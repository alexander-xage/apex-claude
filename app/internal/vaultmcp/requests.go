package vaultmcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"apex/app/internal/vault"
)

const (
	maxRequestNameLen   = 120
	maxRequestReasonLen = 500
	maxRequestFieldLen  = 256
	maxRequestListItems = 32
)

var (
	// ErrRequestBrokerUnavailable is returned when vault_request_entry is called without an interactive broker.
	ErrRequestBrokerUnavailable = errors.New("vaultmcp: interactive vault entry requests are unavailable")

	requestEnvVarPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	forbiddenSecretArgKeys = map[string]struct{}{
		"value":           {},
		"secret":          {},
		"secretvalue":     {},
		"password":        {},
		"pass":            {},
		"seed":            {},
		"totp":            {},
		"totpseed":        {},
		"otpauth":         {},
		"token":           {},
		"apikey":          {},
		"privatekey":      {},
		"sshprivatekey":   {},
		"passphrase":      {},
		"sshpassphrase":   {},
		"credentialvalue": {},
	}
)

// VaultRequestEntryArgs are the strict metadata-only arguments to vault_request_entry.
// Raw secret material (value, password, seed, SSH private key, passphrase) is NEVER accepted.
type VaultRequestEntryArgs struct {
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Reason       string   `json:"reason"`
	EnvVar       string   `json:"envVar,omitempty"`
	Domains      []string `json:"domains,omitempty"`
	Username     string   `json:"username,omitempty"`
	Issuer       string   `json:"issuer,omitempty"`
	Account      string   `json:"account,omitempty"`
	AllowedHosts []string `json:"allowedHosts,omitempty"`
	Scope        string   `json:"scope,omitempty"`
}

// VaultEntryRequest represents a pending agent request for the user to add a credential
// directly into the encrypted Vault via the local masked UI prompt.
type VaultEntryRequest struct {
	ID           string               `json:"id"`
	ThreadID     string               `json:"threadId,omitempty"`
	Caller       string               `json:"caller,omitempty"`
	Kind         vault.CredentialKind `json:"kind"`
	Name         string               `json:"name"`
	Reason       string               `json:"reason"`
	EnvVar       string               `json:"envVar,omitempty"`
	Domains      []string             `json:"domains,omitempty"`
	Username     string               `json:"username,omitempty"`
	Issuer       string               `json:"issuer,omitempty"`
	Account      string               `json:"account,omitempty"`
	AllowedHosts []string             `json:"allowedHosts,omitempty"`
	Scope        string               `json:"scope,omitempty"`
	CreatedAt    time.Time            `json:"createdAt"`
}

// VaultEntryRequestResult is returned by Options.RequestEntryBroker after the user
// approves (creating an encrypted Vault credential) or denies a pending request.
// Credential contains ONLY non-secret metadata (never raw secret values).
type VaultEntryRequestResult struct {
	Approved   bool                     `json:"approved"`
	Reason     string                   `json:"reason,omitempty"`
	Credential *vault.CredentialSummary `json:"credential,omitempty"`
}

type vaultRequestEntryToolResult struct {
	Approved     bool                     `json:"approved"`
	Reason       string                   `json:"reason,omitempty"`
	ID           string                   `json:"id,omitempty"`
	Name         string                   `json:"name,omitempty"`
	Kind         vault.CredentialKind     `json:"kind,omitempty"`
	Scope        string                   `json:"scope,omitempty"`
	EnvVar       string                   `json:"envVar,omitempty"`
	Domains      []string                 `json:"domains,omitempty"`
	Username     string                   `json:"username,omitempty"`
	Issuer       string                   `json:"issuer,omitempty"`
	Account      string                   `json:"account,omitempty"`
	AllowedHosts []string                 `json:"allowedHosts,omitempty"`
	Credential   *vault.CredentialSummary `json:"credential,omitempty"`
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func rejectRawSecretFields(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil
	}
	for k := range obj {
		norm := strings.ToLower(strings.TrimSpace(k))
		norm = strings.ReplaceAll(norm, "_", "")
		norm = strings.ReplaceAll(norm, "-", "")
		if _, forbidden := forbiddenSecretArgKeys[norm]; forbidden {
			return fmt.Errorf("vault_request_entry must not accept raw secret field %q; only the user enters secrets in the Vault prompt", k)
		}
	}
	return nil
}

func generateVaultRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("vreq_%d", time.Now().UnixNano())
	}
	return "vreq_" + hex.EncodeToString(b[:])
}

func validateAndBuildEntryRequest(callerID, defaultScope string, rawArgs json.RawMessage) (VaultEntryRequest, error) {
	if err := rejectRawSecretFields(rawArgs); err != nil {
		return VaultEntryRequest{}, err
	}

	var args VaultRequestEntryArgs
	if err := decodeStrict(rawArgs, &args); err != nil {
		return VaultEntryRequest{}, fmt.Errorf("vault_request_entry arguments: %w", err)
	}

	kind := vault.CredentialKind(strings.TrimSpace(args.Kind))
	switch kind {
	case vault.KindSecret, vault.KindPassword, vault.KindAuthCode, vault.KindSSHKey:
	default:
		return VaultEntryRequest{}, fmt.Errorf("invalid kind %q (expected secret, password, auth_code, or ssh_key)", args.Kind)
	}

	if containsControlChars(args.Name) {
		return VaultEntryRequest{}, errors.New("name must not contain control characters")
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return VaultEntryRequest{}, errors.New("vault_request_entry requires name")
	}
	if len(name) > maxRequestNameLen {
		return VaultEntryRequest{}, fmt.Errorf("name exceeds maximum length of %d characters", maxRequestNameLen)
	}

	if containsControlChars(args.Reason) {
		return VaultEntryRequest{}, errors.New("reason must not contain control characters")
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return VaultEntryRequest{}, errors.New("vault_request_entry requires reason")
	}
	if len(reason) > maxRequestReasonLen {
		return VaultEntryRequest{}, fmt.Errorf("reason exceeds maximum length of %d characters", maxRequestReasonLen)
	}

	for fieldName, val := range map[string]string{
		"envVar":   args.EnvVar,
		"username": args.Username,
		"issuer":   args.Issuer,
		"account":  args.Account,
		"scope":    args.Scope,
	} {
		if containsControlChars(val) {
			return VaultEntryRequest{}, fmt.Errorf("%s must not contain control characters", fieldName)
		}
		if len(strings.TrimSpace(val)) > maxRequestFieldLen {
			return VaultEntryRequest{}, fmt.Errorf("%s exceeds maximum length of %d characters", fieldName, maxRequestFieldLen)
		}
	}

	envVar := strings.TrimSpace(args.EnvVar)
	if envVar != "" && !requestEnvVarPattern.MatchString(envVar) {
		return VaultEntryRequest{}, fmt.Errorf("invalid envVar %q", args.EnvVar)
	}

	if len(args.Domains) > maxRequestListItems {
		return VaultEntryRequest{}, fmt.Errorf("domains exceeds maximum of %d entries", maxRequestListItems)
	}
	for _, d := range args.Domains {
		if containsControlChars(d) {
			return VaultEntryRequest{}, errors.New("domains must not contain control characters")
		}
	}
	var domains []string
	if len(args.Domains) > 0 {
		norm, err := vault.NormalizeDomains(args.Domains)
		if err != nil {
			return VaultEntryRequest{}, fmt.Errorf("domains: %w", err)
		}
		domains = norm
	}

	if len(args.AllowedHosts) > maxRequestListItems {
		return VaultEntryRequest{}, fmt.Errorf("allowedHosts exceeds maximum of %d entries", maxRequestListItems)
	}
	var allowedHosts []string
	if len(args.AllowedHosts) > 0 {
		seen := make(map[string]struct{}, len(args.AllowedHosts))
		allowedHosts = make([]string, 0, len(args.AllowedHosts))
		for _, h := range args.AllowedHosts {
			if containsControlChars(h) {
				return VaultEntryRequest{}, errors.New("allowedHosts must not contain control characters")
			}
			for _, part := range strings.Split(h, ",") {
				p := strings.TrimSpace(part)
				if p == "" {
					continue
				}
				if len(p) > maxRequestFieldLen {
					return VaultEntryRequest{}, fmt.Errorf("allowedHost exceeds maximum length of %d characters", maxRequestFieldLen)
				}
				key := strings.ToLower(p)
				if _, dup := seen[key]; !dup {
					seen[key] = struct{}{}
					allowedHosts = append(allowedHosts, p)
				}
			}
		}
	}

	scope := strings.TrimSpace(args.Scope)
	if scope == "" {
		if strings.TrimSpace(defaultScope) != "" {
			scope = strings.TrimSpace(defaultScope)
		} else {
			scope = "global"
		}
	}

	threadID := ""
	if callerID != "" && callerID != CallerExternalMCP {
		threadID = callerID
	}

	return VaultEntryRequest{
		ID:           generateVaultRequestID(),
		ThreadID:     threadID,
		Caller:       callerID,
		Kind:         kind,
		Name:         name,
		Reason:       reason,
		EnvVar:       envVar,
		Domains:      domains,
		Username:     strings.TrimSpace(args.Username),
		Issuer:       strings.TrimSpace(args.Issuer),
		Account:      strings.TrimSpace(args.Account),
		AllowedHosts: allowedHosts,
		Scope:        scope,
		CreatedAt:    time.Now().UTC(),
	}, nil
}

func (s *Server) handleRequestEntry(ctx context.Context, callerID string, rawArgs json.RawMessage) (any, *rpcError) {
	req, err := validateAndBuildEntryRequest(callerID, s.workspaceForCaller(callerID), rawArgs)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}

	broker := s.requestEntryBroker
	if broker == nil {
		return toolOutcome(nil, ErrRequestBrokerUnavailable), nil
	}

	res, err := broker(ctx, req)
	if err != nil {
		return toolOutcome(nil, err), nil
	}

	if !res.Approved {
		reason := strings.TrimSpace(res.Reason)
		if reason == "" {
			reason = "user denied vault entry request"
		}
		return toolOutcome(vaultRequestEntryToolResult{
			Approved: false,
			Reason:   reason,
		}, nil), nil
	}

	if res.Credential == nil {
		return toolOutcome(nil, errors.New("vaultmcp: approved vault entry missing credential summary")), nil
	}

	cred := *res.Credential
	return toolOutcome(vaultRequestEntryToolResult{
		Approved:     true,
		Reason:       strings.TrimSpace(res.Reason),
		ID:           cred.ID,
		Name:         cred.Name,
		Kind:         cred.Kind,
		Scope:        cred.Scope,
		EnvVar:       cred.EnvVar,
		Domains:      append([]string(nil), cred.Domains...),
		Username:     cred.Username,
		Issuer:       cred.Issuer,
		Account:      cred.Account,
		AllowedHosts: append([]string(nil), cred.AllowedHosts...),
		Credential:   &cred,
	}, nil), nil
}

func requestEntryToolDefinition() toolDefinition {
	return toolDefinition{
		Name:        ToolVaultRequestEntry,
		Description: "Ask the user in chat to add a missing API key, website password, 2FA TOTP authenticator, or SSH key directly into the encrypted Vault via a masked UI prompt. NEVER pass raw secret values; only safe metadata is returned if approved.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind": map[string]any{
					"type":        "string",
					"enum":        []string{"secret", "password", "auth_code", "ssh_key"},
					"description": "Type of credential to request from the user.",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "Suggested display name for the credential in the Vault.",
				},
				"reason": map[string]any{
					"type":        "string",
					"description": "Clear, concise explanation shown to the user describing why this credential is needed.",
				},
				"envVar": map[string]any{
					"type":        "string",
					"description": "Optional suggested environment variable name (for kind=secret, e.g. STRIPE_API_KEY).",
				},
				"domains": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional suggested site domains (for kind=password or kind=auth_code, e.g. [\"github.com\"]).",
				},
				"username": map[string]any{
					"type":        "string",
					"description": "Optional suggested username or email (for kind=password or kind=ssh_key).",
				},
				"issuer": map[string]any{
					"type":        "string",
					"description": "Optional suggested TOTP issuer (for kind=auth_code, e.g. GitHub).",
				},
				"account": map[string]any{
					"type":        "string",
					"description": "Optional suggested TOTP account label (for kind=auth_code).",
				},
				"allowedHosts": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional suggested SSH hosts/VMs (for kind=ssh_key).",
				},
				"scope": map[string]any{
					"type":        "string",
					"description": "Optional suggested scope (\"global\" or a workspace ID).",
				},
			},
			"required":             []string{"kind", "name", "reason"},
			"additionalProperties": false,
		},
	}
}
