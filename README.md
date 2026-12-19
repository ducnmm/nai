<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/banner-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/banner-light.svg">
  <img alt="nai — ultra-minimal virtual Linux desktop, native macOS menu bar app & MCP sandbox" src="docs/banner-dark.svg" width="100%">
</picture>

<br/>

[![Go 1.23+](https://img.shields.io/badge/Go-1.23+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![macOS SwiftUI](https://img.shields.io/badge/macOS-Native_SwiftUI_(1MB)-000000?logo=apple&logoColor=white)](macos/)
[![Direct Deps](https://img.shields.io/badge/Go_Deps-2_only-10b981)](#architecture)
[![RAM](https://img.shields.io/badge/RAM-~220_MiB-38bdf8)](#how-nai-compares)
[![MCP](https://img.shields.io/badge/MCP-9_Core_Tools-818cf8)](#mcp-tools)
[![License: MIT](https://img.shields.io/badge/License-MIT-f59e0b.svg)](LICENSE)

<p>
  <a href="#quickstart">Quickstart</a> ·
  <a href="#how-nai-compares">Comparison</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#cold--hot-skills">Cold → Hot Skills</a> ·
  <a href="#keychain-blind-secrets">Blind Secrets</a> ·
  <a href="#mcp-tools">MCP Tools</a>
</p>

</div>

---

**AI coding agents hit a wall on real-world apps** — browser extensions (Slush, MetaMask, passkeys), multi-popup OAuth/SIWS wallet sign-ins, browser-native OS permission bubbles, and secrets you never want pasted into prompts.

Heavy macOS/Linux VMs burn **4–8 GB RAM** and crawl. Browser-only Playwright scripts choke on extension popups and offer no live human handoff.

**`nai`** takes the **`pi` philosophy** for agent harnesses — *radically minimal core, sharp primitives, zero bloat* — and gives any MCP agent (Claude Code, Antigravity, Cursor, Codex) its own isolated **~220 MiB Linux desktop + headed Chromium + native 1 MB macOS menu bar mirror**:

- **Zero Electron, zero Python, 2 Go deps** (`go-sdk` + `websocket`) — `nai` (~9 MB) + `naid` (~8 MB) + `Nai.app` (~1 MB).
- **Real Chrome Extensions as first-class MCP targets** — `chrome-extension://` popups appear right beside normal tabs, plus OS-level `xdotool` fallback for browser-native dialogs.
- **Keychain Blind Secret Injection** — agents fill `$secret:slush_pw` into `<input type="password">` locked to an origin allowlist, **never seeing plaintext**.
- **Cold → Hot Self-Improving Skills** — explore a new app cold once, distill the scrubbed action trace into a `SKILL.md` playbook, and run hot on every future visit via origin/extension auto-matching.
- **Seamless Human Takeover + Watchable Shell** — click **Take Over** in `Nai.app` with native 2-way Mac ↔ Linux `⌘V/⌘C` clipboard (~18ms), or click the minimized **`Agent Shell`** tab in the bottom taskbar to watch agent shell output live.

<div align="center">
  <img src="docs/desktop-preview.jpg" alt="nai virtual Linux desktop running headed Chromium with extensions and minimized Agent Shell taskbar" width="92%"/>
  <br/>
  <sub><i>Isolated Linux desktop (~220 MiB RAM): headed Chromium with wallet extensions in front, minimized <code>Agent Shell</code> streaming live in the bottom taskbar.</i></sub>
</div>

---

## How `nai` Compares

| Capability | **`nai`** | CUA / Lume | Playwright / Browser-Use | Docker + noVNC | Cloud Sandboxes (E2B) |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **Memory per box** | **~220 MiB** | 4–8 GiB VM | ~300 MiB (browser only) | ~400 MiB | Remote (paid) |
| **Stop / Resume (0 RAM)** | **~0.4s** (full state kept) | ~10–30s VM boot | Stateless / profile hacks | Manual | Cold boot + latency |
| **Native macOS Menu Bar App** | **1 MB SwiftUI** (frameless) | Heavy desktop client | None | Browser tab only | Web dashboard only |
| **Chrome Extension Popups (`chrome-extension://`)** | **Native CDP target** | Vision/OCR clicks | Fragile / headless gaps | No MCP control | Limited |
| **OS-Level Fallback (native Chrome bubbles)** | **Built-in (`screen` + `input`)** | Vision-only | Cannot click outside DOM | Manual | Vision-only |
| **Local `localhost:3000` Mirroring** | **Built-in (`--mirror`)** | Manual port forward | Same host (no isolation) | Manual socat | Requires tunnel |
| **Keychain Blind Secrets (`$secret:…`)** | **Keychain + Origin + `<input type=password>`** | None | Plaintext in env/prompt | None | Env vars |
| **Cold → Hot Skills (`SKILL.md` + Trace)** | **Built-in auto-match & distill** | None | None | None | None |
| **Human Takeover + 2-way `⌘V`/`⌘C`** | **1-click (`ask_human` / `Nai.app`)** | Manual VNC | No live handoff | Broken clipboard | Browser VNC lag |

---

## Architecture

```mermaid
flowchart LR
  subgraph Host["macOS / Linux Host"]
    Agent["MCP Client<br/>(Claude Code · Antigravity · Cursor · Codex)"]
    CLI["nai CLI + MCP Server<br/>(Go · ~9 MB · 2 deps)"]
    App["Nai.app Menu Bar<br/>(SwiftUI · ~1 MB · ⌘V/⌘C)"]
    KC["macOS Keychain<br/>($secret:key + origin guard)"]
    Skills["Host Skills Store<br/>(~/.nai/skills + ./.nai/skills)"]
    Dev["Host App<br/>(localhost:3000)"]
  end

  subgraph Box["Isolated Linux Box (~220 MiB RAM)"]
    Naid["naid Daemon (Go · ~8 MB)<br/>(WS-VNC · CDP Proxy · API)"]
    Desktop["Xvnc + Openbox + tint2<br/>(Light/Dark Live Theme Sync)"]
    Chrome["Headed Chromium<br/>(Extensions · Popups · DOM AXTree)"]
    Shell["Watchable Agent Shell<br/>(Minimized Taskbar Stream)"]
  end

  Agent <-->|stdio MCP · 9 tools| CLI
  CLI -->|resolve $secret blindly| KC
  CLI <-->|auto-match & save| Skills
  CLI <-->|CDP :9222 + Control API :6080| Naid
  App <-->|Frameless VNC + Clipboard + SSE| Naid
  Dev -.->|--mirror 3000| Naid
  Skills -.->|read-only mount :ro| Shell
  Naid --- Desktop
  Naid --- Chrome
  Naid --- Shell
```

---

## Quickstart

### Requirements
- **Docker runtime**: [Colima](https://github.com/abiosoft/colima) (`brew install colima docker`), [OrbStack](https://orbstack.dev/), or Docker Desktop.
- **Go 1.23+** (builds both `nai` and `naid`).
- **macOS (optional, for `Nai.app`)**: Xcode Command Line Tools (`swiftc`) — works on Apple Silicon & Intel Macs.

### 1. Build & Install (under 60 seconds)

```bash
git clone https://github.com/ducnmm/nai.git
cd nai

make install     # builds & installs ~/.local/bin/nai
nai build        # cross-compiles naid (Linux) + builds nai-box:latest
make app         # compiles native ~/Applications/Nai.app (macOS)
open ~/Applications/Nai.app
```

### 2. Spin Up a Persistent Box

```bash
# Start a box mirroring host localhost:3000 -> inside box 127.0.0.1:3000
nai up mybox --mirror 3000

# Open native frameless mirror window in Nai.app (or bash shell)
nai open mybox
nai sh mybox

# Freeze at 0 RAM (preserves /home/nai, apt/npm packages, browser & wallet!)
nai stop mybox
nai up mybox     # resumes in ~0.4s

# Snapshot & restore full box state (/home/nai + Chromium profile)
nai snapshot save mybox wallet-ready
nai snapshot restore mybox wallet-ready
```

### 3. Connect Your MCP Agent

```bash
# Claude Code
claude mcp add nai -- nai mcp --box mybox
```

Or add to any MCP client config (`mcp.json`):
```json
{
  "mcpServers": {
    "nai": {
      "command": "nai",
      "args": ["mcp", "--box", "mybox"]
    }
  }
}
```

---

## Keychain Blind Secrets

Never paste wallet passwords or test credentials into agent chats. Store them in **macOS Keychain** locked to an origin prefix:

```bash
# Prompts with masked input; stores value in macOS Keychain (zero plaintext on disk)
nai secret set mybox slush_pw \
  --origin chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/

# Shows key names & scopes only — never prints values
nai secret ls mybox
```

At runtime, the agent inspects key names via `inspect(what="secrets")` and fills blindly:
```json
{ "op": "fill", "ref": "@e4", "value": "$secret:slush_pw" }
```
`nai` enforces **three guards** before injecting:
1. **Zero LLM exposure** — resolved host-side directly into CDP `Input.insertText`; never returned in tool output or traces.
2. **Origin allowlist** — rejects cross-origin injection attempts (e.g. a phishing page trying to harvest `slush_pw`).
3. **Password-field guard** — restricts injection to `<input type="password">` unless explicitly opted in via `--allow-any-type`.

---

## Cold → Hot Skills

The first time an agent automates a complex app (wallet popups, multi-step consent flows, OS permission bubbles), it explores **Cold** — taking 15–20 turns of trial and error. `nai` turns hard-won cold runs into instant **Hot** runs:

```text
[Cold Run] ──(auto trace, secret-scrubbed)──▶ skill(action="trace")
                                                    │
                                      agent distills verified steps & gotchas
                                                    ▼
[Hot Run]  ◀──(auto-match by origin/ext)────  ~/.nai/skills/<name>/SKILL.md
```

- **Host-managed & Git-shareable**: global skills live in `~/.nai/skills/` (also mounted read-only at `/home/nai/.nai/skills:ro` inside boxes); project-local skills live in `./.nai/skills/` (override global skills & commit directly to your project repo).
- **Progressive Disclosure**: MCP `initialize` injects only a compact 1-line index + built-in Cold guide; opening a matching URL or Chrome extension surfaces a 1-line hint (`[hot skill matched: suipay-agentpayments]`) so the agent loads the full `SKILL.md` only when needed.
- **Secret Leak Guard**: `skill(action="save")` automatically refuses to write any skill containing a raw Keychain secret value or API/private key pattern.

```bash
# Install the included real-world hot skills
nai skill add ./examples/skills/slush-wallet
nai skill add ./examples/skills/suipay-agentpayments

nai skill ls
nai skill show slush-wallet
```

---

## Native macOS App (`Nai.app`) & Watchable Terminal

- **Menu bar native (`NSMenu`)**: clean status dots, quick Open Screen / Stop / Start / Copy MCP / Snapshots / Secrets / Light-Dark-Auto theme switcher.
- **Frameless borderless mirror windows**: exact display aspect-ratio lock (zero black bars, zero clipped tab bar), double-click top edge to toggle Compact ↔ Max-Fit, dynamic `⌘+Tab` support, hover-revealed right-edge glass dock.
- **Native 2-way Clipboard (~18ms)**: press `⌘V`, `⌘C`, `⌘X`, `⌘A`, `⌘Z` directly inside the mirror window — automatically maps to `Ctrl+...` in Chromium and `Ctrl+Shift+...` in Terminal, and syncs clipboard on window focus.
- **Watchable `Agent Shell`**: every MCP `shell` call returns clean `stdout`/`stderr` to the agent while streaming color-coded output live into a minimized **`Agent Shell`** taskbar window (`Agent Shell (running...)` while active). Click the taskbar tab anytime to inspect without interrupting the browser.

---

## Extensions (`nai ext`)

Extend `nai` in `pi` style without touching core binaries (`~/.nai/extensions/{chrome,recipe,tool}/`):

```bash
# 1. Custom MCP tool plugin (auto-registered as ext_<name> in `nai mcp`)
nai ext add ./examples/extensions/box-info

# 2. Box provisioning recipe (runs install.sh inside a running box)
nai ext add ./examples/extensions/dev-extras
nai ext apply mybox dev-extras

# 3. Unpacked Chrome extension (mounted read-only by name)
nai ext add /path/to/unpacked-extension --name myext
nai up mybox --ext myext
```

---

## MCP Tools

`nai mcp` exposes **9 sharp core tools** plus any installed `ext_*` tool plugins:

| Tool | Purpose |
| :--- | :--- |
| `pages` | List/select/open/close browser tabs **and extension popups** (`chrome-extension://`) with hot-skill auto-hints |
| `snapshot` | DOM-preorder Accessibility Tree with headings + short `@eN` refs (`wait_ms` for SPA/popup hydration) |
| `act` | `click`, `fill` (supports blind `$secret:<key>`), `press`, `select`, `scroll`, `wait` (`popup` / text) |
| `inspect` | Read `console`, filtered `network` (`filter` / `only_errors`), `eval` JS, or `secrets` key metadata |
| `screen` | Compressed JPEG screenshot of the full virtual X11 display |
| `input` | OS-level `xdotool` click/type/hotkey fallback (handles browser-native OS bubbles outside DOM) |
| `ask_human` | Pause agent, pop native `Nai.app` window with alert pill, resume once user clicks **Hand Back** |
| `shell` | Execute bash commands inside the isolated Linux box (streams live into minimized `Agent Shell`) |
| `skill` | `list`, `read`, `match`, `trace`, and `save` Cold → Hot `SKILL.md` playbooks |

---

## Battle-Tested Real-World E2E Flows

`nai` has been verified end-to-end on real multi-party Web3 & agentic payment workflows:
1. **Walrus Memory Playground** (`memory.walrus.xyz`): autonomous Slush wallet unlock via Keychain `$secret:slush_pw` → multi-popup Connect + delegate approval → remember/recall encrypted blob verification with zero secret exposure.
2. **Sui Agent Payments on Mainnet** (`sui.io/agentpayments`): Claude Code + `@mysten-incubation/suipay-mcp` inside a `nai` box → Chromium OS-level *"Local network access"* bubble click via `input` → 4-step Slush consent & scoped spending key → real HTTP 402 gasless USDC settlement → unauthorized service guardrail (`account.grant_denied`) → on-chain key revoke verification (`account.grant_revoked`).

---

## Development & License

```bash
make test    # go vet ./... && go test -v ./...
make build   # build ./bin/nai
make image   # cross-compile naid + rebuild nai-box:latest
make app     # rebuild ~/Applications/Nai.app
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

Licensed under [MIT](LICENSE). Embedded noVNC assets under `internal/webui/assets/novnc/` are licensed under MPL-2.0 (see [LICENSE.txt](internal/webui/assets/novnc/LICENSE.txt)).
