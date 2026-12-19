<div align="center">
  <img src="docs/icon.png" width="80" alt="nai" />
  <h1>nai</h1>
  <p>Minimal MCP sandbox & virtual Linux desktop for AI agents (macOS & Linux, plus an optional 1 MB macOS menu bar app).</p>
  <p><code>~220 MiB RAM</code> · <code>0.4s resume</code> · <code>2 Go deps</code> · <code>MIT</code></p>
</div>

![nai virtual Linux desktop](docs/desktop-preview.jpg)

## Why

- **MCP-first, zero bloat** — two static Go binaries (`nai` + `naid`) expose 9 sharp MCP tools + a built-in Web Live Viewer (`:6080`) on macOS and Linux. No Electron, no Python, no VM gigabytes.
- **Real Chrome extensions + OS fallback** — headed Chromium with `chrome-extension://` popups (Slush, MetaMask, passkeys) as first-class CDP targets, plus `xdotool` input for native browser dialogs.
- **Zero-exposure blind secrets** — passwords live in macOS Keychain (or `0600` store on Linux), locked to URL origins and `<input type="password">`. Agents fill `$secret:<key>` and never see plaintext.
- **Cold → Hot skills** — first run explores cold and records a scrubbed trace; distill into `SKILL.md` (`~/.nai/skills/` or `./.nai/skills/`) so future runs auto-match hot by URL or extension ID.
- **Instant human takeover & watchable shell** — pause/resume via `ask_human`, freeze at 0 RAM with `nai stop` (resumes in ~0.4s), and click the minimized **`Agent Shell`** taskbar tab to watch agent commands live.

## Compare

| | **nai** | CUA / Lume | Playwright / Browser-Use | Cloud (E2B) |
| :--- | :---: | :---: | :---: | :---: |
| **Memory / Resume** | **~220 MiB · 0.4s** | 4–8 GiB · ~20s | ~300 MiB · stateless | Remote · paid |
| **Extension Popups + OS Bubbles** | **Native CDP + xdotool** | Vision only | Fragile / DOM only | Vision only |
| **Human Takeover** | **Web Viewer + optional Mac app** | Heavy VNC client | None | Web VNC |
| **Blind Keychain Secrets** | **Origin + password guard** | None | Env / prompt | Env vars |
| **Cold → Hot Skills** | **Built-in `SKILL.md`** | None | None | None |

## Quickstart (macOS & Linux)

Requires Docker ([Colima](https://github.com/abiosoft/colima), [OrbStack](https://orbstack.dev/), or Docker Desktop) and Go 1.23+.

```bash
git clone https://github.com/ducnmm/nai.git && cd nai
make install && nai build

# Start a persistent box (mirrors host localhost:3000 -> box 127.0.0.1:3000)
nai up mybox --mirror 3000
nai open mybox                    # opens Live Viewer in your browser (or Nai.app if installed)

# Connect to Claude Code (or any stdio MCP client)
claude mcp add nai -- nai mcp --box mybox
```

### Optional: Native macOS Companion (`Nai.app`, 1 MB SwiftUI)

Prefer a frameless iPhone-Simulator-style window with menu bar controls, native 2-way `⌘V`/`⌘C` clipboard, Light/Dark sync, and auto-pop on `ask_human`? (Requires Xcode CLT):

```bash
make app && open ~/Applications/Nai.app
```

## Secrets, Skills, Snapshots & Extensions

```bash
# Freeze at 0 RAM / resume in ~0.4s / instant copy-on-write clone / snapshot
nai stop mybox && nai up mybox
nai clone mybox worker-2 --start
nai snapshot save mybox clean && nai snapshot restore mybox clean

# Blind secret (origin-locked, password inputs only)
nai secret set mybox slush_pw --origin chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/

# Cold -> Hot skills (~/.nai/skills or repo-local ./.nai/skills)
nai skill add ./examples/skills/slush-wallet
nai skill add ./examples/skills/suipay-agentpayments

# Extensions: import code-only from host Chrome/Brave/Arc (zero cookies) or add pi-style plugins
nai ext import-chrome                                       # list host browser extensions
nai ext import-chrome slush --name slush                    # copy extension code only
nai ext add ./examples/extensions/box-info                  # custom MCP tool ext_box_info
nai ext add ./examples/extensions/dev-extras && nai ext apply mybox dev-extras
```

## GitHub Actions (AI E2E in CI)

Run real headed Chromium + Chrome extensions + blind secrets + `./.nai/skills/` on `ubuntu-latest` with just a `prompt:` and any LLM API key (`DEEPSEEK_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `OPENROUTER_API_KEY`, `ANTHROPIC_API_KEY`, or `NAI_LLM_API_KEY` + `NAI_LLM_BASE_URL`). Fails fast on `ask_human` and writes `verdict.md`, screenshot, and trace artifacts to the Job Summary:

```yaml
- uses: ducnmm/nai@main
  env:
    DEEPSEEK_API_KEY: ${{ secrets.DEEPSEEK_API_KEY }}
    TEST_WALLET_PW: ${{ secrets.TEST_WALLET_PW }}
  with:
    mirror: "3000"
    ext: ./extensions/slush
    skills: ./.nai/skills/suipay-agentpayments
    secrets: |
      slush_pw=TEST_WALLET_PW::chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/
    prompt: |
      Follow hot skill suipay-agentpayments, verify checkout + zero 5xx errors.
```

Prefer your own harness (`claude -p`, `codex`, Playwright)? Swap `prompt:` for `run:` and use `"$NAI_MCP_CONFIG"`.

## MCP Tools

| Tool | Purpose |
| :--- | :--- |
| `pages` | List/select/open/close tabs & `chrome-extension://` popups (with hot-skill hints) |
| `snapshot` | DOM-ordered accessibility tree with `@eN` refs (`wait_ms` for hydration) |
| `act` | `click`, `fill` (`$secret:<key>`), `press`, `select`, `scroll`, `wait` |
| `inspect` | `console`, filtered `network`, `eval` JS, or `secrets` key names |
| `screen` | Compressed JPEG screenshot of the virtual display |
| `input` | OS-level `xdotool` click/type/hotkey fallback |
| `ask_human` | Pause agent, notify/pop viewer for manual control, resume on Hand Back |
| `shell` | Run bash inside the box (streams live into minimized `Agent Shell`) |
| `skill` | `list`, `read`, `match`, `trace`, and `save` Cold → Hot `SKILL.md` playbooks |

## License

[MIT](LICENSE) · See [CONTRIBUTING.md](CONTRIBUTING.md). Embedded noVNC assets are MPL-2.0 ([LICENSE.txt](internal/webui/assets/novnc/LICENSE.txt)).
