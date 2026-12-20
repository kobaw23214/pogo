"""The product's own API: /api/web-units (web/web_units.go, webunit/view.go) and conversations.

What the product does not serve yet (a unit's builds, requests for a new version,
delivery packages, outside addresses) is asked for as the design has it (4.4), and
read with pick(), which knows the likely names; when it is there, the names go here.
"""
from __future__ import annotations

import http.client
import io
import json
import socket
import threading
import time
import urllib.parse
import uuid
import zipfile
from dataclasses import dataclass
from typing import Any, Optional

from . import dock, samples, wire
from .qa import Failed, service_containers
from .report import STUB, Item, Stop
from .stack import Stack
from .tarball import Tree

NOT_THERE = "主进程还没有 /api/web-units（404），服务单元、服务包这些还没有做"
NO_ROUTE = "没有这个接口"

# What a unit's state comes to rest in; before that something is under way.
SETTLED = ("ready", "stopped", "failed", "interrupted", "expired")


def pick(value: Any, *names: str, default: Any = None) -> Any:
    """The first of the names found in a JSON object, or in the objects right inside it."""
    if not isinstance(value, dict):
        return default
    for name in names:
        if value.get(name) not in (None, ""):
            return value[name]
    for inner in value.values():
        if isinstance(inner, dict):
            for name in names:
                if inner.get(name) not in (None, ""):
                    return inner[name]
    return default


def zip_of(tree: Tree) -> bytes:
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w", zipfile.ZIP_DEFLATED) as archive:
        for path in tree.ordered():
            data, executable = tree.files[path]
            info = zipfile.ZipInfo(path, time.localtime()[:6])
            info.compress_type = zipfile.ZIP_DEFLATED
            info.external_attr = (0o100755 if executable else 0o100644) << 16
            archive.writestr(info, data)
    return buffer.getvalue()


def unzip(data: bytes) -> Tree:
    tree = Tree()
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        for info in archive.infolist():
            if not info.is_dir():
                tree.files[info.filename] = (archive.read(info), bool((info.external_attr >> 16) & 0o111))
    return tree


def unzipped(data: bytes) -> bytes:
    """Everything in an exported package as one run of bytes, names included, archives inside it opened too."""
    parts = []
    for path, (content, _) in unzip(data).files.items():
        parts.append(path.encode())
        parts.append(content)
        if path.endswith((".jar", ".zip", ".whl")):
            try:
                parts.append(unzipped(content))
            except (zipfile.BadZipFile, RuntimeError, NotImplementedError):
                pass
    return b"\n".join(parts)


@dataclass
class Running:
    ok: bool
    why: str = ""
    unit: Optional[dict] = None


class Client:
    def __init__(self, stack: Stack, account: str = "bob", label: str = "accept") -> None:
        self.stack, self.account, self.label = stack, account, label
        self._agent = ""
        self.units: list[str] = []

    # ---- transport ----

    def api(self, method: str, path: str, body: Any = None, kind: str = "", timeout: float = 120) -> tuple[int, Any]:
        headers = {"Authorization": "Bearer " + self.stack.tokens["accounts"][self.account]}
        if kind:
            headers["Content-Type"] = kind
        status, data, _ = wire.call(method, self.stack.origin + path, body, headers, timeout)
        return status, wire.decode(data) if data else None

    def raw(self, method: str, path: str, timeout: float = 300) -> tuple[int, bytes]:
        headers = {"Authorization": "Bearer " + self.stack.tokens["accounts"][self.account]}
        status, data, _ = wire.call(method, self.stack.origin + path, None, headers, timeout)
        return status, data

    def ask(self, method: str, path: str, body: Any = None, kind: str = "", timeout: float = 120) -> Any:
        status, value = self.api(method, path, body, kind, timeout)
        if status in (200, 201, 202, 204):
            return value
        if no_route(status, value):
            raise Failed("", f"{NO_ROUTE}：{method} {path.split('?')[0]}", 404)
        if not isinstance(value, dict):
            raise Failed("", str(value)[:500], status)
        raise Failed(str(value.get("code") or ""), str(value.get("error") or value)[:500], status, value.get("details") or value)

    def has(self) -> bool:
        return not no_route(*self.api("GET", f"/api/web-units?agent={self.agent()}"))

    # ---- an Agent and its conversations ----

    def agent(self) -> str:
        """An Agent of this account's own that may use the web service tool."""
        if not self._agent:
            made = self.ask("POST", "/api/manage/agents", {
                "name": f"验收 {self.label}", "description": "验收用，用完即删", "instructions": "照消息里的脚本做。", "model": "accept-model", "models": ["accept-model"],
                "status": "ready", "color": "indigo", "icon": "spark", "category": "general", "tools": ["web_service", "write", "edit", "read"], "starters": []})
            self._agent = made["id"]
        return self._agent

    def conversation(self) -> "Conversation":
        return Conversation(self)

    def _delete_agent(self, agent: str) -> None:
        credential = self.stack.tokens["agent_delete"]
        status, _ = self.api("DELETE", f"/api/manage/agents/{agent}", {"credential": credential})
        if status not in (200, 202, 204, 404):
            # Never include a response that might echo the submitted credential.
            raise Failed("", f"删除验收 Agent 失败（HTTP {status}）", status)

    def cleanup(self) -> None:
        for unit in self.units:
            for path in (f"/api/web-units/{unit}/stop", ""):
                try:
                    if path:
                        self.api("POST", path, {})
                    else:
                        self.api("DELETE", f"/api/web-units/{unit}")
                except Failed:
                    pass
        if self._agent:
            status, listed = self.api("GET", f"/api/apps/{self._agent}/sessions")
            rows = listed if isinstance(listed, list) else pick(listed, "sessions", "items", default=[]) or []
            for row in rows:
                identifier = pick(row, "id", "session_id")
                if identifier:
                    self.api("DELETE", f"/api/sessions/{identifier}")
            self._delete_agent(self._agent)

    # ---- units ----

    def list(self) -> list[dict]:
        return self.ask("GET", f"/api/web-units?agent={self.agent()}")["units"]

    def get(self, unit: str) -> dict:
        return self.ask("GET", f"/api/web-units/{unit}")

    def check_zip(self, data: bytes, form: bool = False, unit: str = "") -> tuple[int, Any]:
        """Send a package, as the whole body or the way a page's form does; whatever the check answers, unchanged."""
        path, kind = f"/api/web-units/import?agent={self.agent()}" + (f"&unit={unit}" if unit else ""), "application/zip"
        if form:
            boundary = "accept" + uuid.uuid4().hex
            data = (f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="package.zip"\r\nContent-Type: application/zip\r\n\r\n').encode() + data + f"\r\n--{boundary}--\r\n".encode()
            kind = f"multipart/form-data; boundary={boundary}"
        return self.api("POST", path, data, kind, 300)

    def check_project(self, tree: Tree, form: bool = False) -> dict:
        status, value = self.check_zip(zip_of(tree), form)
        if status != 200:
            raise Failed(str(pick(value, "code", default="")), str(pick(value, "error", default=value))[:500], status, pick(value, "details"))
        return value

    def confirm(self, checked: dict, mode: str, name: str, start: bool, health: str = "") -> dict:
        body: dict[str, Any] = {"mode": mode, "name": name, "start": start}
        if health:
            body["health"] = health
        made = self.ask("POST", f"/api/web-units/import/{checked['token']}/confirm", body)
        if made.get("start_error"):
            self.units.append(made["id"])
            raise Failed(made["start_error"].get("code", ""), f"导入了，没有启动：{made['start_error'].get('message', '')}")
        return made

    def discard(self, checked: dict) -> None:
        self.api("DELETE", f"/api/web-units/import/{checked['token']}")

    def import_project(self, tree: Tree, name: str, start: bool = True) -> str:
        health = samples.manifest(tree).get("health", "") if "pogo-web.json" in tree.files else ""
        unit = self.confirm(self.check_project(tree), "new", name, start, health)["id"]
        self.units.append(unit)
        return unit

    def state(self, unit: str) -> str:
        return self.get(unit)["state"]

    def wait_settled(self, unit: str, seconds: float = 300) -> dict:
        """Until nothing is under way: no version being built or put into use, nothing starting or stopping."""
        deadline = time.monotonic() + seconds
        while True:
            value = self.get(unit)
            if not value.get("busy") and not value.get("activation") and value["state"] in SETTLED or time.monotonic() > deadline:
                return value
            time.sleep(0.5)

    def wait_running(self, unit: str, seconds: float = 300) -> Running:
        value = self.wait_settled(unit, seconds)
        if value["state"] == "ready" and not value.get("activation"):
            return Running(True, "", value)
        failure = value.get("last_error") or value.get("failure") or {}
        return Running(False, f"状态 {value['state']} {value.get('phase', '')} {failure.get('code', '')} {failure.get('message', '')}".strip()[:300], value)

    def address(self, unit: str) -> str:
        return self.action(unit, "open")["preview_url"]

    def action(self, unit: str, action: str) -> Any:
        return self.ask("POST", f"/api/web-units/{unit}/{action}", {})

    def container(self, unit: str) -> dict:
        """The running container of a unit, found by its service id among the stack's own sites."""
        service = self.get(unit)["service_id"]
        rows = service_containers(self.stack, service)
        if not rows:
            raise Failed("", f"找不到单元 {unit} 正在跑的容器（service_id {service or '没有给'}）")
        return rows[0]

    # ---- configuration ----

    def config(self, unit: str) -> dict:
        return self.ask("GET", f"/api/web-units/{unit}/config")

    def configure(self, unit: str, change: dict) -> dict:
        return self.ask("PATCH", f"/api/web-units/{unit}/config", change)

    def set_secret(self, unit: str, name: str, value: str) -> Any:
        return self.ask("PUT", f"/api/web-units/{unit}/secrets/{name}", {"value": value})

    # ---- versions ----

    def versions(self, unit: str) -> list[dict]:
        return self.ask("GET", f"/api/web-units/{unit}/versions")["versions"]

    def current_version(self, unit: str) -> int:
        return self.get(unit)["current_version"]

    def new_version(self, unit: str, tree: Tree, note: str) -> int:
        """Change the source outside and bring it back: the export's origin mark makes it an update."""
        changed = tree.copy()
        changed.files[".pogo/origin.json"] = unzip(self.export(unit, "source")).files[".pogo/origin.json"]
        checked = self.check_project(changed)
        if checked["mode"] != "update":
            raise Failed("", f"带着来源标记的包没有被认作更新：{checked['mode']} {checked.get('warnings')}")
        return self.confirm(checked, "update", "", False)["version"]

    def edit(self, unit: str, base: int, note: str, files: dict[str, str], deleted: tuple = ()) -> dict:
        """Store changed files as the next version, the way the panel does."""
        return self.ask("POST", f"/api/web-units/{unit}/versions", {"base": base, "note": note, "files": [{"path": p, "content": t} for p, t in files.items()], "deleted": list(deleted)})

    def activate(self, unit: str, number: int) -> Any:
        return self.ask("POST", f"/api/web-units/{unit}/versions/{number}/activate", {})

    def version(self, unit: str, number: int) -> dict:
        return self.ask("GET", f"/api/web-units/{unit}/versions/{number}")

    def outcome(self, unit: str, number: int) -> dict:
        """How putting a version into use last went: state, error, build_id, excerpt, restored."""
        return self.version(unit, number).get("outcome") or {}

    def build_log(self, unit: str, build_id: str) -> str:
        """Everything a build's steps printed, page by page."""
        build, text = self.ask("GET", f"/api/web-units/{unit}/builds/{build_id}"), ""
        for step, row in enumerate(build.get("steps") or []):
            if row.get("kind") not in ("build", "test") or row.get("state") in ("pending", "skipped"):
                continue
            cursor = ""
            for _ in range(100):
                page = self.ask("GET", f"/api/web-units/{unit}/builds/{build_id}/logs?step={step}&cursor={cursor}")
                text += page["text"]
                if not page["text"] or page["next_cursor"] == cursor:
                    break
                cursor = page["next_cursor"]
        return text

    def diff(self, unit: str, number: int, base: int) -> Any:
        return self.ask("GET", f"/api/web-units/{unit}/versions/{number}/diff?base={base}")

    # ---- the rest ----

    def requests(self, unit: str) -> list[dict]:
        return self.ask("GET", f"/api/web-units/{unit}/requests")["requests"]

    def decide(self, unit: str, request: str, accept: bool, reason: str = "") -> Any:
        return self.ask("POST", f"/api/web-units/{unit}/requests/{request}/{'accept' if accept else 'decline'}", {"reason": reason} if reason else {})

    def logs(self, unit: str) -> str:
        text, cursor = "", ""
        for _ in range(100):
            page = self.ask("GET", f"/api/web-units/{unit}/logs?start=current&cursor={cursor}")
            text += page.get("text", "")
            if not page.get("text") or page.get("next_cursor") == cursor:
                break
            cursor = page["next_cursor"]
        return text

    def export(self, unit: str, kind: str, version: Optional[int] = None) -> bytes:
        path = f"/api/web-units/{unit}/export?kind={kind}" + (f"&version={version}" if version else "")
        status, data = self.raw("GET", path)
        if status != 200:
            raise Failed("", f"导出没有成功：{status} {data[:200].decode(errors='replace')}", status)
        return data

    def keep(self, session: str, service: str) -> str:
        unit = self.ask("POST", f"/api/sessions/{session}/web-services/{service}/keep", {})["id"]
        self.units.append(unit)
        return unit


class Conversation:
    """One conversation with the scripted model."""

    def __init__(self, client: Client) -> None:
        self.client = client
        made = client.ask("POST", f"/api/apps/{client.agent()}/sessions", {"approval_mode": "auto"})
        self.id = made["id"]
        self.last = ""

    def send(self, steps: list[dict], text: str = "请照做：") -> str:
        self.last = "s" + uuid.uuid4().hex[:10]
        self.client.ask("POST", f"/api/sessions/{self.id}/messages", {"prompt": f"{text}ACCEPT-ID {self.last} ACCEPT-SCRIPT {json.dumps(steps, ensure_ascii=False)}"})
        return self.last

    def brief(self) -> dict:
        return (self.client.ask("GET", f"/api/sessions/runs?ids={self.id}").get("runs") or {}).get(self.id) or {}

    def wait(self, seconds: float = 180) -> dict:
        """Until the run is over or it stops to ask the person."""
        dock.wait_for(lambda: self.results() or self.brief().get("active"), 5, 0.2)
        dock.wait_for(lambda: not self.brief().get("active") or self.brief().get("gates"), seconds, 0.4)
        return self.brief()

    def gate(self) -> Optional[dict]:
        gates = self.brief().get("gates") or []
        return gates[0] if gates else None

    def decide(self, gate: str, allow: bool) -> Any:
        return self.client.ask("POST", f"/api/sessions/{self.id}/control", {"action": "gate_decide", "gate_id": gate, "allow": allow})

    def results(self, script: str = "") -> list[str]:
        """The tool results the model was shown, in order, as text."""
        found: dict[int, str] = {}
        for line in dock.logs(self.client.stack.p + "model", 4000).splitlines():
            try:
                row = json.loads(line)
            except ValueError:
                continue
            if isinstance(row, dict) and row.get("script") == (script or self.last) and "number" in row:
                found[row["number"]] = row["text"]
        return [found[n] for n in sorted(found)]

    def missing(self) -> list[str]:
        """Tools the script wanted and the conversation did not have."""
        rows = []
        for line in dock.logs(self.client.stack.p + "model", 4000).splitlines():
            if '"missing_tool"' in line and self.last in line:
                rows.append(json.loads(line)["missing_tool"])
        return rows

    def delete(self) -> None:
        self.client.api("DELETE", f"/api/sessions/{self.id}")


class Stream:
    """A conversation's event stream, read in the background."""

    def __init__(self, client: Client, session: str) -> None:
        self.client, self.session = client, session
        self.events: list[dict] = []
        self.status = 0
        self.opened = threading.Event()
        parts = urllib.parse.urlsplit(client.stack.origin)
        self._connection = http.client.HTTPConnection(parts.hostname, parts.port, timeout=600)
        self._thread = threading.Thread(target=self._run, daemon=True)

    def start(self) -> "Stream":
        self._thread.start()
        self.opened.wait(15)
        return self

    def stop(self) -> None:
        try:
            self._connection.sock.shutdown(socket.SHUT_RDWR)
        except (AttributeError, OSError):
            pass
        self._thread.join(5)

    def of(self, kind: str) -> list[dict]:
        return [event for event in list(self.events) if event.get("type") == kind]

    def _run(self) -> None:
        connection = self._connection
        try:
            connection.request("GET", f"/api/sessions/{self.session}/stream", headers={"Authorization": "Bearer " + self.client.stack.tokens["accounts"][self.client.account]})
            response = connection.getresponse()
            self.status = response.status
            self.opened.set()
            while line := response.readline():
                if line.startswith(b"data:"):
                    try:
                        value = json.loads(line[5:])
                    except ValueError:
                        continue
                    if isinstance(value, dict):
                        self.events.append(value)
        except (OSError, http.client.HTTPException):
            pass
        finally:
            connection.close()


def result_json(text: str) -> dict:
    """The JSON object inside a tool result, whatever notes the platform put around it."""
    start = text.find("{")
    if start < 0:
        return {}
    try:
        return json.JSONDecoder().raw_decode(text[start:])[0]
    except ValueError:
        return {}


def no_route(status: int, value: Any) -> bool:
    """Whether the program has no such route at all, rather than nothing behind it."""
    return status == 405 or status == 404 and "page not found" in str(value)


def account_client(stack: Stack, account: str, label: str) -> Client:
    """A client of one account; nothing is asked of the product yet."""
    if STUB:
        from .stub_product import StubClient
        return StubClient(stack, account, label)
    return Client(stack, account, label)


def client(item: Item, stack: Stack, label: str, account: str = "bob", gate: bool = True) -> Client:
    """A product client for one item. With gate, the item's product half stops here while the API is missing."""
    made = account_client(stack, account, label)
    if gate:
        item.cleanup(made.cleanup)
        if not made.has():
            item.check("产品的接口在", False, NOT_THERE, "产品")
            raise Stop()
    return made


# ---- what an Agent does to a service (docs/design/web-services.md 3.7; the parameters are tools/web_service.go's) ----

SWAP_CARD = "web-service-swap"  # the confirmation a proposal stops at, in every approval mode


def service_of(made: Client, unit: str) -> str:
    """A unit's website record: what status, logs and restart take. The actions on its source take the unit."""
    return made.get(unit)["service_id"]


def folder_of(made: Client, unit: str) -> str:
    """The workspace folder checkout fills: the service's own name."""
    return made.get(unit)["slot_name"]


def agent_cannot(made: Client) -> str:
    """Why an Agent cannot change a service's source yet; empty when it can. Only an Agent with a service on it can: ask once there is one."""
    if STUB:
        return ""
    talk = made.conversation()
    missing = []
    for action, more in (("checkout", {}), ("build", {"project_root": "nowhere"}), ("test", {"project_root": "nowhere"}), ("propose", {"project_root": "nowhere", "message": "nothing"})):
        talk.send([tool_step(action, "wu_" + "0" * 24, **more)])
        talk.wait(60)
        said = " ".join(talk.results())
        if not said or "unknown web_service action" in said or "CONFIRMATION_UNAVAILABLE" in said or talk.missing():
            missing.append(action)
    return "工具 web_service 还没有这些动作：" + "、".join(missing) if missing else ""


def tool_step(action: str, service: str, **more: Any) -> dict:
    return {"tool": "web_service", "args": {"action": action, "service_id": service, **({} if action in ("builds", "status", "list") else {"operation_id": f"{action}-{uuid.uuid4().hex[:8]}"}), **more}}


def change_steps(made: Client, unit: str, file: str, text: str, note: str, test: bool = True) -> list[dict]:
    """checkout, change one file, build, test, propose."""
    folder = folder_of(made, unit)
    steps = [tool_step("checkout", unit), {"tool": "write", "args": {"path": f"{folder}/{file}", "content": text}}, tool_step("build", unit, project_root=folder)]
    if test:
        steps.append(tool_step("test", unit, project_root=folder))
    return steps + [tool_step("propose", unit, project_root=folder, message=note)]
