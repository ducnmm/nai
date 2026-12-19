package ext

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadManifestAutoDetection(t *testing.T) {
	tmp := t.TempDir()

	// 1. Auto-detect unpacked Chrome extension
	chromeDir := filepath.Join(tmp, "my-wallet")
	_ = os.MkdirAll(chromeDir, 0o755)
	_ = os.WriteFile(filepath.Join(chromeDir, "manifest.json"), []byte(`{"name":"Wallet","description":"Sui Wallet"}`), 0o644)
	m, err := LoadManifest(chromeDir)
	if err != nil || m.Type != "chrome" || m.Name != "my-wallet" {
		t.Fatalf("expected chrome extension, got %+v err=%v", m, err)
	}

	// 2. Auto-detect recipe via install.sh
	recDir := filepath.Join(tmp, "dev-tools")
	_ = os.MkdirAll(recDir, 0o755)
	_ = os.WriteFile(filepath.Join(recDir, "install.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755)
	m, err = LoadManifest(recDir)
	if err != nil || m.Type != "recipe" || m.Script != "install.sh" {
		t.Fatalf("expected recipe extension, got %+v err=%v", m, err)
	}

	// 3. Explicit tool manifest
	toolDir := filepath.Join(tmp, "ping-tool")
	_ = os.MkdirAll(toolDir, 0o755)
	_ = os.WriteFile(filepath.Join(toolDir, "nai-ext.json"), []byte(`{"name":"ping","type":"tool","description":"Ping box","command":"echo"}`), 0o644)
	m, err = LoadManifest(toolDir)
	if err != nil || m.Type != "tool" || m.Name != "ping" {
		t.Fatalf("expected tool extension, got %+v err=%v", m, err)
	}
}
