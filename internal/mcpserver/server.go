package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nai/internal/boxclient"
	"nai/internal/cdp"
	"nai/internal/ext"
	"nai/internal/secrets"
	"nai/internal/skills"
)

type Options struct {
	CIMode   bool
	TraceOut string
}

type Server struct {
	boxName      string
	uiPort       int
	cdpPort      int
	ciMode       bool
	cdp          *cdp.Client
	box          *boxclient.Client
	trace        *skills.TraceRecorder
	hintMu       sync.Mutex
	hintedSkills map[string]bool
}

func New(boxName string, uiPort, cdpPort int, opts ...Options) *Server {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	tr := skills.NewTraceRecorder(80)
	if opt.TraceOut != "" {
		tr.SetOutputFile(opt.TraceOut)
	}
	return &Server{
		boxName:      boxName,
		uiPort:       uiPort,
		cdpPort:      cdpPort,
		ciMode:       opt.CIMode,
		cdp:          cdp.New(cdpPort),
		box:          boxclient.New(uiPort),
		trace:        tr,
		hintedSkills: make(map[string]bool),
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

func (s *Server) buildInstructions() string {
	all, _ := skills.List()
	ciNote := ""
	if s.ciMode {
		ciNote = "\nCI MODE ACTIVE (unattended): ask_human is disabled and fails fast. Rely on hot skills and $secret:<key>."
	}
	return fmt.Sprintf(`nai sandbox guide (box=%s):%s

COLD USE (first time on an app/flow):
- Always call snapshot(wait_ms=2000) before act(op="click"|"fill") to obtain fresh @eN refs.
- Browser extensions (like Slush wallet) open separate targets shown as (ext-popup) in pages(action="list"). Switch via pages(action="select", target_id=...) and re-snapshot.
- Passwords/secrets: NEVER ask the user to paste plaintext. Call inspect(what="secrets") and pass value="$secret:<key>" to act(op="fill") (enforced via Keychain + origin allowlist + password-input guard).
- Browser-native OS prompts (e.g. Chromium "Local network access" permission bubble) live outside the DOM: call screen() to inspect coordinates, then click with OS-level input(op="click", x=..., y=...).
- Shell commands run inside the isolated Linux box and stream live into a minimized "Agent Shell" taskbar terminal so the human can inspect anytime.

HOT USE (reusable skills — Cold -> Hot promotion):
- Before exploring a known site or wallet cold, check if a hot skill matches below or via skill(action="match") and read it with skill(action="read", name="...").
- After solving a new multi-step flow cold, call skill(action="trace") to review what worked, then distill verified steps and gotchas into a SKILL.md via skill(action="save") so future runs execute hot in far fewer turns.

Installed hot skills:
%s`, s.boxName, ciNote, skills.FormatIndex(all))
}

func (s *Server) hotSkillHint(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	all, err := skills.List()
	if err != nil || len(all) == 0 {
		return ""
	}
	matched := skills.Match(all, urls, "")
	if len(matched) == 0 {
		return ""
	}
	s.hintMu.Lock()
	defer s.hintMu.Unlock()
	var fresh []string
	for _, sk := range matched {
		if !s.hintedSkills[sk.Name] {
			s.hintedSkills[sk.Name] = true
			fresh = append(fresh, sk.Name)
		}
	}
	if len(fresh) == 0 {
		return ""
	}
	return fmt.Sprintf("\n[hot skill matched: %s — call skill(action=\"read\", name=%q) for verified steps & gotchas]",
		strings.Join(fresh, ", "), fresh[0])
}

func (s *Server) RunStdio(ctx context.Context) error {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "nai",
		Version: "0.5.0",
	}, &mcp.ServerOptions{
		Instructions: s.buildInstructions(),
	})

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
		start := time.Now()
		switch a.Action {
		case "", "list":
			targets, err := s.cdp.ListTargets(ctx)
			if err != nil {
				s.trace.Record("pages", "list", "", false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			active := s.cdp.ActiveID()
			var b strings.Builder
			urls := make([]string, 0, len(targets))
			for _, t := range targets {
				urls = append(urls, t.URL)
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
			out := b.String() + s.hotSkillHint(urls)
			s.trace.Record("pages", fmt.Sprintf("list (%d targets)", len(targets)), "", true, "", time.Since(start))
			return textResult(out), nil, nil

		case "select":
			if a.TargetID == "" {
				return nil, nil, fmt.Errorf("target_id is required for select")
			}
			if err := s.cdp.SelectTarget(ctx, a.TargetID); err != nil {
				s.trace.Record("pages", "select "+a.TargetID, "", false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			curURL, _ := s.cdp.ActiveURL(ctx)
			s.trace.Record("pages", "select "+a.TargetID, curURL, true, "", time.Since(start))
			return textResult("selected target " + a.TargetID + s.hotSkillHint([]string{curURL})), nil, nil

		case "open":
			if a.URL == "" {
				return nil, nil, fmt.Errorf("url is required for open")
			}
			if _, err := s.box.WaitForAgent(ctx, 0); err != nil {
				return nil, nil, err
			}
			t, err := s.cdp.OpenURL(ctx, a.URL, a.NewTab)
			if err != nil {
				s.trace.Record("pages", "open", a.URL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("pages", "open", a.URL, true, "", time.Since(start))
			hint := s.hotSkillHint([]string{a.URL})
			if t != nil {
				return textResult(fmt.Sprintf("opened [%s] %s%s", t.ID[:min(8, len(t.ID))], a.URL, hint)), nil, nil
			}
			return textResult("navigated to " + a.URL + hint), nil, nil

		case "close":
			id := a.TargetID
			if id == "" {
				id = s.cdp.ActiveID()
			}
			if id == "" {
				return nil, nil, fmt.Errorf("no target to close")
			}
			if err := s.cdp.CloseTarget(ctx, id); err != nil {
				s.trace.Record("pages", "close "+id, "", false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("pages", "close "+id, "", true, "", time.Since(start))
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
		start := time.Now()
		interOnly := true
		if a.InteractiveOnly != nil {
			interOnly = *a.InteractiveOnly
		}
		tree, err := s.cdp.Snapshot(ctx, interOnly, a.WaitMs)
		if err != nil {
			s.trace.Record("snapshot", "snapshot", "", false, err.Error(), time.Since(start))
			return nil, nil, err
		}
		curURL, _ := s.cdp.ActiveURL(ctx)
		s.trace.Record("snapshot", "snapshot", curURL, true, "", time.Since(start))
		return textResult(tree + s.hotSkillHint([]string{curURL})), nil, nil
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
		start := time.Now()
		if _, err := s.box.WaitForAgent(ctx, 0); err != nil {
			return nil, nil, err
		}
		curURL, _ := s.cdp.ActiveURL(ctx)
		switch a.Op {
		case "click":
			if err := s.cdp.ClickRef(ctx, a.Ref); err != nil {
				s.trace.Record("act", "click "+a.Ref, curURL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("act", "click "+a.Ref, curURL, true, "", time.Since(start))
			return textResult("clicked " + a.Ref), nil, nil

		case "fill":
			var val, secretName string
			if strings.HasPrefix(a.Value, secrets.Prefix) {
				var err error
				curURL, err = s.cdp.ActiveURL(ctx)
				if err != nil {
					return nil, nil, err
				}
				var meta secrets.EntryMeta
				val, secretName, meta, err = secrets.Resolve(s.boxName, a.Value, curURL)
				if err != nil {
					s.trace.Record("act", fmt.Sprintf("fill %s (%s)", a.Ref, a.Value), curURL, false, err.Error(), time.Since(start))
					return nil, nil, err
				}
				if !meta.AllowAnyType {
					isPw, kind, err := s.cdp.IsPasswordRef(ctx, a.Ref)
					if err != nil {
						return nil, nil, err
					}
					if !isPw {
						err := fmt.Errorf("blocked: secret %q is restricted to <input type=password> (target %s is %s); pass --allow-any-type if intended for non-password fields", secretName, a.Ref, kind)
						s.trace.Record("act", fmt.Sprintf("fill %s ($secret:%s)", a.Ref, secretName), curURL, false, err.Error(), time.Since(start))
						return nil, nil, err
					}
				}
			} else {
				val = a.Value
			}
			if err := s.cdp.FillRef(ctx, a.Ref, val); err != nil {
				s.trace.Record("act", "fill "+a.Ref, curURL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			if secretName != "" {
				s.trace.Record("act", fmt.Sprintf("fill %s ($secret:%s)", a.Ref, secretName), curURL, true, "", time.Since(start))
				return textResult(fmt.Sprintf("filled %s (using $secret:%s)", a.Ref, secretName)), nil, nil
			}
			s.trace.Record("act", fmt.Sprintf("fill %s (%q)", a.Ref, a.Value), curURL, true, "", time.Since(start))
			return textResult(fmt.Sprintf("filled %s", a.Ref)), nil, nil

		case "select":
			if err := s.cdp.SelectOptionRef(ctx, a.Ref, a.Value); err != nil {
				s.trace.Record("act", "select "+a.Ref, curURL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("act", fmt.Sprintf("select %s=%q", a.Ref, a.Value), curURL, true, "", time.Since(start))
			return textResult(fmt.Sprintf("selected %q on %s", a.Value, a.Ref)), nil, nil

		case "press":
			if err := s.cdp.PressKey(ctx, a.Value); err != nil {
				s.trace.Record("act", "press "+a.Value, curURL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("act", "press "+a.Value, curURL, true, "", time.Since(start))
			return textResult("pressed " + a.Value), nil, nil

		case "scroll":
			dy := 400
			if a.Value != "" {
				fmt.Sscanf(a.Value, "%d", &dy)
			}
			if err := s.cdp.Scroll(ctx, dy); err != nil {
				s.trace.Record("act", "scroll", curURL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("act", fmt.Sprintf("scroll %dpx", dy), curURL, true, "", time.Since(start))
			return textResult(fmt.Sprintf("scrolled %dpx", dy)), nil, nil

		case "wait":
			msg, err := s.cdp.Wait(ctx, a.Value, a.TimeoutMs)
			if err != nil {
				s.trace.Record("act", "wait "+a.Value, curURL, false, err.Error(), time.Since(start))
				return nil, nil, err
			}
			s.trace.Record("act", "wait "+a.Value, curURL, true, "", time.Since(start))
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
		start := time.Now()
		txt := a.Text
		secretName := ""
		if a.Op == "type" && strings.HasPrefix(txt, secrets.Prefix) {
			curURL, _ := s.cdp.ActiveURL(ctx)
			var err error
			txt, secretName, _, err = secrets.Resolve(s.boxName, txt, curURL)
			if err != nil {
				s.trace.Record("input", fmt.Sprintf("type (%s)", a.Text), curURL, false, err.Error(), time.Since(start))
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
		summary := fmt.Sprintf("%s (%d,%d)", a.Op, a.X, a.Y)
		if secretName != "" {
			summary = fmt.Sprintf("type ($secret:%s)", secretName)
		} else if a.Op == "key" {
			summary = "key " + a.Combo
		}
		if err != nil {
			s.trace.Record("input", summary, "", false, err.Error(), time.Since(start))
			return nil, nil, err
		}
		s.trace.Record("input", summary, "", true, "", time.Since(start))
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
		start := time.Now()
		if a.Message == "" {
			a.Message = "Human assistance requested"
		}
		if s.ciMode {
			errMsg := fmt.Sprintf("CI mode (--ci): ask_human is disabled in unattended runs (requested: %q). Use a hot skill, blind $secret:<key>, or OS input() instead.", a.Message)
			s.trace.Record("ask_human", a.Message, "", false, errMsg, time.Since(start))
			return nil, nil, fmt.Errorf("%s", errMsg)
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
			s.trace.Record("ask_human", a.Message, "", false, err.Error(), time.Since(start))
			return nil, nil, fmt.Errorf("human did not hand back within %ds: %w", timeout, err)
		}
		s.trace.Record("ask_human", a.Message, "", true, "", time.Since(start))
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
		Description: "Run a bash command inside the isolated Linux box (streams live into the minimized 'Agent Shell' taskbar terminal).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a shellArgs) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		res, err := s.box.Shell(ctx, a.Cmd, a.Cwd, a.TimeoutSec)
		if err != nil {
			s.trace.Record("shell", a.Cmd, "", false, err.Error(), time.Since(start))
			return nil, nil, err
		}
		s.trace.Record("shell", fmt.Sprintf("exit=%d %s", res.ExitCode, a.Cmd), "", res.ExitCode == 0, "", time.Since(start))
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

	// 9. skill (Cold -> Trace -> Distill -> Hot reusable playbooks)
	type skillArgs struct {
		Action  string `json:"action" jsonschema:"list | read | match | trace | save"`
		Name    string `json:"name,omitempty" jsonschema:"skill name for read/save (lowercase, e.g. slush-wallet)"`
		URL     string `json:"url,omitempty" jsonschema:"URL to match against when action='match' (defaults to active browser targets)"`
		Query   string `json:"query,omitempty" jsonschema:"keyword query when action='match'"`
		Scope   string `json:"scope,omitempty" jsonschema:"global (~/.nai/skills, default) | local (./.nai/skills) for save"`
		Content string `json:"content,omitempty" jsonschema:"full SKILL.md markdown with YAML frontmatter for save"`
		Clear   bool   `json:"clear,omitempty" jsonschema:"clear trace buffer after reading when action='trace'"`
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "skill",
		Description: "Manage Cold->Hot skills (SKILL.md playbooks). Use 'match'/'read' before exploring an app cold, and 'trace' + 'save' after solving a new flow to promote it to a hot skill.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, a skillArgs) (*mcp.CallToolResult, any, error) {
		switch a.Action {
		case "", "list":
			all, err := skills.List()
			if err != nil {
				return nil, nil, err
			}
			return textResult(skills.FormatIndex(all)), nil, nil

		case "read":
			if strings.TrimSpace(a.Name) == "" {
				return nil, nil, fmt.Errorf("name is required for action='read'")
			}
			sk, err := skills.Read(a.Name)
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("# Skill: %s (%s — %s)\n\n%s", sk.Name, sk.Scope, sk.Path, sk.Body)), nil, nil

		case "match":
			all, err := skills.List()
			if err != nil {
				return nil, nil, err
			}
			var urls []string
			if strings.TrimSpace(a.URL) != "" {
				urls = append(urls, a.URL)
			} else if targets, err := s.cdp.ListTargets(ctx); err == nil {
				for _, t := range targets {
					urls = append(urls, t.URL)
				}
			}
			matched := skills.Match(all, urls, a.Query)
			if len(matched) == 0 {
				return textResult("(no matching hot skills — proceed in Cold mode, then distill via skill(action='trace') + skill(action='save'))"), nil, nil
			}
			return textResult("Matching hot skills:\n" + skills.FormatIndex(matched)), nil, nil

		case "trace":
			out := s.trace.Format()
			if a.Clear {
				s.trace.Clear()
			}
			return textResult("Session action trace (use to distill into a hot SKILL.md via skill(action='save')):\n" + out), nil, nil

		case "save":
			sk, err := skills.Save(a.Name, a.Scope, a.Content, func(text string) (string, bool) {
				return secrets.ContainsSecretValue(s.boxName, text)
			})
			if err != nil {
				return nil, nil, err
			}
			return textResult(fmt.Sprintf("Saved hot skill %q (%s) -> %s", sk.Name, sk.Scope, sk.Path)), nil, nil

		default:
			return nil, nil, fmt.Errorf("unknown skill action: %s (expected list | read | match | trace | save)", a.Action)
		}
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
