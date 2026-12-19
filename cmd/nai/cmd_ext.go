package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nai/internal/boxclient"
	"nai/internal/docker"
	"nai/internal/ext"
)

func cmdExt(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: nai ext <add|import-chrome|ls|apply|rm> ...")
	}
	switch args[0] {
	case "import-chrome", "import":
		asJSON := false
		var query, override string
		for i := 1; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "--json":
				asJSON = true
			case a == "--name" && i+1 < len(args):
				override = args[i+1]
				i++
			case strings.HasPrefix(a, "--name="):
				override = strings.TrimPrefix(a, "--name=")
			case !strings.HasPrefix(a, "-") && query == "":
				query = a
			}
		}
		if query == "" {
			found := ext.ScanBrowserExtensions()
			if asJSON {
				b, _ := json.Marshal(found)
				fmt.Println(string(b))
				return nil
			}
			if len(found) == 0 {
				fmt.Println("No host Chrome/Brave/Arc/Chromium extensions found.")
				return nil
			}
			fmt.Printf("%-10s %-34s %-12s %s\n", "BROWSER", "ID", "VERSION", "NAME")
			for _, ex := range found {
				fmt.Printf("%-10s %-34s %-12s %s\n", ex.Browser, ex.ID, ex.Version, ex.Name)
			}
			fmt.Println("\nImport extension code ONLY (never touches cookies or wallet data):")
			fmt.Println("  nai ext import-chrome <id-or-name> [--name <alias>]")
			return nil
		}
		m, srcExt, err := ext.ImportChromeExt(query, override)
		if err != nil {
			return err
		}
		fmt.Printf("✔ Imported Chrome extension %q (%s v%s from %s) -> %s\n", srcExt.Name, srcExt.ID, srcExt.Version, srcExt.Browser, m.Dir)
		fmt.Printf("  Code only — zero cookies, profiles, or wallet seeds copied.\n")
		fmt.Printf("  Mount in a box: nai up <box> --ext %s\n", m.Name)
		return nil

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
