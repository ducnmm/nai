# nai

Minimal virtual Linux desktop, native macOS menu bar app, and MCP sandbox for AI agents.

`~220 MiB RAM` · `0.4s resume` · `2 Go deps` · `1 MB SwiftUI app` · `MIT`

![nai virtual Linux desktop](docs/desktop-preview.jpg)

## Why

- **Real browser extensions, not headless hacks** — headed Chromium with `chrome-extension://` popups (Slush, MetaMask, passkeys) as first-class MCP targets, plus OS-level `xdotool` fallback for native browser dialogs.
- **Instant human takeover** — click **Take Over** in `Nai.app` (frameless mirror window, native 2-way `⌘V`/`⌘C` clipboard, Light/Dark sync), or click the minimized **`Agent Shell`** taskbar tab to watch agent commands live.
- **Zero-exposure secrets** — passwords live in **macOS Keychain**, locked to URL origins and `<input type="password">`. Agents fill `$secret:<key>` blindly and never see plaintext.
- **Cold → Hot skills** — first run explores cold and records a scrubbed trace; distill into `SKILL.md` (`~/.nai/skills/` or `./.nai/skills/`) and every future run auto-matches hot by URL or extension ID.
- **Persistent, tiny lifecycle** — `nai stop` freezes at 0 RAM while keeping `/home/nai`, packages, and wallet profiles; `nai up` resumes in ~0.4s.

## Compare

| | **nai** | CUA / Lume | Playwright / Browser-Use | Cloud (E2B) |
| :--- | :---: | :---: | :---: | :---: |
| **Memory / Resume** | **~220 MiB · 0.4s** | 4–8 GiB · ~20s | ~300 MiB · stateless | Remote · paid |
| **Extension Popups + OS Bubbles** | **Native CDP + xdotool** | Vision only | Fragile / DOM only | Vision only |
| **Native Mac App + `⌘V`/`⌘C`** | **1 MB SwiftUI** | Heavy client | None | Web VNC |
| **Blind Keychain Secrets** | **Origin + password guard** | None | Env / prompt | Env vars |
| **Cold → Hot Skills** | **Built-in `SKILL.md`** | None | None | None |

## Quickstart

Requires Docker ([Colima](https://github.com/abiosoft/colima), [OrbStack](https://orbstack.dev/), or Docker Desktop), Go 1.23+, and Xcode CLT on macOS.

```bash
git clone https://github.com/ducnmm/nai.git && cd nai
make install && nai build && make app
open ~/Applications/Nai.app

# Start a persistent box (mirrors Mac localhost:3000 -> box 127.0.0.1:3000)
nai up mybox --mirror 3000
nai open mybox

# Connect to Claude Code (or any stdio MCP client)
claude mcp add nai -- nai mcp --box mybox
```

Freeze/resume & snapshots:

```bash
nai stop mybox && nai up mybox
nai snapshot save mybox clean && nai snapshot restore mybox clean
```

## Secrets, Skills & Extensions

```bash
# Blind Keychain secret (origin-locked, password inputs only)
nai secret set mybox slush_pw --origin chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/

# Reusable Cold -> Hot skills (~/.nai/skills or repo-local ./.nai/skills)
nai skill add ./examples/skills/slush-wallet
nai skill add ./examples/skills/suipay-agentpayments

# pi-style extensions (chrome | recipe | tool -> auto-loaded as ext_<name>)
nai ext add ./examples/extensions/box-info
nai ext add ./examples/extensions/dev-extras && nai ext apply mybox dev-extras
```

## MCP Tools

| Tool | Purpose |
| :--- | :--- |
| `pages` | List/select/open/close tabs & `chrome-extension://` popups (with hot-skill hints) |
| `snapshot` | DOM-ordered accessibility tree with `@eN` refs (`wait_ms` for hydration) |
| `act` | `click`, `fill` (`$secret:<key>`), `press`, `select`, `scroll`, `wait` |
| `inspect` | `console`, filtered `network`, `eval` JS, or `secrets` key names |
| `screen` | Compressed JPEG screenshot of the virtual display |
| `input` | OS-level `xdotool` click/type/hotkey fallback |
| `ask_human` | Pause agent, pop `Nai.app` for manual control, resume on Hand Back |
| `shell` | Run bash inside the box (streams live into minimized `Agent Shell`) |
| `skill` | `list`, `read`, `match`, `trace`, and `save` Cold → Hot `SKILL.md` playbooks |

## License

[MIT](LICENSE) · See [CONTRIBUTING.md](CONTRIBUTING.md). Embedded noVNC assets are MPL-2.0 ([LICENSE.txt](internal/webui/assets/novnc/LICENSE.txt)).
