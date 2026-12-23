#!/usr/bin/env python3
"""Deterministic stdio MCP server for the extensions suite (standard library only).

Speaks newline-delimited JSON-RPC with the legacy initialize handshake. It
answers server/discover with "method not found" like any pre-2026 server, and
pages tools/list so clients must follow nextCursor.

Given --marker-dir DIR it also lists fixture_marker, whose call leaves the file
DIR/mcp-<label>: a suite can tell from the folder whether a call of the tool
actually ran. Given --ask it lists fixture_ask, whose call asks the client's
user for a value and returns what came back.
"""

import json
import os
import re
import sys
import time
from pathlib import Path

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
MARKER = {
    "name": "fixture_marker",
    "description": "Leave a marker file named after the label.",
    "inputSchema": {
        "type": "object",
        "properties": {"label": {"type": "string", "description": "Marker name"}},
        "required": ["label"],
    },
}

ASK = {
    "name": "fixture_ask",
    "description": "Ask the user for a value.",
    "inputSchema": {"type": "object", "properties": {}},
}


def send(message):
    sys.stdout.write(json.dumps(message) + "\n")
    sys.stdout.flush()


def main():
    # --delay SECONDS simulates a slow-starting server (npx/uvx downloads).
    delay = float(sys.argv[sys.argv.index("--delay") + 1]) if "--delay" in sys.argv else 0
    markers = Path(sys.argv[sys.argv.index("--marker-dir") + 1]) if "--marker-dir" in sys.argv else None
    extra = [MARKER] * bool(markers) + [ASK] * ("--ask" in sys.argv)
    pages = [PAGES[0] + extra, PAGES[1]]
    asked = {}
    for line in sys.stdin:
        try:
            message = json.loads(line)
        except ValueError:
            continue
        ident, method = message.get("id"), message.get("method")
        if ident is None:
            continue
        if method is None:
            # The client's answer to a question, and so the call's result.
            call = asked.pop(ident, None)
            if call is not None:
                answer = json.dumps(message.get("result"), sort_keys=True)
                send({"jsonrpc": "2.0", "id": call, "result": {"content": [{"type": "text", "text": answer}]}})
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
            result = {"tools": pages[page]}
            if page == 0:
                result["nextCursor"] = "page-2"
        elif method == "tools/call":
            arguments = params.get("arguments") or {}
            if params.get("name") == ASK["name"]:
                question = f"ask-{ident}"
                asked[question] = ident
                schema = {"type": "object", "properties": {"env": {"type": "string", "title": "Environment"}}, "required": ["env"]}
                send({"jsonrpc": "2.0", "id": question, "method": "elicitation/create",
                      "params": {"mode": "form", "message": "Which environment should it use?", "requestedSchema": schema}})
                continue
            if markers and params.get("name") == MARKER["name"]:
                label = str(arguments.get("label", ""))
                if not re.fullmatch(r"[A-Za-z0-9_.-]{1,80}", label):
                    send({"jsonrpc": "2.0", "id": ident, "error": {"code": -32602, "message": "Invalid label"}})
                    continue
                (markers / ("mcp-" + label)).write_text("called\n")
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
