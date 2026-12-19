#!/usr/bin/env python3
"""Unit tests for ci/runner.py (pure Python stdlib unittest)."""

from __future__ import annotations

import json
import os
import tempfile
import unittest
from unittest import mock

import runner


class FakeMCPClient:
    def __init__(self, instructions: str, tools: list[dict], responses: dict[str, tuple[str, list, bool]]):
        self.instructions = instructions
        self.tools = tools
        self.responses = responses
        self.calls: list[tuple[str, dict]] = []

    def initialize(self):
        return self.instructions, self.tools

    def call_tool(self, name: str, arguments: dict):
        self.calls.append((name, arguments))
        return self.responses.get(name, ("ok", [], False))

    def close(self):
        pass


class TestProviderResolution(unittest.TestCase):
    def test_auto_detect_all_providers(self):
        cases = [
            ({"DEEPSEEK_API_KEY": "k1"}, "deepseek", "openai", "deepseek-chat", "https://api.deepseek.com/chat/completions"),
            ({"OPENAI_API_KEY": "k2"}, "openai", "openai", "gpt-4.1-mini", "https://api.openai.com/v1/chat/completions"),
            (
                {"GEMINI_API_KEY": "k3"},
                "gemini",
                "openai",
                "gemini-2.5-flash",
                "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions",
            ),
            (
                {"OPENROUTER_API_KEY": "k4"},
                "openrouter",
                "openai",
                "anthropic/claude-sonnet-4",
                "https://openrouter.ai/api/v1/chat/completions",
            ),
            (
                {"ANTHROPIC_API_KEY": "k5"},
                "anthropic",
                "anthropic",
                "claude-sonnet-4-20250514",
                "https://api.anthropic.com/v1/messages",
            ),
        ]
        for env, name, proto, model, url in cases:
            with self.subTest(provider=name):
                cfg = runner.resolve_provider(env=env)
                self.assertEqual(cfg.name, name)
                self.assertEqual(cfg.protocol, proto)
                self.assertEqual(cfg.model, model)
                self.assertEqual(cfg.base_url, url)

    def test_custom_provider_takes_priority_and_normalizes_url(self):
        env = {
            "NAI_LLM_API_KEY": "custom-key",
            "NAI_LLM_BASE_URL": "http://localhost:11434/v1/",
            "NAI_LLM_MODEL": "qwen2.5:14b",
            "DEEPSEEK_API_KEY": "should-be-ignored",
        }
        cfg = runner.resolve_provider(env=env)
        self.assertEqual(cfg.name, "custom")
        self.assertEqual(cfg.protocol, "openai")
        self.assertEqual(cfg.base_url, "http://localhost:11434/v1/chat/completions")
        self.assertEqual(cfg.model, "qwen2.5:14b")

    def test_custom_provider_missing_url_or_model_raises(self):
        with self.assertRaises(ValueError):
            runner.resolve_provider(env={"NAI_LLM_API_KEY": "k"})
        with self.assertRaises(ValueError):
            runner.resolve_provider(env={"NAI_LLM_API_KEY": "k", "NAI_LLM_BASE_URL": "https://example.com/v1"})

    def test_overrides_and_anthropic_normalization(self):
        cfg = runner.resolve_provider(
            env={"ANTHROPIC_API_KEY": "k"},
            model_override="claude-opus-4-20250514",
            base_url_override="https://proxy.example.com/v1",
        )
        self.assertEqual(cfg.protocol, "anthropic")
        self.assertEqual(cfg.model, "claude-opus-4-20250514")
        self.assertEqual(cfg.base_url, "https://proxy.example.com/v1/messages")

    def test_missing_all_keys_raises(self):
        with self.assertRaises(ValueError):
            runner.resolve_provider(env={})


class TestSchemaAndMessageConversion(unittest.TestCase):
    def test_tool_schema_conversion_openai_and_anthropic(self):
        mcp_tools = [
            {"name": "pages", "description": "Manage tabs", "inputSchema": {"type": "object", "properties": {"action": {"type": "string"}}}},
            {"name": "screen", "description": "Take screenshot"},
        ]
        oa = runner.to_openai_tools(mcp_tools)
        self.assertEqual(len(oa), 2)
        self.assertEqual(oa[0]["type"], "function")
        self.assertEqual(oa[0]["function"]["name"], "pages")
        self.assertEqual(oa[1]["function"]["parameters"], {"type": "object", "properties": {}})

        an = runner.to_anthropic_tools(mcp_tools)
        self.assertEqual(len(an), 2)
        self.assertEqual(an[0]["name"], "pages")
        self.assertIn("input_schema", an[0])
        self.assertEqual(an[1]["input_schema"], {"type": "object", "properties": {}})

    def test_anthropic_groups_consecutive_tool_results_and_images(self):
        history = [
            {"role": "user", "text": "check site"},
            {
                "role": "assistant",
                "text": "checking",
                "tool_calls": [
                    {"id": "t1", "name": "pages", "arguments": {"action": "list"}},
                    {"id": "t2", "name": "screen", "arguments": {}},
                ],
            },
            {"role": "tool", "tool_call_id": "t1", "name": "pages", "text": "[0] https://example.com", "images": [], "is_error": False, "turn": 1},
            {"role": "tool", "tool_call_id": "t2", "name": "screen", "text": "", "images": [{"mime": "image/jpeg", "data": "QUJD"}], "is_error": False, "turn": 1},
        ]
        an_msgs = runner.to_anthropic_messages(history)
        self.assertEqual(len(an_msgs), 3)
        self.assertEqual(an_msgs[2]["role"], "user")
        self.assertEqual(len(an_msgs[2]["content"]), 2)
        self.assertEqual(an_msgs[2]["content"][0]["tool_use_id"], "t1")
        self.assertEqual(an_msgs[2]["content"][1]["content"][0]["type"], "image")

        oa_msgs = runner.to_openai_messages("sys", history)
        self.assertEqual(oa_msgs[0]["role"], "system")
        self.assertIn("[image captured: image/jpeg", oa_msgs[-1]["content"])

    def test_parse_openai_and_anthropic_responses(self):
        oa_text, oa_tcs = runner.parse_openai_response({
            "choices": [{
                "message": {
                    "content": "running",
                    "tool_calls": [{"id": "c1", "function": {"name": "snapshot", "arguments": '{"wait_ms": 1000}'}}],
                }
            }]
        })
        self.assertEqual(oa_text, "running")
        self.assertEqual(oa_tcs, [{"id": "c1", "name": "snapshot", "arguments": {"wait_ms": 1000}}])

        an_text, an_tcs = runner.parse_anthropic_response({
            "content": [
                {"type": "text", "text": "calling tool"},
                {"type": "tool_use", "id": "u1", "name": "report_result", "input": {"status": "PASS", "summary": "ok"}},
            ]
        })
        self.assertEqual(an_text, "calling tool")
        self.assertEqual(an_tcs[0]["name"], "report_result")
        self.assertEqual(an_tcs[0]["arguments"]["status"], "PASS")


class TestCompactionAndVerdict(unittest.TestCase):
    def test_compact_history_collapses_old_snapshots_and_truncates_large_output(self):
        big_snap = "button @e1 " * 40
        huge_log = "x" * 9500
        history = [
            {"role": "tool", "tool_call_id": "1", "name": "snapshot", "text": big_snap, "images": [], "turn": 1},
            {"role": "tool", "tool_call_id": "2", "name": "screen", "text": "", "images": [{"mime": "image/jpeg", "data": "AA=="}], "turn": 1},
            {"role": "tool", "tool_call_id": "3", "name": "snapshot", "text": big_snap, "images": [], "turn": 7},
            {"role": "tool", "tool_call_id": "4", "name": "shell", "text": huge_log, "images": [], "turn": 8},
        ]
        compacted = runner.compact_history(history, current_turn=9, keep_recent_turns=6, max_tool_chars=8192)
        self.assertEqual(compacted[0]["text"], "[earlier snapshot omitted for brevity]")
        self.assertEqual(compacted[1]["images"], [])
        self.assertEqual(compacted[1]["text"], "[earlier screenshot omitted for brevity]")
        self.assertEqual(compacted[2]["text"], big_snap)  # recent snapshot preserved
        self.assertTrue(compacted[3]["text"].endswith("\n...[truncated]"))
        self.assertLess(len(compacted[3]["text"]), 8250)

    def test_verdict_downgrades_pass_when_check_fails(self):
        v = runner.build_verdict(
            {
                "status": "PASS",
                "summary": "All good",
                "checks": [
                    {"name": "Render", "passed": True, "detail": "OK"},
                    {"name": "No 5xx", "passed": False, "detail": "Got 502 | gateway"},
                ],
            },
            provider_name="deepseek",
            model="deepseek-chat",
            turns=4,
            duration_sec=12.34,
        )
        self.assertEqual(v["status"], "FAIL")
        self.assertIn("downgraded to FAIL", v["summary"])
        md = runner.format_verdict_md(v)
        self.assertIn("❌ FAIL", md)
        self.assertIn("Got 502 \\| gateway", md)

    def test_write_verdict_files(self):
        v = runner.build_verdict({"status": "PASS", "summary": "Smoke passed", "checks": []}, "openai", "gpt-4.1-mini", 2, 3.5)
        with tempfile.TemporaryDirectory() as tmp:
            runner.write_verdict_files(tmp, v)
            with open(os.path.join(tmp, "verdict.json"), encoding="utf-8") as f:
                loaded = json.load(f)
            self.assertEqual(loaded["status"], "PASS")
            with open(os.path.join(tmp, "verdict.md"), encoding="utf-8") as f:
                md = f.read()
            self.assertIn("✅ PASS", md)


class TestAgentLoop(unittest.TestCase):
    def setUp(self):
        self.provider = runner.ProviderConfig("deepseek", "openai", "k", "https://api.deepseek.com/chat/completions", "deepseek-chat")

    def test_positive_pass_flow(self):
        mcp = FakeMCPClient(
            "guide",
            [{"name": "pages", "description": "tabs", "inputSchema": {"type": "object", "properties": {}}}],
            {"pages": ("[0] https://example.com", [], False)},
        )
        turns = [
            ("", [{"id": "c1", "name": "pages", "arguments": {"action": "list"}}]),
            (
                "",
                [{
                    "id": "c2",
                    "name": "report_result",
                    "arguments": {
                        "status": "PASS",
                        "summary": "Page loaded cleanly.",
                        "checks": [{"name": "load", "passed": True, "detail": "200 OK"}],
                    },
                }],
            ),
        ]
        with mock.patch.object(runner, "call_llm", side_effect=turns):
            verdict = runner.run_agent_loop(mcp, self.provider, "Verify page", max_turns=5)
        self.assertEqual(verdict["status"], "PASS")
        self.assertEqual(verdict["turns"], 2)
        self.assertEqual(mcp.calls, [("pages", {"action": "list"})])

    def test_negative_fail_flow(self):
        mcp = FakeMCPClient("guide", [], {})
        turns = [
            (
                "",
                [{
                    "id": "c1",
                    "name": "report_result",
                    "arguments": {
                        "status": "FAIL",
                        "summary": "Missing expected widget.",
                        "checks": [{"name": "widget", "passed": False, "detail": "Not found"}],
                    },
                }],
            )
        ]
        with mock.patch.object(runner, "call_llm", side_effect=turns):
            verdict = runner.run_agent_loop(mcp, self.provider, "Verify missing widget", max_turns=5)
        self.assertEqual(verdict["status"], "FAIL")

    def test_nudge_on_plain_text_stop(self):
        mcp = FakeMCPClient("guide", [], {})
        turns = [
            ("Everything looks good!", []),
            ("", [{"id": "c1", "name": "report_result", "arguments": {"status": "PASS", "summary": "Verified"}}]),
        ]
        with mock.patch.object(runner, "call_llm", side_effect=turns):
            verdict = runner.run_agent_loop(mcp, self.provider, "Verify", max_turns=5)
        self.assertEqual(verdict["status"], "PASS")
        self.assertEqual(verdict["turns"], 2)

    def test_ask_human_fails_fast(self):
        mcp = FakeMCPClient(
            "guide",
            [{"name": "ask_human", "description": "pause"}],
            {"ask_human": ("ERROR: CI mode active; ask_human disabled", [], True)},
        )
        turns = [("", [{"id": "c1", "name": "ask_human", "arguments": {"message": "need captcha"}}])]
        with mock.patch.object(runner, "call_llm", side_effect=turns):
            verdict = runner.run_agent_loop(mcp, self.provider, "Verify", max_turns=5)
        self.assertEqual(verdict["status"], "FAIL")
        self.assertIn("ask_human", verdict["summary"])

    def test_max_turns_exceeded_returns_fail(self):
        mcp = FakeMCPClient("guide", [{"name": "pages", "description": "tabs"}], {"pages": ("ok", [], False)})
        turns = [("", [{"id": f"c{i}", "name": "pages", "arguments": {"action": "list"}}]) for i in range(3)]
        with mock.patch.object(runner, "call_llm", side_effect=turns):
            verdict = runner.run_agent_loop(mcp, self.provider, "Verify", max_turns=3)
        self.assertEqual(verdict["status"], "FAIL")
        self.assertIn("Exceeded max_turns", verdict["summary"])

    def test_repeated_tool_call_injects_loop_warning(self):
        mcp = FakeMCPClient("guide", [{"name": "shell", "description": "run"}], {"shell": ("same output", [], False)})
        seen_histories = []

        def fake_call_llm(provider, system_prompt, history, tools, timeout=120):
            seen_histories.append(history)
            idx = len(seen_histories)
            if idx <= 3:
                return "", [{"id": f"c{idx}", "name": "shell", "arguments": {"cmd": "ls"}}]
            return "", [{"id": "c4", "name": "report_result", "arguments": {"status": "FAIL", "summary": "loop broken"}}]

        with mock.patch.object(runner, "call_llm", side_effect=fake_call_llm):
            verdict = runner.run_agent_loop(mcp, self.provider, "Verify", max_turns=5)
        self.assertEqual(verdict["status"], "FAIL")
        self.assertIn("repeated this exact shell call 3 times", seen_histories[3][-1]["text"])


if __name__ == "__main__":
    unittest.main()
