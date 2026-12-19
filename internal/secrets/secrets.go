package secrets

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"nai/internal/docker"
)

const Prefix = "$secret:"

type EntryMeta struct {
	Origins      []string `json:"origins,omitempty"`       // URL prefixes allowed to receive this secret
	AllowAnyType bool     `json:"allow_any_type,omitempty"` // default false: only fill <input type="password"> unless opted in
}

func metaPath(box string) (string, error) {
	dir, err := docker.BoxDir(box)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "secrets-meta.json"), nil
}

func legacyFilePath(box string) (string, error) {
	dir, err := docker.BoxDir(box)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "secrets.json"), nil
}

func keychainService(box string) string {
	return "dev.nai.secret." + box
}

func loadMeta(box string) (map[string]EntryMeta, error) {
	p, err := metaPath(box)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return map[string]EntryMeta{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]EntryMeta{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func saveMeta(box string, m map[string]EntryMeta) error {
	p, err := metaPath(box)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

// --- Platform secret value store (macOS Keychain on darwin, 0600 JSON fallback on Linux) ---

func storeValue(box, key, value string) error {
	if runtime.GOOS == "darwin" {
		// Delete existing item if any, then add cleanly to user's login Keychain
		_ = exec.Command("security", "delete-generic-password", "-s", keychainService(box), "-a", key).Run()
		cmd := exec.Command("security", "add-generic-password", "-U", "-s", keychainService(box), "-a", key, "-w", value)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("keychain store failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
		}
		// Ensure legacy plaintext secrets.json does not linger on macOS
		if lp, err := legacyFilePath(box); err == nil {
			_ = os.Remove(lp)
		}
		return nil
	}
	return storeValueFile(box, key, value)
}

func readValue(box, key string) (string, bool, error) {
	if runtime.GOOS == "darwin" {
		cmd := exec.Command("security", "find-generic-password", "-s", keychainService(box), "-a", key, "-w")
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return "", false, nil
		}
		return strings.TrimRight(stdout.String(), "\r\n"), true, nil
	}
	return readValueFile(box, key)
}

func deleteValue(box, key string) error {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("security", "delete-generic-password", "-s", keychainService(box), "-a", key).Run()
		return nil
	}
	return deleteValueFile(box, key)
}

func storeValueFile(box, key, value string) error {
	p, err := legacyFilePath(box)
	if err != nil {
		return err
	}
	m := map[string]string{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	m[key] = value
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

func readValueFile(box, key string) (string, bool, error) {
	p, err := legacyFilePath(box)
	if err != nil {
		return "", false, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	m := map[string]string{}
	if err := json.Unmarshal(b, &m); err != nil {
		return "", false, err
	}
	v, ok := m[key]
	return v, ok, nil
}

func deleteValueFile(box, key string) error {
	p, err := legacyFilePath(box)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	m := map[string]string{}
	_ = json.Unmarshal(b, &m)
	delete(m, key)
	out, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(p, out, 0o600)
}

// --- Public API ---

func BackendName() string {
	if runtime.GOOS == "darwin" {
		return "macOS Keychain"
	}
	return "local 0600 file"
}

func Set(box, key, value string, meta EntryMeta) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("secret key cannot be empty")
	}
	var cleaned []string
	for _, o := range meta.Origins {
		if o = strings.TrimSpace(o); o != "" {
			cleaned = append(cleaned, o)
		}
	}
	meta.Origins = cleaned

	if err := storeValue(box, key, value); err != nil {
		return err
	}
	all, err := loadMeta(box)
	if err != nil {
		return err
	}
	all[key] = meta
	return saveMeta(box, all)
}

func Delete(box, key string) error {
	_ = deleteValue(box, key)
	all, err := loadMeta(box)
	if err != nil {
		return err
	}
	delete(all, key)
	return saveMeta(box, all)
}

type KeyInfo struct {
	Key          string   `json:"key"`
	Origins      []string `json:"origins,omitempty"`
	AllowAnyType bool     `json:"allow_any_type,omitempty"`
}

// List returns key names and scope metadata ONLY (never plaintext values!).
func List(box string) ([]KeyInfo, error) {
	all, err := loadMeta(box)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]KeyInfo, 0, len(keys))
	for _, k := range keys {
		m := all[k]
		out = append(out, KeyInfo{Key: k, Origins: m.Origins, AllowAnyType: m.AllowAnyType})
	}
	return out, nil
}

func ListKeys(box string) ([]string, error) {
	items, err := List(box)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Key
	}
	return out, nil
}

// CheckOrigin enforces origin allowlisting when configured on a secret.
func CheckOrigin(meta EntryMeta, currentURL string) error {
	if len(meta.Origins) == 0 {
		return nil
	}
	cur := strings.ToLower(strings.TrimSpace(currentURL))
	for _, allowed := range meta.Origins {
		if strings.HasPrefix(cur, strings.ToLower(allowed)) {
			return nil
		}
	}
	return fmt.Errorf("blocked: secret is restricted to origins %v (current page: %q)", meta.Origins, currentURL)
}

// Resolve resolves "$secret:<key>" from Keychain/store, enforcing origin allowlist against currentURL.
// Returns (plaintextValue, secretKeyName, entryMeta, error).
func Resolve(box, input, currentURL string) (string, string, EntryMeta, error) {
	if !strings.HasPrefix(input, Prefix) {
		return input, "", EntryMeta{}, nil
	}
	key := strings.TrimSpace(strings.TrimPrefix(input, Prefix))
	if key == "" {
		return "", "", EntryMeta{}, fmt.Errorf("empty secret name after %s", Prefix)
	}
	all, err := loadMeta(box)
	if err != nil {
		return "", "", EntryMeta{}, err
	}
	meta, ok := all[key]
	if !ok {
		return "", "", EntryMeta{}, fmt.Errorf("secret %q not found for box %q — add it via `nai secret set %s %s` or call ask_human", key, box, box, key)
	}
	if err := CheckOrigin(meta, currentURL); err != nil {
		return "", "", EntryMeta{}, fmt.Errorf("secret %q %w", key, err)
	}
	val, found, err := readValue(box, key)
	if err != nil {
		return "", "", EntryMeta{}, err
	}
	if !found {
		return "", "", EntryMeta{}, fmt.Errorf("secret %q value missing from %s", key, BackendName())
	}
	return val, key, meta, nil
}

// ContainsSecretValue checks whether text accidentally embeds any raw secret value stored for box.
// Returns the matching secret key name without ever revealing the value.
func ContainsSecretValue(box, text string) (string, bool) {
	if strings.TrimSpace(box) == "" || text == "" {
		return "", false
	}
	keys, err := ListKeys(box)
	if err != nil {
		return "", false
	}
	for _, k := range keys {
		val, found, err := readValue(box, k)
		if err != nil || !found || len(val) < 4 {
			continue
		}
		if strings.Contains(text, val) {
			return k, true
		}
	}
	return "", false
}
