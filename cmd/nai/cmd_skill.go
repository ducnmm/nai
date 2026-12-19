package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"nai/internal/skills"
)

func cmdSkill(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: nai skill <ls|show|add|rm> ...")
	}
	switch args[0] {
	case "ls", "list":
		asJSON := len(args) >= 2 && args[1] == "--json"
		items, err := skills.List()
		if err != nil {
			return err
		}
		if asJSON {
			if items == nil {
				items = []skills.Skill{}
			}
			b, _ := json.Marshal(items)
			fmt.Println(string(b))
			return nil
		}
		if len(items) == 0 {
			fmt.Println("No skills installed yet. Run `nai skill add <path|git-url>` or save one via MCP skill(action='save').")
			return nil
		}
		fmt.Printf("%-24s %-8s %-10s %s\n", "NAME", "SCOPE", "TRIGGERS", "DESCRIPTION")
		for _, sk := range items {
			trig := len(sk.Match.Origins) + len(sk.Match.Extensions)
			fmt.Printf("%-24s %-8s %-10d %s\n", sk.Name, sk.Scope, trig, sk.Description)
		}
		return nil

	case "show", "read":
		if len(args) < 2 {
			return fmt.Errorf("usage: nai skill show <name>")
		}
		sk, err := skills.Read(args[1])
		if err != nil {
			return err
		}
		fmt.Print(sk.Body)
		if !strings.HasSuffix(sk.Body, "\n") {
			fmt.Println()
		}
		return nil

	case "add", "install":
		if len(args) < 2 {
			return fmt.Errorf("usage: nai skill add <local-path|git-url> [--name <name>]")
		}
		src := args[1]
		override := ""
		for i := 2; i < len(args); i++ {
			if args[i] == "--name" && i+1 < len(args) {
				override = args[i+1]
				i++
			}
		}
		sk, err := skills.Add(src, override)
		if err != nil {
			return err
		}
		fmt.Printf("✔ Installed hot skill %q -> %s\n", sk.Name, sk.Path)
		return nil

	case "rm", "remove":
		if len(args) < 2 {
			return fmt.Errorf("usage: nai skill rm <name>")
		}
		if err := skills.Remove(args[1]); err != nil {
			return err
		}
		fmt.Printf("✔ Removed skill %q\n", args[1])
		return nil

	default:
		return fmt.Errorf("unknown skill subcommand: %s", args[0])
	}
}
