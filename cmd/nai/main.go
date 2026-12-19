package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"nai/internal/docker"
	"nai/internal/mcpserver"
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
  nai clone <src> <dst> [--start]            Instant copy-on-write clone of a box (fresh ports, skips secrets)
  nai rm <name> [--rm-data]                  Delete container (keeps /home & profile unless --rm-data)
  nai open [name]                            Open the Live Viewer + Human Takeover UI
  nai sh [name]                              Open interactive bash shell inside box
  nai ls                                     List all boxes and ports
  nai report <box> [--out ./nai-artifacts]   Dump screenshot, open pages, logs & trace for CI artifacts
  nai snapshot save <box> <snap>             Save profile + /home/nai snapshot (e.g. slush-ready)
  nai snapshot restore <box> <snap>          Restore snapshot cleanly
  nai snapshot ls [box]                      List saved snapshots
  nai secret set <box> <key> [value]         Store password/secret (supports --from-env VAR, --stdin, --origin)
  nai secret ls <box>                        List configured secret names (never prints values)
  nai secret rm <box> <key>                  Remove a box secret
  nai ext add <path|git-url>                 Install a plugin (chrome | recipe | tool)
  nai ext import-chrome [id|name]            List or import extension code from host Chrome/Brave/Arc (no cookies/data)
  nai ext ls                                 List installed extensions
  nai ext apply <box> <recipe>               Run a recipe extension inside a running box
  nai ext rm <name>                          Remove an extension
  nai skill ls                               List installed Cold->Hot skills (~/.nai/skills + ./.nai/skills)
  nai skill show <name>                      Display a skill's SKILL.md playbook
  nai skill add <path|git-url>               Install a reusable skill directory
  nai skill rm <name>                        Remove a global skill
  nai mcp [--box <name>] [--ci] [--trace-out <file>]
                                             Start stdio MCP server (9 core tools + tool extensions)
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
	case "clone":
		err = cmdClone(os.Args[2:])
	case "rm", "delete":
		err = cmdRemove(os.Args[2:])
	case "open":
		err = cmdOpen(os.Args[2:])
	case "sh", "shell":
		err = cmdShell(os.Args[2:])
	case "ls", "list":
		err = cmdList(os.Args[2:])
	case "report":
		err = cmdReport(os.Args[2:])
	case "snapshot", "snap":
		err = cmdSnapshot(os.Args[2:])
	case "secret", "secrets":
		err = cmdSecret(os.Args[2:])
	case "ext", "extension", "extensions":
		err = cmdExt(os.Args[2:])
	case "skill", "skills":
		err = cmdSkill(os.Args[2:])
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

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	boxName := fs.String("box", "", "target box name (auto-detects if only 1 box is running)")
	ciFlag := fs.Bool("ci", false, "unattended CI mode (fail fast on ask_human instead of blocking)")
	traceOut := fs.String("trace-out", "", "append scrubbed MCP action trace lines to file")
	_ = fs.Parse(args)

	meta, err := resolveBox(*boxName)
	if err != nil {
		return err
	}
	if docker.ContainerStatus(meta.Name) != "running" {
		return fmt.Errorf("box %q is not running — run `nai up %s` first", meta.Name, meta.Name)
	}
	ciMode := *ciFlag || os.Getenv("NAI_CI") == "1" || strings.EqualFold(os.Getenv("NAI_CI"), "true") || os.Getenv("GITHUB_ACTIONS") == "true"
	tPath := strings.TrimSpace(*traceOut)
	if tPath == "" {
		tPath = strings.TrimSpace(os.Getenv("NAI_TRACE_OUT"))
	}
	srv := mcpserver.New(meta.Name, meta.UIPort, meta.CDPPort, mcpserver.Options{
		CIMode:   ciMode,
		TraceOut: tPath,
	})
	return srv.RunStdio(context.Background())
}
