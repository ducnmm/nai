package skills

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"nai/internal/docker"
)

type MatchRules struct {
	Origins    []string `json:"origins,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	Keywords   []string `json:"keywords,omitempty"`
}

type Skill struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Match       MatchRules `json:"match,omitempty"`
	Secrets     []string   `json:"secrets,omitempty"`
	Version     int        `json:"version,omitempty"`
	Scope       string     `json:"scope"` // "local" | "global"
	Path        string     `json:"path"`
	Body        string     `json:"-"`
}

var (
	validSkillName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	leakPatterns   = []*regexp.Regexp{
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bsuiprivkey1[a-z0-9]{30,}\b`),
		regexp.MustCompile(`\bghp_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	}
)

func GlobalRootDir() (string, error) {
	base, err := docker.HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "skills"), nil
}

func LocalRootDir() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(wd, ".nai", "skills"), nil
}

// ParseSkillMarkdown parses a SKILL.md document with optional YAML frontmatter.
func ParseSkillMarkdown(raw, fallbackName string) Skill {
	sk := Skill{
		Name:    fallbackName,
		Version: 1,
		Body:    raw,
	}
	trimmed := strings.TrimPrefix(raw, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return sk
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return sk
	}

	section := ""
	listKey := ""
	for _, rawLine := range lines[1:endIdx] {
		line := strings.TrimRight(rawLine, " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		st := strings.TrimSpace(line)

		if strings.HasPrefix(st, "- ") {
			val := unquoteScalar(strings.TrimSpace(strings.TrimPrefix(st, "- ")))
			appendSkillList(&sk, section, listKey, val)
			continue
		}

		colon := strings.IndexByte(st, ':')
		if colon < 0 {
			continue
		}
		key := strings.TrimSpace(st[:colon])
		val := strings.TrimSpace(st[colon+1:])

		if indent == 0 {
			section = ""
			listKey = ""
			switch key {
			case "name":
				if v := unquoteScalar(val); v != "" {
					sk.Name = v
				}
			case "description":
				sk.Description = unquoteScalar(val)
			case "version":
				if n, err := strconv.Atoi(unquoteScalar(val)); err == nil && n > 0 {
					sk.Version = n
				}
			case "secrets":
				if val != "" {
					sk.Secrets = parseInlineList(val)
				} else {
					listKey = "secrets"
				}
			case "match":
				section = "match"
			}
			continue
		}

		if section == "match" {
			listKey = ""
			if val != "" {
				items := parseInlineList(val)
				for _, it := range items {
					appendSkillList(&sk, "match", key, it)
				}
			} else {
				listKey = key
			}
		}
	}
	return sk
}

func appendSkillList(sk *Skill, section, key, val string) {
	if val == "" {
		return
	}
	if section == "" && key == "secrets" {
		sk.Secrets = append(sk.Secrets, val)
		return
	}
	if section == "match" {
		switch key {
		case "origins":
			sk.Match.Origins = append(sk.Match.Origins, val)
		case "extensions":
			sk.Match.Extensions = append(sk.Match.Extensions, val)
		case "keywords":
			sk.Match.Keywords = append(sk.Match.Keywords, val)
		}
	}
}

func unquoteScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func parseInlineList(s string) []string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if inner == "" {
			return nil
		}
		var out []string
		for _, part := range strings.Split(inner, ",") {
			if v := unquoteScalar(part); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	if v := unquoteScalar(s); v != "" {
		return []string{v}
	}
	return nil
}

func loadFromRoot(root, scope string) []Skill {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []Skill
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		mdPath := filepath.Join(root, e.Name(), "SKILL.md")
		b, err := os.ReadFile(mdPath)
		if err != nil {
			continue
		}
		sk := ParseSkillMarkdown(string(b), e.Name())
		sk.Scope = scope
		sk.Path = mdPath
		out = append(out, sk)
	}
	return out
}

// List returns all skills from project-local ./.nai/skills (higher priority) and global ~/.nai/skills.
func List() ([]Skill, error) {
	return ListFromDirs("", "")
}

// ListFromDirs supports dependency-injected directories for clean unit testing.
func ListFromDirs(localDir, globalDir string) ([]Skill, error) {
	if localDir == "" {
		localDir, _ = LocalRootDir()
	}
	if globalDir == "" {
		globalDir, _ = GlobalRootDir()
	}

	seen := map[string]bool{}
	var out []Skill
	for _, pair := range [][2]string{{localDir, "local"}, {globalDir, "global"}} {
		if pair[0] == "" {
			continue
		}
		for _, sk := range loadFromRoot(pair[0], pair[1]) {
			if seen[sk.Name] {
				continue
			}
			seen[sk.Name] = true
			out = append(out, sk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func Read(name string) (*Skill, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("skill %q not found", name)
}

// Match returns skills whose origins, extension IDs, or keywords match the active URLs or query.
func Match(all []Skill, urls []string, query string) []Skill {
	q := strings.ToLower(strings.TrimSpace(query))
	var matched []Skill
	for _, sk := range all {
		if skillMatches(sk, urls, q) {
			matched = append(matched, sk)
		}
	}
	return matched
}

func skillMatches(sk Skill, urls []string, queryLower string) bool {
	for _, rawURL := range urls {
		u := strings.ToLower(strings.TrimSpace(rawURL))
		if u == "" {
			continue
		}
		for _, orig := range sk.Match.Origins {
			if o := strings.ToLower(strings.TrimSpace(orig)); o != "" && strings.HasPrefix(u, o) {
				return true
			}
		}
		for _, extID := range sk.Match.Extensions {
			id := strings.ToLower(strings.TrimSpace(extID))
			if id != "" && strings.Contains(u, "chrome-extension://"+id) {
				return true
			}
		}
	}
	if queryLower != "" {
		if strings.Contains(strings.ToLower(sk.Name), queryLower) ||
			strings.Contains(strings.ToLower(sk.Description), queryLower) {
			return true
		}
		for _, kw := range sk.Match.Keywords {
			if k := strings.ToLower(strings.TrimSpace(kw)); k != "" && strings.Contains(queryLower, k) {
				return true
			}
		}
	}
	return false
}

// CheckForSecretLeaks ensures distilled skills never embed plaintext secrets or API keys.
func CheckForSecretLeaks(content string, boxSecretCheck func(string) (string, bool)) error {
	if boxSecretCheck != nil {
		if keyName, leaked := boxSecretCheck(content); leaked {
			return fmt.Errorf("refused to save skill: content contains plaintext value of box secret %q — use $secret:%s instead", keyName, keyName)
		}
	}
	for _, re := range leakPatterns {
		if re.MatchString(content) {
			return fmt.Errorf("refused to save skill: content appears to contain a raw API key or private key — replace with a placeholder or $secret:<name>")
		}
	}
	return nil
}

// Save writes or updates a SKILL.md under global (~/.nai/skills) or local (./.nai/skills).
func Save(name, scope, content string, boxSecretCheck func(string) (string, bool)) (*Skill, error) {
	return SaveToDir("", name, scope, content, boxSecretCheck)
}

func SaveToDir(overrideRoot, name, scope, content string, boxSecretCheck func(string) (string, bool)) (*Skill, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !validSkillName.MatchString(name) {
		return nil, fmt.Errorf("invalid skill name %q (use lowercase letters, digits, hyphens, underscores)", name)
	}
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("skill content cannot be empty")
	}
	if err := CheckForSecretLeaks(content, boxSecretCheck); err != nil {
		return nil, err
	}

	root := overrideRoot
	if root == "" {
		var err error
		if scope == "local" {
			root, err = LocalRootDir()
		} else {
			scope = "global"
			root, err = GlobalRootDir()
		}
		if err != nil {
			return nil, err
		}
	}
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	mdPath := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(mdPath, []byte(content), 0o644); err != nil {
		return nil, err
	}
	sk := ParseSkillMarkdown(content, name)
	sk.Scope = scope
	sk.Path = mdPath
	return &sk, nil
}

// Add installs a skill directory (containing SKILL.md) from a local path or git URL into ~/.nai/skills/<name>.
func Add(source, overrideName string) (*Skill, error) {
	srcDir := source
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "git@") {
		tmpDir, err := os.MkdirTemp("", "nai-skill-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmpDir)
		cmd := exec.Command("git", "clone", "--depth", "1", source, tmpDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git clone failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		srcDir = tmpDir
	} else {
		abs, err := filepath.Abs(source)
		if err != nil {
			return nil, err
		}
		srcDir = abs
	}

	raw, err := os.ReadFile(filepath.Join(srcDir, "SKILL.md"))
	if err != nil {
		return nil, fmt.Errorf("SKILL.md not found in %s", srcDir)
	}
	sk := ParseSkillMarkdown(string(raw), filepath.Base(srcDir))
	if overrideName != "" {
		sk.Name = overrideName
	}
	sk.Name = strings.ToLower(strings.TrimSpace(sk.Name))
	if !validSkillName.MatchString(sk.Name) {
		return nil, fmt.Errorf("invalid skill name %q", sk.Name)
	}

	root, err := GlobalRootDir()
	if err != nil {
		return nil, err
	}
	dst := filepath.Join(root, sk.Name)
	_ = os.RemoveAll(dst)
	if err := copyDir(srcDir, dst); err != nil {
		return nil, err
	}
	sk.Scope = "global"
	sk.Path = filepath.Join(dst, "SKILL.md")
	return &sk, nil
}

func Remove(name string) error {
	root, err := GlobalRootDir()
	if err != nil {
		return err
	}
	dst := filepath.Join(root, name)
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		return fmt.Errorf("global skill %q not installed", name)
	}
	return os.RemoveAll(dst)
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if info, err := d.Info(); err == nil {
			mode = info.Mode()
		}
		return os.WriteFile(target, data, mode)
	})
}

// FormatIndex builds a compact Progressive Disclosure index for MCP Instructions.
func FormatIndex(all []Skill) string {
	if len(all) == 0 {
		return "(no hot skills installed yet — solve a flow cold, call skill(action='trace'), then skill(action='save') to promote it to a hot skill)"
	}
	var b strings.Builder
	for _, sk := range all {
		fmt.Fprintf(&b, "- %s (%s): %s", sk.Name, sk.Scope, sk.Description)
		var triggers []string
		triggers = append(triggers, sk.Match.Origins...)
		for _, ext := range sk.Match.Extensions {
			triggers = append(triggers, "ext:"+ext)
		}
		if len(triggers) > 0 {
			fmt.Fprintf(&b, " [match: %s]", strings.Join(triggers, ", "))
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}
