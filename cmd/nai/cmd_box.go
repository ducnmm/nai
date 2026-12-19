package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nai/internal/boxclient"
	"nai/internal/cdp"
	"nai/internal/docker"
	"nai/internal/ext"
	"nai/internal/secrets"
)

func waitHealthy(meta *docker.BoxMeta) error {
	bc := boxclient.New(meta.UIPort)
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		ok, err := bc.Health(context.Background())
		if err == nil && ok {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("box %q started but health check timed out (check `docker logs %s`)", meta.Name, meta.Container)
}

func resolveBox(name string) (*docker.BoxMeta, error) {
	if name != "" {
		return docker.LoadMeta(name)
	}
	metas, err := docker.ListMetas()
	if err != nil {
		return nil, err
	}
	var running []docker.BoxMeta
	for _, m := range metas {
		if docker.ContainerStatus(m.Name) == "running" {
			running = append(running, m)
		}
	}
	if len(running) == 1 {
		return &running[0], nil
	}
	if len(running) == 0 {
		return nil, fmt.Errorf("no running box found — start one with `nai up <name>`")
	}
	return nil, fmt.Errorf("multiple running boxes found — specify one with --box <name>")
}

func cmdUp(args []string) error {
	var name string
	var flagArgs []string
	for _, a := range args {
		if name == "" && !strings.HasPrefix(a, "-") {
			name = a
		} else {
			flagArgs = append(flagArgs, a)
		}
	}
	if name == "" {
		name = "default"
	}

	fs := flag.NewFlagSet("up", flag.ExitOnError)
	mirror := fs.String("mirror", "", "comma-separated host localhost ports to mirror into box (e.g. 3000,8080)")
	startURL := fs.String("url", "", "initial URL to open in Chromium")
	uiPort := fs.Int("ui-port", 0, "host port for Live Viewer (default auto 6080+)")
	cdpPort := fs.Int("cdp-port", 0, "host port for CDP (default auto 9222+)")
	width := fs.Int("width", 1280, "virtual screen width")
	height := fs.Int("height", 800, "virtual screen height")
	recreate := fs.Bool("recreate", false, "recreate container from latest image (preserves /home/nai & browser profile)")
	var extDirs multiFlag
	var mounts multiFlag
	fs.Var(&extDirs, "ext", "path to unpacked Chrome extension dir (repeatable)")
	fs.Var(&mounts, "mount", "hostPath:containerPath mount (repeatable, default containerPath=/workspace)")
	_ = fs.Parse(flagArgs)

	var mirrors []string
	if strings.TrimSpace(*mirror) != "" {
		for _, p := range strings.Split(*mirror, ",") {
			if p = strings.TrimSpace(p); p != "" {
				mirrors = append(mirrors, p)
			}
		}
	}

	// Inherit saved metadata when recreating OR starting a freshly cloned box
	if *recreate || docker.ContainerStatus(name) == "none" {
		if prev, err := docker.LoadMeta(name); err == nil {
			if len(mirrors) == 0 {
				mirrors = prev.MirrorPorts
			}
			if len(mounts) == 0 {
				mounts = prev.Mounts
			}
			if *startURL == "" {
				*startURL = prev.StartURL
			}
		}
	}

	var resolvedExts []string
	for _, ed := range extDirs {
		resolvedExts = append(resolvedExts, ext.ResolveChromeExt(ed))
	}

	fmt.Printf("==> Starting box %q...\n", name)
	meta, reused, err := docker.Up(docker.UpOptions{
		Name:        name,
		UIPort:      *uiPort,
		CDPPort:     *cdpPort,
		MirrorPorts: mirrors,
		Mounts:      mounts,
		StartURL:    *startURL,
		ExtDirs:     resolvedExts,
		Width:       *width,
		Height:      *height,
		Recreate:    *recreate,
	})
	if err != nil {
		return err
	}

	if err := waitHealthy(meta); err != nil {
		return err
	}

	if reused {
		fmt.Printf("✔ Resumed box %q (all installed packages, /home/nai & browser profile preserved)!\n", name)
	} else {
		fmt.Printf("✔ Box %q is ready!\n", name)
	}
	fmt.Printf("  Live Viewer : http://127.0.0.1:%d\n", meta.UIPort)
	fmt.Printf("  CDP Endpoint: http://127.0.0.1:%d\n", meta.CDPPort)
	if len(meta.MirrorPorts) > 0 {
		fmt.Printf("  Mirrored    : localhost:%s -> inside box 127.0.0.1\n", strings.Join(meta.MirrorPorts, ","))
	}
	if len(meta.Mounts) > 0 {
		fmt.Printf("  Mounted     : %s\n", strings.Join(meta.Mounts, ", "))
	}
	fmt.Printf("\nConnect to Claude Code:\n  claude mcp add nai -- nai mcp --box %s\n", name)
	return nil
}

func cmdStop(args []string) error {
	name := "default"
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			name = a
			break
		}
	}
	st := docker.ContainerStatus(name)
	if st == "none" {
		return fmt.Errorf("box %q container not found", name)
	}
	if st == "running" {
		if err := docker.Stop(name); err != nil {
			return err
		}
	}
	fmt.Printf("✔ Stopped box %q (0 RAM; full OS state, /home/nai & wallet preserved — resume anytime with `nai up %s`)\n", name, name)
	return nil
}

func cmdClone(args []string) error {
	var pos []string
	startNow := false
	for _, a := range args {
		if a == "--start" || a == "--up" {
			startNow = true
		} else if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
		}
	}
	if len(pos) < 2 {
		return fmt.Errorf("usage: nai clone <src-box> <dst-box> [--start]")
	}
	src, dst := pos[0], pos[1]
	start := time.Now()
	meta, err := docker.Clone(src, dst)
	if err != nil {
		return err
	}
	fmt.Printf("✔ Cloned %q -> %q in %dms (ports UI:%d CDP:%d)\n", src, dst, time.Since(start).Milliseconds(), meta.UIPort, meta.CDPPort)
	if keys, err := secrets.ListKeys(src); err == nil && len(keys) > 0 {
		fmt.Printf("  Note: %d Keychain secret(s) on %q were NOT copied. Configure for %q via `nai secret set %s <key>` if needed.\n", len(keys), src, dst, dst)
	}
	if startNow {
		return cmdUp([]string{dst})
	}
	fmt.Printf("  Start anytime with: nai up %s\n", dst)
	return nil
}

func cmdRemove(args []string) error {
	var name string
	rmData := false
	for _, a := range args {
		if a == "--rm-data" {
			rmData = true
		} else if name == "" && !strings.HasPrefix(a, "-") {
			name = a
		}
	}
	if name == "" {
		name = "default"
	}
	_ = docker.StopAndRemove(name)
	if rmData {
		if dir, err := docker.BoxDir(name); err == nil {
			_ = os.RemoveAll(dir)
		}
		fmt.Printf("✔ Deleted box %q and all persistent data\n", name)
	} else {
		fmt.Printf("✔ Removed container for box %q (/home/nai & browser profile preserved in ~/.nai/boxes/%s)\n", name, name)
	}
	return nil
}

func cmdOpen(args []string) error {
	name := ""
	useWeb := false
	for _, a := range args {
		if a == "--web" {
			useWeb = true
		} else if name == "" && !strings.HasPrefix(a, "-") {
			name = a
		}
	}
	meta, err := resolveBox(name)
	if err != nil {
		return err
	}
	if runtime.GOOS == "darwin" && !useWeb {
		home, _ := os.UserHomeDir()
		appPath := filepath.Join(home, "Applications", "Nai.app")
		if _, err := os.Stat(appPath); err == nil {
			fmt.Printf("Opening %q in Nai.app\n", meta.Name)
			return exec.Command("open", "nai://open/"+meta.Name).Start()
		}
	}
	url := fmt.Sprintf("http://127.0.0.1:%d", meta.UIPort)
	fmt.Printf("Opening %s\n", url)
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "linux":
		return exec.Command("xdg-open", url).Start()
	default:
		return nil
	}
}

func cmdShell(args []string) error {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	meta, err := resolveBox(name)
	if err != nil {
		return err
	}
	cmd := exec.Command("docker", "exec", "-it", meta.Container, "bash", "-l")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func cmdList(args []string) error {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	metas, err := docker.ListMetas()
	if err != nil {
		return err
	}
	type item struct {
		Name        string   `json:"name"`
		Status      string   `json:"status"`
		UIPort      int      `json:"ui_port"`
		CDPPort     int      `json:"cdp_port"`
		MirrorPorts []string `json:"mirror_ports,omitempty"`
		Mounts      []string `json:"mounts,omitempty"`
		Width       int      `json:"width"`
		Height      int      `json:"height"`
		Mode        string   `json:"mode,omitempty"`
		Message     string   `json:"message,omitempty"`
	}
	items := make([]item, 0, len(metas))
	for _, m := range metas {
		st := docker.ContainerStatus(m.Name)
		if st == "exited" || st == "none" {
			st = "stopped"
		}
		it := item{
			Name:        m.Name,
			Status:      st,
			UIPort:      m.UIPort,
			CDPPort:     m.CDPPort,
			MirrorPorts: m.MirrorPorts,
			Mounts:      m.Mounts,
			Width:       m.Width,
			Height:      m.Height,
		}
		if st == "running" {
			ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			if bs, err := boxclient.New(m.UIPort).State(ctx); err == nil && bs != nil {
				it.Mode = bs.Mode
				it.Message = bs.Message
			}
			cancel()
		}
		items = append(items, it)
	}
	if asJSON {
		b, _ := json.Marshal(items)
		fmt.Println(string(b))
		return nil
	}
	if len(items) == 0 {
		fmt.Println("No boxes yet. Run `nai up suipay --mirror 3000` to start one.")
		return nil
	}
	fmt.Printf("%-14s %-10s %-24s %-10s %s\n", "NAME", "STATUS", "LIVE VIEWER", "CDP", "MIRROR")
	for _, it := range items {
		viewer := fmt.Sprintf("http://127.0.0.1:%d", it.UIPort)
		if it.Status != "running" {
			viewer = "-"
		}
		fmt.Printf("%-14s %-10s %-24s %-10d %s\n", it.Name, it.Status, viewer, it.CDPPort, strings.Join(it.MirrorPorts, ","))
	}
	return nil
}

func cmdReport(args []string) error {
	var boxName string
	outDir := "./nai-artifacts"
	traceFile := strings.TrimSpace(os.Getenv("NAI_TRACE_OUT"))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--out" && i+1 < len(args):
			outDir = args[i+1]
			i++
		case strings.HasPrefix(a, "--out="):
			outDir = strings.TrimPrefix(a, "--out=")
		case a == "--trace" && i+1 < len(args):
			traceFile = args[i+1]
			i++
		case !strings.HasPrefix(a, "-") && boxName == "":
			boxName = a
		}
	}
	meta, err := resolveBox(boxName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var summary strings.Builder
	fmt.Fprintf(&summary, "### nai CI report (`%s`)\n\n", meta.Name)

	// 1. Capture final full-res screenshot
	if img, w, h, err := boxclient.New(meta.UIPort).Screen(ctx, 85, 1.0); err == nil && len(img) > 0 {
		_ = os.WriteFile(filepath.Join(outDir, "screen.jpg"), img, 0o644)
		fmt.Fprintf(&summary, "- **Screenshot:** `screen.jpg` (%sx%s)\n", w, h)
	} else if err != nil {
		fmt.Fprintf(&summary, "- **Screenshot:** unavailable (%v)\n", err)
	}

	// 2. Dump open browser pages (tabs & extension popups)
	if targets, err := cdp.New(meta.CDPPort).ListTargets(ctx); err == nil {
		var pb strings.Builder
		for _, t := range targets {
			kind := "tab"
			if strings.HasPrefix(t.URL, "chrome-extension://") {
				kind = "ext-popup"
			}
			fmt.Fprintf(&pb, "[%s] (%s) %s — %s\n", t.ID[:min(8, len(t.ID))], kind, t.Title, t.URL)
		}
		_ = os.WriteFile(filepath.Join(outDir, "pages.txt"), []byte(pb.String()), 0o644)
		fmt.Fprintf(&summary, "- **Open browser targets (%d):**\n", len(targets))
		for _, t := range targets {
			fmt.Fprintf(&summary, "  - `%s` — %s\n", t.Title, t.URL)
		}
	}

	// 3. Tail container daemon logs
	if logs, err := exec.Command("docker", "logs", "--tail", "200", meta.Container).CombinedOutput(); err == nil && len(logs) > 0 {
		_ = os.WriteFile(filepath.Join(outDir, "naid.log"), logs, 0o644)
	}

	// 4. Include MCP action trace if present
	if traceFile != "" {
		if b, err := os.ReadFile(traceFile); err == nil && len(b) > 0 {
			dstTrace := filepath.Join(outDir, "trace.log")
			if absSrc, _ := filepath.Abs(traceFile); absSrc != "" {
				if absDst, _ := filepath.Abs(dstTrace); absSrc != absDst {
					_ = os.WriteFile(dstTrace, b, 0o644)
				}
			}
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(lines) > 25 {
				lines = lines[len(lines)-25:]
			}
			fmt.Fprintf(&summary, "\n<details><summary>Last %d MCP actions</summary>\n\n```text\n%s\n```\n</details>\n",
				len(lines), strings.Join(lines, "\n"))
		}
	}

	sumPath := filepath.Join(outDir, "summary.md")
	_ = os.WriteFile(sumPath, []byte(summary.String()), 0o644)
	fmt.Printf("✔ Wrote CI report artifacts to %s (screen.jpg, pages.txt, naid.log, summary.md)\n", outDir)
	return nil
}

func cmdSnapshot(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: nai snapshot <save|restore|ls> ...")
	}
	switch args[0] {
	case "save":
		if len(args) < 3 {
			return fmt.Errorf("usage: nai snapshot save <box> <snapshot-name>")
		}
		box, snap := args[1], args[2]
		boxDir, err := docker.BoxDir(box)
		if err != nil {
			return err
		}
		var targets []string
		for _, sub := range []string{"profile", "home"} {
			if _, err := os.Stat(filepath.Join(boxDir, sub)); err == nil {
				targets = append(targets, sub)
			}
		}
		if len(targets) == 0 {
			return fmt.Errorf("no data found for box %q", box)
		}
		snapDir, err := docker.SnapshotsDir(box)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(snapDir, 0o755); err != nil {
			return err
		}
		outFile := filepath.Join(snapDir, snap+".tar.gz")
		tarArgs := []string{"-czf", outFile,
			"--exclude=Cache", "--exclude=Code Cache", "--exclude=GPUCache",
			"--exclude=GrShaderCache", "--exclude=Singleton*", "--exclude=node_modules",
			"-C", boxDir}
		tarArgs = append(tarArgs, targets...)
		cmd := exec.Command("tar", tarArgs...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("tar save failed: %w (%s)", err, string(out))
		}
		fi, _ := os.Stat(outFile)
		fmt.Printf("✔ Saved snapshot %q for box %q (%.1f MB — includes %s)\n", snap, box, float64(fi.Size())/(1024*1024), strings.Join(targets, " + "))
		return nil

	case "restore":
		if len(args) < 3 {
			return fmt.Errorf("usage: nai snapshot restore <box> <snapshot-name>")
		}
		box, snap := args[1], args[2]
		snapDir, err := docker.SnapshotsDir(box)
		if err != nil {
			return err
		}
		inFile := filepath.Join(snapDir, snap+".tar.gz")
		if _, err := os.Stat(inFile); err != nil {
			return fmt.Errorf("snapshot %q for box %q not found", snap, box)
		}
		wasRunning := docker.ContainerStatus(box) == "running"
		if wasRunning {
			_ = docker.Stop(box)
		}
		boxDir, err := docker.BoxDir(box)
		if err != nil {
			return err
		}
		_ = os.RemoveAll(filepath.Join(boxDir, "profile"))
		_ = os.RemoveAll(filepath.Join(boxDir, "home"))
		if err := os.MkdirAll(boxDir, 0o755); err != nil {
			return err
		}
		cmd := exec.Command("tar", "-xzf", inFile, "-C", boxDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("tar restore failed: %w (%s)", err, string(out))
		}
		fmt.Printf("✔ Restored snapshot %q for box %q\n", snap, box)
		if wasRunning {
			fmt.Printf("==> Starting box %q...\n", box)
			if err := docker.StartExisting(box); err != nil {
				return err
			}
			if meta, err := docker.LoadMeta(box); err == nil {
				return waitHealthy(meta)
			}
		}
		return nil

	case "ls", "list":
		asJSON := false
		boxFilter := ""
		for _, a := range args[1:] {
			if a == "--json" {
				asJSON = true
			} else if boxFilter == "" && !strings.HasPrefix(a, "-") {
				boxFilter = a
			}
		}
		base, err := docker.HomeDir()
		if err != nil {
			return err
		}
		root := filepath.Join(base, "snapshots")
		if boxFilter != "" {
			root = filepath.Join(root, boxFilter)
		}
		type snapItem struct {
			Box     string  `json:"box"`
			Name    string  `json:"name"`
			SizeMB  float64 `json:"size_mb"`
			ModTime string  `json:"mod_time"`
		}
		var snaps []snapItem
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(info.Name(), ".tar.gz") {
				return nil
			}
			rel, _ := filepath.Rel(filepath.Join(base, "snapshots"), p)
			rel = strings.TrimSuffix(rel, ".tar.gz")
			parts := strings.SplitN(rel, string(filepath.Separator), 2)
			bx, nm := "", rel
			if len(parts) == 2 {
				bx, nm = parts[0], parts[1]
			}
			snaps = append(snaps, snapItem{
				Box:     bx,
				Name:    nm,
				SizeMB:  float64(info.Size()) / (1024 * 1024),
				ModTime: info.ModTime().Format("2006-01-02 15:04"),
			})
			return nil
		})
		if asJSON {
			if snaps == nil {
				snaps = []snapItem{}
			}
			b, _ := json.Marshal(snaps)
			fmt.Println(string(b))
			return nil
		}
		if len(snaps) == 0 {
			fmt.Println("No snapshots saved yet.")
			return nil
		}
		for _, s := range snaps {
			fmt.Printf("%-30s %6.1f MB   %s\n", s.Box+"/"+s.Name, s.SizeMB, s.ModTime)
		}
		return nil

	default:
		return fmt.Errorf("unknown snapshot subcommand: %s", args[0])
	}
}
