package shell

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"apex/internal/layout"
	"apex/internal/skills"
)

// Doc caps: git.md and tiers.md are small by design, a skill body is a page or two.
const (
	maxDocBytes   = 64 << 10
	maxSkillBytes = 256 << 10
)

// MarkdownTable is one pipe table from a markdown file, under the nearest heading above it.
type MarkdownTable struct {
	Heading string     `json:"heading"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

// PolicyRow is one row of git.md's convention table.
type PolicyRow struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Worker merge policies, from git.md's "Worker merge" row (git-discipline's default is on-request).
const (
	MergeOnRequest         = "on-request"
	MergeAfterVerification = "after-verification"
)

// GitPolicy is <state>/git.md as git-discipline reads it. A missing file or row falls back to the skill's defaults;
// an unfilled template placeholder ({{...}}) counts as missing. Conventional is true when the message format names
// Conventional Commits, which makes a merge message mandatory and checked.
type GitPolicy struct {
	Path         string      `json:"path"`
	Exists       bool        `json:"exists"`
	Rows         []PolicyRow `json:"rows"`
	WorkerMerge  string      `json:"workerMerge"`
	Conventional bool        `json:"conventional"`
	Markdown     string      `json:"markdown"`
}

// TiersDoc is <state>/tiers.md: its tables parsed generically, the raw markdown (capped at 64KiB) as a fallback, and
// the tier names skills may ask for.
type TiersDoc struct {
	Path       string          `json:"path"`
	Exists     bool            `json:"exists"`
	Tables     []MarkdownTable `json:"tables"`
	KnownTiers []string        `json:"knownTiers"`
	Markdown   string          `json:"markdown"`
	Truncated  bool            `json:"truncated"`
}

// readCapped reads at most max bytes of path. A missing file is not an error.
func readCapped(path string, max int) (string, bool, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return "", true, false, err
	}
	if len(data) > max {
		return string(data[:max]), true, true, nil
	}
	return string(data), true, false, nil
}

func readGitPolicy(path string) GitPolicy {
	p := GitPolicy{Path: path, Rows: []PolicyRow{}, WorkerMerge: MergeOnRequest}
	md, ok, _, err := readCapped(path, maxDocBytes)
	if err != nil || !ok {
		return p
	}
	p.Exists, p.Markdown = true, md
	for _, t := range parseTables(md) {
		if len(t.Columns) < 2 || !strings.EqualFold(t.Columns[0], "Convention") {
			continue
		}
		for _, row := range t.Rows {
			if len(row) < 2 || row[0] == "" || strings.Contains(row[1], "{{") {
				continue
			}
			p.Rows = append(p.Rows, PolicyRow{Key: row[0], Value: row[1]})
			key, val := strings.ToLower(row[0]), strings.ToLower(row[1])
			switch key {
			case "worker merge":
				if strings.Contains(val, "after verification") {
					p.WorkerMerge = MergeAfterVerification
				}
			case "message format":
				p.Conventional = strings.Contains(val, "conventional")
			}
		}
	}
	return p
}

func readTiers(path string) TiersDoc {
	d := TiersDoc{Path: path, Tables: []MarkdownTable{}, KnownTiers: append([]string(nil), skills.Tiers...)}
	md, ok, cut, err := readCapped(path, maxDocBytes)
	if err != nil || !ok {
		return d
	}
	d.Exists, d.Markdown, d.Truncated, d.Tables = true, md, cut, parseTables(md)
	return d
}

// parseTables finds every pipe table (a header row, then a |---| separator row) in md.
func parseTables(md string) []MarkdownTable {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	tables := []MarkdownTable{}
	heading := ""
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if h, ok := headingText(line); ok {
			heading = h
			continue
		}
		if !strings.HasPrefix(line, "|") || i+1 >= len(lines) || !isSeparator(strings.TrimSpace(lines[i+1])) {
			continue
		}
		t := MarkdownTable{Heading: heading, Columns: splitRow(line), Rows: [][]string{}}
		i += 2
		for ; i < len(lines); i++ {
			row := strings.TrimSpace(lines[i])
			if !strings.HasPrefix(row, "|") {
				break
			}
			t.Rows = append(t.Rows, splitRow(row))
		}
		i-- // reread the line that ended the table
		tables = append(tables, t)
	}
	return tables
}

func headingText(line string) (string, bool) {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(line) || line[n] != ' ' {
		return "", false
	}
	return strings.TrimSpace(line[n:]), true
}

func isSeparator(line string) bool {
	if !strings.HasPrefix(line, "|") {
		return false
	}
	cells := splitRow(line)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		c = strings.Trim(c, ":")
		if c == "" || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

// splitRow splits a table row into trimmed cells; an escaped \| stays inside its cell.
func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = line[:len(line)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cur.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

// ---- Skills ----

// SkillSummary is a discovered skill: skills.Skill's fields plus its ref (name or domain/name), its search score
// (0 outside a search) and every way it breaks the frontmatter schema.
type SkillSummary struct {
	Name        string   `json:"name"`
	Ref         string   `json:"ref"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`
	Tier        string   `json:"tier,omitempty"`
	Tags        []string `json:"tags"`
	Triggers    []string `json:"triggers"`
	Inputs      []string `json:"inputs"`
	Outputs     []string `json:"outputs"`
	Verify      []string `json:"verify"`
	Requires    []string `json:"requires"`
	Path        string   `json:"path"`
	Source      string   `json:"source"`
	Domain      string   `json:"domain"`
	Shadows     []string `json:"shadows"`
	Score       int      `json:"score"`
	Issues      []string `json:"issues"`
}

// SkillList is the skills found from a repo, as `apex skill list` or `apex skill search` would find them there.
type SkillList struct {
	Skills   []SkillSummary `json:"skills"`
	Warnings []string       `json:"warnings"`
}

// SkillDetail is a skill with its SKILL.md (capped at 256KiB).
type SkillDetail struct {
	SkillSummary
	Body      string `json:"body"`
	Truncated bool   `json:"truncated"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func skillSummary(sk *skills.Skill, score int) SkillSummary {
	return SkillSummary{Name: sk.Name, Ref: sk.Ref(), Description: sk.Description, Kind: sk.Kind, Tier: sk.Tier,
		Tags: nonNil(sk.Tags), Triggers: nonNil(sk.Triggers), Inputs: nonNil(sk.Inputs), Outputs: nonNil(sk.Outputs),
		Verify: nonNil(sk.Verify), Requires: nonNil(sk.Requires), Path: sk.Path, Source: sk.Source, Domain: sk.Domain,
		Shadows: nonNil(sk.Shadows), Score: score, Issues: nonNil(skills.Check(sk))}
}

func (s *ApexService) discover(repoPath string) ([]*skills.Skill, []string, error) {
	r, err := s.resolve(repoPath)
	if err != nil {
		return nil, nil, err
	}
	found, warnings := skills.Discover(layout.SkillRoots(r.root))
	return found, nonNil(warnings), nil
}

// ListSkills lists every skill discovered from the repo, by name; a non-empty query returns the best matches instead,
// best first. limit > 0 caps the result.
func (s *ApexService) ListSkills(repoPath, query string, limit int) (SkillList, error) {
	found, warnings, err := s.discover(repoPath)
	if err != nil {
		return SkillList{}, err
	}
	out := SkillList{Skills: []SkillSummary{}, Warnings: warnings}
	if strings.TrimSpace(query) != "" {
		for _, h := range skills.Search(found, query, limit) {
			out.Skills = append(out.Skills, skillSummary(h.Skill, h.Score))
		}
		return out, nil
	}
	for _, sk := range found {
		if limit > 0 && len(out.Skills) == limit {
			break
		}
		out.Skills = append(out.Skills, skillSummary(sk, 0))
	}
	return out, nil
}

// GetSkill reads one skill, by name or domain/name, with its SKILL.md.
func (s *ApexService) GetSkill(repoPath, ref string) (SkillDetail, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return SkillDetail{}, apexErr(CodeUsage, "skill ref is empty")
	}
	found, _, err := s.discover(repoPath)
	if err != nil {
		return SkillDetail{}, err
	}
	sk := skills.Find(found, ref)
	if sk == nil {
		return SkillDetail{}, apexErr(CodeNotFound, "no skill %q", ref)
	}
	body, _, cut, err := readCapped(sk.Path, maxSkillBytes)
	if err != nil {
		return SkillDetail{}, coded(err)
	}
	return SkillDetail{SkillSummary: skillSummary(sk, 0), Body: body, Truncated: cut}, nil
}
