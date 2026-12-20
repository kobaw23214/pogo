"""Talking to the core stack: the web_service tool, the runner's wire contract, the gateway.

Everything goes through pogo-web-check on the stack's own port; the runner's
token never leaves that container.
"""
from __future__ import annotations

import hashlib
import json
import re
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from typing import Any, Optional, Union

from . import dock, wire
from .stack import Stack
from .tarball import Tree


class Failed(RuntimeError):
    """The platform answered with an error. code is empty when it gave none."""

    def __init__(self, code: str, message: str, status: int = 0, details: Optional[dict] = None) -> None:
        super().__init__(f"{code or status or 'error'}: {message}")
        self.code, self.message, self.status, self.details = code, message, status, details or {}


def _error(status: int, value: Any) -> Failed:
    error = value.get("error") if isinstance(value, dict) else value
    if isinstance(error, dict):
        return Failed(error.get("code", ""), error.get("message", ""), status, error.get("details"))
    text = str(error).strip()
    return Failed("", text[:500] or f"HTTP {status}", status)


@dataclass
class QA:
    stack: Stack
    owner: str = "isolated-qa-owner"
    session: str = "isolated-qa-session"
    unit: str = ""

    @classmethod
    def fresh(cls, stack: Stack, label: str, owner: str = "") -> "QA":
        """An identity nothing else has used: a deleted session can never be used again."""
        return cls(stack, owner or f"{label}-owner", f"{label}-{uuid.uuid4().hex[:8]}")

    # ---- transport ----

    def _headers(self) -> dict[str, str]:
        headers = {"Authorization": "Bearer " + self.stack.tokens["qa"], "X-QA-Owner": self.owner, "X-QA-Session": self.session}
        if self.unit:
            headers["X-QA-Unit"] = self.unit
        return headers

    def call(self, path: str, body: Any = None, method: str = "POST", timeout: float = 60, kind: str = "") -> tuple[int, Any]:
        headers = self._headers()
        if kind:
            headers["Content-Type"] = kind
        status, data, _ = wire.call(method, self.stack.origin + path, body, headers, timeout)
        return status, wire.decode(data) if data else None

    def _ask(self, path: str, body: Any = None, timeout: float = 60) -> Any:
        status, value = self.call(path, body, timeout=timeout)
        if status != 200:
            raise _error(status, value)
        return value

    # ---- the tool ----

    def tool(self, action: str, **arguments: Any) -> Any:
        if action not in ("list", "status", "logs", "builds") and "operation_id" not in arguments:
            arguments["operation_id"] = "op-" + uuid.uuid4().hex[:20]
        return self._ask("/qa/execute", {"action": action, **arguments})

    def host(self, what: str, **arguments: Any) -> Any:
        """Something the Manager does that the tool does not: deploy, activate, build, run, runs, run-logs, cancel, results, hold, execute."""
        return self._ask("/qa/host/" + what, arguments)

    def has_host(self) -> bool:
        return self.call("/qa/host/execute", {"action": "list"})[0] == 200

    def describe(self) -> dict:
        return self._ask("/qa/tool")

    def settings(self, change: Optional[dict] = None) -> dict:
        return self._ask("/qa/settings", change)

    def delete_session(self) -> None:
        self._ask("/qa/delete-session", {}, timeout=120)

    def delete_service(self, service_id: str) -> None:
        self._ask("/qa/delete-service", {"service_id": service_id}, timeout=120)

    def write(self, project: str, tree: Tree) -> None:
        """Put a project into this scope's workspace, replacing what was there."""
        where = self.describe()["workspace"]
        dock.guard(self.stack.host)
        dock.run("exec", self.stack.host, "rm", "-rf", f"{where}/{project}")
        dock.put_archive(self.stack.host, where, Tree().add(tree, project).tar(root=False))

    def services(self) -> list[dict]:
        return self.tool("list")["services"]

    def status(self, service_id: str) -> dict:
        return self.tool("status", service_id=service_id)

    def wait(self, service_id: str, states: tuple = ("ready",), seconds: float = 90, operation: bool = True) -> dict:
        """Until the service is in one of the states, and (by default) its last operation is over."""
        last: dict = {}

        def settled():
            nonlocal last
            last = self.status(service_id)
            if last["state"] in states and not (operation and last.get("operation_status") in ("accepted", "running")):
                return last
            if last["state"] in ("failed", "stopped", "expired", "interrupted") and last["state"] not in states and last.get("operation_status") not in ("accepted", "running"):
                return last
            return None

        dock.wait_for(settled, seconds, 0.3)
        return last

    def open(self, service_id: str) -> str:
        return self.tool("open", service_id=service_id)["preview_url"]

    def logs(self, service_id: str, **more: Any) -> str:
        text, cursor = "", ""
        for _ in range(200):
            page = self.tool("logs", service_id=service_id, limit_bytes=65536, **({"cursor": cursor} if cursor else {}), **more)
            text += page["text"]
            if not page["text"] or page["next_cursor"] == cursor:
                break
            cursor = page["next_cursor"]
        return text

    # ---- the runner's wire contract ----

    def runner(self, action: str, body: Any = None, method: str = "POST", timeout: float = 130, kind: str = "") -> Any:
        status, value = self.call("/qa/runner/" + action, {} if body is None else body, method, timeout, kind)
        if status == 200 and isinstance(value, dict) and not value.get("error"):
            return value.get("result")
        raise _error(status, value)

    def runner_capabilities(self) -> Optional[dict]:
        """None when the runner has no such action (an older runner answers 404)."""
        try:
            return self.runner("capabilities")
        except Failed as error:
            if error.status == 404:
                return None
            raise

    def gateway(self, action: str, record: Optional[dict] = None, grant_id: str = "") -> Any:
        body: dict[str, Any] = {}
        if record is not None:
            body["record"] = record
        if grant_id:
            body["grant_id"] = grant_id
        return self._ask("/qa/gateway/" + action, body)

    def gateway_capabilities(self) -> Optional[dict]:
        try:
            return self.gateway("capabilities")
        except Failed as error:
            if error.code in ("NOT_FOUND", "INVALID_REQUEST"):
                return None
            raise


# ---- addresses ----

def fetcher(url: str, timeout: float = 15):
    """fetch(path, method, body) → (status, text) on a website's address."""
    base = url.rstrip("/")

    def fetch(path: str, method: str = "GET", body: Union[str, dict] = "") -> tuple[int, str]:
        headers = {"Content-Type": "application/json"} if body else {}
        status, data, _ = wire.call(method, base + path, body or None, headers, timeout)
        return status, data.decode("utf-8", "replace")

    return fetch


# ---- a record the Manager does not hold ----

def now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


@dataclass
class Direct:
    """One website started on the runner and published on the gateway without the Manager.

    This judges the runner and the gateway by the contract alone, before (and
    independently of) the host's own orchestration.
    """

    qa: QA
    spec: dict
    runtime: dict = field(default_factory=lambda: {"internal_port": 8080, "cpus": 1, "memory_mib": 512})
    artifact: Optional[dict] = None
    secrets: Optional[dict] = None
    archive: Optional[bytes] = None
    unit: str = ""
    record: dict = field(default_factory=dict)

    def __post_init__(self) -> None:
        digest = hashlib.sha256(json.dumps(self.spec, sort_keys=True).encode()).hexdigest()
        self.record = {
            "schema_version": 1, "service_id": "ws_" + uuid.uuid4().hex, "owner": self.qa.owner, "session": f"unit:{self.unit}" if self.unit else self.qa.session,
            "installation": self.qa.stack.installation, "spec": self.spec, "display_name": self.spec.get("name", "direct"), "lease_id": "lease_" + uuid.uuid4().hex,
            "runtime": self.runtime, "spec_digest": digest, "source_digest": hashlib.sha256(self.archive or b"").hexdigest(), "generation": 1, "revision": 1,
            "state": "preparing", "created_at": now(), "updated_at": now(), "instance": {"id": "", "network_id": "", "upstream": ""},
            "lease_expires_at": (datetime.now(timezone.utc) + timedelta(hours=2)).isoformat().replace("+00:00", "Z"),
        }
        if self.artifact:
            self.record["artifact"] = self.artifact
        if self.unit:
            self.record["unit"] = self.unit

    @property
    def base(self) -> str:
        r = self.record
        return self.qa.stack.site_prefix + "-" + hashlib.sha256("\0".join((r["installation"], r["owner"], r["session"], r["service_id"])).encode()).hexdigest()[:20]

    @property
    def container(self) -> str:
        return f"{self.base}-g{self.record['generation']}"

    @property
    def network(self) -> str:
        return self.container + "-net"

    @property
    def data_volume(self) -> str:
        return self.base + "-data"

    def start(self) -> dict:
        import base64
        launch: dict[str, Any] = {"record": self.record, "archive": base64.b64encode(self.archive).decode() if self.archive else None}
        if self.secrets:
            launch["secrets"] = self.secrets
        self.record["instance"] = self.qa.runner("start", {"record": self.record, "launch": launch})
        return self.record["instance"]

    def publish(self, seconds: float = 60) -> str:
        """Wait for the health check through the gateway, then return the website's address."""
        self.record.update(state="starting", revision=self.record["revision"] + 1)
        self.qa.gateway("apply", self.record)

        def healthy():
            try:
                seen = self.qa.gateway("probe", self.record)
            except Failed as error:
                self.last = error
                return None
            return 200 <= seen["upstream_status"] < 300 and 200 <= seen["gateway_status"] < 300

        self.last: Optional[Failed] = None
        if not dock.wait_for(healthy, seconds, 0.3):
            raise self.last or Failed("HEALTH_CHECK_FAILED", "没有在规定时间里通过健康检查")
        self.record.update(state="ready", revision=self.record["revision"] + 1)
        self.qa.gateway("apply", self.record)
        return self.qa.gateway("open", {**self.record, "operation_id": "op-" + uuid.uuid4().hex[:16]})["preview_url"]

    def next_generation(self) -> None:
        self.record.update(generation=self.record["generation"] + 1, revision=self.record["revision"] + 1, state="preparing",
                           instance={"id": "", "network_id": "", "upstream": ""}, updated_at=now())

    def inspect(self) -> dict:
        return self.qa.runner("inspect", {"record": self.record})

    def logs(self) -> str:
        text, cursor = "", ""
        for _ in range(200):
            page = self.qa.runner("logs", {"record": self.record, "cursor": cursor, "limit": 65536})
            text += page["text"]
            if not page["text"] or page["next_cursor"] == cursor:
                break
            cursor = page["next_cursor"]
        return text

    def stop(self) -> None:
        try:
            self.qa.gateway("revoke", {**self.record, "revision": self.record["revision"] + 1})
        except Failed:
            pass
        self.qa.runner("stop", {"record": self.record})

    def remove(self) -> None:
        for action in ("stop", "delete-data"):
            try:
                if action == "stop":
                    self.stop()
                else:
                    self.qa.runner("delete-data", {"record": self.record})
            except Failed:
                pass


# ---- what the Manager started ----

def service_containers(stack: Stack, service_id: str, running: bool = True) -> list[dict]:
    """The containers a service runs in, by its id: not the runner's own small ones (meters, initializers, builds)."""
    rows = []
    for name in dock.own_containers():
        if re.fullmatch(re.escape(stack.site_prefix) + r"-[0-9a-f]{20}-g\d+", name):
            row = dock.container(name)
            if row and (row["Config"].get("Labels") or {}).get("pogo.web.service") == service_id and (row["State"]["Running"] or not running):
                rows.append(row)
    return rows


def site_container(qa: QA, service: dict) -> str:
    """The container the runner gives this service, by its own naming rule."""
    session = f"unit:{qa.unit}" if qa.unit else qa.session
    base = hashlib.sha256("\0".join((qa.stack.installation, qa.owner, session, service["service_id"])).encode()).hexdigest()[:20]
    return f"{qa.stack.site_prefix}-{base}-g{service['generation']}"
