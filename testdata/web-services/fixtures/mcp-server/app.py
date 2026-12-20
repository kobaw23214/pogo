"""A standard-library MCP server to run as a website (C1 to C5).

POST /mcp and /mcp/events speak streamable HTTP. Tools: echo, slow (answers
only after the given seconds, headers included), headers (what reached us).
Events are kept in the data directory, so a restart replays instead of losing
them; POST /emit adds some, GET /emitted lists what was ever emitted.
"""
import hashlib
import json
import os
import threading
import time
import uuid
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

VERSION = "1"
EVENTS_VERSION = "2026-07-28"
EVENTS_EXTENSION = "io.modelcontextprotocol/events"
SUBSCRIPTION = "io.modelcontextprotocol/subscriptionId"
EVENT = "note.added"
LOG = os.path.join(os.environ.get("POGO_DATA_DIR", "data"), "events.jsonl")
HEARTBEAT_MS = 3000

TOOLS = [
    {"name": "echo", "description": "Returns the text it was given.", "inputSchema": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]}},
    {"name": "slow", "description": "Answers after the given number of seconds.", "inputSchema": {"type": "object", "properties": {"seconds": {"type": "number"}}, "required": ["seconds"]}},
    {"name": "headers", "description": "Reports which request headers reached the service.", "inputSchema": {"type": "object", "properties": {}}},
]

sessions = set()
changed = threading.Condition()


def events():
    try:
        with open(LOG, encoding="utf-8") as file:
            return [json.loads(row) for row in file if row.strip()]
    except FileNotFoundError:
        return []


def emit(count, text):
    with changed:
        at = len(events())
        with open(LOG, "a", encoding="utf-8") as file:
            for step in range(count):
                file.write(json.dumps({"eventId": f"evt-{at + step + 1}", "name": EVENT, "timestamp": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
                                       "data": {"text": text, "number": at + step + 1}}) + "\n")
            file.flush()
            os.fsync(file.fileno())
        changed.notify_all()
    return [f"evt-{at + step + 1}" for step in range(count)]


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def send(self, value, status=200, headers=None):
        data = b"" if value is None else json.dumps(value, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        for name, content in (headers or {}).items():
            self.send_header(name, content)
        self.end_headers()
        self.wfile.write(data)

    def body(self):
        return json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")

    def do_GET(self):
        path = self.path.split("?")[0]
        if path == "/health":
            self.send({"status": "ok", "version": VERSION})
        elif path == "/emitted":
            self.send({"events": [row["eventId"] for row in events()]})
        elif path in ("/mcp", "/mcp/events"):
            # No general listening stream: the client then simply does without one.
            self.send({"error": "no stream"}, 405, {"Allow": "POST, DELETE"})
        else:
            self.send({"error": "not found"}, 404)

    def do_DELETE(self):
        sessions.discard(self.headers.get("Mcp-Session-Id", ""))
        self.send(None, 204)

    def do_POST(self):
        path = self.path.split("?")[0]
        if path == "/emit":
            wanted = self.body()
            return self.send({"emitted": emit(int(wanted.get("count", 1)), str(wanted.get("text", "")))})
        if path not in ("/mcp", "/mcp/events"):
            return self.send({"error": "not found"}, 404)
        request = self.body()
        method, ident, params = request.get("method", ""), request.get("id"), request.get("params") or {}
        print("mcp", method, "session" if self.headers.get("Mcp-Session-Id") else "-", flush=True)

        def result(value, headers=None):
            self.send({"jsonrpc": "2.0", "id": ident, "result": value}, headers=headers)

        def failure(code, message, status=200):
            self.send({"jsonrpc": "2.0", "id": ident, "error": {"code": code, "message": message}}, status)

        if method == "server/discover":
            return result({"resultType": "complete", "supportedVersions": [EVENTS_VERSION],
                           "capabilities": {"tools": {}, "extensions": {EVENTS_EXTENSION: {}}}, "serverInfo": {"name": "accept-mcp", "version": VERSION}})
        if method == "events/list":
            return result({"resultType": "complete", "events": [{
                "name": EVENT, "description": "A note was added.", "delivery": ["push"],
                "inputSchema": {"type": "object", "properties": {}},
                "payloadSchema": {"type": "object", "required": ["text", "number"], "properties": {"text": {"type": "string"}, "number": {"type": "integer"}}}}]})
        if method == "events/stream":
            return self.stream(ident, params)
        if method == "initialize":
            session = uuid.uuid4().hex
            sessions.add(session)
            return result({"protocolVersion": params.get("protocolVersion") if params.get("protocolVersion") in ("2025-06-18", "2025-11-25") else "2025-06-18",
                           "capabilities": {"tools": {}}, "serverInfo": {"name": "accept-mcp", "version": VERSION}}, {"Mcp-Session-Id": session})
        if method.startswith("notifications/"):
            return self.send(None, 202)
        if method == "ping":
            return result({})
        # The session of a server that has restarted is gone; the client must start a new one.
        session = self.headers.get("Mcp-Session-Id", "")
        stateless = self.headers.get("MCP-Protocol-Version", "") >= EVENTS_VERSION
        if not stateless and session not in sessions:
            return failure(-32001, "unknown session", 404 if session else 400)
        if method == "tools/list":
            return result({"resultType": "complete", "tools": TOOLS} if stateless else {"tools": TOOLS})
        if method == "tools/call":
            return result(self.call(params.get("name"), params.get("arguments") or {}, stateless))
        return failure(-32601, "unknown method")

    def call(self, name, arguments, stateless):
        if name == "echo":
            text = str(arguments.get("text", ""))
        elif name == "slow":
            time.sleep(min(float(arguments.get("seconds", 0)), 900))
            text = f"answered after {arguments.get('seconds')} seconds"
        elif name == "headers":
            seen = {key.lower(): value for key, value in self.headers.items()}
            report = {key: seen.get(key, "") for key in ("mcp-session-id", "mcp-protocol-version", "last-event-id", "accept", "cookie", "x-forwarded-for")}
            report["authorization-sha256"] = hashlib.sha256(seen["authorization"].encode()).hexdigest() if seen.get("authorization") else ""
            text = json.dumps(report)
        else:
            return {"content": [{"type": "text", "text": "unknown tool"}], "isError": True, **({"resultType": "complete"} if stateless else {})}
        return {"content": [{"type": "text", "text": text}], **({"resultType": "complete"} if stateless else {})}

    def stream(self, ident, params):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Connection", "close")
        self.end_headers()
        self.close_connection = True

        def frame(kind, content):
            content["_meta"] = {SUBSCRIPTION: ident}
            data = json.dumps({"jsonrpc": "2.0", "method": f"notifications/events/{kind}", "params": content}, ensure_ascii=False)
            self.wfile.write(f"event: message\ndata: {data}\n\n".encode())
            self.wfile.flush()

        # The cursor is how many events the client has already committed.
        cursor = params.get("cursor")
        at = len(events()) if cursor is None else int(cursor or 0)
        try:
            frame("active", {"heartbeatMs": HEARTBEAT_MS, "cursor": str(at)})
            while True:
                with changed:
                    rows = events()[at:]
                    if not rows:
                        changed.wait(HEARTBEAT_MS / 2000)
                        rows = events()[at:]
                for row in rows:
                    at += 1
                    frame("event", {**row, "cursor": str(at)})
                if not rows:
                    frame("heartbeat", {"cursor": str(at)})
        except (BrokenPipeError, ConnectionResetError, OSError):
            pass

    def log_message(self, *_):
        pass


if __name__ == "__main__":
    os.makedirs(os.path.dirname(LOG) or ".", exist_ok=True)
    ThreadingHTTPServer((os.environ.get("HOST", "0.0.0.0"), int(os.environ.get("PORT", "8080"))), Handler).serve_forever()
