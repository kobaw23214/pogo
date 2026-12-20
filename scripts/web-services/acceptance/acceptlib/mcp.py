"""A small MCP client for judging the MCP fixture and the path to it."""
from __future__ import annotations

import http.client
import json
import threading
import time
import urllib.parse
from dataclasses import dataclass, field
from typing import Optional

from . import wire

EVENTS_VERSION = "2026-07-28"


@dataclass
class Client:
    base: str
    headers: dict[str, str] = field(default_factory=dict)
    session: str = ""
    number: int = 0

    def call(self, method: str, params: Optional[dict] = None, timeout: float = 30) -> tuple[int, dict]:
        self.number += 1
        headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream", **self.headers}
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        status, data, answered = wire.call("POST", self.base.rstrip("/") + "/mcp", {"jsonrpc": "2.0", "id": self.number, "method": method, "params": params or {}}, headers, timeout)
        if answered.get("mcp-session-id"):
            self.session = answered["mcp-session-id"]
        value = wire.decode(data)
        return status, value if isinstance(value, dict) else {"text": value}

    def start(self) -> bool:
        status, value = self.call("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "accept", "version": "1"}})
        return status == 200 and "result" in value

    def tool(self, name: str, arguments: Optional[dict] = None, timeout: float = 30) -> tuple[int, str]:
        status, value = self.call("tools/call", {"name": name, "arguments": arguments or {}}, timeout)
        content = ((value.get("result") or {}).get("content") or [{}])
        return status, content[0].get("text", "") if content else ""


class EventReader:
    """Follows events/stream from a cursor, reconnecting where it left off."""

    def __init__(self, base: str) -> None:
        self.base, self.cursor = base.rstrip("/"), "0"
        self.events: list[str] = []
        self.connections = 0
        self.heartbeats = 0
        self.stopped = threading.Event()
        self.thread = threading.Thread(target=self._run, daemon=True)

    def start(self) -> "EventReader":
        self.thread.start()
        return self

    def stop(self) -> None:
        self.stopped.set()
        self.thread.join(15)

    def _run(self) -> None:
        while not self.stopped.is_set():
            try:
                self._follow()
            except (OSError, http.client.HTTPException, ValueError):
                pass
            self.stopped.wait(0.5)

    def _follow(self) -> None:
        parts = urllib.parse.urlsplit(self.base + "/mcp/events")
        connection = http.client.HTTPConnection(parts.hostname, parts.port, timeout=12)
        ident = f"sub-{self.connections}"
        body = json.dumps({"jsonrpc": "2.0", "id": ident, "method": "events/stream", "params": {"name": "note.added", "cursor": self.cursor, "_meta": {"io.modelcontextprotocol/protocolVersion": EVENTS_VERSION}}})
        try:
            connection.request("POST", parts.path, body, {"Content-Type": "application/json", "Accept": "text/event-stream", "MCP-Protocol-Version": EVENTS_VERSION, "Mcp-Method": "events/stream"})
            response = connection.getresponse()
            if response.status != 200:
                return
            self.connections += 1
            while not self.stopped.is_set():
                line = response.readline()
                if not line:
                    return
                if not line.startswith(b"data: "):
                    continue
                frame = json.loads(line[6:])
                kind, params = frame["method"].rsplit("/", 1)[1], frame["params"]
                if kind == "event":
                    self.events.append(params["eventId"])
                elif kind == "heartbeat":
                    self.heartbeats += 1
                if params.get("cursor") is not None:
                    self.cursor = params["cursor"]
        finally:
            connection.close()

    def wait(self, count: int, seconds: float) -> bool:
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if len(self.events) >= count:
                return True
            time.sleep(0.2)
        return False


def emit(base: str, count: int, text: str = "") -> list[str]:
    status, data, _ = wire.call("POST", base.rstrip("/") + "/emit", {"count": count, "text": text}, timeout=10)
    return wire.decode(data)["emitted"] if status == 200 else []


def emitted(base: str) -> list[str]:
    status, data, _ = wire.call("GET", base.rstrip("/") + "/emitted", timeout=10)
    return wire.decode(data)["events"] if status == 200 else []
