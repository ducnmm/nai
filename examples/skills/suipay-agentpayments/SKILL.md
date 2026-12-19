---
name: suipay-agentpayments
description: End-to-end consent, scoped spending-key approval, paid HTTP 402 testing, and key revocation on Sui Agent Payments
match:
  origins: ["https://www.sui.io/agentpayments"]
  keywords: ["suipay", "agent payments", "suipay_login", "402", "spending pool"]
secrets: ["slush_pw"]
version: 1
---

# Sui Agent Payments E2E Playbook (Hot Skill)

## Critical Gotchas (Learned Cold)
1. **Keep the `suipay` MCP process alive across all 4 steps:** `suipay_login` binds an ephemeral loopback port (`127.0.0.1:<port>`) inside the box. The browser consent page posts the authorized grant back to that exact port at Step 4. If the `suipay` process exits early, credentials will never be written to `~/.suipay/credentials.json`.
2. **Chromium 156+ "Local network access" OS bubble:** On first visit to `https://www.sui.io/agentpayments/connect/agent?...`, Chromium displays a browser-native permission bubble (*"www.sui.io wants to look for and connect to any device on your local network"*). This bubble is **outside the DOM** — use `screen()` to locate the `Allow` button and click it via OS-level `input(op="click", x=..., y=...)`. Once allowed, the permission persists in `/data/profile`.
3. **Never navigate to bare `/connect/agent`:** Always open the full verbatim `connectUrl` returned by `suipay_login(label=...)`.
4. **Always pass `maxAmount` on `pay`:** `mcp__suipay__pay` enforces a client-side ceiling and rejects requests missing `maxAmount` with `account.policy_rejected`.
5. **Sui public JSON-RPC is deprecated:** Verify on-chain digests via Sui Mainnet GraphQL (`https://graphql.mainnet.sui.io/graphql`), not legacy JSON-RPC.

## Verified 4-Step Consent Flow (Hot Path)
1. Call `suipay_login(label="<key-name>")` from the live agent/MCP session and open the returned `connectUrl` (must match `https://www.sui.io/agentpayments/connect/agent?...` — never the gateway URL) in a new tab. If running unattended in CI via `shell`, spawn a background keeper with `</dev/null >/tmp/keeper.log 2>&1 &` and parse `connectUrl` from the JSON block in the tool response.
2. **Step 1 (Wallet):** If Slush auto-pops a SIWS signature request, follow the `slush-wallet` hot skill to sign. Otherwise click `Connect wallet` -> `Slush` -> `Approve Connection` -> `Sign`.
3. **Step 2 (Key):** Click `Create a key`. In the `New key` dialog:
   - Fill `Name` (e.g. `nai-e2e`).
   - Fill `Spending limit` with a tight cap (e.g. `0.01` or `0.02` USDC; requires available balance in Spending Pool).
   - Filter `Search services...` (cheapest test API is `Current Weather` / `openweather` at 0.001 USDC/req), check ONLY the target service checkbox, then click `Continue`.
   - Sub-step `Agent key` (pre-filled with agent delegate address): click `Next`.
   - Sub-step `Review`: verify cap and 1 whitelisted service, then click `Continue`.
4. **Step 3 & 4 (Authorize & Confirm):** Click `Authorize agent`, approve the on-chain transaction popup in Slush, and wait for `"Agent connected"` / `"Authorized"`.
5. Poll `suipay_login_status` to confirm `"status": "connected"`.

## Recommended E2E Verification Matrix
- **Positive:** `access_context` -> `pay` (whitelisted `Current Weather` with `maxAmount: "2000"`) -> `receipts` -> verify tx digest on GraphQL & `/dashboard/buyer/payments`.
- **Negative Guardrail:** `pay` an un-whitelisted endpoint (e.g. `POST https://suipay-gateway.sui.io/v1/ip/lookup` with `maxAmount: "2000"`) -> expect `account.grant_denied`, `paymentState: "not_charged"`, unchanged `sessionRemaining`.
- **Revoke & Cleanup:** Open `/agentpayments/dashboard/buyer/overview`, click `Manage <key-name>` -> `Revoke` -> confirm `Revoke` -> approve in Slush -> confirm status `REVOKED` and that subsequent `pay` returns `account.grant_revoked`.
