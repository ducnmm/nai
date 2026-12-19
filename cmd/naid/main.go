package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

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
	mu           sync.Mutex
	state        BoxState
	agentWaitCh  chan struct{} // closed when mode == "agent"
	sseSubs      map[chan []byte]struct{}
	browserMu    sync.Mutex
	browserCmd   *exec.Cmd
	tint2Mu      sync.Mutex
	tint2Cmd     *exec.Cmd
	screenMu     sync.Mutex
	watchMu      sync.Mutex
	watchStarted bool
	width        int
	height       int
	display      string
	chromiumPort int
	cdpProxyPort int
	httpPort     int
	vncPort      int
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
