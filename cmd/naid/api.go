package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func (d *Daemon) handleHealth(w http.ResponseWriter, r *http.Request) {
	vncOK := false
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", d.vncPort), 250*time.Millisecond); err == nil {
		vncOK = true
		_ = c.Close()
	}
	cdpOK := false
	cli := &http.Client{Timeout: 500 * time.Millisecond}
	if resp, err := cli.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", d.chromiumPort)); err == nil {
		cdpOK = resp.StatusCode == 200
		_ = resp.Body.Close()
	}
	status := http.StatusOK
	if !vncOK || !cdpOK {
		status = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    vncOK && cdpOK,
		"vnc":   vncOK,
		"cdp":   cdpOK,
		"state": d.getState(),
	})
}

func (d *Daemon) handleState(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d.getState())
}

func (d *Daemon) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsub := d.subscribeSSE()
	defer unsub()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case data := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case <-ticker.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (d *Daemon) handleMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Mode    string `json:"mode"`
		Message string `json:"message"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	st := d.setMode(req.Mode, req.Message, req.Note)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (d *Daemon) handleWaitAgent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		TimeoutSec int `json:"timeout_sec"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ctx := r.Context()
	if req.TimeoutSec > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSec)*time.Second)
		defer cancel()
	}
	note, err := d.waitForAgent(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusRequestTimeout)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"mode": "agent",
		"note": note,
	})
}

func downscaleNearest(src image.Image, scale float64) image.Image {
	b := src.Bounds()
	nw := max(1, int(float64(b.Dx())*scale))
	nh := max(1, int(float64(b.Dy())*scale))
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy := b.Min.Y + y*b.Dy()/nh
		for x := 0; x < nw; x++ {
			sx := b.Min.X + x*b.Dx()/nw
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

func (d *Daemon) handleScreen(w http.ResponseWriter, r *http.Request) {
	quality := 75
	if q := r.URL.Query().Get("quality"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n >= 20 && n <= 100 {
			quality = n
		}
	}
	scale := 1.0
	if s := r.URL.Query().Get("scale"); s != "" {
		if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0.25 && f <= 1.0 {
			scale = f
		}
	}

	d.screenMu.Lock()
	defer d.screenMu.Unlock()

	tmpFile := "/tmp/nai-screen.png"
	cmd := exec.CommandContext(r.Context(), "scrot", "-o", "-z", tmpFile)
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	if out, err := cmd.CombinedOutput(); err != nil {
		http.Error(w, fmt.Sprintf("scrot failed: %v (%s)", err, string(out)), http.StatusInternalServerError)
		return
	}
	raw, err := os.ReadFile(tmpFile)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if scale < 0.999 {
		img = downscaleNearest(img, scale)
	} else if _, ok := img.(*image.RGBA); !ok {
		rgba := image.NewRGBA(img.Bounds())
		draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
		img = rgba
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Nai-Width", strconv.Itoa(img.Bounds().Dx()))
	w.Header().Set("X-Nai-Height", strconv.Itoa(img.Bounds().Dy()))
	_, _ = w.Write(buf.Bytes())
}

func (d *Daemon) activeWindowIsTerminal(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(cctx, "xdotool", "getactivewindow", "getwindowclassname")
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	cls := strings.ToLower(strings.TrimSpace(string(out)))
	for _, k := range []string{"terminal", "xterm", "alacritty", "kitty", "konsole", "urxvt"} {
		if strings.Contains(cls, k) {
			return true
		}
	}
	return false
}

func (d *Daemon) handleInput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Op    string `json:"op"` // click | dblclick | rightclick | move | type | key | scroll
		X     int    `json:"x"`
		Y     int    `json:"y"`
		Text  string `json:"text"`
		Combo string `json:"combo"`
		Delta int    `json:"delta"`
		Force bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !req.Force {
		if _, err := d.waitForAgent(r.Context()); err != nil {
			http.Error(w, "blocked while human in control: "+err.Error(), http.StatusConflict)
			return
		}
	}

	var args []string
	switch req.Op {
	case "move":
		args = []string{"mousemove", strconv.Itoa(req.X), strconv.Itoa(req.Y)}
	case "click":
		args = []string{"mousemove", strconv.Itoa(req.X), strconv.Itoa(req.Y), "click", "1"}
	case "dblclick":
		args = []string{"mousemove", strconv.Itoa(req.X), strconv.Itoa(req.Y), "click", "--repeat", "2", "--delay", "80", "1"}
	case "rightclick":
		args = []string{"mousemove", strconv.Itoa(req.X), strconv.Itoa(req.Y), "click", "3"}
	case "type":
		args = []string{"type", "--clearmodifiers", "--delay", "12", "--", req.Text}
	case "key":
		combo := req.Combo
		switch combo {
		case "smart_copy":
			if d.activeWindowIsTerminal(r.Context()) {
				combo = "ctrl+shift+c"
			} else {
				combo = "ctrl+c"
			}
		case "smart_cut":
			if d.activeWindowIsTerminal(r.Context()) {
				combo = "ctrl+shift+x"
			} else {
				combo = "ctrl+x"
			}
		case "smart_paste":
			if d.activeWindowIsTerminal(r.Context()) {
				combo = "ctrl+shift+v"
			} else {
				combo = "ctrl+v"
			}
		}
		args = []string{"key", "--clearmodifiers", combo}
	case "scroll":
		btn := "5"
		steps := req.Delta
		if steps == 0 {
			steps = 3
		}
		if steps < 0 {
			btn = "4"
			steps = -steps
		}
		args = []string{"mousemove", strconv.Itoa(req.X), strconv.Itoa(req.Y), "click", "--repeat", strconv.Itoa(steps), btn}
	default:
		http.Error(w, "unsupported op: "+req.Op, http.StatusBadRequest)
		return
	}

	cmd := exec.CommandContext(r.Context(), "xdotool", args...)
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	if out, err := cmd.CombinedOutput(); err != nil {
		http.Error(w, fmt.Sprintf("xdotool failed: %v (%s)", err, string(out)), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (d *Daemon) handleClipboard(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		cctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(cctx, "xclip", "-o", "-selection", "clipboard")
		cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
		out, _ := cmd.Output()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"text": string(out)})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "GET or POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Text  string `json:"text"`
		Paste bool   `json:"paste"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Leave Stdout/Stderr nil (/dev/null) so xclip's background selection daemon
	// does not hold pipes open and cmd.Run() returns in ~5ms instead of hanging.
	cmd := exec.Command("xclip", "-i", "-selection", "clipboard")
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	cmd.Stdin = strings.NewReader(req.Text)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		http.Error(w, fmt.Sprintf("xclip failed: %v", err), http.StatusInternalServerError)
		return
	}
	if req.Paste {
		time.Sleep(25 * time.Millisecond)
		combo := "ctrl+v"
		if d.activeWindowIsTerminal(r.Context()) {
			combo = "ctrl+shift+v"
		}
		kcmd := exec.CommandContext(r.Context(), "xdotool", "key", "--clearmodifiers", combo)
		kcmd.Env = append(os.Environ(), "DISPLAY="+d.display)
		if out, err := kcmd.CombinedOutput(); err != nil {
			http.Error(w, fmt.Sprintf("paste key failed: %v (%s)", err, string(out)), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (d *Daemon) handleShell(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Cmd        string `json:"cmd"`
		Cwd        string `json:"cwd"`
		TimeoutSec int    `json:"timeout_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Cmd) == "" {
		http.Error(w, "cmd is required", http.StatusBadRequest)
		return
	}
	timeout := req.TimeoutSec
	if timeout <= 0 {
		timeout = 60
	}
	if timeout > 300 {
		timeout = 300
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeout)*time.Second)
	defer cancel()

	// Spawn a minimized watchable terminal in the bottom taskbar and stream live command output to it
	d.ensureWatchTerminal()
	watchFile := d.openWatchShellWriter()
	if watchFile != nil {
		defer watchFile.Close()
		_, _ = fmt.Fprintf(watchFile, "\033]0;Agent Shell (running...)\007\n\033[1;36m[%s] $ %s\033[0m\n",
			time.Now().Format("15:04:05"), req.Cmd)
	}

	cmd := exec.CommandContext(ctx, "bash", "-lc", req.Cmd)
	cmd.Dir = envOr("HOME", "/home/nai")
	if strings.TrimSpace(req.Cwd) != "" {
		cmd.Dir = req.Cwd
	}
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	// Prevent background child processes (e.g. `nohup ... &`) from holding Go's stdout/stderr
	// pipes open forever after bash exits or the command timeout fires.
	cmd.WaitDelay = 2 * time.Second

	var stdout, stderr bytes.Buffer
	if watchFile != nil {
		cmd.Stdout = io.MultiWriter(&stdout, watchFile)
		cmd.Stderr = io.MultiWriter(&stderr, watchFile)
	} else {
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	}

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			exitCode = 124
			stderr.WriteString("\n[timed out]")
		} else {
			exitCode = 1
			stderr.WriteString("\n" + err.Error())
		}
	}
	if watchFile != nil {
		if exitCode == 0 {
			_, _ = fmt.Fprintf(watchFile, "\033[32m[done: exit 0]\033[0m\033]0;Agent Shell\007\n")
		} else {
			_, _ = fmt.Fprintf(watchFile, "\033[31m[failed: exit %d]\033[0m\033]0;Agent Shell\007\n", exitCode)
		}
	}

	const maxOut = 32 * 1024
	outStr := stdout.String()
	errStr := stderr.String()
	if len(outStr) > maxOut {
		outStr = outStr[:maxOut] + "\n...[truncated]"
	}
	if len(errStr) > maxOut {
		errStr = errStr[:maxOut] + "\n...[truncated]"
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"exit_code": exitCode,
		"stdout":    outStr,
		"stderr":    errStr,
	})
}

func (d *Daemon) handleLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		App string `json:"app"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var cmd *exec.Cmd
	switch req.App {
	case "terminal":
		cmd = exec.Command("xfce4-terminal", "--working-directory", envOr("HOME", "/home/nai"))
	case "files":
		cmd = exec.Command("pcmanfm", envOr("HOME", "/home/nai"))
	default:
		http.Error(w, "unknown app", http.StatusBadRequest)
		return
	}
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	if err := cmd.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	go func() { _ = cmd.Wait() }()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}
