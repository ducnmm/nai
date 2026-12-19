package main

import (
	"bufio"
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
	"nai/internal/docker"
	"nai/internal/ext"
	"nai/internal/mcpserver"
	"nai/internal/secrets"
)

func usage() {
	fmt.Fprintf(os.Stderr, `nai — ultra-minimal virtual Linux desktop & MCP sandbox

Usage:
  nai build                                  Build naid (Linux) + nai-box Docker image
  nai up <name> [flags]                      Create box or resume stopped box (keeps ALL state!)
      --mirror 3000,8080                     Mirror host localhost ports into box 127.0.0.1
      --mount ./repo:/workspace              Mount host folder into box (repeatable)
      --url http://localhost:3000            Initial URL to open
      --ext /path/to/ext                     Mount unpacked Chrome extension (repeatable)
      --recreate                             Recreate container from latest image (keeps /home/nai & profile)
      --ui-port 6080 --cdp-port 9222         Explicit host ports (auto-assigned by default)
      --width 1280 --height 800              Virtual display resolution
  nai stop <name>                            Gracefully stop box (0 RAM; preserves OS packages, /home, wallet)
  nai rm <name> [--rm-data]                  Delete container (keeps /home & profile unless --rm-data)
  nai open [name]                            Open the Live Viewer + Human Takeover UI
  nai sh [name]                              Open interactive bash shell inside box
  nai ls                                     List all boxes and ports
  nai snapshot save <box> <snap>             Save profile + /home/nai snapshot (e.g. slush-ready)
  nai snapshot restore <box> <snap>          Restore snapshot cleanly
  nai snapshot ls [box]                      List saved snapshots
  nai secret set <box> <key> [value]         Store password/secret for blind $secret:<key> injection
  nai secret ls <box>                        List configured secret names (never prints values)
  nai secret rm <box> <key>                  Remove a box secret
  nai ext add <path|git-url>                 Install a plugin (chrome | recipe | tool)
  nai ext ls                                 List installed extensions
  nai ext apply <box> <recipe>               Run a recipe extension inside a running box
  nai ext rm <name>                          Remove an extension
  nai mcp [--box <name>]                     Start stdio MCP server (8 core tools + tool extensions)
`)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	var err error
	switch os.Args[1] {
	case "build":
		err = cmdBuild(os.Args[2:])
	case "up", "start":
		err = cmdUp(os.Args[2:])
	case "stop", "down":
		err = cmdStop(os.Args[2:])
	case "rm", "delete":
		err = cmdRemove(os.Args[2:])
	case "open":
		err = cmdOpen(os.Args[2:])
	case "sh", "shell":
		err = cmdShell(os.Args[2:])
	case "ls", "list":
		err = cmdList(os.Args[2:])
	case "snapshot", "snap":
		err = cmdSnapshot(os.Args[2:])
	case "secret", "secrets":
		err = cmdSecret(os.Args[2:])
	case "ext", "extension", "extensions":
		err = cmdExt(os.Args[2:])
	case "mcp":
		err = cmdMCP(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		usage()
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func cmdBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	repoDir := fs.String("dir", ".", "path to nai repo root")
	_ = fs.Parse(args)

	absDir, err := filepath.Abs(*repoDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(absDir, "docker", "Dockerfile")); err != nil {
		return fmt.Errorf("docker/Dockerfile not found in %s (pass --dir /path/to/nai)", absDir)
	}

	arch := docker.Arch()
	outBin := filepath.Join(absDir, ".build", "naid-linux")
	if err := os.MkdirAll(filepath.Dir(outBin), 0o755); err != nil {
		return err
	}

	fmt.Printf("==> Cross-compiling naid (linux/%s)...\n", arch)
	goBuild := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", outBin, "./cmd/naid")
	goBuild.Dir = absDir
	goBuild.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)
	goBuild.Stdout = os.Stdout
	goBuild.Stderr = os.Stderr
	if err := goBuild.Run(); err != nil {
		return fmt.Errorf("build naid: %w", err)
	}

	fmt.Printf("==> Building Docker image %s...\n", docker.ImageName)
	dBuild := exec.Command("docker", "build", "-f", "docker/Dockerfile", "-t", docker.ImageName, ".")
	dBuild.Dir = absDir
	dBuild.Stdout = os.Stdout
	dBuild.Stderr = os.Stderr
	if err := dBuild.Run(); err != nil {
		return fmt.Errorf("docker build: %w", err)
	}
	fmt.Printf("✔ Built %s\n", docker.ImageName)
	return nil
}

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

	// If recreating without explicit flags, inherit previous box metadata
	if *recreate {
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

func readHiddenInput(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	// Disable TTY echo cleanly on macOS/Linux
	_ = exec.Command("stty", "-F", "/dev/tty", "-echo").Run()
	_ = exec.Command("stty", "-f", "/dev/tty", "-echo").Run()
	defer func() {
		_ = exec.Command("stty", "-F", "/dev/tty", "echo").Run()
		_ = exec.Command("stty", "-f", "/dev/tty", "echo").Run()
		fmt.Fprintln(os.Stderr)
	}()
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cmdSecret(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: nai secret <set|ls|rm> <box> [key] [value] [--origin <prefix>] [--allow-any-type]")
	}
	switch args[0] {
	case "set":
		// Support flags before or after positional args: nai secret set suipay slush_pw [val] --origin chrome-extension://...
		var pos []string
		var origins []string
		allowAny := false
		for i := 1; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "--allow-any-type":
				allowAny = true
			case a == "--origin" && i+1 < len(args):
				origins = append(origins, args[i+1])
				i++
			case strings.HasPrefix(a, "--origin="):
				origins = append(origins, strings.TrimPrefix(a, "--origin="))
			default:
				pos = append(pos, a)
			}
		}
		if len(pos) < 2 {
			return fmt.Errorf("usage: nai secret set <box> <key> [value] [--origin <url-prefix>] [--allow-any-type]")
		}
		box, key := pos[0], pos[1]
		val := ""
		if len(pos) >= 3 {
			val = pos[2]
		} else {
			var err error
			val, err = readHiddenInput(fmt.Sprintf("Enter secret %q for box %q: ", key, box))
			if err != nil {
				return err
			}
		}
		meta := secrets.EntryMeta{Origins: origins, AllowAnyType: allowAny}
		if err := secrets.Set(box, key, val, meta); err != nil {
			return err
		}
		scope := "any origin"
		if len(origins) > 0 {
			scope = "origins=" + strings.Join(origins, ",")
		}
		pwGuard := "password-inputs only"
		if allowAny {
			pwGuard = "any input type"
		}
		fmt.Printf("✔ Saved secret %q in %s for box %q (%s; %s)\n", key, secrets.BackendName(), box, scope, pwGuard)
		return nil

	case "ls", "list":
		if len(args) < 2 {
			return fmt.Errorf("usage: nai secret ls <box> [--json]")
		}
		box := args[1]
		asJSON := len(args) >= 3 && args[2] == "--json"
		items, err := secrets.List(box)
		if err != nil {
			return err
		}
		if asJSON {
			keys := make([]string, len(items))
			for i, it := range items {
				keys[i] = it.Key
			}
			b, _ := json.Marshal(keys)
			fmt.Println(string(b))
			return nil
		}
		if len(items) == 0 {
			fmt.Printf("No secrets configured for box %q.\n", box)
			return nil
		}
		fmt.Printf("Storage backend: %s\n", secrets.BackendName())
		for _, it := range items {
			scope := "any origin"
			if len(it.Origins) > 0 {
				scope = strings.Join(it.Origins, ", ")
			}
			guard := "password-only"
			if it.AllowAnyType {
				guard = "any-input"
			}
			fmt.Printf("  $secret:%-16s [%s] (%s)\n", it.Key, guard, scope)
		}
		return nil

	case "rm", "delete":
		if len(args) < 3 {
			return fmt.Errorf("usage: nai secret rm <box> <key>")
		}
		if err := secrets.Delete(args[1], args[2]); err != nil {
			return err
		}
		fmt.Printf("✔ Removed secret %q from %s (box %q)\n", args[2], secrets.BackendName(), args[1])
		return nil

	default:
		return fmt.Errorf("unknown secret subcommand: %s", args[0])
	}
}

func cmdExt(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: nai ext <add|ls|apply|rm> ...")
	}
	switch args[0] {
	case "add", "install":
		if len(args) < 2 {
			return fmt.Errorf("usage: nai ext add <local-path|git-url> [--name <name>]")
		}
		src := args[1]
		override := ""
		for i := 2; i < len(args); i++ {
			if args[i] == "--name" && i+1 < len(args) {
				override = args[i+1]
				i++
			}
		}
		m, err := ext.Add(src, override)
		if err != nil {
			return err
		}
		fmt.Printf("✔ Installed %s extension %q -> %s\n", m.Type, m.Name, m.Dir)
		switch m.Type {
		case "chrome":
			fmt.Printf("  Use with: nai up <box> --ext %s\n", m.Name)
		case "recipe":
			fmt.Printf("  Apply with: nai ext apply <box> %s\n", m.Name)
		case "tool":
			fmt.Printf("  Auto-loaded as MCP tool: ext_%s\n", strings.ReplaceAll(m.Name, "-", "_"))
		}
		return nil

	case "ls", "list":
		asJSON := len(args) >= 2 && args[1] == "--json"
		items, err := ext.List()
		if err != nil {
			return err
		}
		if asJSON {
			if items == nil {
				items = []ext.Manifest{}
			}
			b, _ := json.Marshal(items)
			fmt.Println(string(b))
			return nil
		}
		if len(items) == 0 {
			fmt.Println("No extensions installed. Run `nai ext add <path-or-git-url>` to install one.")
			return nil
		}
		fmt.Printf("%-10s %-18s %s\n", "TYPE", "NAME", "DESCRIPTION")
		for _, m := range items {
			fmt.Printf("%-10s %-18s %s\n", m.Type, m.Name, m.Description)
		}
		return nil

	case "apply":
		if len(args) < 3 {
			return fmt.Errorf("usage: nai ext apply <box> <recipe-name>")
		}
		boxName, recipeName := args[1], args[2]
		m, err := ext.Find("recipe", recipeName)
		if err != nil {
			return err
		}
		meta, err := resolveBox(boxName)
		if err != nil {
			return err
		}
		if docker.ContainerStatus(meta.Name) != "running" {
			return fmt.Errorf("box %q is not running — run `nai up %s` first", meta.Name, meta.Name)
		}
		scriptPath := filepath.Join(m.Dir, m.Script)
		scriptBytes, err := os.ReadFile(scriptPath)
		if err != nil {
			return fmt.Errorf("read recipe script %s: %w", scriptPath, err)
		}
		fmt.Printf("==> Applying recipe %q to box %q...\n", m.Name, meta.Name)
		res, err := boxclient.New(meta.UIPort).Shell(context.Background(), string(scriptBytes), "/home/nai", 300)
		if err != nil {
			return err
		}
		if res.Stdout != "" {
			fmt.Print(res.Stdout)
		}
		if res.Stderr != "" {
			fmt.Fprint(os.Stderr, res.Stderr)
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("recipe %q exited with code %d", m.Name, res.ExitCode)
		}
		fmt.Printf("✔ Applied recipe %q to box %q\n", m.Name, meta.Name)
		return nil

	case "rm", "remove":
		if len(args) < 2 {
			return fmt.Errorf("usage: nai ext rm <name>")
		}
		if err := ext.Remove(args[1]); err != nil {
			return err
		}
		fmt.Printf("✔ Removed extension %q\n", args[1])
		return nil

	default:
		return fmt.Errorf("unknown ext subcommand: %s", args[0])
	}
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	boxName := fs.String("box", "", "target box name (auto-detects if only 1 box is running)")
	_ = fs.Parse(args)

	meta, err := resolveBox(*boxName)
	if err != nil {
		return err
	}
	if docker.ContainerStatus(meta.Name) != "running" {
		return fmt.Errorf("box %q is not running — run `nai up %s` first", meta.Name, meta.Name)
	}
	srv := mcpserver.New(meta.Name, meta.UIPort, meta.CDPPort)
	return srv.RunStdio(context.Background())
}
