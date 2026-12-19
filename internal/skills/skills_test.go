package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSkillMarkdown(t *testing.T) {
	raw := `---
name: slush-wallet
description: Unlock and approve Slush wallet popups
match:
  extensions: ["opcgpfmipidbgpenhmajoajpbobppdil"]
  origins:
    - "chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil"
  keywords: ["slush", "wallet"]
secrets: ["slush_pw"]
version: 2
---

# Playbook
Use $secret:slush_pw to unlock.
`
	sk := ParseSkillMarkdown(raw, "fallback")
	if sk.Name != "slush-wallet" {
		t.Fatalf("expected slush-wallet, got %q", sk.Name)
	}
	if sk.Version != 2 {
		t.Fatalf("expected version 2, got %d", sk.Version)
	}
	if len(sk.Match.Extensions) != 1 || sk.Match.Extensions[0] != "opcgpfmipidbgpenhmajoajpbobppdil" {
		t.Fatalf("unexpected extensions: %+v", sk.Match.Extensions)
	}
	if len(sk.Match.Origins) != 1 || sk.Match.Origins[0] != "chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil" {
		t.Fatalf("unexpected origins: %+v", sk.Match.Origins)
	}
	if len(sk.Secrets) != 1 || sk.Secrets[0] != "slush_pw" {
		t.Fatalf("unexpected secrets: %+v", sk.Secrets)
	}
}

func TestListLocalPrecedenceAndMatch(t *testing.T) {
	tmp := t.TempDir()
	localDir := filepath.Join(tmp, "local")
	globalDir := filepath.Join(tmp, "global")

	if _, err := SaveToDir(globalDir, "suipay", "global", "---\nname: suipay\ndescription: global version\nmatch:\n  origins: [\"https://www.sui.io/agentpayments\"]\n---\n# Global", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveToDir(localDir, "suipay", "local", "---\nname: suipay\ndescription: local override\nmatch:\n  origins: [\"https://www.sui.io/agentpayments\"]\n---\n# Local", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveToDir(globalDir, "slush", "global", "---\nname: slush\ndescription: slush helper\nmatch:\n  extensions: [\"opcgpfmipidbgpenhmajoajpbobppdil\"]\n---\n# Slush", nil); err != nil {
		t.Fatal(err)
	}

	all, err := ListFromDirs(localDir, globalDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 skills, got %d", len(all))
	}
	var suipay Skill
	for _, sk := range all {
		if sk.Name == "suipay" {
			suipay = sk
		}
	}
	if suipay.Scope != "local" || suipay.Description != "local override" {
		t.Fatalf("expected local override to win, got %+v", suipay)
	}

	matched := Match(all, []string{
		"https://www.sui.io/agentpayments/connect/agent?port=1234",
		"chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/index.html",
	}, "")
	if len(matched) != 2 {
		t.Fatalf("expected both skills matched, got %d: %+v", len(matched), matched)
	}
}

func TestSaveSecretLeakProtection(t *testing.T) {
	tmp := t.TempDir()
	boxCheck := func(text string) (string, bool) {
		if strings.Contains(text, "SuperSecretPass99!") {
			return "slush_pw", true
		}
		return "", false
	}

	// Must block raw box secret
	if _, err := SaveToDir(tmp, "bad1", "global", "password is SuperSecretPass99!", boxCheck); err == nil {
		t.Fatal("expected refusal when box secret value is embedded")
	}
	// Must block raw API key pattern
	if _, err := SaveToDir(tmp, "bad2", "global", "export KEY=sk-1234567890abcdefghij123456", boxCheck); err == nil {
		t.Fatal("expected refusal when API key pattern is embedded")
	}
	// Must allow $secret:<name> placeholder
	sk, err := SaveToDir(tmp, "good", "global", "---\nname: good\ndescription: safe\n---\nUse $secret:slush_pw\n", boxCheck)
	if err != nil {
		t.Fatalf("unexpected error for safe skill: %v", err)
	}
	if _, err := os.Stat(sk.Path); err != nil {
		t.Fatalf("expected SKILL.md on disk: %v", err)
	}
}

func TestTraceRecorderRingBufferAndRedaction(t *testing.T) {
	tr := NewTraceRecorder(3)
	for i := 0; i < 5; i++ {
		tr.Record("shell", "echo sk-1234567890abcdefghijklmnop", "https://example.com", true, "", 10*time.Millisecond)
	}
	entries := tr.Entries()
	if len(entries) != 3 {
		t.Fatalf("expected ring buffer length 3, got %d", len(entries))
	}
	formatted := tr.Format()
	if strings.Contains(formatted, "sk-1234567890") || !strings.Contains(formatted, "[REDACTED]") {
		t.Fatalf("expected API key to be scrubbed in trace output: %s", formatted)
	}
}

func TestTraceRecorderOutputFile(t *testing.T) {
	tmp := t.TempDir()
	out := filepath.Join(tmp, "ci", "trace.log")
	tr := NewTraceRecorder(10)
	tr.SetOutputFile(out)
	tr.Record("pages", "open", "https://example.com", true, "", 12*time.Millisecond)
	tr.Record("ask_human", "blocked", "", false, "CI mode disabled", 1*time.Millisecond)

	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("expected trace file on disk: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, "pages — open @ https://example.com") || !strings.Contains(s, "CI mode disabled") {
		t.Fatalf("unexpected trace file content: %s", s)
	}
}
