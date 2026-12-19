# nai

Ultra-minimal virtual Linux desktop, native macOS menu bar app, and MCP sandbox — inspired by the `pi` philosophy for harnesses.

- **Single static Go binaries**: `nai` (host CLI + stdio MCP server, ~8.6 MB) & `naid` (in-container daemon, ~8 MB).
- **Native macOS Menu Bar App (`Nai.app`, ~1 MB)**: pure SwiftUI + AppKit (zero Electron), clean `NSMenu` dropdown, frameless borderless mirror windows (zero black borders, `⌘+Tab` support, hover-revealed VisionOS-style vertical glass dock, Light/Dark/System Auto mode).
- **Isolated Linux desktop + headed Chromium**: `Xvnc` (TigerVNC) + `openbox` (`NaiDark`/`NaiLight`) + `Arc`/`Arc-Dark` + `tint2` + `xfce4-terminal` (`JetBrains Mono`) + ARM64 Chromium supporting Chrome Extensions (**Slush wallet**, MetaMask, etc.) in ~220 MiB RAM.
- **Persistent VM lifecycle**: `nai stop <box>` freezes at 0 RAM while preserving all apt/npm packages, `/home/nai`, and browser/wallet state; `nai up <box>` resumes in ~0.4s.
- **Localhost mirroring**: `--mirror 3000` forwards Mac `localhost:3000` to `127.0.0.1:3000` inside the box (`window.isSecureContext === true`).
- **Blind Secret Injection**: store test passwords per box (`nai secret set suipay slush_pw` or via `Nai.app`); agents fill them via `$secret:slush_pw` without ever seeing plaintext in prompts, logs, or tool results.
- **`pi`-style Extensions (`nai ext`)**: install Chrome extensions, box provisioning recipes (`install.sh`), or custom MCP tool plugins (`nai-ext.json`) without bloating core `nai`.

## Quickstart

```bash
# 1. Build CLI + Docker image + native macOS menu bar app
make install
nai build
make app
open ~/Applications/Nai.app

# 2. Start box (or resume if stopped)
nai up suipay --mirror 3000

# 3. Open native mirror window in Nai.app (or bash shell)
nai open suipay
nai sh suipay

# 4. Stop (0 RAM, preserves full state) / Resume (~0.4s)
nai stop suipay
nai up suipay

# 5. Snapshot / restore (/home/nai + Chromium/Slush profile)
nai snapshot save suipay slush-ready
nai snapshot restore suipay slush-ready

# 6. Connect MCP to Claude Code / Antigravity / Codex / Cursor
claude mcp add nai -- nai mcp --box suipay
```

## Blind Secrets (Zero-Exposure Password Fill)

```bash
# Store a test wallet password locally (0600 permissions, masked prompt)
nai secret set suipay slush_pw

# List key names only (never prints values)
nai secret ls suipay
```

Agents call `inspect(what="secrets")` to discover allowed key names (never values), then fill password inputs blindly:
```json
{ "op": "fill", "ref": "@e4", "value": "$secret:slush_pw" }
```

## Extensions (`nai ext`)

Drop extensions into `~/.nai/extensions/{chrome,recipe,tool}/` or install with `nai ext add`:

```bash
# Install an MCP tool plugin (auto-registered as ext_<name> in `nai mcp`)
nai ext add ./examples/extensions/box-info

# Install & apply a box recipe (runs install.sh inside the box)
nai ext add ./examples/extensions/dev-extras
nai ext apply suipay dev-extras

# Install an unpacked Chrome extension and mount by name
nai ext add /path/to/unpacked-ext --name slush
nai up suipay --ext slush

nai ext ls
nai ext rm box-info
```

## Core MCP Tools (8 + dynamic `ext_*` plugins)

| Tool | Purpose |
| :--- | :--- |
| `pages` | List/select/open/close tabs **and extension popups** (`chrome-extension://...`) |
| `snapshot` | DOM-ordered accessibility tree with headings + `@eN` refs (`wait_ms` for hydration) |
| `act` | `click`, `fill` (supports `$secret:<key>`), `press`, `select`, `scroll`, `wait` |
| `inspect` | Read `console`, filtered `network` (`filter`/`only_errors`), `eval` JS, or `secrets` keys |
| `screen` | Compressed JPEG screenshot of full virtual display |
| `input` | OS-level `xdotool` click/type/hotkey fallback (supports `$secret:<key>`) |
| `ask_human` | Pause agent, pop native `Nai.app` window for human control, wait until Hand Back |
| `shell` | Run bash commands inside the isolated Linux box |
