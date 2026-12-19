package docker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCloneDataDirsSkipsSecretsAndSingletonLocks(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")

	_ = os.MkdirAll(filepath.Join(src, "home"), 0o755)
	_ = os.MkdirAll(filepath.Join(src, "profile"), 0o755)
	_ = os.MkdirAll(filepath.Join(src, "extensions"), 0o755)

	_ = os.WriteFile(filepath.Join(src, "home", "note.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "profile", "Preferences"), []byte("{}"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "profile", "SingletonLock"), []byte("lock"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "secrets-meta.json"), []byte(`{"pw":{}}`), 0o600)

	if err := CloneDataDirs(src, dst); err != nil {
		t.Fatalf("CloneDataDirs failed: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "home", "note.txt")); err != nil || string(b) != "hello" {
		t.Fatalf("expected cloned home file, got %q err=%v", string(b), err)
	}
	if _, err := os.Stat(filepath.Join(dst, "profile", "Preferences")); err != nil {
		t.Fatalf("expected cloned profile Preferences: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "profile", "SingletonLock")); !os.IsNotExist(err) {
		t.Fatal("expected SingletonLock to be cleaned in cloned profile")
	}
	if _, err := os.Stat(filepath.Join(dst, "secrets-meta.json")); !os.IsNotExist(err) {
		t.Fatal("expected secrets-meta.json NOT to be cloned")
	}
}
