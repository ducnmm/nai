package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nai/internal/boxclient"
	"nai/internal/cdp"
	"nai/internal/ext"
	"nai/internal/secrets"
)

type Server struct {
	boxName string
	uiPort  int
	cdpPort int
	cdp     *cdp.Client
	box     *boxclient.Client
}

func New(boxName string, uiPort, cdpPort int) *Server {
	return &Server{
		boxName: boxName,
		uiPort:  uiPort,
		cdpPort: cdpPort,
		cdp:     cdp.New(cdpPort),
		box:     boxclient.New(uiPort),
	}
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: s}},
	}
}

func notifyMac(title, body string) {
	if runtime.GOOS != "darwin" {
		return
	}
	script := fmt.Sprintf(`display notification %q with title %q sound name "Glass"`, body, title)
	_ = exec.Command("osascript", "-e", script).Start()
}

func (s *Server) RunStdio(ctx context.Context) error {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "nai",
		Version: "0.3.0",
	}, nil)

	// 1. pages
	type pagesArgs struct {
		Action   string `json:"action" jsonschema:"list | select | open | close"`
		TargetID string `json:"target_id,omitempty" jsonschema:"target id (or prefix) for select/close"`
		URL      string `json:"url,omitempty" jsonschema:"URL for open"`
		NewTab   bool   `json:"new_tab,omitempty" jsonschema:"open URL in a new tab instead of navigating active tab"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "pages",
		Description: "List, select, open, or close browser tabs and extension popups (including chrome-extension:// wallets like Slush).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a pagesArgs) (*mcp.CallToolResult, any, error) {
		switch a.Action {
		case "", "list":
			targets, err := s.cdp.ListTargets(ctx)
			if err != nil {
				return nil, nil, err
			}
			active := s.cdp.ActiveID()
			var b strings.Builder
			for _, t := range targets {
				mark := " "
				if t.ID == active {
					mark = "*"
				}
				kind := "tab"
				if strings.HasPrefix(t.URL, "chrome-extension://") {
					kind = "ext-popup"
				}
				fmt.Fprintf(&b, "%s [%s] (%s) %s — %s\n", mark, t.ID[:min(8, len(t.ID))], kind, t.Title, t.URL)
			}
			if b.Len() == 0 {
				b.WriteString("(no open pages)")
			}
			return textResult(b.String()), nil, nil

		case "select":
			if a.TargetID == "" {
				return nil, nil, fmt.Errorf("target_id is required for select")
			}
			if err := s.cdp.SelectTarget(ctx, a.TargetID); err != nil {
				return nil, nil, err
			}
			return textResult("selected target " + a.TargetID), nil, nil

		case "open":
			if a.URL == "" {
				return nil, nil, fmt.Errorf("url is required for open")
			}
			if _, err := s.box.WaitForAgent(ctx, 0); err != nil {
				return nil, nil, err
			}
			t, err := s.cdp.OpenURL(ctx, a.URL, a.NewTab)
			if err != nil {
				return nil, nil, err
			}
			if t != nil {
				return textResult(fmt.Sprintf("opened [%s] %s", t.ID[:min(8, len(t.ID))], a.URL)), nil, nil
			}
			return textResult("navigated to " + a.URL), nil, nil

		case "close":
			id := a.TargetID
			if id == "" {
				id = s.cdp.ActiveID()
			}
			if id == "" {
				return nil, nil, fmt.Errorf("no target to close")
			}
			if err := s.cdp.CloseTarget(ctx, id); err != nil {
				return nil, nil, err
			}
			return textResult("closed target " + id), nil, nil

		default:
			return nil, nil, fmt.Errorf("unknown pages action: %s", a.Action)
		}
	})

	// 2. snapshot
	type snapshotArgs struct {
		InteractiveOnly *bool `json:"interactive_only,omitempty" jsonschema:"default true; set false to include static text"`
		WaitMs          int   `json:"wait_ms,omitempty" jsonschema:"optional ms to wait for UI hydration until interactive elements appear (useful right after opening extension popups)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "snapshot",
		Description: "Return a DOM-ordered compact accessibility tree with headings and short @eN refs. Pass wait_ms (e.g. 2000) when waiting for an extension popup to hydrate.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a snapshotArgs) (*mcp.CallToolResult, any, error) {
		interOnly := true
		if a.InteractiveOnly != nil {
			interOnly = *a.InteractiveOnly
		}
		tree, err := s.cdp.Snapshot(ctx, interOnly, a.WaitMs)
		if err != nil {
			return nil, nil, err
		}
		return textResult(tree), nil, nil
	})

	// 3. act
	type actArgs struct {
		Op        string `json:"op" jsonschema:"click | fill | press | select | scroll | wait"`
		Ref       string `json:"ref,omitempty" jsonschema:"element ref like @e1 from snapshot (required for click/fill/select)"`
		Value     string `json:"value,omitempty" jsonschema:"text for fill (supports $secret:<name> for blind password injection!), key for press, option for select, scroll deltaY, or wait condition ('popup', 'chrome-extension://', or text)"`
		TimeoutMs int    `json:"timeout_ms,omitempty" jsonschema:"timeout in milliseconds for wait (default 5000)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "act",
		Description: "Interact with the active page via @eN refs. For passwords, pass value='$secret:<key>' (check inspect(what='secrets') for allowed key names) to fill blindly without exposing plaintext.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a actArgs) (*mcp.CallToolResult, any, error) {
		if _, err := s.box.WaitForAgent(ctx, 0); err != nil {
			return nil, nil, err
		}
		switch a.Op {
		case "click":
			if err := s.cdp.ClickRef(ctx, a.Ref); err != nil {
				return nil, nil, err
			}
			return textResult("clicked " + a.Ref), nil, nil
		case "fill":
			var val, secretName string
			if strings.HasPrefix(a.Value, secrets.Prefix) {
				curURL, err := s.cdp.ActiveURL(ctx)
				if err != nil {
					return nil, nil, err
				}
				var meta secrets.EntryMeta
				val, secretName, meta, err = secrets.Resolve(s.boxName, a.Value, curURL)
				if err != nil {
					return nil, nil, err
				}
				if !meta.AllowAnyType {
					isPw, kind, err := s.cdp.IsPasswordRef(ctx, a.Ref)
					if err != nil {
						return nil, nil, err
					}
					if !isPw {
						return nil, nil, fmt.Errorf("blocked: secret %q is restricted to <input type=password> (target %s is %s); pass --allow-any-type if intended for non-password fields", secretName, a.Ref, kind)
					}
				}
			} else {
				val = a.Value
			}
			if err := s.cdp.FillRef(ctx, a.Ref, val); err != nil {
				return nil, nil, err
			}
			if secretName != "" {
				return textResult(fmt.Sprintf("filled %s (using $secret:%s)", a.Ref, secretName)), nil, nil
			}
			return textResult(fmt.Sprintf("filled %s", a.Ref)), nil, nil
		case "select":
			if err := s.cdp.SelectOptionRef(ctx, a.Ref, a.Value); err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("selected %q on %s", a.Value, a.Ref)), nil, nil
		case "press":
			if err := s.cdp.PressKey(ctx, a.Value); err != nil {
				return nil, nil, err
			}
			return textResult("pressed " + a.Value), nil, nil
		case "scroll":
			dy := 400
			if a.Value != "" {
				fmt.Sscanf(a.Value, "%d", &dy)
			}
			if err := s.cdp.Scroll(ctx, dy); err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("scrolled %dpx", dy)), nil, nil
		case "wait":
			msg, err := s.cdp.Wait(ctx, a.Value, a.TimeoutMs)
			if err != nil {
				return nil, nil, err
			}
			return textResult(msg), nil, nil
		default:
			return nil, nil, fmt.Errorf("unknown act op: %s", a.Op)
		}
	})

	// 4. inspect
	type inspectArgs struct {
		What       string `json:"what" jsonschema:"console | network | eval | secrets"`
		Expr       string `json:"expr,omitempty" jsonschema:"JavaScript expression when what='eval'"`
		Filter     string `json:"filter,omitempty" jsonschema:"URL substring filter when what='network' (e.g. 'api/' or 'relayer')"`
		OnlyErrors bool   `json:"only_errors,omitempty" jsonschema:"when what='network', return only failed or HTTP >=400 requests"`
		Clear      bool   `json:"clear,omitempty" jsonschema:"clear buffer after reading (for console/network)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "inspect",
		Description: "Read console logs, filtered network requests, eval JS, or list configured secret key names (what='secrets', never values) available for $secret:<key>.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a inspectArgs) (*mcp.CallToolResult, any, error) {
		switch a.What {
		case "console":
			entries := s.cdp.InspectConsole(a.Clear)
			if len(entries) == 0 {
				return textResult("(no console messages)"), nil, nil
			}
			b, _ := json.MarshalIndent(entries, "", "  ")
			return textResult(string(b)), nil, nil
		case "network":
			entries := s.cdp.InspectNetwork(a.Clear, a.Filter, a.OnlyErrors)
			if len(entries) == 0 {
				return textResult("(no matching network requests)"), nil, nil
			}
			b, _ := json.MarshalIndent(entries, "", "  ")
			return textResult(string(b)), nil, nil
		case "eval":
			if a.Expr == "" {
				return nil, nil, fmt.Errorf("expr is required when what='eval'")
			}
			out, err := s.cdp.Eval(ctx, a.Expr)
			if err != nil {
				return nil, nil, err
			}
			return textResult(out), nil, nil
		case "secrets":
			items, err := secrets.List(s.boxName)
			if err != nil {
				return nil, nil, err
			}
			if len(items) == 0 {
				return textResult("No secrets configured for box " + s.boxName + ". Use ask_human when credentials are required."), nil, nil
			}
			b, _ := json.MarshalIndent(items, "", "  ")
			return textResult("Available secrets (use as $secret:<key> in act/input; values stored in " + secrets.BackendName() + "):\n" + string(b)), nil, nil
		default:
			return nil, nil, fmt.Errorf("unknown inspect target: %s", a.What)
		}
	})

	// 5. screen
	type screenArgs struct {
		Quality int     `json:"quality,omitempty" jsonschema:"JPEG quality 20-100 (default 75)"`
		Scale   float64 `json:"scale,omitempty" jsonschema:"resize scale 0.25-1.0 (default 0.8)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "screen",
		Description: "Capture a compressed screenshot of the full virtual X11 display.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a screenArgs) (*mcp.CallToolResult, any, error) {
		q := a.Quality
		if q == 0 {
			q = 75
		}
		sc := a.Scale
		if sc == 0 {
			sc = 0.8
		}
		img, w, h, err := s.box.Screen(ctx, q, sc)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Screen %sx%s (box=%s)", w, h, s.boxName)},
				&mcp.ImageContent{Data: img, MIMEType: "image/jpeg"},
			},
		}, nil, nil
	})

	// 6. input
	type inputArgs struct {
		Op    string `json:"op" jsonschema:"click | dblclick | rightclick | move | type | key | scroll"`
		X     int    `json:"x,omitempty" jsonschema:"X coordinate on virtual display"`
		Y     int    `json:"y,omitempty" jsonschema:"Y coordinate on virtual display"`
		Text  string `json:"text,omitempty" jsonschema:"text for op='type' (supports $secret:<name> blindly)"`
		Combo string `json:"combo,omitempty" jsonschema:"X11 key combo for op='key' (e.g. ctrl+v, Return, Escape)"`
		Delta int    `json:"delta,omitempty" jsonschema:"scroll ticks (positive=down, negative=up)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "input",
		Description: "OS-level mouse and keyboard fallback via xdotool (supports $secret:<key> for op='type').",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a inputArgs) (*mcp.CallToolResult, any, error) {
		txt := a.Text
		secretName := ""
		if a.Op == "type" && strings.HasPrefix(txt, secrets.Prefix) {
			curURL, _ := s.cdp.ActiveURL(ctx)
			var err error
			txt, secretName, _, err = secrets.Resolve(s.boxName, txt, curURL)
			if err != nil {
				return nil, nil, err
			}
		}
		err := s.box.Input(ctx, boxclient.InputReq{
			Op:    a.Op,
			X:     a.X,
			Y:     a.Y,
			Text:  txt,
			Combo: a.Combo,
			Delta: a.Delta,
		})
		if err != nil {
			return nil, nil, err
		}
		if secretName != "" {
			return textResult(fmt.Sprintf("input type ok (using $secret:%s)", secretName)), nil, nil
		}
		return textResult(fmt.Sprintf("input %s ok", a.Op)), nil, nil
	})

	// 7. ask_human
	type askHumanArgs struct {
		Message    string `json:"message" jsonschema:"Clear instruction for the human"`
		TimeoutSec int    `json:"timeout_sec,omitempty" jsonschema:"Max seconds to wait (default 600)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "ask_human",
		Description: "Pause the agent, pop the native Nai.app mirror window to the user for manual interaction, and resume once they click Hand Back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a askHumanArgs) (*mcp.CallToolResult, any, error) {
		if a.Message == "" {
			a.Message = "Human assistance requested"
		}
		timeout := a.TimeoutSec
		if timeout <= 0 {
			timeout = 600
		}
		if _, err := s.box.SetMode(ctx, "human", a.Message, ""); err != nil {
			return nil, nil, err
		}
		notifyMac(fmt.Sprintf("nai (%s) needs you", s.boxName), a.Message)

		if _, err := s.box.WaitForAgent(ctx, timeout); err != nil {
			return nil, nil, fmt.Errorf("human did not hand back within %ds: %w", timeout, err)
		}
		return textResult("Human handed back control. Inspect pages/screen and continue."), nil, nil
	})

	// 8. shell
	type shellArgs struct {
		Cmd        string `json:"cmd" jsonschema:"Bash command to run inside the isolated Linux box"`
		Cwd        string `json:"cwd,omitempty" jsonschema:"Working directory inside the box (default /home/nai)"`
		TimeoutSec int    `json:"timeout_sec,omitempty" jsonschema:"Command timeout in seconds (default 60, max 300)"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "shell",
		Description: "Run a bash command inside the isolated Linux box (git, node, npm, python3, curl, jq, rg, tmux, sudo).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a shellArgs) (*mcp.CallToolResult, any, error) {
		res, err := s.box.Shell(ctx, a.Cmd, a.Cwd, a.TimeoutSec)
		if err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "exit_code: %d\n", res.ExitCode)
		if res.Stdout != "" {
			fmt.Fprintf(&b, "--- stdout ---\n%s\n", strings.TrimRight(res.Stdout, "\n"))
		}
		if res.Stderr != "" {
			fmt.Fprintf(&b, "--- stderr ---\n%s\n", strings.TrimRight(res.Stderr, "\n"))
		}
		return textResult(b.String()), nil, nil
	})

	// Dynamically register installed pi-style MCP tool plugins (~/.nai/extensions/tool/*)
	s.registerToolExtensions(srv)

	return srv.Run(ctx, &mcp.StdioTransport{})
}

func (s *Server) registerToolExtensions(srv *mcp.Server) {
	all, err := ext.List()
	if err != nil {
		return
	}
	for _, m := range all {
		if m.Type != "tool" {
			continue
		}
		manifest := m
		schema := manifest.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		desc := manifest.Description
		if desc == "" {
			desc = "nai extension tool: " + manifest.Name
		}
		toolDef := &mcp.Tool{
			Name:        "ext_" + strings.ReplaceAll(manifest.Name, "-", "_"),
			Description: desc,
			InputSchema: schema,
		}
		srv.AddTool(toolDef, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var rawArgs []byte
			if req != nil && req.Params != nil {
				rawArgs = req.Params.Arguments
			}
			out, err := ext.RunTool(ctx, manifest, rawArgs, s.boxName, s.uiPort, s.cdpPort)
			if err != nil {
				r := textResult("error: " + err.Error())
				r.IsError = true
				return r, nil
			}
			return textResult(out), nil
		})
	}
}
