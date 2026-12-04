"""Stub OpenAI-compatible server for the host-http gates
(docs/superpowers/specs/2026-12-04-sandbox-host-http-design.md §5).

    python3 scripts/sandbox/host_http_stub.py PORT [--delay SECONDS] [--log FILE]

/v1/models lists one model; /v1/chat/completions streams an SSE answer
("stub says hi") when stream=true, else returns it whole. --delay holds the
first byte of every completion that long. Every request is logged with its
Host and Authorization headers.
"""
import json
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

port = int(sys.argv[1])
delay = float(sys.argv[sys.argv.index("--delay") + 1]) if "--delay" in sys.argv else 0.0
logf = sys.argv[sys.argv.index("--log") + 1] if "--log" in sys.argv else None


def log(msg):
    line = time.strftime("%H:%M:%S ") + msg
    print(line, flush=True)
    if logf:
        with open(logf, "a") as f:
            f.write(line + "\n")


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def _json(self, code, obj):
        b = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        log(f"GET {self.path} host={self.headers.get('Host')} auth={self.headers.get('Authorization')}")
        if self.path.startswith("/v1/models"):
            return self._json(200, {"object": "list", "data": [{"id": "stub-model", "object": "model", "owned_by": "stub"}]})
        self._json(404, {"error": "not found"})

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n) if n else b""
        log(f"POST {self.path} host={self.headers.get('Host')} auth={self.headers.get('Authorization')} bytes={len(body)}")
        if not self.path.startswith("/v1/chat/completions"):
            return self._json(404, {"error": "not found"})
        try:
            req = json.loads(body or b"{}")
        except ValueError:
            req = {}
        if delay:
            log(f"holding the first byte {delay}s")
            time.sleep(delay)
        text = "stub says hi"
        if not req.get("stream"):
            return self._json(200, {"id": "c1", "object": "chat.completion", "created": int(time.time()), "model": "stub-model",
                                    "choices": [{"index": 0, "message": {"role": "assistant", "content": text}, "finish_reason": "stop"}],
                                    "usage": {"prompt_tokens": 1, "completion_tokens": 3, "total_tokens": 4}})
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "close")
        self.end_headers()
        base = {"id": "c1", "object": "chat.completion.chunk", "created": int(time.time()), "model": "stub-model"}
        chunks = [{"index": 0, "delta": {"role": "assistant", "content": ""}, "finish_reason": None}]
        chunks += [{"index": 0, "delta": {"content": w}, "finish_reason": None} for w in ("stub ", "says ", "hi")]
        chunks += [{"index": 0, "delta": {}, "finish_reason": "stop"}]
        for c in chunks:
            self.wfile.write(b"data: " + json.dumps({**base, "choices": [c]}).encode() + b"\n\n")
            self.wfile.flush()
            time.sleep(0.05)
        self.wfile.write(b"data: " + json.dumps({**base, "choices": [], "usage": {"prompt_tokens": 1, "completion_tokens": 3, "total_tokens": 4}}).encode() + b"\n\n")
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()
        self.close_connection = True

    def log_message(self, *a):
        pass


ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
