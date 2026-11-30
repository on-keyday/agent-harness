#!/usr/bin/env python3
"""Deterministic neutral stream adapter for disposable authorization tests."""
import json
import os
from pathlib import Path
import sys


def send(kind, payload):
    print(json.dumps({"v": 1, "kind": kind, kind: payload}), flush=True)


if "--protocol-version" in sys.argv:
    print(1)
    raise SystemExit

log = Path("authz-stream-" + os.environ["HARNESS_TASK_ID"] + ".jsonl")
send("hello", {"protocol": 1, "vendor": "authz-fixture",
               "capabilities": ["approvals", "user_turns", "interrupt"]})
send("event", {"kind": "text", "text": "stream-initial-marker"})
send("request", {"id": "approval-1", "tool": "test-tool", "input": {}})
send("request", {"id": "question-1", "tool": "test-question", "input": {},
                 "questions": [{"question": "Choose", "header": "choice",
                                "options": [{"label": "yes"}, {"label": "no"}]}]})
for line in sys.stdin:
    msg = json.loads(line)
    with log.open("a") as f:
        f.write(json.dumps(msg) + "\n")
    if msg["kind"] == "response":
        send("resolved", {"id": msg["response"]["id"], "behavior": "allow"})
    send("event", {"kind": "text", "text": "stream-received-" + msg["kind"]})
    if msg["kind"] == "finish":
        break
send("exit", {"code": 0})
