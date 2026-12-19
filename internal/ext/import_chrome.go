package ext

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

type BrowserExt struct {
	Browser     string `json:"browser"`
	Profile     string `json:"profile"`
	ID          string `json:"id"`
	Version     string `json:"version"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Dir         string `json:"dir"`
}

var (
	chromeIDPattern = regexp.MustCompile(`^[a-p]{32}$`)
	msgPlaceholder  = regexp.MustCompile(`^__MSG_(.+)__$`)
	slugCleaner     = regexp.MustCompile(`[^a-z0-9]+`)
)

func resolveManifestString(extDir, raw string) string {
	raw = strings.TrimSpace(raw)
	m := msgPlaceholder.FindStringSubmatch(raw)
	if len(m) != 2 {
		return raw
	}
	key := m[1]
	for _, loc := range []string{"en", "en_US", "en_GB"} {
		p := filepath.Join(extDir, "_locales", loc, "messages.json")
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var msgs map[string]struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &msgs) != nil {
			continue
		}
		if v, ok := msgs[key]; ok && v.Message != "" {
			return v.Message
		}
		for k, v := range msgs {
			if strings.EqualFold(k, key) && v.Message != "" {
				return v.Message
			}
		}
	}
	return raw
}

func slugifyName(name, fallbackID string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugCleaner.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 32 {
		s = strings.Trim(s[:32], "-")
	}
	if s == "" {
		return fallbackID
	}
	return s
}

func browserSearchRoots() [][2]string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	if runtime.GOOS == "darwin" {
		appSup := filepath.Join(home, "Library", "Application Support")
		return [][2]string{
			{"Chrome", filepath.Join(appSup, "Google", "Chrome")},
			{"Brave", filepath.Join(appSup, "BraveSoftware", "Brave-Browser")},
			{"Arc", filepath.Join(appSup, "Arc", "User Data")},
			{"Chromium", filepath.Join(appSup, "Chromium")},
		}
	}
	cfg := filepath.Join(home, ".config")
	return [][2]string{
		{"Chrome", filepath.Join(cfg, "google-chrome")},
		{"Brave", filepath.Join(cfg, "BraveSoftware", "Brave-Browser")},
		{"Chromium", filepath.Join(cfg, "chromium")},
	}
}

// ScanExtensionRoot scans a single browser profile's Extensions directory for unpacked extension code.
// It ONLY reads manifest.json and _locales — never cookies, Login Data, or wallet storage.
func ScanExtensionRoot(browser, profile, extRoot string) []BrowserExt {
	idEntries, err := os.ReadDir(extRoot)
	if err != nil {
		return nil
	}
	var out []BrowserExt
	for _, idEnt := range idEntries {
		if !idEnt.IsDir() || !chromeIDPattern.MatchString(idEnt.Name()) {
			continue
		}
		idDir := filepath.Join(extRoot, idEnt.Name())
		verEntries, err := os.ReadDir(idDir)
		if err != nil {
			continue
		}
		var vers []string
		for _, v := range verEntries {
			if v.IsDir() {
				vers = append(vers, v.Name())
			}
		}
		if len(vers) == 0 {
			continue
		}
		sort.Strings(vers)
		latest := vers[len(vers)-1]
		verDir := filepath.Join(idDir, latest)
		b, err := os.ReadFile(filepath.Join(verDir, "manifest.json"))
		if err != nil {
			continue
		}
		var cm struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Version     string `json:"version"`
		}
		if json.Unmarshal(b, &cm) != nil {
			continue
		}
		name := resolveManifestString(verDir, cm.Name)
		if name == "" {
			name = idEnt.Name()
		}
		desc := resolveManifestString(verDir, cm.Description)
		ver := cm.Version
		if ver == "" {
			ver = latest
		}
		out = append(out, BrowserExt{
			Browser:     browser,
			Profile:     profile,
			ID:          idEnt.Name(),
			Version:     ver,
			Name:        name,
			Description: desc,
			Dir:         verDir,
		})
	}
	return out
}

// ScanBrowserExtensions discovers installed extension code directories across host Chromium browsers.
func ScanBrowserExtensions() []BrowserExt {
	seen := map[string]BrowserExt{}
	for _, pair := range browserSearchRoots() {
		browser, userData := pair[0], pair[1]
		entries, err := os.ReadDir(userData)
		if err != nil {
			continue
		}
		for _, prof := range entries {
			if !prof.IsDir() {
				continue
			}
			extRoot := filepath.Join(userData, prof.Name(), "Extensions")
			if _, err := os.Stat(extRoot); err != nil {
				continue
			}
			for _, ex := range ScanExtensionRoot(browser, prof.Name(), extRoot) {
				if prev, ok := seen[ex.ID]; !ok || ex.Version > prev.Version {
					seen[ex.ID] = ex
				}
			}
		}
	}
	out := make([]BrowserExt, 0, len(seen))
	for _, ex := range seen {
		out = append(out, ex)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// ImportChromeExt copies ONLY the selected browser extension's static code into ~/.nai/extensions/chrome/<name>.
func ImportChromeExt(query, overrideName string) (*Manifest, BrowserExt, error) {
	all := ScanBrowserExtensions()
	if len(all) == 0 {
		return nil, BrowserExt{}, fmt.Errorf("no Chromium/Chrome/Brave/Arc extensions found on this host")
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var matches []BrowserExt
	for _, ex := range all {
		if strings.EqualFold(ex.ID, q) {
			matches = []BrowserExt{ex}
			break
		}
		if strings.HasPrefix(strings.ToLower(ex.ID), q) || strings.Contains(strings.ToLower(ex.Name), q) {
			matches = append(matches, ex)
		}
	}
	if len(matches) == 0 {
		return nil, BrowserExt{}, fmt.Errorf("no host browser extension matching %q (run `nai ext import-chrome` to list available extensions)", query)
	}
	if len(matches) > 1 {
		var names []string
		for _, m := range matches {
			names = append(names, fmt.Sprintf("%s (%s)", m.Name, m.ID))
		}
		return nil, BrowserExt{}, fmt.Errorf("multiple extensions match %q: %s — specify the exact extension ID", query, strings.Join(names, ", "))
	}
	chosen := matches[0]
	alias := overrideName
	if alias == "" {
		alias = slugifyName(chosen.Name, chosen.ID)
	}
	m, err := Add(chosen.Dir, alias)
	return m, chosen, err
}
