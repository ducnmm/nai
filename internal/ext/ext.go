package ext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nai/internal/docker"
)

// Manifest defines a pi-style nai extension (chrome | recipe | tool).
type Manifest struct {
	Name        string         `json:"name"`
	Type        string         `json:"type"` // "chrome" | "recipe" | "tool"
	Description string         `json:"description,omitempty"`
	Script      string         `json:"script,omitempty"`       // for type="recipe" (default "install.sh")
	Command     string         `json:"command,omitempty"`      // for type="tool"
	Args        []string       `json:"args,omitempty"`         // for type="tool"
	InputSchema map[string]any `json:"input_schema,omitempty"` // for type="tool"
	Dir         string         `json:"-"`
}

func RootDir() (string, error) {
	base, err := docker.HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "extensions"), nil
}

func LoadManifest(dir string) (*Manifest, error) {
	// 1. Explicit nai-ext.json
	if b, err := os.ReadFile(filepath.Join(dir, "nai-ext.json")); err == nil {
		var m Manifest
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("invalid nai-ext.json in %s: %w", dir, err)
		}
		if m.Name == "" {
			m.Name = filepath.Base(dir)
		}
		if m.Type == "recipe" && m.Script == "" {
			m.Script = "install.sh"
		}
		m.Dir = dir
		return &m, nil
	}
	// 2. Auto-detect unpacked Chrome extension via manifest.json
	if b, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
		var cm struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		_ = json.Unmarshal(b, &cm)
		return &Manifest{
			Name:        filepath.Base(dir),
			Type:        "chrome",
			Description: cm.Description,
			Dir:         dir,
		}, nil
	}
	// 3. Auto-detect bare recipe via install.sh
	if _, err := os.Stat(filepath.Join(dir, "install.sh")); err == nil {
		return &Manifest{
			Name:        filepath.Base(dir),
			Type:        "recipe",
			Description: "Box provisioning script (install.sh)",
			Script:      "install.sh",
			Dir:         dir,
		}, nil
	}
	return nil, fmt.Errorf("no nai-ext.json, manifest.json (Chrome), or install.sh found in %s", dir)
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
		info, _ := d.Info()
		mode := fs.FileMode(0o644)
		if info != nil {
			mode = info.Mode()
		}
		return os.WriteFile(target, data, mode)
	})
}

// Add installs an extension from a local directory or git URL into ~/.nai/extensions/<type>/<name>.
func Add(source, overrideName string) (*Manifest, error) {
	srcDir := source
	tmpDir := ""
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "git@") {
		var err error
		tmpDir, err = os.MkdirTemp("", "nai-ext-*")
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

	m, err := LoadManifest(srcDir)
	if err != nil {
		return nil, err
	}
	if overrideName != "" {
		m.Name = overrideName
	}
	if m.Type != "chrome" && m.Type != "recipe" && m.Type != "tool" {
		return nil, fmt.Errorf("unsupported extension type %q (expected chrome, recipe, or tool)", m.Type)
	}

	root, err := RootDir()
	if err != nil {
		return nil, err
	}
	dst := filepath.Join(root, m.Type, m.Name)
	_ = os.RemoveAll(dst)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return nil, err
	}
	if err := copyDir(srcDir, dst); err != nil {
		return nil, err
	}
	m.Dir = dst
	return m, nil
}

// List returns all installed extensions (global ~/.nai/extensions + optional local ./.nai/extensions).
func List() ([]Manifest, error) {
	var roots []string
	if r, err := RootDir(); err == nil {
		roots = append(roots, r)
	}
	if wd, err := os.Getwd(); err == nil {
		localRoot := filepath.Join(wd, ".nai", "extensions")
		if _, err := os.Stat(localRoot); err == nil {
			roots = append(roots, localRoot)
		}
	}

	seen := map[string]bool{}
	var out []Manifest
	for _, root := range roots {
		for _, typ := range []string{"chrome", "recipe", "tool"} {
			entries, err := os.ReadDir(filepath.Join(root, typ))
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				dir := filepath.Join(root, typ, e.Name())
				m, err := LoadManifest(dir)
				if err != nil {
					continue
				}
				key := m.Type + "/" + m.Name
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, *m)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func Find(typ, name string) (*Manifest, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	for i := range all {
		if (typ == "" || all[i].Type == typ) && all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("extension %q not found", name)
}

func Remove(name string) error {
	root, err := RootDir()
	if err != nil {
		return err
	}
	removed := false
	for _, typ := range []string{"chrome", "recipe", "tool"} {
		p := filepath.Join(root, typ, name)
		if _, err := os.Stat(p); err == nil {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
			removed = true
		}
	}
	if !removed {
		return fmt.Errorf("extension %q not installed", name)
	}
	return nil
}

// ResolveChromeExt resolves either an installed chrome extension name or a filesystem path.
func ResolveChromeExt(spec string) string {
	if m, err := Find("chrome", spec); err == nil {
		return m.Dir
	}
	return spec
}

// RunTool executes a type="tool" MCP plugin with JSON args on stdin and box env vars.
func RunTool(ctx context.Context, m Manifest, argsJSON []byte, boxName string, uiPort, cdpPort int) (string, error) {
	if m.Command == "" {
		return "", fmt.Errorf("tool extension %q has empty command", m.Name)
	}
	tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, m.Command, m.Args...)
	cmd.Dir = m.Dir
	boxDir, _ := docker.BoxDir(boxName)
	cmd.Env = append(os.Environ(),
		"NAI_BOX="+boxName,
		fmt.Sprintf("NAI_UI_PORT=%d", uiPort),
		fmt.Sprintf("NAI_CDP_PORT=%d", cdpPort),
		"NAI_BOX_DIR="+boxDir,
	)
	if len(argsJSON) == 0 {
		argsJSON = []byte("{}")
	}
	cmd.Stdin = bytes.NewReader(argsJSON)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("extension %s failed: %w (%s)", m.Name, err, msg)
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "ok", nil
	}
	return out, nil
}
