package secrets

import "testing"

func TestCheckOrigin(t *testing.T) {
	meta := EntryMeta{Origins: []string{"chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/"}}

	if err := CheckOrigin(meta, "chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/index.html#unlock"); err != nil {
		t.Fatalf("expected matching origin to be allowed, got: %v", err)
	}
	if err := CheckOrigin(meta, "CHROME-EXTENSION://OPCGPFMIPIDBGPENHMAJOAJPBOBPPDIL/index.html"); err != nil {
		t.Fatalf("expected case-insensitive prefix match, got: %v", err)
	}
	if err := CheckOrigin(meta, "https://evil.example.com/phish"); err == nil {
		t.Fatal("expected cross-origin page to be blocked")
	}
	if err := CheckOrigin(EntryMeta{}, "https://anything.example.com"); err != nil {
		t.Fatalf("expected unrestricted secret to allow any origin, got: %v", err)
	}
}
