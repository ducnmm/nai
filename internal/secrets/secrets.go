package secrets

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nai/internal/docker"
)

const Prefix = "$secret:"

func filePath(box string) (string, error) {
	dir, err := docker.BoxDir(box)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "secrets.json"), nil
}

func load(box string) (map[string]string, error) {
	p, err := filePath(box)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func save(box string, m map[string]string) error {
	p, err := filePath(box)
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

func Set(box, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("secret key cannot be empty")
	}
	m, err := load(box)
	if err != nil {
		return err
	}
	m[key] = value
	return save(box, m)
}

func Delete(box, key string) error {
	m, err := load(box)
	if err != nil {
		return err
	}
	delete(m, key)
	return save(box, m)
}

// ListKeys returns ONLY the secret key names (never plaintext values!).
func ListKeys(box string) ([]string, error) {
	m, err := load(box)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

// Resolve replaces "$secret:<key>" with the stored secret in memory without exposing it to callers' logs.
// If input does not start with "$secret:", returns (input, "", nil).
func Resolve(box, input string) (string, string, error) {
	if !strings.HasPrefix(input, Prefix) {
		return input, "", nil
	}
	key := strings.TrimSpace(strings.TrimPrefix(input, Prefix))
	if key == "" {
		return "", "", fmt.Errorf("empty secret name after %s", Prefix)
	}
	m, err := load(box)
	if err != nil {
		return "", "", err
	}
	val, ok := m[key]
	if !ok {
		return "", "", fmt.Errorf("secret %q not found for box %q — add it via `nai secret set %s %s` or call ask_human", key, box, box, key)
	}
	return val, key, nil
}
