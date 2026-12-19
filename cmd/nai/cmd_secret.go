package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"nai/internal/secrets"
)

func readHiddenInput(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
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
		var pos []string
		var origins []string
		allowAny := false
		fromEnv := ""
		fromStdin := false
		for i := 1; i < len(args); i++ {
			a := args[i]
			switch {
			case a == "--allow-any-type":
				allowAny = true
			case a == "--stdin":
				fromStdin = true
			case a == "--from-env" && i+1 < len(args):
				fromEnv = args[i+1]
				i++
			case strings.HasPrefix(a, "--from-env="):
				fromEnv = strings.TrimPrefix(a, "--from-env=")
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
			return fmt.Errorf("usage: nai secret set <box> <key> [value] [--from-env VAR | --stdin] [--origin <url-prefix>] [--allow-any-type]")
		}
		box, key := pos[0], pos[1]
		val := ""
		switch {
		case fromEnv != "":
			var ok bool
			val, ok = os.LookupEnv(fromEnv)
			if !ok || val == "" {
				return fmt.Errorf("environment variable %q is unset or empty", fromEnv)
			}
		case fromStdin:
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			val = strings.TrimRight(string(b), "\r\n")
		case len(pos) >= 3:
			val = pos[2]
		default:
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
