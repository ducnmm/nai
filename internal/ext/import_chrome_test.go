package ext

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanExtensionRootAndLocaleResolution(t *testing.T) {
	tmp := t.TempDir()
	extID := "opcgpfmipidbgpenhmajoajpbobppdil"
	verDir := filepath.Join(tmp, extID, "26.23.0_0")
	_ = os.MkdirAll(filepath.Join(verDir, "_locales", "en"), 0o755)
	_ = os.WriteFile(filepath.Join(verDir, "manifest.json"), []byte(`{
		"name": "__MSG_appName__",
		"description": "__MSG_appDesc__",
		"version": "26.23.0"
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(verDir, "_locales", "en", "messages.json"), []byte(`{
		"appName": {"message": "Slush — A Sui wallet"},
		"appDesc": {"message": "Official Sui wallet"}
	}`), 0o644)

	// Non-extension directory should be ignored
	_ = os.MkdirAll(filepath.Join(tmp, "Temp"), 0o755)

	found := ScanExtensionRoot("Chrome", "Default", tmp)
	if len(found) != 1 {
		t.Fatalf("expected 1 extension, got %d", len(found))
	}
	if found[0].Name != "Slush — A Sui wallet" {
		t.Fatalf("expected localized name, got %q", found[0].Name)
	}
	if found[0].ID != extID || found[0].Version != "26.23.0" {
		t.Fatalf("unexpected extension metadata: %+v", found[0])
	}
	if slug := slugifyName(found[0].Name, found[0].ID); slug != "slush-a-sui-wallet" {
		t.Fatalf("unexpected slug: %q", slug)
	}
}
