#!/usr/bin/env python3
"""Deterministic stdio MCP server for the extensions suite (standard library only).

Speaks newline-delimited JSON-RPC with the legacy initialize handshake. It
answers server/discover with "method not found" like any pre-2026 server, and
pages tools/list so clients must follow nextCursor.
"""

import json
import os
import sys
import time

PAGES = [
    [
        {
            "name": "fixture_echo",
            "title": "Echo",
            "description": "Return the given text unchanged.",
            "inputSchema": {
                "type": "object",
                "properties": {"text": {"type": "string", "description": "Text to return"}},
                "required": ["text"],
            },
        },
        {
            "name": "fixture_add",
            "description": "Add two numbers.",
            "inputSchema": {
                "type": "object",
                "properties": {"a": {"type": "number"}, "b": {"type": "number"}},
                "required": ["a", "b"],
            },
        },
    ],
    [
        {
            "name": "fixture_environment",
            "description": "Configured environment: "
            + ("token present" if os.environ.get("FIXTURE_TOKEN") else "token missing"),
            "inputSchema": {"type": "object", "properties": {}},
        }
    ],
]


def send(message):
    sys.stdout.write(json.dumps(message) + "\n")
    sys.stdout.flush()


def main():
    # --delay SECONDS simulates a slow-starting server (npx/uvx downloads).
    delay = float(sys.argv[sys.argv.index("--delay") + 1]) if "--delay" in sys.argv else 0
    for line in sys.stdin:
        try:
            message = json.loads(line)
        except ValueError:
            continue
        ident, method = message.get("id"), message.get("method")
        if ident is None:
            continue
        params = message.get("params") or {}
        if method == "initialize":
            time.sleep(delay)
            result = {
                "protocolVersion": params.get("protocolVersion", "2025-06-18"),
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "ez-fixture", "version": "1.0.0"},
            }
        elif method == "tools/list":
            page = 1 if params.get("cursor") == "page-2" else 0
            result = {"tools": PAGES[page]}
            if page == 0:
                result["nextCursor"] = "page-2"
        elif method == "tools/call":
            arguments = params.get("arguments") or {}
            result = {"content": [{"type": "text", "text": json.dumps(arguments, sort_keys=True)}]}
        elif method == "ping":
            result = {}
        elif method in ("resources/list", "prompts/list", "resources/templates/list"):
            key = {"resources/list": "resources", "prompts/list": "prompts"}.get(method, "resourceTemplates")
            result = {key: []}
        else:
            send({"jsonrpc": "2.0", "id": ident, "error": {"code": -32601, "message": "Method not found"}})
            continue
        send({"jsonrpc": "2.0", "id": ident, "result": result})


if __name__ == "__main__":
    main()
