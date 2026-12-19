---
name: slush-wallet
description: Unlock, connect accounts, sign SIWS messages, and approve Sui transactions in the Slush browser wallet extension
match:
  extensions: ["opcgpfmipidbgpenhmajoajpbobppdil"]
  origins: ["chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil"]
  keywords: ["slush", "sui wallet", "wallet popup", "siws"]
secrets: ["slush_pw"]
version: 1
---

# Slush Wallet Playbook (Hot Skill)

## Prerequisites
- Slush extension ID: `opcgpfmipidbgpenhmajoajpbobppdil`.
- Optional blind password secret stored in Keychain:
  `nai secret set <box> slush_pw --origin chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/`

## Popup Detection & Handling Loop
Slush popups open as separate CDP targets tagged `(ext-popup)` in `pages(action="list")` with `isPopup=1` in their URL.

1. Call `pages(action="list")` and look for an `(ext-popup)` target containing `opcgpfmipidbgpenhmajoajpbobppdil` and `isPopup=1`.
2. Switch to it via `pages(action="select", target_id="<prefix>")`.
3. Call `snapshot(interactive_only=false, wait_ms=2500)` — extension popups take ~0.5–1.5s to hydrate.
4. Handle by popup screen type:
   - **Unlock screen** (`Password` textbox + `Unlock` button):
     - Fill password textbox with `$secret:slush_pw` via `act(op="fill", ref="@e...", value="$secret:slush_pw")`.
     - Click `Unlock`, wait ~1.5s, re-snapshot.
   - **Connection request** (`#approve-connection`):
     - If multiple accounts exist, check only the intended account checkbox (uncheck unwanted accounts).
     - Click button `"Approve Connection"` (exact label is `"Approve Connection"`, not just `"Approve"`).
   - **Personal message / SIWS sign** (`#sign-personal-message`):
     - Verify `From` domain and account address, then click button `"Sign"`.
   - **Transaction approval** (`#approval` / `#sign-transaction`):
     - Verify asset changes / gas sponsorship, then click button `"Approve"`.
5. After clicking, wait ~1.5s and re-run `pages(action="list")` — multi-step flows (Connect -> SIWS Sign) often open a second popup immediately.
6. Switch back to the main dApp tab via `pages(action="select", target_id="<tab>")`.

## Checking Accounts & Balances Directly
- Open `chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/index.html#/account-switcher` in a new tab to inspect or switch active accounts.
- Open `chrome-extension://opcgpfmipidbgpenhmajoajpbobppdil/index.html` (fresh tab without hash suffix) to view total balance and tokens.
- Note: Chromium's extension entrypoint is `index.html`, not `ui.html`.
