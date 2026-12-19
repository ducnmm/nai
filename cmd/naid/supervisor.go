package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const watchShellLogPath = "/tmp/nai-agent-shell.log"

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
	for _, dir := range []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".config", "openbox"),
		filepath.Join(home, ".config", "tint2"),
		filepath.Join(home, ".config", "gtk-3.0"),
		filepath.Join(home, ".config", "xfce4", "terminal"),
	} {
		_ = os.MkdirAll(dir, 0o755)
	}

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

// --- Minimized Watchable Agent Terminal (sits quietly in bottom taskbar) ---

// ensureWatchTerminal starts a single minimized xfce4-terminal following watchShellLogPath
// so the user always sees a taskbar indicator when the agent runs shell commands and can
// click the bottom taskbar tab at any time to inspect live output without covering Chromium.
func (d *Daemon) ensureWatchTerminal() {
	d.watchMu.Lock()
	if d.watchStarted {
		d.watchMu.Unlock()
		return
	}
	d.watchStarted = true
	d.watchMu.Unlock()

	if f, err := os.OpenFile(watchShellLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		_ = f.Close()
	}

	go func() {
		cmd := exec.Command("xfce4-terminal",
			"--title=Agent Shell",
			"--hide-menubar",
			"--geometry=100x32+80+60",
			"-e", "tail -n 200 -F "+watchShellLogPath,
		)
		cmd.Env = append(os.Environ(), "DISPLAY="+d.display)
		if err := cmd.Start(); err != nil {
			d.watchMu.Lock()
			d.watchStarted = false
			d.watchMu.Unlock()
			return
		}
		// Immediately minimize the watch terminal so Chromium stays cleanly in front
		go func() {
			for i := 0; i < 15; i++ {
				time.Sleep(120 * time.Millisecond)
				out, err := exec.Command("bash", "-c", fmt.Sprintf("DISPLAY=%s xdotool search --name 'Agent Shell' | tail -n1", d.display)).Output()
				wid := strings.TrimSpace(string(out))
				if err == nil && wid != "" {
					minCmd := exec.Command("xdotool", "windowminimize", wid)
					minCmd.Env = append(os.Environ(), "DISPLAY="+d.display)
					_ = minCmd.Run()
					return
				}
			}
		}()
		_ = cmd.Wait()
		d.watchMu.Lock()
		d.watchStarted = false
		d.watchMu.Unlock()
	}()
}

func (d *Daemon) openWatchShellWriter() *os.File {
	f, err := os.OpenFile(watchShellLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil
	}
	return f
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
