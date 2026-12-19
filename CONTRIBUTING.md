# Contributing to nai

`nai` follows the `pi` philosophy for agent harnesses: **radically minimal core, sharp primitives, zero bloat**.

## Design Principles
- **Keep core tiny**: `nai` & `naid` are single static Go binaries with minimal dependencies (`go.mod` currently has 2 direct deps). Prefer stdlib over pulling in frameworks.
- **Extend via plugins & skills**: App-specific workflows belong in **Skills** (`examples/skills/<name>/SKILL.md`), and optional integrations belong in **Extensions** (`examples/extensions/` — `chrome | recipe | tool`).
- **Security by default**: Never log or expose secret values to agents, traces, or disk. Secrets resolve host-side with origin allowlists and `<input type="password">` guards.

## Local Development

```bash
# Run vet + unit tests
make test

# Build host CLI
make build

# Rebuild Linux daemon + Docker image (nai-box:latest)
make image

# Rebuild native macOS menu bar app (~/Applications/Nai.app)
make app
```

## Contributing a Skill or Extension
1. Add a new folder under `examples/skills/<name>/SKILL.md` (with `match.origins` / `match.extensions` frontmatter) or `examples/extensions/<name>/`.
2. Ensure zero personal URLs, wallet addresses, passwords, or API keys appear in your files (use `$secret:<key>` placeholders).
3. Run `make test` and open a PR!
