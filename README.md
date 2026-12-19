# nai

Ultra-minimal virtual Linux desktop, native macOS menu bar app, and MCP sandbox for AI agents — inspired by the `pi` philosophy for harnesses.

Give any MCP-compatible agent (Claude Code, Antigravity, Cursor, Codex, etc.) its own isolated Linux desktop + headed Chromium with real Chrome Extensions (crypto wallets, auth plugins), instant human takeover, Keychain-backed blind secret injection, and self-improving **Cold → Hot Skills**.

## Why nai?

- **Tiny, zero-bloat architecture**:
  - `nai` — host CLI + stdio MCP server (~9 MB static Go binary, only 2 Go dependencies).
  - `naid` — in-container supervisor, WS-VNC bridge, CDP proxy, localhost port mirror, and control API (~8 MB static Go binary).
  - `Nai.app` — native SwiftUI + AppKit macOS menu bar app (~1 MB, zero Electron): frameless borderless mirror windows (exact aspect-ratio lock, `⌘+Tab` support, hover-revealed glass dock, Light/Dark/System Auto sync), native 2-way Mac ↔ Linux clipboard (`⌘V`, `⌘C`, `⌘X`, `⌘A`, `⌘Z`).
- **Headed Chromium + real Extensions (~220 MiB RAM)**: `Xvnc` (TigerVNC) + `openbox` (`NaiDark`/`NaiLight`) + `tint2` taskbar + `xfce4-terminal` (`JetBrains Mono`) + headed Chromium supporting unpacked/Web Store extensions (e.g. Slush wallet, MetaMask) — including `chrome-extension://` popups as first-class CDP targets.
- **Persistent VM lifecycle**: `nai stop <box>` freezes at 0 RAM while keeping `/home/nai`, installed apt/npm packages, and browser/wallet profiles intact; `nai up <box>` resumes in ~0.4s.
- **Watchable Agent Terminal**: commands run via MCP `shell` return clean stdout/stderr to the agent while streaming live into a minimized **`Agent Shell`** tab in the bottom taskbar — Chromium stays unobstructed, and you can click the taskbar tab anytime to watch live.
- **Human-in-the-Loop Takeover**: click **Take Over** in `Nai.app` (or let the agent call `ask_human`) to interact manually with mouse/keyboard and `⌘V` paste, then click **Hand Back** to resume the agent.
- **Keychain Blind Secret Injection**: store test passwords in **macOS Keychain** locked to specific URL origins (`--origin`) and `<input type="password">` elements. Agents fill them via `$secret:<key>` without ever seeing plaintext in prompts, traces, or tool results.
- **Cold → Hot Skills (`nai skill`)**: first-time (**Cold**) runs get a built-in MCP guide and record a scrubbed action trace; after solving a tricky flow once, agents distill verified steps & gotchas into standard `SKILL.md` playbooks (`~/.nai/skills/` or project-local `./.nai/skills/`). Subsequent (**Hot**) runs auto-match by origin or Chrome extension ID.
- **`pi`-style Extensions (`nai ext`)**: install Chrome extensions, box provisioning recipes (`install.sh`), or custom MCP tool plugins (`nai-ext.json`) without bloating core `nai`.

## Requirements

- **Docker runtime**: Colima (`brew install colima docker`), OrbStack, or Docker Desktop.
- **Go 1.23+** (to build `nai` & `naid`).
- **macOS (optional, for `Nai.app`)**: Xcode Command Line Tools (`swiftc`). Works on both Apple Silicon and Intel Macs.

## Quickstart

```bash
# 1. Build & install CLI, Linux box image, and native macOS menu bar app
make install
nai build
make app
open ~/Applications/Nai.app

# 2. Start a box (mirrors host localhost:3000 -> inside box 127.0.0.1:3000)
nai up suipay --mirror 3000

# 3. Open native mirror window in Nai.app (or drop into bash shell)
nai open suipay
nai sh suipay

# 4. Stop (0 RAM, preserves full state) / Resume (~0.4s)
nai stop suipay
nai up suipay

# 5. Save & restore full snapshots (/home/nai + Chromium/wallet profile)
nai snapshot save suipay wallet-ready
nai snapshot restore suipay wallet-ready

# 6. Connect MCP to Claude Code / Antigravity / Cursor / Codex
claude mcp add nai -- nai mcp --box suipay
```

## Blind Secrets (macOS Keychain + Origin Allowlist)

```bash
# Store a wallet password in macOS Keychain locked to a specific extension origin
nai secret set suipay slush_pw \
  --origin chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/

# List key names & origin scopes only (never prints values)
nai secret ls suipay
```

Agents call `inspect(what="secrets")` to discover key names, then fill password inputs blindly:
```json
{ "op": "fill", "ref": "@e4", "value": "$secret:slush_pw" }
```
Any cross-origin exfiltration attempt or non-password input target is rejected automatically by `nai`.

## Cold → Hot Skills (`nai skill`)

Skills live on the host in `~/.nai/skills/<name>/SKILL.md` (global, also mounted read-only at `/home/nai/.nai/skills:ro` inside boxes) and `./.nai/skills/<name>/SKILL.md` (project-local, commit to Git to share with teammates):

```bash
# Install example hot skills
nai skill add ./examples/skills/slush-wallet
nai skill add ./examples/skills/suipay-agentpayments

# Inspect installed skills
nai skill ls
nai skill show slush-wallet
```

Inside MCP sessions:
1. **Auto-match (Hot Use):** opening a matching URL or extension popup surfaces a one-line hint (`[hot skill matched: ...]`); the agent calls `skill(action="read", name="...")` to skip cold exploration.
2. **Distill (Cold → Hot):** after solving a new flow cold, call `skill(action="trace")` to review the scrubbed session trace, then `skill(action="save")` to persist a verified `SKILL.md` (raw Keychain secrets & API key patterns are automatically rejected).

## Extensions (`nai ext`)

```bash
# Install a custom MCP tool plugin (auto-registered as ext_<name> in `nai mcp`)
nai ext add ./examples/extensions/box-info

# Install & apply a box provisioning recipe (runs install.sh inside the box)
nai ext add ./examples/extensions/dev-extras
nai ext apply suipay dev-extras

# Install an unpacked Chrome extension and mount by name
nai ext add /path/to/unpacked-ext --name slush
nai up suipay --ext slush
```

## Core MCP Tools (9 + dynamic `ext_*` plugins)

| Tool | Purpose |
| :--- | :--- |
| `pages` | List/select/open/close tabs **and extension popups** (`chrome-extension://...`) with hot-skill auto-hints |
| `snapshot` | DOM-ordered accessibility tree with headings + `@eN` refs (`wait_ms` for popup hydration) |
| `act` | `click`, `fill` (supports `$secret:<key>`), `press`, `select`, `scroll`, `wait` |
| `inspect` | Read `console`, filtered `network` (`filter`/`only_errors`), `eval` JS, or `secrets` metadata |
| `screen` | Compressed JPEG screenshot of the full virtual X11 display |
| `input` | OS-level `xdotool` click/type/hotkey fallback (great for browser-native permission bubbles) |
| `ask_human` | Pause agent, pop native `Nai.app` mirror window for manual control, resume on Hand Back |
| `shell` | Run bash commands inside the isolated Linux box (streams live into minimized `Agent Shell`) |
| `skill` | `list`, `read`, `match`, `trace`, and `save` Cold → Hot `SKILL.md` playbooks |

## Development & Tests

```bash
make test    # go vet ./... && go test -v ./...
make build   # build ./bin/nai
make image   # rebuild naid (Linux) + nai-box:latest Docker image
make app     # rebuild ~/Applications/Nai.app
```

## License

MIT — see [LICENSE](LICENSE). Embedded noVNC assets under `internal/webui/assets/novnc/` are licensed under MPL-2.0 (see `internal/webui/assets/novnc/LICENSE.txt`).
