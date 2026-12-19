package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func (d *Daemon) applyTheme(theme string) error {
	if theme != "light" {
		theme = "dark"
	}
	home := envOr("HOME", "/home/nai")
	copyFile := func(src, dst string) {
		if b, err := os.ReadFile(src); err == nil {
			_ = os.WriteFile(dst, b, 0o644)
		}
	}

	rcPath := filepath.Join(home, ".config", "openbox", "rc.xml")
	if b, err := os.ReadFile(rcPath); err == nil {
		s := string(b)
		if theme == "light" {
			s = strings.ReplaceAll(s, "<name>NaiDark</name>", "<name>NaiLight</name>")
		} else {
			s = strings.ReplaceAll(s, "<name>NaiLight</name>", "<name>NaiDark</name>")
		}
		_ = os.WriteFile(rcPath, []byte(s), 0o644)
	}

	if theme == "light" {
		copyFile("/etc/nai-skel-light/tint2rc", filepath.Join(home, ".config", "tint2", "tint2rc"))
		copyFile("/etc/nai-skel-light/gtk3-settings.ini", filepath.Join(home, ".config", "gtk-3.0", "settings.ini"))
		copyFile("/etc/nai-skel-light/terminalrc", filepath.Join(home, ".config", "xfce4", "terminal", "terminalrc"))
	} else {
		copyFile("/etc/nai-skel/.config/tint2/tint2rc", filepath.Join(home, ".config", "tint2", "tint2rc"))
		copyFile("/etc/nai-skel/.config/gtk-3.0/settings.ini", filepath.Join(home, ".config", "gtk-3.0", "settings.ini"))
		copyFile("/etc/nai-skel/.config/xfce4/terminal/terminalrc", filepath.Join(home, ".config", "xfce4", "terminal", "terminalrc"))
	}

	ob := exec.Command("openbox", "--reconfigure")
	ob.Env = append(os.Environ(), "DISPLAY="+d.display)
	_ = ob.Run()

	d.tint2Mu.Lock()
	if d.tint2Cmd != nil && d.tint2Cmd.Process != nil {
		_ = d.tint2Cmd.Process.Signal(syscall.SIGTERM)
	}
	d.tint2Mu.Unlock()
	return nil
}

func (d *Daemon) handleTheme(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Theme string `json:"theme"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_ = d.applyTheme(req.Theme)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "theme": req.Theme})
}
