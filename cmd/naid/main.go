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
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"nai/internal/webui"
)

type BoxState struct {
	Box           string   `json:"box"`
	Mode          string   `json:"mode"` // "agent" | "human"
	Message       string   `json:"message,omitempty"`
	Note          string   `json:"note,omitempty"`
	Since         string   `json:"since"`
	Width         int      `json:"width"`
	Height        int      `json:"height"`
	MirroredPorts []string `json:"mirrored_ports,omitempty"`
}

type Daemon struct {
	mu            sync.Mutex
	state         BoxState
	agentWaitCh   chan struct{} // closed when mode == "agent"
	sseSubs       map[chan []byte]struct{}
	browserMu     sync.Mutex
	browserCmd    *exec.Cmd
	tint2Mu       sync.Mutex
	tint2Cmd      *exec.Cmd
	screenMu      sync.Mutex
	width         int
	height        int
	display       string
	chromiumPort  int
	cdpProxyPort  int
	httpPort      int
	vncPort       int
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func newDaemon() *Daemon {
	w := envInt("NAI_WIDTH", 1280)
	h := envInt("NAI_HEIGHT", 800)
	boxName := envOr("NAI_BOX_NAME", "default")
	var mirrors []string
	if raw := strings.TrimSpace(os.Getenv("NAI_MIRROR_PORTS")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				mirrors = append(mirrors, p)
			}
		}
	}
	closedCh := make(chan struct{})
	close(closedCh)
	return &Daemon{
		state: BoxState{
			Box:           boxName,
			Mode:          "agent",
			Since:         time.Now().UTC().Format(time.RFC3339),
			Width:         w,
			Height:        h,
			MirroredPorts: mirrors,
		},
		agentWaitCh:  closedCh,
		sseSubs:      make(map[chan []byte]struct{}),
		width:        w,
		height:       h,
		display:      envOr("DISPLAY", ":99"),
		chromiumPort: 9223,
		cdpProxyPort: 9222,
		httpPort:     6080,
		vncPort:      5900,
	}
}

func (d *Daemon) getState() BoxState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

func (d *Daemon) setMode(mode, message, note string) BoxState {
	d.mu.Lock()
	if mode != "human" {
		mode = "agent"
	}
	prev := d.state.Mode
	d.state.Mode = mode
	d.state.Since = time.Now().UTC().Format(time.RFC3339)
	if mode == "human" {
		d.state.Message = message
		d.state.Note = ""
		if prev == "agent" {
			d.agentWaitCh = make(chan struct{})
		}
	} else {
		d.state.Message = ""
		d.state.Note = note
		if prev == "human" {
			close(d.agentWaitCh)
		}
	}
	st := d.state
	payload, _ := json.Marshal(st)
	for ch := range d.sseSubs {
		select {
		case ch <- payload:
		default:
		}
	}
	d.mu.Unlock()
	return st
}

func (d *Daemon) waitForAgent(ctx context.Context) (string, error) {
	for {
		d.mu.Lock()
		if d.state.Mode == "agent" {
			note := d.state.Note
			d.mu.Unlock()
			return note, nil
		}
		ch := d.agentWaitCh
		d.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

func (d *Daemon) subscribeSSE() (chan []byte, func()) {
	ch := make(chan []byte, 8)
	d.mu.Lock()
	d.sseSubs[ch] = struct{}{}
	payload, _ := json.Marshal(d.state)
	d.mu.Unlock()
	ch <- payload
	return ch, func() {
		d.mu.Lock()
		delete(d.sseSubs, ch)
		d.mu.Unlock()
	}
}

// --- Process supervision ---

func (d *Daemon) startXvnc(ctx context.Context) error {
	// Clean stale X11 lock & socket left over from a previous `nai stop`
	dispNum := strings.TrimPrefix(d.display, ":")
	_ = os.Remove("/tmp/.X" + dispNum + "-lock")
	_ = os.Remove("/tmp/.X11-unix/X" + dispNum)

	geom := fmt.Sprintf("%dx%d", d.width, d.height)
	args := []string{
		d.display,
		"-geometry", geom,
		"-depth", "24",
		"-rfbport", strconv.Itoa(d.vncPort),
		"-SecurityTypes", "None",
		"-localhost", "yes",
		"-AlwaysShared",
		"-AcceptPointerEvents=1",
		"-AcceptKeyEvents=1",
		"-AcceptSetDesktopSize=1",
	}
	cmd := exec.CommandContext(ctx, "Xvnc", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Xvnc: %w", err)
	}
	go func() {
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			log.Printf("Xvnc exited: %v", err)
		}
	}()

	// Wait until VNC TCP port is accepting connections
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", d.vncPort), 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("timed out waiting for Xvnc")
}

func seedHomeDir() {
	home := envOr("HOME", "/home/nai")
	for _, d := range []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".config", "openbox"),
		filepath.Join(home, ".config", "tint2"),
		filepath.Join(home, ".config", "gtk-3.0"),
		filepath.Join(home, ".config", "xfce4", "terminal"),
	} {
		_ = os.MkdirAll(d, 0o755)
	}

	// Upgrade theme files cleanly once per theme version without touching user files
	marker := filepath.Join(home, ".config", ".nai-theme-v2")
	upgrade := false
	if _, err := os.Stat(marker); os.IsNotExist(err) {
		upgrade = true
	}

	seedFile := func(src, dst string) {
		if !upgrade {
			if _, err := os.Stat(dst); err == nil {
				return
			}
		}
		if b, err := os.ReadFile(src); err == nil {
			_ = os.WriteFile(dst, b, 0o644)
		}
	}
	seedFile("/etc/nai-skel/.config/openbox/rc.xml", filepath.Join(home, ".config", "openbox", "rc.xml"))
	seedFile("/etc/nai-skel/.config/openbox/menu.xml", filepath.Join(home, ".config", "openbox", "menu.xml"))
	seedFile("/etc/nai-skel/.config/tint2/tint2rc", filepath.Join(home, ".config", "tint2", "tint2rc"))
	seedFile("/etc/nai-skel/.config/gtk-3.0/settings.ini", filepath.Join(home, ".config", "gtk-3.0", "settings.ini"))
	seedFile("/etc/nai-skel/.config/xfce4/terminal/terminalrc", filepath.Join(home, ".config", "xfce4", "terminal", "terminalrc"))
	if upgrade {
		_ = os.WriteFile(marker, []byte("v2\n"), 0o644)
	}

	bashrc := filepath.Join(home, ".bashrc")
	if _, err := os.Stat(bashrc); os.IsNotExist(err) {
		content := "export PATH=\"$HOME/.local/bin:$PATH\"\nexport NPM_CONFIG_PREFIX=\"$HOME/.local\"\nPS1='\\[\\e[36m\\]\\u\\[\\e[0m\\]@\\[\\e[34m\\]nai\\[\\e[0m\\]:\\[\\e[33m\\]\\w\\[\\e[0m\\]\\$ '\n"
		_ = os.WriteFile(bashrc, []byte(content), 0o644)
	}
}

func (d *Daemon) startOpenbox(ctx context.Context) {
	go func() {
		for ctx.Err() == nil {
			cmd := exec.CommandContext(ctx, "openbox")
			cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil && ctx.Err() == nil {
				log.Printf("openbox exited (%v), restarting...", err)
				time.Sleep(500 * time.Millisecond)
			}
		}
	}()
	// Start lightweight bottom taskbar (tint2)
	go func() {
		time.Sleep(400 * time.Millisecond)
		for ctx.Err() == nil {
			cmd := exec.CommandContext(ctx, "tint2")
			cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			d.tint2Mu.Lock()
			d.tint2Cmd = cmd
			d.tint2Mu.Unlock()
			if err := cmd.Run(); err != nil && ctx.Err() == nil {
				log.Printf("tint2 exited (%v), restarting...", err)
				time.Sleep(300 * time.Millisecond)
			}
		}
	}()
}

func discoverExtensions() []string {
	var dirs []string
	entries, err := os.ReadDir("/data/extensions")
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join("/data/extensions", e.Name())
		if _, err := os.Stat(filepath.Join(p, "manifest.json")); err == nil {
			dirs = append(dirs, p)
		}
	}
	return dirs
}

func (d *Daemon) runChromiumLoop(ctx context.Context) {
	go func() {
		for ctx.Err() == nil {
			// Clear stale singleton locks after container restart
			for _, f := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
				_ = os.Remove(filepath.Join("/data/profile", f))
			}

			args := []string{
				fmt.Sprintf("--remote-debugging-port=%d", d.chromiumPort),
				"--user-data-dir=/data/profile",
				"--no-sandbox",
				"--test-type",
				"--disable-dev-shm-usage",
				"--no-first-run",
				"--no-default-browser-check",
				"--disable-infobars",
				"--hide-crash-restore-bubble",
				"--disable-session-crashed-bubble",
				"--disable-background-timer-throttling",
				"--disable-renderer-backgrounding",
				"--disable-backgrounding-occluded-windows",
				"--password-store=basic",
				"--start-maximized",
				fmt.Sprintf("--window-size=%d,%d", d.width, d.height-34),
			}
			if exts := discoverExtensions(); len(exts) > 0 {
				joined := strings.Join(exts, ",")
				args = append(args, "--load-extension="+joined)
				log.Printf("loading extensions: %s", joined)
			}
			startURL := envOr("NAI_START_URL", "about:blank")
			args = append(args, startURL)

			cmd := exec.CommandContext(ctx, "chromium", args...)
			cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr

			d.browserMu.Lock()
			d.browserCmd = cmd
			d.browserMu.Unlock()

			log.Printf("starting chromium on %s (CDP 127.0.0.1:%d)", d.display, d.chromiumPort)
			if err := cmd.Run(); err != nil && ctx.Err() == nil {
				log.Printf("chromium exited (%v), restarting in 1s...", err)
			}
			time.Sleep(1 * time.Second)
		}
	}()
}

func (d *Daemon) restartBrowser() {
	d.browserMu.Lock()
	cmd := d.browserCmd
	d.browserMu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
}

// --- Localhost port mirroring (replaces socat) ---

func (d *Daemon) startPortMirrors(ctx context.Context) {
	for _, spec := range d.state.MirroredPorts {
		localPort, remotePort := spec, spec
		if parts := strings.SplitN(spec, ":", 2); len(parts) == 2 {
			localPort, remotePort = parts[0], parts[1]
		}
		go d.mirrorTCP(ctx, localPort, "host.docker.internal:"+remotePort)
	}
}

func (d *Daemon) mirrorTCP(ctx context.Context, localPort, remoteAddr string) {
	ln, err := net.Listen("tcp", "127.0.0.1:"+localPort)
	if err != nil {
		log.Printf("mirror 127.0.0.1:%s failed: %v", localPort, err)
		return
	}
	log.Printf("mirroring 127.0.0.1:%s -> %s", localPort, remoteAddr)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		go func(src net.Conn) {
			defer src.Close()
			dst, err := net.DialTimeout("tcp", remoteAddr, 3*time.Second)
			if err != nil {
				return
			}
			defer dst.Close()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); _, _ = io.Copy(dst, src) }()
			go func() { defer wg.Done(); _, _ = io.Copy(src, dst) }()
			wg.Wait()
		}(c)
	}
}

// --- CDP Proxy (:9222 -> 127.0.0.1:9223) ---

func (d *Daemon) serveCDPProxy(ctx context.Context) {
	targetHost := fmt.Sprintf("127.0.0.1:%d", d.chromiumPort)
	client := &http.Client{Timeout: 15 * time.Second}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			d.proxyCDPWebSocket(w, r, targetHost)
			return
		}
		targetURL := "http://" + targetHost + r.URL.RequestURI()
		req, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		req.Host = targetHost
		resp, err := client.Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		// Rewrite webSocketDebuggerUrl so host Mac clients connect cleanly
		if r.Host != "" {
			body = bytes.ReplaceAll(body, []byte(targetHost), []byte(r.Host))
		}
		for k, vals := range resp.Header {
			if strings.EqualFold(k, "Content-Length") {
				continue
			}
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	})

	srv := &http.Server{Addr: fmt.Sprintf(":%d", d.cdpProxyPort), Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	go func() {
		log.Printf("CDP proxy listening on :%d -> %s", d.cdpProxyPort, targetHost)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("CDP proxy error: %v", err)
		}
	}()
}

func (d *Daemon) proxyCDPWebSocket(w http.ResponseWriter, r *http.Request, targetHost string) {
	upURL := "ws://" + targetHost + r.URL.RequestURI()
	upConn, _, err := websocket.Dial(r.Context(), upURL, &websocket.DialOptions{
		Host: targetHost,
	})
	if err != nil {
		http.Error(w, "upstream cdp dial failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer upConn.CloseNow()
	upConn.SetReadLimit(64 << 20)

	downConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer downConn.CloseNow()
	downConn.SetReadLimit(64 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	pipe := func(dst, src *websocket.Conn) {
		defer wg.Done()
		defer cancel()
		for {
			typ, data, err := src.Read(ctx)
			if err != nil {
				return
			}
			if err := dst.Write(ctx, typ, data); err != nil {
				return
			}
		}
	}
	go pipe(upConn, downConn)
	go pipe(downConn, upConn)
	wg.Wait()
}

// --- WebSocket VNC bridge (replaces Python websockify!) ---

func (d *Daemon) handleVNC(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{"binary"},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(32 << 20)

	tcpConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", d.vncPort), 3*time.Second)
	if err != nil {
		_ = ws.Close(websocket.StatusInternalError, "vnc unreachable")
		return
	}
	defer tcpConn.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	wsNet := websocket.NetConn(ctx, ws, websocket.MessageBinary)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cancel()
		_, _ = io.Copy(tcpConn, wsNet)
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		_, _ = io.Copy(wsNet, tcpConn)
	}()
	wg.Wait()
}

// --- Control API handlers ---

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
		args = []string{"key", "--clearmodifiers", req.Combo}
	case "scroll":
		btn := "5" // scroll down
		steps := req.Delta
		if steps == 0 {
			steps = 3
		}
		if steps < 0 {
			btn = "4" // scroll up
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
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cmd := exec.CommandContext(r.Context(), "xclip", "-selection", "clipboard")
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
	cmd.Stdin = strings.NewReader(req.Text)
	if out, err := cmd.CombinedOutput(); err != nil {
		http.Error(w, fmt.Sprintf("xclip failed: %v (%s)", err, string(out)), http.StatusInternalServerError)
		return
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

	cmd := exec.CommandContext(ctx, "bash", "-lc", req.Cmd)
	cmd.Dir = envOr("HOME", "/home/nai")
	if strings.TrimSpace(req.Cwd) != "" {
		cmd.Dir = req.Cwd
	}
	cmd.Env = append(os.Environ(), "DISPLAY="+d.display)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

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

	// Live reconfigure Openbox & restart tint2 (takes <100ms, zero container restart!)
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

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[naid] ")

	seedHomeDir()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	d := newDaemon()
	if err := d.startXvnc(ctx); err != nil {
		log.Fatalf("Xvnc startup failed: %v", err)
	}
	d.startOpenbox(ctx)
	d.startPortMirrors(ctx)
	d.runChromiumLoop(ctx)
	d.serveCDPProxy(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("/vnc", d.handleVNC)
	mux.HandleFunc("/api/health", d.handleHealth)
	mux.HandleFunc("/api/state", d.handleState)
	mux.HandleFunc("/api/events", d.handleEvents)
	mux.HandleFunc("/api/mode", d.handleMode)
	mux.HandleFunc("/api/wait-agent", d.handleWaitAgent)
	mux.HandleFunc("/api/screen", d.handleScreen)
	mux.HandleFunc("/api/input", d.handleInput)
	mux.HandleFunc("/api/clipboard", d.handleClipboard)
	mux.HandleFunc("/api/shell", d.handleShell)
	mux.HandleFunc("/api/launch", d.handleLaunch)
	mux.HandleFunc("/api/theme", d.handleTheme)
	mux.HandleFunc("/api/restart-browser", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		d.restartBrowser()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.Handle("/", webui.Handler())

	srv := &http.Server{Addr: fmt.Sprintf(":%d", d.httpPort), Handler: mux}
	go func() {
		<-ctx.Done()
		// Gracefully close Chromium first so it saves session cleanly (no "Restore pages?" next boot)
		d.restartBrowser()
		time.Sleep(800 * time.Millisecond)
		_ = srv.Close()
	}()

	log.Printf("box %q ready on http://0.0.0.0:%d (CDP :%d)", d.state.Box, d.httpPort, d.cdpProxyPort)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("http server error: %v", err)
	}
}
