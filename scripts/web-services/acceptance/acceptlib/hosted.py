"""A service the Manager builds, starts and replaces, without the product around it.

Everything goes through pogo-web-check's /qa/host, which calls the Manager's own
methods (webservice/manager_builds.go): what is judged here is the host's half
of a deploy, whoever orders it later, the Agent or a page.
"""
from __future__ import annotations

import json
import threading
import time
import uuid
from dataclasses import dataclass, field
from typing import Any, Optional

from . import dock, samples, wire
from .qa import QA, service_containers
from .stack import REGISTRY
from .tarball import Tree

OVER = ("succeeded", "failed", "timed-out", "cancelled")


def why_not(qa: QA, profile: str = "", version: str = "") -> str:
    """Why this Manager cannot build and deploy; empty when it can."""
    from . import builds
    missing = builds.why_not(qa, "build", "artifact-launch", "loopback-network", profile=profile, version=version)
    if missing:
        return missing
    return "" if qa.has_host() else "主进程没有构建和换版（这一版的验收小程序是不带它的）"


@dataclass
class Service:
    """One service of a QA identity. With a unit it is a standing one, else a conversation's website."""

    qa: QA
    folder: str
    id: str = ""

    def spec(self, project: Tree, **more: Any) -> dict:
        manifest = samples.manifest(project)
        spec = {"name": self.folder, "project_root": self.folder, "profile": manifest["profile"], "version": manifest["version"], "start_argv": manifest["start"], "health_path": manifest["health"],
                "build": manifest.get("build"), "test": manifest.get("test"), "artifact": manifest.get("artifact"), "start_timeout_seconds": manifest.get("start_timeout_seconds", 60),
                "env": [{"name": e["name"], "value": e["value"]} for e in manifest.get("env", []) if not e.get("secret")], **more}
        return {name: value for name, value in spec.items() if value not in (None, [])}

    def deploy(self, project: Tree, test: bool = False, wait: float = 600, operation: str = "", **more: Any) -> dict:
        """Put the project into the workspace, order the deploy, and (by default) wait for the run to end."""
        self.qa.write(self.folder, project)
        order = {"operation_id": operation or "op-" + uuid.uuid4().hex[:20], "spec": self.spec(project, **more), **({"service_id": self.id} if self.id else {}), **({"test": True} if test else {})}
        run = self.qa.host("deploy", **order)
        self.id = run["service_id"]
        return self.over(run, wait) if wait else run

    def activate(self, result: dict, wait: float = 300, **more: Any) -> dict:
        run = self.qa.host("activate", operation_id="op-" + uuid.uuid4().hex[:20], service_id=self.id, artifact=result, **more)
        return self.over(run, wait) if wait else run

    def restart(self, wait: float = 180) -> dict:
        """Restart the version that runs, as it is."""
        self.qa.host("execute", action="restart", operation_id="op-" + uuid.uuid4().hex[:20], service_id=self.id)
        return self.settled(wait)

    def run(self, build_id: str) -> dict:
        return self.qa.host("run", build_id=build_id)

    def over(self, run: dict, seconds: float = 600) -> dict:
        deadline = time.monotonic() + seconds
        while run["state"] not in OVER and time.monotonic() < deadline:
            time.sleep(0.25)
            run = self.run(run["build_id"])
        return run

    def runs(self) -> list[dict]:
        return self.qa.host("runs", service_id=self.id)

    def output(self, run: dict, kind: str = "build") -> str:
        """What the steps of one kind printed, read by cursor."""
        text = ""
        for index, step in enumerate(run["steps"]):
            if step["kind"] != kind or step["state"] in ("pending", "skipped"):
                continue
            cursor = ""
            for _ in range(200):
                page = self.qa.host("run-logs", build_id=run["build_id"], step=index, cursor=cursor, limit_bytes=65536)
                text += page["text"]
                if not page["text"] or page["next_cursor"] == cursor:
                    break
                cursor = page["next_cursor"]
        return text

    def status(self) -> dict:
        return self.qa.status(self.id)

    def settled(self, seconds: float = 180) -> dict:
        return self.qa.wait(self.id, seconds=seconds)

    def address(self) -> str:
        return self.qa.open(self.id)

    def container(self) -> dict:
        """The running container of the service, {} when there is none."""
        rows = service_containers(self.qa.stack, self.id)
        return rows[0] if rows else {}

    def data_volume(self) -> list[str]:
        return [m["Name"] for m in self.container().get("Mounts", []) if m["Destination"] == "/data"]

    def history(self, generation: int) -> dict:
        """What the Manager keeps of an earlier generation, from its own state (no interface shows it)."""
        dock.guard(self.qa.stack.host)
        for file in ("services.json", "registry.json"):
            text = dock.run("exec", self.qa.stack.host, "cat", f"{REGISTRY}/{file}", check=False).stdout
            if text:
                record = (json.loads(text).get("history") or {}).get(self.id, {}).get(str(generation))
                if record:
                    return record
        return {}

    def remove(self) -> None:
        if self.id:
            self.qa.delete_service(self.id)
            self.id = ""


def why(run: dict) -> str:
    """Everything worth printing about a run that did not succeed."""
    error = run.get("error") or {}
    return f"{run['state']} {error.get('code', '')} {error.get('message', '')} {error.get('details') or ''} {run.get('excerpt', '')[-300:]}".strip()


@dataclass
class Watch:
    """Asks an address again and again, to tell how long it did not answer."""

    url: str
    path: str = "/health"
    every: float = 0.1
    down: list[tuple[float, float]] = field(default_factory=list)
    asked: int = 0

    def __enter__(self) -> "Watch":
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._go, daemon=True)
        self._thread.start()
        return self

    def __exit__(self, *_: Any) -> None:
        self._stop.set()
        self._thread.join(30)

    def _go(self) -> None:
        since: Optional[float] = None
        while not self._stop.is_set():
            # A busy machine answers late; that is not the service being down.
            ok = wire.call("GET", self.url.rstrip("/") + self.path, timeout=20)[0] == 200
            now, self.asked = time.monotonic(), self.asked + 1
            if not ok and since is None:
                since = now
            if ok and since is not None:
                self.down.append((since, now))
                since = None
            self._stop.wait(self.every)
        if since is not None:
            self.down.append((since, time.monotonic()))

    @property
    def seconds(self) -> float:
        return sum(end - begin for begin, end in self.down)

    def down_between(self, begin: float, end: float) -> float:
        return sum(max(0.0, min(end, b) - max(begin, a)) for a, b in self.down)
