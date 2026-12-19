#!/usr/bin/env python3
import json, os, urllib.request

box = os.environ.get("NAI_BOX", "default")
ui_port = os.environ.get("NAI_UI_PORT", "6080")
cdp_port = os.environ.get("NAI_CDP_PORT", "9222")
box_dir = os.environ.get("NAI_BOX_DIR", "")

state = json.loads(urllib.request.urlopen(f"http://127.0.0.1:{ui_port}/api/state", timeout=5).read())
targets = json.loads(urllib.request.urlopen(f"http://127.0.0.1:{cdp_port}/json/list", timeout=5).read())
pages = [{"title": t.get("title"), "url": t.get("url")} for t in targets if t.get("type") == "page"]

ext_dir = os.path.join(box_dir, "profile", "Default", "Extensions")
chrome_exts = []
if os.path.isdir(ext_dir):
    chrome_exts = [d for d in sorted(os.listdir(ext_dir)) if d != "Temp" and not d.startswith(".")]

print(json.dumps({
    "box": box,
    "mode": state.get("mode"),
    "resolution": f"{state.get('width')}x{state.get('height')}",
    "mirrored_ports": state.get("mirrored_ports") or [],
    "chrome_extensions": chrome_exts,
    "open_pages": pages,
}, indent=2))
