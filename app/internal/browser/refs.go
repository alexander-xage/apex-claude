package browser

import (
	"fmt"
	"strings"
)

const (
	defaultMaxSnapshotNodes = 400
	redactedVaultValue      = "[REDACTED:vault]"
)

// SnapshotBuildOptions controls BuildSnapshot filtering and capping.
type SnapshotBuildOptions struct {
	TabID    string
	Epoch    uint64
	Mode     string // "interactive" | "full" | "text"
	MaxNodes int
}

// BuildSnapshot transforms raw DOM+AX nodes into token-dense @e1..@eN refs and
// human/LLM-readable treeText. ALWAYS masks node.Tainted || inputType=="password"
// values as "[REDACTED:vault]" and scrubs all text through taint.Scrub.
func BuildSnapshot(raw RawDOMSnapshot, opts SnapshotBuildOptions, taint *TabTaintSet) (SnapshotResult, map[string]DOMRef) {
	maxNodes := opts.MaxNodes
	if maxNodes <= 0 {
		maxNodes = defaultMaxSnapshotNodes
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "interactive"
	}

	scrub := func(s string) string {
		if taint == nil || s == "" {
			return s
		}
		out, _ := taint.Scrub(s)
		return out
	}

	humanReq, humanReason := DetectHumanChallenge(raw)
	refs := make([]DOMRef, 0, minInt(len(raw.Nodes), maxNodes))
	refMap := make(map[string]DOMRef, minInt(len(raw.Nodes), maxNodes))

	var tree strings.Builder
	title := scrub(strings.TrimSpace(raw.Title))
	if title != "" {
		fmt.Fprintf(&tree, "Page: %s\n", title)
	}
	if raw.URL != "" {
		fmt.Fprintf(&tree, "URL: %s\n", scrub(raw.URL))
	}
	if humanReq {
		fmt.Fprintf(&tree, "[HUMAN ACTION REQUIRED: %s — stop and ask operator to complete verification]\n", humanReason)
	}

	if mode == "text" {
		if strings.TrimSpace(raw.TextContent) != "" {
			tree.WriteString("\n")
			tree.WriteString(scrub(strings.TrimSpace(raw.TextContent)))
			tree.WriteByte('\n')
		}
		return SnapshotResult{
			TabID:         opts.TabID,
			CommittedURL:  scrub(raw.URL),
			Origin:        raw.Origin,
			Title:         title,
			SnapshotEpoch: opts.Epoch,
			Refs:          refs,
			TreeText:      tree.String(),
			HumanRequired: humanReq,
			HumanReason:   humanReason,
		}, refMap
	}

	topOrigin, _ := ExtractOrigin(raw.Origin)
	if topOrigin == "" {
		topOrigin, _ = ExtractOrigin(raw.URL)
	}

	nextID := 1
	for _, n := range raw.Nodes {
		if nextID > maxNodes {
			fmt.Fprintf(&tree, "... (truncated at %d nodes)\n", maxNodes)
			break
		}
		if !n.Visible && !n.Focused && !n.Tainted {
			continue
		}
		isInteractive := isNodeInteractive(n)
		if mode == "interactive" && !isInteractive && !n.Tainted {
			continue
		}

		tag := strings.ToLower(strings.TrimSpace(n.Tag))
		inputType := strings.ToLower(strings.TrimSpace(n.InputType))
		isSecretField := n.Tainted || inputType == "password"

		val := ""
		if isSecretField {
			val = redactedVaultValue
		} else {
			val = scrub(n.Value)
		}

		label := scrub(strings.TrimSpace(n.Label))
		if label == "" {
			label = scrub(strings.TrimSpace(n.Text))
		}
		name := scrub(strings.TrimSpace(n.Name))
		placeholder := scrub(strings.TrimSpace(n.Placeholder))
		role := strings.TrimSpace(n.Role)
		if role == "" {
			role = inferRole(tag, inputType)
		}

		frameOrigin := strings.TrimSpace(n.FrameOrigin)
		if frameOrigin == "" {
			frameOrigin = topOrigin
		} else if norm, opaque := ExtractOrigin(frameOrigin); !opaque {
			frameOrigin = norm
		}
		crossOrigin := topOrigin != "" && frameOrigin != "" && !strings.EqualFold(topOrigin, frameOrigin)

		refID := fmt.Sprintf("@e%d", nextID)
		nextID++

		dr := DOMRef{
			Ref:             refID,
			Role:            role,
			Tag:             tag,
			Name:            name,
			Label:           truncateText(label, 120),
			InputType:       inputType,
			Autocomplete:    strings.TrimSpace(n.Autocomplete),
			Placeholder:     truncateText(placeholder, 80),
			Value:           truncateText(val, 120),
			Disabled:        n.Disabled,
			Checked:         n.Checked,
			Focused:         n.Focused,
			Tainted:         isSecretField,
			FrameOrigin:     frameOrigin,
			Rect:            n.Rect,
			BackendNodeID:   n.BackendNodeID,
			FormBackendID:   n.FormBackendID,
			CrossOriginOnly: crossOrigin,
		}
		refs = append(refs, dr)
		refMap[refID] = dr

		writeRefLine(&tree, dr)
	}

	if len(refs) == 0 && strings.TrimSpace(raw.TextContent) != "" {
		tree.WriteString(scrub(truncateText(strings.TrimSpace(raw.TextContent), 2000)))
		tree.WriteByte('\n')
	}

	return SnapshotResult{
		TabID:         opts.TabID,
		CommittedURL:  scrub(raw.URL),
		Origin:        raw.Origin,
		Title:         title,
		SnapshotEpoch: opts.Epoch,
		Refs:          refs,
		TreeText:      tree.String(),
		HumanRequired: humanReq,
		HumanReason:   humanReason,
	}, refMap
}

func isNodeInteractive(n RawDOMNode) bool {
	if n.Interactive {
		return true
	}
	tag := strings.ToLower(strings.TrimSpace(n.Tag))
	switch tag {
	case "a", "button", "input", "select", "textarea", "summary":
		return true
	}
	role := strings.ToLower(strings.TrimSpace(n.Role))
	switch role {
	case "button", "link", "textbox", "searchbox", "checkbox", "radio", "combobox", "listbox", "menuitem", "tab", "switch", "option":
		return true
	}
	return false
}

func inferRole(tag, inputType string) string {
	switch tag {
	case "a":
		return "link"
	case "button":
		return "button"
	case "select":
		return "combobox"
	case "textarea":
		return "textbox"
	case "input":
		switch inputType {
		case "submit", "button", "reset":
			return "button"
		case "checkbox":
			return "checkbox"
		case "radio":
			return "radio"
		case "search":
			return "searchbox"
		default:
			return "textbox"
		}
	default:
		return tag
	}
}

func writeRefLine(b *strings.Builder, r DOMRef) {
	b.WriteString(r.Ref)
	b.WriteByte(' ')
	if r.Tag == "input" && r.InputType != "" {
		fmt.Fprintf(b, "input[%s]", r.InputType)
	} else if r.Role != "" {
		b.WriteString(r.Role)
	} else {
		b.WriteString(r.Tag)
	}
	if r.Name != "" {
		fmt.Fprintf(b, " name=%q", r.Name)
	}
	if r.Label != "" {
		fmt.Fprintf(b, " %q", r.Label)
	} else if r.Placeholder != "" {
		fmt.Fprintf(b, " placeholder=%q", r.Placeholder)
	}
	if r.Value != "" {
		fmt.Fprintf(b, " value=%q", r.Value)
	}
	if r.Autocomplete != "" {
		fmt.Fprintf(b, " autocomplete=%q", r.Autocomplete)
	}
	if r.Tainted {
		b.WriteString(" [tainted]")
	}
	if r.Disabled {
		b.WriteString(" [disabled]")
	}
	if r.Checked {
		b.WriteString(" [checked]")
	}
	if r.CrossOriginOnly {
		fmt.Fprintf(b, " [cross-origin:%s]", r.FrameOrigin)
	}
	b.WriteByte('\n')
}

func truncateText(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
