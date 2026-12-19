---
name: suipay-agentpayments
description: End-to-end consent, scoped spending-key approval, paid HTTP 402 testing, and key revocation on Sui Agent Payments
match:
  origins: ["https://www.sui.io/agentpayments"]
  keywords: ["suipay", "agent payments", "suipay_login", "402", "spending pool"]
secrets: ["slush_pw"]
version: 2
---

# Sui Agent Payments E2E Playbook (Hot Skill)

## Critical Gotchas (Learned Cold)
1. **Keep the `suipay` MCP process alive across all 4 steps:** `suipay_login` binds an ephemeral loopback port (`127.0.0.1:<port>`) inside the box. The browser consent page posts the authorized grant back to that exact port at Step 4. If the `suipay` process exits early, credentials will never be written to `~/.suipay/credentials.json`.
2. **Chromium 156+ "Local network access" OS bubble:** On first visit to `https://www.sui.io/agentpayments/connect/agent?...`, Chromium displays a browser-native permission bubble (*"www.sui.io wants to look for and connect to any device on your local network"*). This bubble is **outside the DOM** — use `screen()` to locate the `Allow` button and click it via OS-level `input(op="click", x=..., y=...)`. Once allowed, the permission persists in `/data/profile`.
3. **Never navigate to bare `/connect/agent`:** Always open the full verbatim `connectUrl` returned by `suipay_login(label=...)`.
4. **Always pass `maxAmount` on `pay`:** `mcp__suipay__pay` enforces a client-side ceiling and rejects requests missing `maxAmount` with `account.policy_rejected`.
5. **Sui public JSON-RPC is deprecated:** Verify on-chain digests via Sui Mainnet GraphQL (`https://graphql.mainnet.sui.io/graphql`), not legacy JSON-RPC.
6. **Waiting for Slush popups or on-chain finality:** Use `act(op="wait", value="popup", timeout_ms=8000)` for extension popups or `act(op="wait", value="REVOKED", timeout_ms=10000)` for page text instead of repeating `snapshot(wait_ms=...)` (which returns immediately once DOM is non-empty). When multiple Slush popups exist in `pages(action="list")`, match `appName=` in the popup URL to the current page (and close finished tabs like `/directory` early).

## Verified Unattended CI Keeper (Copy-Paste Ready)
When running `suipay_login` via `shell` in CI, write `/tmp/suipay_keeper.py` and launch it detached with `setsid nohup python3 /tmp/suipay_keeper.py <label> </dev/null >/tmp/keeper.log 2>&1 &` (never run `pkill -f keeper.py` inside the same shell command; use `kill $(pgrep -f "[s]uipay_keeper.py")` to stop it):

```python
import json, re, subprocess, sys, time
label = sys.argv[1]
p = subprocess.Popen(["/home/nai/.local/bin/suipay"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=open("/tmp/keeper.err", "w"), text=True, bufsize=1)
rid = 0
def call(method, params=None):
    global rid; rid += 1
    p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": rid, "method": method, "params": params or {}}) + "\n"); p.stdin.flush()
    for line in p.stdout:
        try: m = json.loads(line)
        except Exception: continue
        if m.get("id") == rid: return m
def text_of(resp):
    return "\n".join(c.get("text", "") for c in (resp.get("result") or {}).get("content", []) if isinstance(c, dict))
call("initialize", {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {"name": "ci", "version": "1"}})
p.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n"); p.stdin.flush()
url = re.search(r"https://www\.sui\.io/agentpayments/connect/agent\?[^\s\"\\)]+", text_of(call("tools/call", {"name": "suipay_login", "arguments": {"label": label}})))
if url: open("/tmp/ci_login_url.txt", "w").write(url.group(0))
for _ in range(180):
    time.sleep(2)
    txt = text_of(call("tools/call", {"name": "suipay_login_status", "arguments": {}}))
    if re.search(r'"status"\s*:\s*"connected"', txt):
        open("/tmp/ci_login_status.json", "w").write(txt); break
p.terminate()
```

## Verified 4-Step Consent Flow (Hot Path)
1. Start the keeper above (wait 2s, read `/tmp/ci_login_url.txt`) and open that exact `connectUrl` in a new tab.
2. **Step 1 (Wallet):** If Slush auto-pops a SIWS signature request, follow the `slush-wallet` hot skill to sign (unlock with `$secret:slush_pw` if locked). Otherwise click `Connect wallet` -> `Slush` -> `Approve Connection` -> `Sign`.
3. **Step 2 (Key):** Click `Create a key`. In the `New key` dialog:
   - Fill `Name` (e.g. `nai-e2e`).
   - Fill `Spending limit` with a tight cap (e.g. `0.01` or `0.02` USDC; requires available balance in Spending Pool).
   - Filter `Search services...` (cheapest test API is `Current Weather` / `openweather` at 0.001 USDC/req), check ONLY the target service checkbox, then click `Continue`.
   - Sub-step `Agent key` (pre-filled with agent delegate address): click `Next`.
   - Sub-step `Review`: verify cap and 1 whitelisted service, then click `Continue`.
4. **Step 3 & 4 (Authorize & Confirm):** Click `Authorize agent`, wait via `act(op="wait", value="popup", timeout_ms=8000)`, approve the on-chain transaction popup in Slush, then confirm `/tmp/ci_login_status.json` (or `"Credentials saved"` on the tab).

## Recommended E2E Verification Matrix
- **Positive:** `access_context` -> `pay` (whitelisted `Current Weather` with `maxAmount: "2000"`) -> `receipts` -> verify tx digest on GraphQL & `/dashboard/buyer/payments`.
- **Negative Guardrail:** `pay` an un-whitelisted endpoint (e.g. `POST https://suipay-gateway.sui.io/v1/ip/lookup` with `maxAmount: "2000"`) -> expect `account.grant_denied`, `paymentState: "not_charged"`, unchanged `sessionRemaining`.
- **Revoke & Cleanup:** Open `/agentpayments/dashboard/buyer/overview`, sign into the Buyer overview Slush popup if prompted, click `Manage <key-name>` -> `Revoke` -> confirm `Revoke` -> `act(op="wait", value="popup", timeout_ms=8000)` -> approve in Slush -> wait ~4s (`sleep 4` in shell or `act(op="wait", value="REVOKED", timeout_ms=6000)`) -> confirm subsequent `pay` returns `account.grant_revoked`.
