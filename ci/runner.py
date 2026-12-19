#!/usr/bin/env python3
"""
Zero-dependency CI Mini-Harness for `nai` GitHub Actions (`prompt:` mode).

Spawns `nai mcp` from `nai-mcp.json`, connects to any OpenAI-compatible or
Anthropic LLM API using Python 3 stdlib only, injects a deterministic
`report_result` verdict tool, and writes `verdict.json` + `verdict.md`.
"""

from __future__ import annotations

import argparse
import dataclasses
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request
from typing import Any

REPORT_RESULT_TOOL: dict[str, Any] = {
    "name": "report_result",
    "description": (
        "Finish the CI E2E test and emit the final PASS/FAIL verdict. "
        "You MUST call this tool once all checks are verified or a fatal failure occurs. "
        "Never end the run with plain text alone."
    ),
    "inputSchema": {
        "type": "object",
        "properties": {
            "status": {
                "type": "string",
                "enum": ["PASS", "FAIL"],
                "description": "PASS only if every requested check succeeded; FAIL otherwise.",
            },
            "summary": {
                "type": "string",
                "description": "Concise 1-2 sentence summary of what passed or why it failed.",
            },
            "checks": {
                "type": "array",
                "description": "Individual assertion results.",
                "items": {
                    "type": "object",
                    "properties": {
                        "name": {"type": "string"},
                        "passed": {"type": "boolean"},
                        "detail": {"type": "string"},
                    },
                    "required": ["name", "passed"],
                },
            },
        },
        "required": ["status", "summary"],
    },
}

CI_SYSTEM_ADDENDUM = (
    "\n\nCI RUNNER RULES:\n"
    "- You are running inside an unattended CI pipeline. Execute every requested check carefully.\n"
    "- Never invent, assume, or guess values you did not directly observe from tool output.\n"
    "- When all checks finish (or if a check fails / is blocked), you MUST call "
    '`report_result(status="PASS"|"FAIL", summary="...", checks=[...])` to conclude the run.'
)

MAX_TOOL_OUTPUT_CHARS = 8192
KEEP_RECENT_TURNS = 6
ANTHROPIC_VERSION = "2023-06-01"


@dataclasses.dataclass
class ProviderConfig:
    name: str
    protocol: str  # "openai" | "anthropic"
    api_key: str
    base_url: str
    model: str


def normalize_endpoint(base_url: str, protocol: str) -> str:
    url = base_url.strip().rstrip("/")
    if not url:
        return ""
    if protocol == "anthropic":
        if url.endswith("/messages"):
            return url
        if url.endswith("/v1"):
            return f"{url}/messages"
        return f"{url}/v1/messages"
    if url.endswith("/chat/completions"):
        return url
    return f"{url}/chat/completions"


def resolve_provider(
    env: dict[str, str] | None = None,
    model_override: str = "",
    base_url_override: str = "",
) -> ProviderConfig:
    """Auto-detect LLM provider from environment variables with optional overrides."""
    e = env if env is not None else dict(os.environ)
    model_ov = (model_override or e.get("NAI_LLM_MODEL", "")).strip()
    url_ov = (base_url_override or e.get("NAI_LLM_BASE_URL", "")).strip()

    # 1. Explicit generic OpenAI-compatible (or Anthropic) override
    if e.get("NAI_LLM_API_KEY", "").strip():
        api_key = e["NAI_LLM_API_KEY"].strip()
        if not url_ov:
            raise ValueError(
                "NAI_LLM_API_KEY is set but no base URL was provided "
                "(set NAI_LLM_BASE_URL or pass --base-url)."
            )
        if not model_ov:
            raise ValueError(
                "NAI_LLM_API_KEY is set but no model was provided "
                "(set NAI_LLM_MODEL or pass --model)."
            )
        proto = e.get("NAI_LLM_PROTOCOL", "").strip().lower()
        if not proto:
            proto = "anthropic" if "api.anthropic.com" in url_ov else "openai"
        return ProviderConfig(
            name="custom",
            protocol=proto,
            api_key=api_key,
            base_url=normalize_endpoint(url_ov, proto),
            model=model_ov,
        )

    # 2. Well-known provider API keys in priority order
    candidates = [
        ("DEEPSEEK_API_KEY", "deepseek", "openai", "https://api.deepseek.com/chat/completions", "deepseek-chat"),
        ("OPENAI_API_KEY", "openai", "openai", "https://api.openai.com/v1/chat/completions", "gpt-4.1-mini"),
        (
            "GEMINI_API_KEY",
            "gemini",
            "openai",
            "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions",
            "gemini-2.5-flash",
        ),
        (
            "OPENROUTER_API_KEY",
            "openrouter",
            "openai",
            "https://openrouter.ai/api/v1/chat/completions",
            "anthropic/claude-sonnet-4",
        ),
        (
            "ANTHROPIC_API_KEY",
            "anthropic",
            "anthropic",
            "https://api.anthropic.com/v1/messages",
            "claude-sonnet-4-20250514",
        ),
    ]
    for env_key, name, proto, default_url, default_model in candidates:
        api_key = e.get(env_key, "").strip()
        if api_key:
            return ProviderConfig(
                name=name,
                protocol=proto,
                api_key=api_key,
                base_url=normalize_endpoint(url_ov or default_url, proto),
                model=model_ov or default_model,
            )

    raise ValueError(
        "No LLM API key found in environment. Set one of: "
        "NAI_LLM_API_KEY (+ NAI_LLM_BASE_URL & NAI_LLM_MODEL), "
        "DEEPSEEK_API_KEY, OPENAI_API_KEY, GEMINI_API_KEY, OPENROUTER_API_KEY, or ANTHROPIC_API_KEY."
    )


def _ensure_object_schema(schema: dict[str, Any] | None) -> dict[str, Any]:
    s = dict(schema) if isinstance(schema, dict) else {}
    if not s.get("type"):
        s["type"] = "object"
    if s["type"] == "object" and "properties" not in s:
        s["properties"] = {}
    return s


def to_openai_tools(mcp_tools: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [
        {
            "type": "function",
            "function": {
                "name": t["name"],
                "description": t.get("description", ""),
                "parameters": _ensure_object_schema(t.get("inputSchema")),
            },
        }
        for t in mcp_tools
    ]


def to_anthropic_tools(mcp_tools: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [
        {
            "name": t["name"],
            "description": t.get("description", ""),
            "input_schema": _ensure_object_schema(t.get("inputSchema")),
        }
        for t in mcp_tools
    ]


def truncate_text(text: str, max_chars: int = MAX_TOOL_OUTPUT_CHARS) -> str:
    if len(text) <= max_chars:
        return text
    return text[:max_chars] + "\n...[truncated]"


def compact_history(
    history: list[dict[str, Any]],
    current_turn: int,
    keep_recent_turns: int = KEEP_RECENT_TURNS,
    max_tool_chars: int = MAX_TOOL_OUTPUT_CHARS,
) -> list[dict[str, Any]]:
    """Return a compacted copy of history, trimming oversized outputs and stale snapshots."""
    compacted: list[dict[str, Any]] = []
    for entry in history:
        if entry.get("role") != "tool":
            compacted.append(entry)
            continue

        item = dict(entry)
        age = current_turn - int(item.get("turn", current_turn))
        text = str(item.get("text", ""))
        images = list(item.get("images") or [])

        if age > keep_recent_turns:
            if item.get("name") == "snapshot" and len(text) > 200:
                text = "[earlier snapshot omitted for brevity]"
            if images:
                images = []
                if not text:
                    text = "[earlier screenshot omitted for brevity]"

        item["text"] = truncate_text(text, max_tool_chars)
        item["images"] = images
        compacted.append(item)
    return compacted


def to_openai_messages(system_prompt: str, history: list[dict[str, Any]]) -> list[dict[str, Any]]:
    msgs: list[dict[str, Any]] = [{"role": "system", "content": system_prompt}]
    for item in history:
        role = item["role"]
        if role == "user":
            msgs.append({"role": "user", "content": item.get("text", "")})
        elif role == "assistant":
            tcs = item.get("tool_calls") or []
            msg: dict[str, Any] = {"role": "assistant", "content": item.get("text") or (None if tcs else "")}
            if tcs:
                msg["tool_calls"] = [
                    {
                        "id": tc["id"],
                        "type": "function",
                        "function": {
                            "name": tc["name"],
                            "arguments": json.dumps(tc.get("arguments") or {}),
                        },
                    }
                    for tc in tcs
                ]
            msgs.append(msg)
        elif role == "tool":
            text = item.get("text", "")
            images = item.get("images") or []
            if images:
                notes = [
                    f"[image captured: {im.get('mime', 'image/jpeg')}, {max(1, len(im.get('data', '')) * 3 // 4 // 1024)}KB]"
                    for im in images
                ]
                text = (text + "\n" if text else "") + "\n".join(notes)
            msgs.append({
                "role": "tool",
                "tool_call_id": item["tool_call_id"],
                "content": text or "(empty)",
            })
    return msgs


def to_anthropic_messages(history: list[dict[str, Any]]) -> list[dict[str, Any]]:
    msgs: list[dict[str, Any]] = []
    i = 0
    while i < len(history):
        item = history[i]
        role = item["role"]
        if role == "user":
            msgs.append({"role": "user", "content": item.get("text", "")})
            i += 1
        elif role == "assistant":
            blocks: list[dict[str, Any]] = []
            if item.get("text"):
                blocks.append({"type": "text", "text": item["text"]})
            for tc in item.get("tool_calls") or []:
                args = tc.get("arguments")
                blocks.append({
                    "type": "tool_use",
                    "id": tc["id"],
                    "name": tc["name"],
                    "input": args if isinstance(args, dict) else {},
                })
            msgs.append({"role": "assistant", "content": blocks or [{"type": "text", "text": ""}]})
            i += 1
        elif role == "tool":
            tool_blocks: list[dict[str, Any]] = []
            while i < len(history) and history[i]["role"] == "tool":
                t = history[i]
                text = t.get("text", "")
                images = t.get("images") or []
                if images:
                    content_blocks: list[dict[str, Any]] = []
                    if text:
                        content_blocks.append({"type": "text", "text": text})
                    for im in images:
                        content_blocks.append({
                            "type": "image",
                            "source": {
                                "type": "base64",
                                "media_type": im.get("mime", "image/jpeg"),
                                "data": im.get("data", ""),
                            },
                        })
                    block_content: Any = content_blocks
                else:
                    block_content = text or "(empty)"
                block: dict[str, Any] = {
                    "type": "tool_result",
                    "tool_use_id": t["tool_call_id"],
                    "content": block_content,
                }
                if t.get("is_error"):
                    block["is_error"] = True
                tool_blocks.append(block)
                i += 1
            msgs.append({"role": "user", "content": tool_blocks})
        else:
            i += 1
    return msgs


def _parse_args(raw: Any) -> dict[str, Any]:
    if isinstance(raw, dict):
        return raw
    if isinstance(raw, str):
        raw = raw.strip()
        if not raw:
            return {}
        try:
            parsed = json.loads(raw)
            return parsed if isinstance(parsed, dict) else {"value": parsed}
        except json.JSONDecodeError:
            return {}
    return {}


def parse_openai_response(data: dict[str, Any]) -> tuple[str, list[dict[str, Any]]]:
    choices = data.get("choices") or []
    if not choices:
        raise RuntimeError(f"LLM returned no choices: {json.dumps(data)[:300]}")
    msg = choices[0].get("message") or {}
    text = msg.get("content") or ""
    tool_calls: list[dict[str, Any]] = []
    for idx, tc in enumerate(msg.get("tool_calls") or []):
        fn = tc.get("function") or {}
        tool_calls.append({
            "id": tc.get("id") or f"call_{idx}",
            "name": fn.get("name", ""),
            "arguments": _parse_args(fn.get("arguments")),
        })
    return text, tool_calls


def parse_anthropic_response(data: dict[str, Any]) -> tuple[str, list[dict[str, Any]]]:
    text_parts: list[str] = []
    tool_calls: list[dict[str, Any]] = []
    for block in data.get("content") or []:
        btype = block.get("type")
        if btype == "text":
            text_parts.append(block.get("text", ""))
        elif btype == "tool_use":
            tool_calls.append({
                "id": block.get("id") or f"toolu_{len(tool_calls)}",
                "name": block.get("name", ""),
                "arguments": _parse_args(block.get("input")),
            })
    return "\n".join(text_parts), tool_calls


def _http_post_json(
    url: str,
    headers: dict[str, str],
    payload: dict[str, Any],
    timeout: int = 120,
    max_retries: int = 2,
) -> dict[str, Any]:
    body = json.dumps(payload).encode("utf-8")
    req_headers = {"Content-Type": "application/json", "User-Agent": "nai-ci-runner/1.0", **headers}

    for attempt in range(max_retries + 1):
        req = urllib.request.Request(url, data=body, headers=req_headers, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                return json.loads(resp.read().decode("utf-8"))
        except urllib.error.HTTPError as err:
            err_body = ""
            try:
                err_body = err.read().decode("utf-8", errors="replace")[:500]
            except Exception:
                pass
            if err.code in (429, 500, 502, 503, 504) and attempt < max_retries:
                time.sleep(2 * (attempt + 1))
                continue
            raise RuntimeError(f"LLM API HTTP {err.code}: {err_body}") from err
        except (urllib.error.URLError, TimeoutError, OSError) as err:
            if attempt < max_retries:
                time.sleep(2 * (attempt + 1))
                continue
            raise RuntimeError(f"LLM API request failed: {err}") from err
    raise RuntimeError("LLM API request exhausted retries")


def call_llm(
    provider: ProviderConfig,
    system_prompt: str,
    history: list[dict[str, Any]],
    mcp_tools: list[dict[str, Any]],
    timeout: int = 120,
) -> tuple[str, list[dict[str, Any]]]:
    if provider.protocol == "anthropic":
        payload = {
            "model": provider.model,
            "max_tokens": 4096,
            "temperature": 0.0,
            "system": system_prompt,
            "messages": to_anthropic_messages(history),
            "tools": to_anthropic_tools(mcp_tools),
        }
        headers = {
            "x-api-key": provider.api_key,
            "anthropic-version": ANTHROPIC_VERSION,
        }
        data = _http_post_json(provider.base_url, headers, payload, timeout=timeout)
        return parse_anthropic_response(data)

    payload = {
        "model": provider.model,
        "temperature": 0.0,
        "messages": to_openai_messages(system_prompt, history),
        "tools": to_openai_tools(mcp_tools),
    }
    headers = {"Authorization": f"Bearer {provider.api_key}"}
    data = _http_post_json(provider.base_url, headers, payload, timeout=timeout)
    return parse_openai_response(data)


def build_verdict(
    raw_args: dict[str, Any],
    provider_name: str,
    model: str,
    turns: int,
    duration_sec: float,
) -> dict[str, Any]:
    raw_status = str(raw_args.get("status", "FAIL")).strip().upper()
    summary = str(raw_args.get("summary", "")).strip() or "No summary provided."
    raw_checks = raw_args.get("checks")
    checks: list[dict[str, Any]] = []
    if isinstance(raw_checks, list):
        for c in raw_checks:
            if not isinstance(c, dict):
                continue
            checks.append({
                "name": str(c.get("name", "check")).strip() or "check",
                "passed": bool(c.get("passed", False)),
                "detail": str(c.get("detail", "")).strip(),
            })

    status = "PASS" if raw_status == "PASS" else "FAIL"
    if status == "PASS" and any(not c["passed"] for c in checks):
        status = "FAIL"
        summary = f"{summary} (downgraded to FAIL because one or more checks did not pass)"

    return {
        "status": status,
        "summary": summary,
        "checks": checks,
        "provider": provider_name,
        "model": model,
        "turns": turns,
        "duration_sec": round(duration_sec, 1),
    }


def _md_cell(text: str) -> str:
    return text.replace("|", "\\|").replace("\r\n", " ").replace("\n", " ").strip()


def format_verdict_md(verdict: dict[str, Any]) -> str:
    badge = "✅ PASS" if verdict.get("status") == "PASS" else "❌ FAIL"
    lines = [
        f"## nai CI Verdict: {badge}",
        "",
        f"**Summary:** {verdict.get('summary', '')}",
        "",
    ]
    checks = verdict.get("checks") or []
    if checks:
        lines.append("| Check | Status | Detail |")
        lines.append("| :--- | :---: | :--- |")
        for c in checks:
            c_status = "✅ PASS" if c.get("passed") else "❌ FAIL"
            lines.append(f"| {_md_cell(str(c.get('name', '')))} | {c_status} | {_md_cell(str(c.get('detail', '')))} |")
        lines.append("")

    lines.append(
        f"<sub>Provider: `{verdict.get('provider', 'unknown')}` · "
        f"Model: `{verdict.get('model', 'unknown')}` · "
        f"Turns: `{verdict.get('turns', 0)}` · "
        f"Duration: `{verdict.get('duration_sec', 0)}s`</sub>"
    )
    return "\n".join(lines) + "\n"


def write_verdict_files(out_dir: str, verdict: dict[str, Any]) -> None:
    if not out_dir:
        return
    os.makedirs(out_dir, exist_ok=True)
    with open(os.path.join(out_dir, "verdict.json"), "w", encoding="utf-8") as f:
        json.dump(verdict, f, indent=2)
        f.write("\n")
    with open(os.path.join(out_dir, "verdict.md"), "w", encoding="utf-8") as f:
        f.write(format_verdict_md(verdict))


class MCPClient:
    """Minimal stdio JSON-RPC 2.0 client for `nai mcp`."""

    def __init__(self, command: str, args: list[str], env: dict[str, str] | None = None):
        self._rid = 0
        self._proc = subprocess.Popen(
            [command, *args],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            env=env,
        )

    def _call(self, method: str, params: dict[str, Any] | None = None) -> dict[str, Any]:
        assert self._proc.stdin is not None and self._proc.stdout is not None
        self._rid += 1
        req_id = self._rid
        payload = {"jsonrpc": "2.0", "id": req_id, "method": method, "params": params or {}}
        self._proc.stdin.write(json.dumps(payload) + "\n")
        self._proc.stdin.flush()

        while True:
            line = self._proc.stdout.readline()
            if not line:
                err_txt = ""
                if self._proc.stderr is not None:
                    try:
                        err_txt = self._proc.stderr.read()[:500]
                    except Exception:
                        pass
                raise EOFError(f"nai mcp exited unexpectedly (stderr: {err_txt.strip()})")
            line = line.strip()
            if not line:
                continue
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if obj.get("id") == req_id:
                if "error" in obj:
                    raise RuntimeError(f"MCP error on {method}: {obj['error']}")
                return obj.get("result") or {}

    def initialize(self) -> tuple[str, list[dict[str, Any]]]:
        assert self._proc.stdin is not None
        init = self._call(
            "initialize",
            {
                "protocolVersion": "2024-11-05",
                "capabilities": {},
                "clientInfo": {"name": "nai-ci-runner", "version": "1.0"},
            },
        )
        self._proc.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n")
        self._proc.stdin.flush()
        instructions = str(init.get("instructions") or "")
        tools_res = self._call("tools/list")
        return instructions, list(tools_res.get("tools") or [])

    def call_tool(self, name: str, arguments: dict[str, Any]) -> tuple[str, list[dict[str, str]], bool]:
        res = self._call("tools/call", {"name": name, "arguments": arguments})
        text_parts: list[str] = []
        images: list[dict[str, str]] = []
        for item in res.get("content") or []:
            itype = item.get("type")
            if itype == "text":
                text_parts.append(str(item.get("text", "")))
            elif itype == "image":
                images.append({
                    "mime": str(item.get("mimeType") or "image/jpeg"),
                    "data": str(item.get("data") or ""),
                })
        is_error = bool(res.get("isError", False))
        text = "\n".join(text_parts)
        if is_error and text and not text.startswith("ERROR:"):
            text = "ERROR: " + text
        return text, images, is_error

    def close(self) -> None:
        try:
            if self._proc.stdin:
                self._proc.stdin.close()
        except Exception:
            pass
        try:
            self._proc.terminate()
            self._proc.wait(timeout=5)
        except Exception:
            try:
                self._proc.kill()
            except Exception:
                pass


def load_mcp_server_config(mcp_config_path: str, server_name: str = "nai") -> tuple[str, list[str], dict[str, str] | None]:
    with open(mcp_config_path, "r", encoding="utf-8") as f:
        data = json.load(f)
    servers = data.get("mcpServers") or {}
    if not servers:
        raise ValueError(f"No mcpServers entries found in {mcp_config_path}")
    cfg = servers.get(server_name) or next(iter(servers.values()))
    cmd = cfg.get("command")
    if not cmd:
        raise ValueError(f"Missing 'command' in MCP config {mcp_config_path}")
    args = [str(a) for a in (cfg.get("args") or [])]
    extra_env = cfg.get("env")
    env = {**os.environ, **{str(k): str(v) for k, v in extra_env.items()}} if isinstance(extra_env, dict) else None
    return str(cmd), args, env


def run_agent_loop(
    mcp: MCPClient,
    provider: ProviderConfig,
    prompt: str,
    max_turns: int = 40,
    timeout: int = 120,
) -> dict[str, Any]:
    t_start = time.time()
    instructions, mcp_tools = mcp.initialize()
    system_prompt = (instructions + CI_SYSTEM_ADDENDUM).strip()
    all_tools = [*mcp_tools, REPORT_RESULT_TOOL]

    history: list[dict[str, Any]] = [{"role": "user", "text": prompt}]
    nudged = False
    turns_used = 0
    last_call_sig = ""
    repeat_count = 0

    for turn in range(1, max_turns + 1):
        turns_used = turn
        compacted = compact_history(history, current_turn=turn)
        text, tool_calls = call_llm(provider, system_prompt, compacted, all_tools, timeout=timeout)
        history.append({"role": "assistant", "text": text, "tool_calls": tool_calls})

        if not tool_calls:
            if not nudged and turn < max_turns:
                nudged = True
                history.append({
                    "role": "user",
                    "text": (
                        "You stopped without calling `report_result`. "
                        'Call `report_result(status="PASS"|"FAIL", summary="...", checks=[...])` now to finish.'
                    ),
                })
                continue
            return build_verdict(
                {
                    "status": "FAIL",
                    "summary": "Agent stopped without calling report_result.",
                    "checks": [],
                },
                provider.name,
                provider.model,
                turns_used,
                time.time() - t_start,
            )

        for tc in tool_calls:
            fn = tc["name"]
            args = tc.get("arguments") or {}
            short_args = json.dumps(args, ensure_ascii=False)[:140]
            print(f"[Turn {turn:02d} · {time.time() - t_start:5.1f}s] -> {fn}({short_args})", flush=True)

            if fn == "report_result":
                return build_verdict(args, provider.name, provider.model, turns_used, time.time() - t_start)

            tool_text, images, is_error = mcp.call_tool(fn, args)

            # Fail fast if agent triggers ask_human in CI mode
            if fn == "ask_human" and is_error:
                return build_verdict(
                    {
                        "status": "FAIL",
                        "summary": f"Blocked: agent requested human intervention via ask_human in CI mode ({tool_text[:200]}).",
                        "checks": [{"name": "unattended_ci", "passed": False, "detail": tool_text[:200]}],
                    },
                    provider.name,
                    provider.model,
                    turns_used,
                    time.time() - t_start,
                )

            # Guard against stuck identical tool-call loops (3+ identical consecutive calls)
            sig = f"{fn}:{json.dumps(args, sort_keys=True, ensure_ascii=False)}"
            if sig == last_call_sig:
                repeat_count += 1
            else:
                last_call_sig = sig
                repeat_count = 1
            if repeat_count >= 3:
                tool_text = (
                    (tool_text + "\n" if tool_text else "")
                    + f"[ci-runner warning: you repeated this exact {fn} call {repeat_count} times in a row. "
                    + 'Do NOT repeat it again — change strategy, inspect a different signal, or call report_result(status="FAIL", ...) if blocked.]'
                )

            history.append({
                "role": "tool",
                "tool_call_id": tc["id"],
                "name": fn,
                "text": tool_text,
                "images": images,
                "is_error": is_error,
                "turn": turn,
            })

    return build_verdict(
        {
            "status": "FAIL",
            "summary": f"Exceeded max_turns ({max_turns}) without calling report_result.",
            "checks": [],
        },
        provider.name,
        provider.model,
        turns_used,
        time.time() - t_start,
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Zero-dependency CI Mini-Harness for nai MCP.")
    parser.add_argument("--mcp-config", required=True, help="Path to nai-mcp.json")
    parser.add_argument("--server", default="nai", help="MCP server name in mcpServers (default: nai)")
    parser.add_argument("--prompt", default="", help="E2E test prompt (or set NAI_PROMPT env var)")
    parser.add_argument("--prompt-file", default="", help="Read E2E test prompt from file")
    parser.add_argument("--model", default="", help="Optional LLM model override")
    parser.add_argument("--base-url", default="", help="Optional LLM API base URL override")
    parser.add_argument("--max-turns", type=int, default=40, help="Maximum agent turns (default: 40)")
    parser.add_argument("--timeout", type=int, default=120, help="HTTP timeout per LLM call in seconds")
    parser.add_argument("--out-dir", default="", help="Output directory for verdict.json and verdict.md")
    args = parser.parse_args(argv)

    prompt = args.prompt
    if args.prompt_file:
        with open(args.prompt_file, "r", encoding="utf-8") as f:
            prompt = f.read()
    if not prompt.strip():
        prompt = os.environ.get("NAI_PROMPT", "")
    if not prompt.strip():
        print("ERROR: empty prompt (pass --prompt, --prompt-file, or set NAI_PROMPT)", file=sys.stderr)
        return 1

    t_start = time.time()
    provider_name = "unknown"
    model_name = args.model or "unknown"
    mcp: MCPClient | None = None

    try:
        provider = resolve_provider(model_override=args.model, base_url_override=args.base_url)
        provider_name = provider.name
        model_name = provider.model
        print(f"[nai-ci] provider={provider.name} protocol={provider.protocol} model={provider.model} max_turns={args.max_turns}", flush=True)

        cmd, cmd_args, cmd_env = load_mcp_server_config(args.mcp_config, args.server)
        mcp = MCPClient(cmd, cmd_args, env=cmd_env)
        verdict = run_agent_loop(mcp, provider, prompt.strip(), max_turns=args.max_turns, timeout=args.timeout)
    except Exception as exc:
        verdict = build_verdict(
            {"status": "FAIL", "summary": f"Runner error: {exc}", "checks": []},
            provider_name,
            model_name,
            0,
            time.time() - t_start,
        )
        print(f"[nai-ci] ERROR: {exc}", file=sys.stderr, flush=True)
    finally:
        if mcp is not None:
            mcp.close()

    write_verdict_files(args.out_dir, verdict)
    print("\n" + format_verdict_md(verdict), flush=True)
    return 0 if verdict["status"] == "PASS" else 1


if __name__ == "__main__":
    sys.exit(main())
