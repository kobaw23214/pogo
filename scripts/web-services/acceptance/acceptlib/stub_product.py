"""A stand-in for /api/web-units and for an Agent, for trying the B scripts themselves.

ACCEPT_STUB=1 makes units.client() return this instead of the product's client.
Builds go to the stand-in builder (stub.py), running services to real containers
behind the real gateway of the core stack; units and versions are kept in memory.
Nothing here judges the platform: it is one reading of the design document, just
enough for the scripts to have something to pass against and to fail against.

ACCEPT_STUB_FAULT: accept-bad-zips, silent-refusal, drop-unit-with-session,
new-data-on-swap, no-rollback, swap-without-asking, ask-twice, hide-failing-test,
ignore-base, slow-rollback, wrong-sums, secret-in-export, restart-everything,
keep-renames, private-base.
"""
from __future__ import annotations

import hashlib
import io
import json
import re
import stat
import threading
import time
import uuid
import xml.etree.ElementTree as ElementTree
import zipfile
from dataclasses import dataclass, field
from typing import Any, Optional

from . import builds, dock, imagery, samples, stub, units
from .qa import Direct, Failed, QA, site_container
from .settings import env
from .tarball import Tree

FAULT = env("ACCEPT_STUB_FAULT")
SKIP = {"node_modules": "dependencies", "target": "build", ".venv": "dependencies", ".git": "vcs"}
LIMIT_FILES, LIMIT_BYTES = 20000, 1 << 30
MAX_MEMORY = 2048


class Refusal(Exception):
    """Why a package is not taken: the code, the file that is wrong (if it is one), the words."""

    def __init__(self, code: str, message: str, file: str = "") -> None:
        super().__init__(message)
        self.code, self.file = code, file


def unpack(data: bytes) -> tuple[Tree, dict[str, str]]:
    """A package as a tree, and what is left out with the reason."""
    if FAULT == "accept-bad-zips":
        try:
            return Tree({k: v for k, v in units.unzip(data).files.items() if len(v[0]) < 1 << 20}), {}
        except Exception:
            return Tree().write("app.py", "x"), {}
    tree, skipped, total = Tree(), {}, 0
    try:
        archive = zipfile.ZipFile(io.BytesIO(data))
        entries = archive.infolist()
    except zipfile.BadZipFile:
        raise Refusal("NOT_A_ZIP", "打不开这个 zip")
    if not entries:
        raise Refusal("PACKAGE_EMPTY", "zip 是空的")
    if len(entries) > LIMIT_FILES:
        raise Refusal("TOO_MANY_FILES", f"文件太多：{len(entries)} 个，最多 {LIMIT_FILES} 个")
    for info in entries:
        name, mode = info.filename, info.external_attr >> 16
        parts = re.split(r"[/\\]", name)
        if name.startswith(("/", "\\")) or re.match(r"^[A-Za-z]:", name):
            raise Refusal("PATH_ABSOLUTE", "绝对路径", name)
        if ".." in parts or "\\" in name or any(ord(c) < 32 for c in name):
            raise Refusal("PATH_INVALID", "不能这样写的路径", name)
        left_out = next((p for p in parts if p in SKIP), "")
        if left_out:
            skipped["/".join(parts[: parts.index(left_out) + 1])] = SKIP[left_out]
            continue
        if mode and not stat.S_ISREG(mode) and not stat.S_ISDIR(mode):
            raise Refusal("LINK", "不收链接和特殊文件", name)
        if info.is_dir():
            continue
        if name in tree.files:
            raise Refusal("PATH_TWICE", "同一个名字出现了两次", name)
        content = bytearray()
        try:
            with archive.open(info) as stream:
                for block in iter(lambda: stream.read(1 << 20), b""):
                    content += block
                    total += len(block)
                    if total > LIMIT_BYTES:
                        raise Refusal("UNPACKED_TOO_LARGE", "解开以后太大，超过 1 GB", name)
        except zipfile.BadZipFile:
            raise Refusal("CONTENT_DAMAGED", "内容和目录写的不一样", name)
        tree.files[name] = (bytes(content), bool(mode & 0o111))
    return tree, skipped


VERSIONS = {"java-web": "17", "go-web": "1.26", "node-web": "24", "python-web": "3.11"}


def unwrap(tree: Tree) -> tuple[Tree, str]:
    """A folder that was zipped whole: what is inside it, and its name."""
    tops = {p.split("/")[0] for p in tree.files}
    if len(tops) != 1 or not all("/" in p for p in tree.files):
        return tree, ""
    top = tops.pop()
    return Tree({p[len(top) + 1:]: v for p, v in tree.files.items()}), top


def guess(tree: Tree) -> dict:
    """A draft of the manifest a project does not have."""
    for prefix in ("", *sorted({p.split("/")[0] + "/" for p in tree.files if "/" in p})):
        for file, profile in (("pom.xml", "java-web"), ("go.mod", "go-web"), ("package.json", "node-web"), ("requirements.txt", "python-web"), ("pyproject.toml", "python-web")):
            if prefix + file in tree.files:
                step = {"toolchain": profile.split("-")[0], "argv": ["build"], **({"workdir": prefix.rstrip("/")} if prefix else {})}
                return {"schema": 1, "profile": profile, "version": VERSIONS[profile], "build": [step], "test": [step], "artifact": {"include": ["app"], "entry": "app"}, "start": ["{{ARTIFACT}}"], "health": "/"}
    if any(p.endswith(".py") for p in tree.files):
        return {"schema": 1, "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/"}
    raise Refusal("KIND_UNKNOWN", "没有清单，也没有 pom.xml、go.mod、package.json、requirements.txt、*.py，认不出是哪一类")


def failed_tests(outcome: builds.Outcome) -> list[str]:
    """The names of tests that failed, from JUnit files or from go test's output."""
    names = []
    import base64
    for row in outcome.reports():
        try:
            for case in ElementTree.fromstring(base64.b64decode(row["data"])).iter("testcase"):
                if case.find("failure") is not None or case.find("error") is not None:
                    names.append(case.get("name", ""))
        except ElementTree.ParseError:
            pass
    return names + re.findall(r"--- FAIL: (\S+)", outcome.logs())


@dataclass
class Version:
    number: int
    tree: Tree
    note: str
    outcome: Optional[builds.Outcome] = None
    ended: dict = field(default_factory=dict)  # how putting it into use last went


@dataclass
class Unit:
    id: str
    name: str
    qa: QA
    account: str = "bob"
    service_id: str = ""
    versions: list[Version] = field(default_factory=list)
    current: int = 0
    state: str = "stopped"
    failure: dict = field(default_factory=dict)
    activation: Optional[dict] = None
    memory: int = 0
    running_memory: int = 0
    previous_log: str = ""
    secrets: dict[str, str] = field(default_factory=dict)
    requests: list[dict] = field(default_factory=list)
    direct: Optional[Direct] = None
    address: str = ""
    generation: int = 0
    revision: int = 1
    kept: Optional[dict] = None  # a conversation's website that was kept

    def manifest(self) -> dict:
        return samples.manifest(self.versions[self.current - 1 if self.current else -1].tree)


class Backend:
    def __init__(self) -> None:
        self.units: dict[str, Unit] = {}
        self.tokens: dict[str, dict] = {}
        self.threads: list[threading.Thread] = []

    # ---- running ----

    def build(self, unit: Unit, version: Version) -> bool:
        manifest = samples.manifest(version.tree)
        if not manifest.get("build"):
            return True
        version.outcome = builds.run(unit.qa, version.tree)
        if not version.outcome.ok:
            version.ended = {"state": "failed", "error": version.outcome.error, "build_id": version.outcome.build_id, "excerpt": "\n".join(version.outcome.logs().splitlines()[-30:])}
            unit.failure = version.outcome.error
        return version.outcome.ok

    def launch(self, unit: Unit, version: Version, seconds: float = 0) -> None:
        manifest = samples.manifest(version.tree)
        spec = {"name": unit.name, "project_root": "source", "profile": manifest["profile"], "version": manifest["version"], "start_argv": manifest["start"], "health_path": manifest["health"],
                "env": [{"name": e["name"], "value": e["value"]} for e in manifest.get("env", []) if not e.get("secret")]}
        resources = manifest.get("resources") or {}
        runtime = {"internal_port": 8080, "cpus": resources.get("cpus", 1), "memory_mib": unit.memory or resources.get("memory_mib", 512), "network": "loopback"}
        unit.running_memory = runtime["memory_mib"]
        direct = Direct(unit.qa, {k: v for k, v in spec.items() if v}, runtime=runtime, secrets=dict(unit.secrets) or None)
        if version.outcome:
            direct.record["artifact"] = version.outcome.reference()
            direct.artifact = direct.record["artifact"]
        else:
            direct.archive = version.tree.tar(root=False)
            if unit.secrets:
                direct.record["spec"]["secrets"] = sorted(unit.secrets)
        unit.generation += 1
        if unit.service_id and FAULT != "new-data-on-swap":
            direct.record["service_id"] = unit.service_id
        direct.record.update(generation=unit.generation, revision=unit.revision + 1, session=f"unit:{unit.id}", unit=unit.id, lease_id=f"lease_{unit.id}")
        unit.direct = direct
        direct.start()
        try:
            unit.address = direct.publish(seconds or manifest.get("start_timeout_seconds", 60))
        finally:
            unit.revision = direct.record["revision"] + 1
        unit.service_id = direct.record["service_id"]

    def halt(self, unit: Unit) -> None:
        if unit.direct:
            unit.direct.stop()
            unit.direct = None

    def swap(self, unit: Unit, version: Version) -> None:
        """Build, stop the old one, start the new one; go back when it does not come up."""
        previous = unit.current
        if not self.build(unit, version):
            unit.state = "ready" if unit.direct else "failed"
            return
        unit.state = "starting"
        stopped = time.monotonic()
        self.halt(unit)
        started = time.monotonic()
        try:
            self.launch(unit, version, 20)
            unit.current, unit.state, unit.failure, version.ended = version.number, "ready", {}, {"state": "ready"}
        except Failed as error:
            waited = time.monotonic() - started
            unit.failure = {"code": error.code or "START_FAILED", "message": f"第 {version.number} 版没有启动起来：{error}"}
            unit.previous_log = unit.direct.logs() if unit.direct else ""
            self.halt(unit)
            if FAULT == "no-rollback" or not previous:
                unit.state, version.ended = "failed", {"state": "failed", "error": unit.failure}
                return
            self.launch(unit, unit.versions[previous - 1])
            unit.state = "ready"
            version.ended = {"state": "rolled-back", "error": unit.failure, "restored": previous, "waited_seconds": waited, "down_seconds": time.monotonic() - stopped}

    def background(self, job, unit: Unit, *arguments) -> None:
        unit.activation = {"state": "activating"}

        def safely() -> None:
            try:
                job(unit, *arguments)
            except Exception as error:
                unit.state, unit.failure = "failed", {"code": type(error).__name__, "message": str(error)}
            finally:
                unit.activation = None

        thread = threading.Thread(target=safely, daemon=True)
        self.threads.append(thread)
        thread.start()

    def activate(self, unit: Unit, number: int) -> None:
        version = unit.versions[number - 1]
        if FAULT == "slow-rollback" and number < unit.current:
            time.sleep(35)
        if FAULT == "restart-everything":
            for other in self.units.values():
                if other is not unit and other.direct:
                    self.halt(other)
                    self.launch(other, other.versions[other.current - 1])
        self.swap(unit, version)

    def view(self, unit: Unit) -> dict:
        row = {"id": unit.id, "name": unit.name, "slot_name": unit.name, "service_id": unit.service_id, "state": unit.state, "running": unit.state == "ready", "busy": unit.activation is not None, "activation": unit.activation,
               "origin": "keep" if unit.kept else "import", "profile": "python-web" if unit.kept else unit.manifest()["profile"], "current_version": unit.current, "latest_version": len(unit.versions)}
        if unit.failure:
            row["failure"] = unit.failure
            if unit.state != "ready":
                row["last_error"] = unit.failure
        if unit.kept:
            row.update(service_id=unit.kept["service_id"], current_version=1)
        return row

    def cleanup(self) -> None:
        for unit in self.units.values():
            if unit.direct:
                unit.direct.remove()


BACKEND = Backend()


class StubClient(units.Client):
    """The product's client, answered from memory."""

    def __init__(self, stack, account: str = "bob", label: str = "accept") -> None:
        super().__init__(stack, account, label)
        fresh = QA.fresh(stack, label)
        self.qa = stub.StubQA(fresh.stack, fresh.owner, fresh.session)
        self.sessions: dict[str, "StubConversation"] = {}

    def agent(self) -> str:
        return "ag_stub"

    def has(self) -> bool:
        return True

    def cleanup(self) -> None:
        for thread in BACKEND.threads:
            thread.join(60)
        for unit in self.units:
            found = BACKEND.units.get(unit)
            if found and found.direct:
                found.direct.remove()
                found.direct = None
        for talk in self.sessions.values():
            try:
                talk.qa.delete_session()
            except Failed:
                pass
        stub.RUNNER.cleanup()

    def conversation(self) -> "StubConversation":
        talk = StubConversation(self)
        self.sessions[talk.id] = talk
        return talk

    def container(self, unit: str) -> dict:
        found = BACKEND.units[unit]
        name = found.kept["container"] if found.kept else found.direct.container
        return dock.container(name)

    def raw(self, method: str, path: str, timeout: float = 300) -> tuple[int, bytes]:
        match = re.match(r"/api/web-units/([^/]+)/export\?kind=(\w+)(?:&version=(\d+))?", path)
        unit = BACKEND.units[match.group(1)]
        version = unit.versions[int(match.group(3) or unit.current or len(unit.versions)) - 1]
        if match.group(2) == "delivery" and not version.outcome:
            return 409, b'{"code": "NO_RESULT"}'
        return 200, self.package(unit, version, match.group(2))

    # ---- packages ----

    def package(self, unit: Unit, version: Version, kind: str) -> bytes:
        origin = json.dumps({"unit": unit.id, "version": version.number})
        source = version.tree.copy()
        if kind == "source":
            return units.zip_of(source.write(".pogo/origin.json", origin))
        out = Tree()
        out.add(source, "source")
        manifest = samples.manifest(version.tree)
        out.write("README.md", version.tree.files.get("README.md", (b"# service\n", False))[0])
        out.write("MANIFEST.json", json.dumps({"version": version.number, "toolchains": {"java": "x"}, "build": manifest.get("build"), "dependencies": []}))
        out.add(self.artifact(version), "artifacts")
        out.write("Dockerfile", self.dockerfile(manifest, version))
        if FAULT == "secret-in-export":
            out.write("source/.env", "\n".join(unit.secrets.values()))
        sums = "".join(f"{hashlib.sha256(data).hexdigest()}  {path}\n" for path, (data, _) in sorted(out.files.items()))
        if FAULT == "wrong-sums":
            sums = sums.replace(sums[:8], "00000000", 1)
        return units.zip_of(out.write("SHA256SUMS", sums))

    def artifact(self, version: Version) -> Tree:
        job = next(j for j in stub.RUNNER.jobs.values() if j.result and version.outcome and j.result.digest == version.outcome.artifact["digest"])
        holder = job.build.key + "-export"
        dock.guard(holder)
        dock.remove_containers([holder])
        dock.run("create", "--name", holder, "--network", "none", "--mount", f"type=volume,src={job.result.volume},dst=/out,volume-nocopy,readonly", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-c", "pass")
        try:
            from .tarball import untar
            files = untar(dock.get_archive(holder, "/out"))
        finally:
            dock.remove_containers([holder])
        return Tree({name.split("/", 1)[1]: (data, bool(mode & 0o111)) for name, (data, mode) in files.items()})

    def dockerfile(self, manifest: dict, version: Version) -> str:
        base = {"java-web": f"eclipse-temurin:{manifest['version']}-jre", "python-web": "python:3.11-slim-bookworm"}.get(manifest["profile"], "node:24-bookworm-slim")
        if FAULT == "private-base":
            base = imagery.python_run()
        argv = [a.replace("{{ARTIFACT}}", "/app/" + version.outcome.artifact["entry"]).replace("{{PORT}}", "8080").replace("{{HOST}}", "0.0.0.0") for a in manifest["start"]]
        return f"FROM {base}\nWORKDIR /app\nCOPY artifacts/ /app/\nENV HOST=0.0.0.0 PORT=8080 SERVER_PORT=8080 POGO_DATA_DIR=/tmp/data\nENTRYPOINT []\nCMD {json.dumps(argv)}\n"

    # ---- the API ----

    def api(self, method: str, path: str, body: Any = None, kind: str = "", timeout: float = 120) -> tuple[int, Any]:
        path, _, query = path.partition("?")
        try:
            return self.route(method, path, query, body, kind)
        except Refusal as refusal:
            if FAULT == "silent-refusal":
                return 422, {"code": "PACKAGE_REJECTED", "error": "不能导入", "details": {"problems": []}}
            said = f"不能导入，什么都没有改：{refusal.file + '：' if refusal.file else ''}{refusal}"
            return 422, {"code": "PACKAGE_REJECTED", "error": said, "details": {"problems": [{"code": refusal.code, "file": refusal.file, "message": str(refusal)}]}}
        except KeyError as error:
            return 404, {"code": "NOT_FOUND", "error": f"not found: {error}"}

    def route(self, method: str, path: str, query: str, body: Any, kind: str) -> tuple[int, Any]:
        parts = path.strip("/").split("/")
        if path == "/api/sessions":
            return 200, []
        if parts[:2] == ["api", "sessions"]:
            return self.session_route(method, parts, body)
        if path == "/api/web-units" and method == "GET":
            return 200, {"units": [BACKEND.view(u) for u in BACKEND.units.values() if u.account == self.account]}
        if path == "/api/web-units/import":
            return self.imported(body, kind)
        if parts[:3] == ["api", "web-units", "import"]:
            return self.confirmed(parts[3], body) if method == "POST" else (204, BACKEND.tokens.pop(parts[3], None) and None)
        if parts[:2] == ["api", "web-units"]:
            unit = BACKEND.units[parts[2]]
            if unit.account != self.account:
                raise KeyError(parts[2])
            return self.unit_route(method, unit, parts[3:], query, body)
        return 404, "404 page not found\n"

    def imported(self, data: bytes, kind: str) -> tuple[int, Any]:
        if kind.startswith("multipart/"):
            data = data.split(b"\r\n\r\n", 1)[1].rsplit(b"\r\n--", 1)[0]
        tree, skipped = unpack(data)
        tree, root = unwrap(tree)
        origin = json.loads(tree.files.pop(".pogo/origin.json")[0]) if ".pogo/origin.json" in tree.files else {}
        guessed = "pogo-web.json" not in tree.files
        manifest = guess(tree) if guessed else samples.manifest(tree)
        token = uuid.uuid4().hex
        self_unit = origin.get("unit") if origin.get("unit") in BACKEND.units else ""
        BACKEND.tokens[token] = {"tree": tree, "unit": self_unit, "base": origin.get("version", 0)}
        return 200, {"token": token, "mode": "update" if self_unit else "new", "manifest": manifest, "guessed": guessed, "profile": manifest["profile"], "profile_version": manifest["version"], "root": root, "runnable": True,
                     "skipped": [{"path": path, "reason": why, "files": 1} for path, why in sorted(skipped.items())], "warnings": [], "files": len(tree.files)}

    def confirmed(self, token: str, body: dict) -> tuple[int, Any]:
        held = BACKEND.tokens.pop(token)
        if body["mode"] == "update":
            unit = BACKEND.units[held["unit"]]
            unit.versions.append(Version(len(unit.versions) + 1, held["tree"], "导入"))
            return 200, {**BACKEND.view(unit), "version": len(unit.versions)}
        unit = Unit("u" + uuid.uuid4().hex[:12], re.sub(r"[^a-z0-9-]", "-", body["name"])[:40], self.qa, self.account)
        unit.versions.append(Version(1, held["tree"], "导入"))
        BACKEND.units[unit.id] = unit
        if body.get("start"):
            BACKEND.background(BACKEND.swap, unit, unit.versions[0])
        return 201, {**BACKEND.view(unit), "version": 1}

    def settings_of(self, unit: Unit) -> dict:
        asked = (unit.manifest().get("resources") or {}).get("memory_mib", 0)
        wanted = unit.memory or asked or 512
        return {"resources": {"own": {"memory_mib": unit.memory} if unit.memory else {}, "requested": {"memory_mib": asked}, "running": {"memory_mib": unit.running_memory} if unit.direct else {}},
                "secrets": [{"name": n, "set": True, "declared": True} for n in unit.secrets], "restart_required": bool(unit.direct) and wanted != unit.running_memory}

    def unit_route(self, method: str, unit: Unit, rest: list[str], query: str, body: Any) -> tuple[int, Any]:
        if not rest:
            if method == "DELETE":
                BACKEND.units.pop(unit.id, None)
                if unit.kept:
                    self.qa_of(unit).delete_service(unit.kept.get("real", unit.kept["service_id"]))
                else:
                    BACKEND.halt(unit)
                return 204, None
            return 200, BACKEND.view(unit)
        if rest == ["config"] and method == "GET":
            return 200, self.settings_of(unit)
        if rest == ["config"]:
            wanted = body["resources"]["memory_mib"] or 0
            if wanted > MAX_MEMORY:
                return 400, {"error": f"INVALID_SETTINGS: 内存最多 {MAX_MEMORY} MiB", "code": "INVALID_SETTINGS", "details": {"field": "memory_mib", "limit": MAX_MEMORY}}
            unit.memory = wanted
            restarted = body.get("restart") is not False and self.settings_of(unit)["restart_required"]
            if restarted:
                BACKEND.background(BACKEND.activate, unit, unit.current)
            return 200, {**self.settings_of(unit), "restarted": restarted}
        if rest[0] == "secrets":
            unit.secrets[rest[1]] = body["value"]
            return 200, {"name": rest[1], "set": True}
        if rest == ["open"]:
            if not unit.address:
                return 409, {"code": "SERVICE_NOT_READY", "error": "没有在跑"}
            return 200, {"preview_url": unit.address}
        if rest == ["start"] or rest == ["restart"]:
            if unit.kept:
                self.qa_of(unit).tool("restart", service_id=unit.kept["service_id"])
                self.qa_of(unit).wait(unit.kept["service_id"])
                unit.kept["container"] = site_container(self.qa_of(unit), self.qa_of(unit).status(unit.kept["service_id"]))
                return 202, {}
            BACKEND.background(BACKEND.swap, unit, unit.versions[(unit.current or len(unit.versions)) - 1])
            return 200, BACKEND.view(unit)
        if rest == ["stop"]:
            BACKEND.halt(unit)
            unit.state = "stopped"
            return 200, BACKEND.view(unit)
        if rest == ["versions"]:
            return 200, {"versions": [{"number": v.number, "note": v.note, "current": v.number == unit.current} for v in reversed(unit.versions)]}
        if rest[0] == "versions" and len(rest) == 3 and rest[2] == "activate":
            BACKEND.background(BACKEND.activate, unit, int(rest[1]))
            return 200, BACKEND.view(unit)
        if rest[0] == "versions":
            version = unit.versions[int(rest[1]) - 1]
            return 200, {"number": version.number, **({"outcome": version.ended} if version.ended else {})}
        if rest[0] == "builds":
            outcome = next(v.outcome for v in unit.versions if v.outcome and v.outcome.build_id == rest[1])
            if len(rest) == 2:
                return 200, {**outcome.build, "steps": [{"kind": "source", "state": "succeeded"}] + [{**s, "kind": "build"} for s in outcome.build["steps"]]}
            step = int(re.search(r"step=(\d+)", query).group(1)) - 1
            return 200, {"text": outcome.logs(step) if "cursor=&" in query + "&" else "", "next_cursor": "end"}
        if rest == ["requests"]:
            return 200, {"requests": unit.requests}
        if rest[0] == "requests":
            return 200, {}
        if rest == ["logs"]:
            text = unit.previous_log if "start=previous" in query else unit.direct.logs() if unit.direct else ""
            return 200, {"text": text if not re.search(r"cursor=[^&]", query) else "", "next_cursor": "end", "eof": True}
        return 404, "404 page not found\n"

    def qa_of(self, unit: Unit) -> QA:
        return unit.qa

    def session_route(self, method: str, parts: list[str], body: Any) -> tuple[int, Any]:
        talk = self.sessions[parts[2]]
        kept = {u.kept.get("real", u.kept["service_id"]) for u in BACKEND.units.values() if u.kept}
        if method == "DELETE" and len(parts) == 3:
            talk.deleted = True
            for unit in list(BACKEND.units.values()):
                if unit.kept and unit.kept["session"] == talk.id and FAULT == "drop-unit-with-session":
                    BACKEND.units.pop(unit.id)
            if not any(u.kept and u.kept["session"] == talk.id for u in BACKEND.units.values()):
                talk.qa.delete_session()
            return 204, None
        if talk.deleted:
            return 404, {"error": "not found"}
        if len(parts) == 3:
            return 200, {"session_id": talk.id}
        if len(parts) == 4:
            return 200, {"services": [row for row in talk.qa.services() if row["service_id"] not in kept]}
        service = parts[4]
        if service in kept:
            return 404, {"code": "NOT_FOUND", "error": "this website was kept"}
        if parts[-1] == "keep":
            status = talk.qa.status(service)
            unit = Unit("u" + uuid.uuid4().hex[:12], status["name"], talk.qa, self.account, service_id=service, state="ready")
            unit.versions.append(Version(1, Tree().write("app.py", talk.files.get("site/app.py", "")), "留下来"))
            unit.address = talk.qa.open(service)
            unit.kept = {"service_id": service if FAULT != "keep-renames" else "ws_" + uuid.uuid4().hex, "session": talk.id, "container": site_container(talk.qa, status)}
            if FAULT == "keep-renames":
                unit.kept["real"] = service
            BACKEND.units[unit.id] = unit
            return 201, {**BACKEND.view(unit), "warnings": [], "skipped": []}
        if parts[-1] == "previews":
            return 201, {"preview_url": talk.qa.open(service)}
        return 200, talk.qa.status(service)


class StubConversation(units.Conversation):
    """An Agent that does what the script says, with the tool the design describes."""

    def __init__(self, client: StubClient) -> None:
        self.client, self.id, self.deleted = client, "s" + uuid.uuid4().hex[:10], False
        fresh = QA.fresh(client.stack, "talk")
        self.qa = stub.StubQA(fresh.stack, fresh.owner, fresh.session)
        self.files: dict[str, str] = {}
        self.base: dict[str, int] = {}
        self.proposals: dict[str, dict] = {}
        self.texts: list[str] = []
        self.waiting: Optional[dict] = None
        self.verdict: Optional[bool] = None
        self.thread: Optional[threading.Thread] = None
        self.last = "stub"

    def send(self, steps: list[dict], text: str = "") -> str:
        self.texts, self.waiting, self.verdict = [], None, None
        self.thread = threading.Thread(target=self._go, args=(steps,), daemon=True)
        self.thread.start()
        return "stub"

    def _go(self, steps: list[dict]) -> None:
        for step in steps:
            try:
                self.texts.append(json.dumps(self._one(step["tool"], json.loads(json.dumps(step["args"]))), ensure_ascii=False))
            except Failed as error:
                self.texts.append(json.dumps({"error": {"code": error.code, "message": error.message}}, ensure_ascii=False))

    def _unit(self, service: str) -> Unit:
        return next(u for u in BACKEND.units.values() if u.service_id == service or u.id == service)

    def _tree(self, unit: Unit) -> Tree:
        tree = unit.versions[self.base[unit.id] - 1].tree.copy()
        for path, text in self.files.items():
            if path.startswith(unit.name + "/"):
                tree.write(path[len(unit.name) + 1:], text)
        return tree

    def _one(self, tool: str, args: dict) -> Any:
        if tool == "write":
            self.files[args["path"]] = args["content"]
            return {"written": args["path"]}
        action = args["action"]
        if action == "start":
            self.qa.write(args["project_root"], Tree().write("app.py", self.files[args["project_root"] + "/app.py"]))
            receipt = self.qa.tool("start", **{k: v for k, v in args.items() if k not in ("action", "operation_id")})
            self.qa.wait(receipt["service_id"])
            return receipt
        if any(k in args for k in ("replacement_spec", "secrets", "resources")):
            raise Failed("INVALID_ARGUMENT", f"{action} does not accept that")
        unit = self._unit(args["service_id"])
        if action == "checkout":
            self.base[unit.id] = unit.current
            return {"service_id": unit.id, "name": unit.name, "service_version": unit.current, "project_root": unit.name}
        if action in ("build", "test"):
            outcome = builds.run(self.qa, self._tree(unit), purpose="test" if action == "test" else "artifact")
            row: dict[str, Any] = {"state": outcome.state, "seconds": round(outcome.seconds, 1)}
            if action == "test":
                self.tests = failed_tests(outcome)
                row["tests"] = {"failed": len(self.tests), "failures": [{"name": name} for name in self.tests]}
            return {"service_id": unit.id, "project_root": unit.name, "build": row}
        if action == "propose":
            return self._propose(unit, args)
        raise Failed("INVALID_ARGUMENT", f"unknown action {action}")

    def _propose(self, unit: Unit, args: dict) -> Any:
        key = args["operation_id"]
        if key in self.proposals and FAULT != "ask-twice":
            return self.proposals[key]
        base, tree = self.base[unit.id], self._tree(unit)
        if base != unit.current and FAULT != "ignore-base":
            now, then = unit.versions[unit.current - 1].tree, unit.versions[base - 1].tree
            changed = sorted(p for p in {*now.files, *then.files} if now.files.get(p) != then.files.get(p))
            raise Failed("VERSION_STALE", f"基于的第 {base} 版已经不是最新，这期间改过：{'、'.join(changed)}")
        version = Version(len(unit.versions) + 1, tree, args.get("message", ""))
        unit.versions.append(version)
        before = unit.versions[base - 1].tree
        failing = [] if FAULT == "hide-failing-test" else list(getattr(self, "tests", []))
        request = {"id": uuid.uuid4().hex, "state": "pending", "service_version": version.number, "based_on": base, "message": version.note,
                   "changes": [{"path": p, "status": "modified"} for p in sorted(tree.files) if tree.files.get(p) != before.files.get(p)],
                   "tests": {"passed": 1, "failed": len(failing), "failures": [{"name": name, "message": "没过"} for name in failing]}}
        unit.requests.append(request)
        if FAULT == "swap-without-asking":
            BACKEND.swap(unit, version)
        self.waiting = {"gate_id": request["id"], "tool": units.SWAP_CARD}
        while self.verdict is None:
            time.sleep(0.1)
        self.waiting = None
        told = {"service_id": unit.id, "name": unit.name, "service_version": version.number, "based_on": base, "request_id": request["id"]}
        if self.verdict:
            BACKEND.swap(unit, version)
            told.update(state="accepted", build={"state": "succeeded"})
        else:
            told.update(state="declined")
        request.update(state=told["state"], decided_by=self.client.account, decided_at="now")
        self.proposals[key] = told
        return told

    def brief(self) -> dict:
        active = bool(self.thread and self.thread.is_alive())
        return {"active": active, "gates": [self.waiting] if self.waiting else []}

    def wait(self, seconds: float = 180) -> dict:
        dock.wait_for(lambda: not self.brief()["active"] or self.brief()["gates"], seconds, 0.2)
        return self.brief()

    def decide(self, gate: str, allow: bool) -> Any:
        self.verdict = allow
        self.waiting = None
        time.sleep(0.3)

    def results(self, script: str = "") -> list[str]:
        return list(self.texts)

    def missing(self) -> list[str]:
        return []

    def delete(self) -> None:
        self.client.api("DELETE", f"/api/sessions/{self.id}")

