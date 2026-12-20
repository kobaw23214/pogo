"""A stand-in for the runner's build interface, for trying the scripts themselves.

ACCEPT_STUB=1 makes builds and starts from a build result go to the reference
engine instead of the runner; everything else (the gateway, the tool, starts
from a snapshot) stays real. A verdict reached this way says that the script
works, never that the platform does, and report.py says so on every line.

ACCEPT_STUB_FAULT makes the stand-in wrong on purpose, to see that the scripts
notice: open-network, leak-env, leak-file, root, wrong-limit, never-reuse,
always-reuse, drop-logs, wrong-code, wrong-artifact, shared-cache, keep-links,
trust-source.
"""
from __future__ import annotations

import base64
import hashlib
import io
import json
import random
import tarfile
import threading
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any, Optional

from . import dock, engine, imagery, stack as stacks
from .qa import Failed, QA
from .settings import PREFIX, env
from .tarball import digest_line

FAULT = env("ACCEPT_STUB_FAULT")
STEP_STATES = {"succeeded": "succeeded", "failed": "failed", "out-of-memory": "failed", "timed-out": "timed-out", "cancelled": "cancelled"}


@dataclass
class Job:
    request: dict
    build: engine.Build
    state: str = "waiting-source"
    reused: bool = False
    steps: list[dict] = field(default_factory=list)
    result: Optional[engine.BuildResult] = None
    error: Optional[dict] = None
    reports: list[dict] = field(default_factory=list)
    online: bool = False


# A project that has a dependency list, and none of these directories, needs the network.
CARRIED = ("vendor/", "wheels/", "npm-cache/", "maven-repo/", "frontend/npm-cache/")
LISTED = ("go.sum", "requirements.txt", "package-lock.json", "pom.xml")


class Runner:
    """Shared by every identity of one script run."""

    def __init__(self) -> None:
        self.jobs: dict[str, Job] = {}
        self.kept: dict[tuple, Job] = {}
        self.sites: dict[str, dict] = {}

    def capabilities(self, real: Optional[dict]) -> dict:
        features = set((real or {}).get("features") or []) | {"build", "artifact-launch", "loopback-network"}
        rows = [{"profile": r["profile"], "version": r["version"], "run": True, "build": "build_image" in r} for r in stacks.registry()["profiles"]]
        return {"profiles": rows, "features": sorted(features), "website_pool": (real or {}).get("website_pool", "")}

    # ---- builds ----

    def key(self, request: dict) -> tuple:
        owner = "" if FAULT == "always-reuse" else request["owner"]
        return (owner, "" if FAULT == "always-reuse" else request["source_digest"], json.dumps(request["steps"]), json.dumps(request.get("artifact")), request["purpose"])

    def create(self, request: dict) -> dict:
        if not any(r["profile"] == request["profile"] for r in stacks.registry()["profiles"]):
            raise Failed("PROFILE_UNAVAILABLE", f"{request['profile']} is not available", 409)
        job = self.jobs.get(request["build_id"])
        if not job:
            job = Job(request, engine.Build("stub-" + request["build_id"][-12:], cache=f"{PREFIX}b-stub-shared-cache" if FAULT == "shared-cache" else ""))
            job.steps = [{"name": " ".join(s["argv"][:3]), "toolchain": s["toolchain"], "state": "queued", "exit_code": 0, "log_bytes": 0} for s in request["steps"]]
            earlier = self.kept.get(self.key(request))
            if earlier and FAULT != "never-reuse":
                job.state, job.reused, job.result, job.steps = "succeeded", True, earlier.result, earlier.steps
            self.jobs[request["build_id"]] = job
        return self.view(job)

    def source(self, identifier: str, data: bytes) -> dict:
        job = self._job(identifier)
        total, files, digest, names = 0, 0, hashlib.sha256(), []
        with tarfile.open(fileobj=io.BytesIO(data)) as archive:
            for member in archive:
                parts = member.name.split("/")
                if FAULT != "trust-source" and (".." in parts or member.name.startswith("/") or not (member.isfile() or member.isdir())):
                    raise Failed("INVALID_PROJECT_ROOT", f"unsafe source entry {member.name}", 409)
                if member.isfile():
                    content = archive.extractfile(member).read()
                    files, total = files + 1, total + len(content)
                    names.append(member.name)
                    digest.update(digest_line(member.name, content, bool(member.mode & 0o111)))
        if digest.hexdigest() != job.request["source_digest"] and FAULT != "trust-source":
            raise Failed("SOURCE_CHANGED", "source digest does not match", 409)
        job.online = any(n in LISTED for n in names) and not any(n.startswith(CARRIED) for n in names)
        job.build.prepare(data)
        job.state = "running"
        threading.Thread(target=self._run, args=(job,), daemon=True).start()
        return {"files": files, "bytes": total, "digest": digest.hexdigest()}

    def _run(self, job: Job) -> None:
        request, limits = job.request, job.request["limits"]
        bounds = engine.Limits(cpus=limits["cpus"], memory_mib=limits["memory_mib"], seconds=limits["seconds"], disk_mib=limits["disk_mib"])
        # A project that carries its dependencies gets no network; one that does not would use the proxy.
        network = "bridge" if FAULT == "open-network" or job.online else "none"
        extra = {"POGO_WEB_RUNNER_TOKEN": stacks.core().tokens["runner"]} if FAULT == "leak-env" else {}
        job.build.root = FAULT == "root"
        job.build.keep_links = FAULT == "keep-links"
        if FAULT == "leak-file":
            job.build.plant("/cache/.npmrc", f"//repo.example.internal/:_authToken={stacks.core().tokens['runner']}\n")
        stop = threading.Event()
        if bounds.disk_mib < 4096:
            threading.Thread(target=self._watch_disk, args=(job, bounds.disk_mib, stop), daemon=True).start()

        def began(index: int, outcome: engine.StepResult) -> None:
            job.steps[index].update(state=STEP_STATES.get(outcome.state, outcome.state), exit_code=outcome.exit_code or 0, log_bytes=len(outcome.log))

        result = job.build.run(request["steps"], request.get("artifact") if request["purpose"] == "artifact" else None, bounds, network, extra, began)
        stop.set()
        job.result = result
        if request["purpose"] == "test":
            job.reports = job.build.reports(request["steps"])
        if result.ok:
            job.state = "succeeded"
            self.kept[self.key(request)] = job
            return
        if job.error:  # the disk watcher already said why
            job.state = "failed"
        elif result.state == "cancelled":
            job.state = "cancelled"
        elif result.state == "timed-out":
            job.state, job.error = "timed-out", {"code": "BUILD_TIMEOUT", "message": "the build ran out of time", "details": {"limit": "time"}}
        elif result.limit:
            job.state, job.error = "failed", {"code": "BUILD_LIMIT_EXCEEDED", "message": f"the build exceeded its {result.limit} limit", "details": {"limit": "time" if FAULT == "wrong-limit" else result.limit}}
        else:
            job.state, job.error = "failed", {"code": "BUILD_LIMIT_EXCEEDED" if FAULT == "wrong-code" else "BUILD_FAILED", "message": "a build step failed"}

    def _watch_disk(self, job: Job, limit: int, stop: threading.Event) -> None:
        while not stop.wait(1):
            try:
                if job.build.used_mib() > limit:
                    job.error = {"code": "BUILD_LIMIT_EXCEEDED", "message": "the build exceeded its disk limit", "details": {"limit": "time" if FAULT == "wrong-limit" else "disk"}}
                    job.build.cancelled.set()
                    return
            except dock.DockerError:
                return

    def _job(self, identifier: str) -> Job:
        if identifier not in self.jobs:
            raise Failed("BUILD_NOT_FOUND", "no such build", 409)
        return self.jobs[identifier]

    def view(self, job: Job) -> dict:
        row: dict[str, Any] = {"build_id": job.request["build_id"], "state": job.state, "step": 0, "steps": job.steps, "created_at": _now(), "updated_at": _now(), "reused": job.reused}
        if job.result and job.result.ok and job.result.digest:
            row["artifact"] = {"digest": job.result.digest, "bytes": sum(f["bytes"] for f in job.result.files), "files": len(job.result.files), "entry": job.result.entry}
        if job.error:
            row["error"] = job.error
        return row

    def logs(self, identifier: str, step: int, cursor: str, limit: int) -> dict:
        job = self._job(identifier)
        text = ""
        if job.result and step < len(job.result.steps):
            text = job.result.steps[step].log
        elif step in job.build.lines:
            text = job.build.lines[step]
        if FAULT == "drop-logs":
            text = "the log is not available\n"
        at = int(cursor or 0)
        return {"generation": 0, "from_cursor": cursor, "next_cursor": str(min(len(text), at + limit)), "text": text[at:at + limit], "truncated": False, "eof": True}

    # ---- starts from a result ----

    def start(self, identity: QA, record: dict, secrets: dict) -> dict:
        reference = record["artifact"]
        job = next((j for j in self.jobs.values() if j.result and j.result.digest == reference["digest"]), None)
        if not job:
            raise Failed("ARTIFACT_INVALID", "no such build result", 409)
        base = identity.stack.site_prefix + "-" + hashlib.sha256("\0".join((record["installation"], record["owner"], record["session"], record["service_id"])).encode()).hexdigest()[:20]
        container = f"{base}-g{record['generation']}"
        network = container + "-net"
        pool = identity.stack.pool.split(".")
        for attempt in range(20):
            octet = random.randrange(0, 4096) * 8
            try:
                engine.site_network(network, f"{pool[0]}.{pool[1]}.{255 - octet // 256}.{octet % 256}/29")
                break
            except dock.DockerError:  # another website has that one
                if attempt == 19:
                    raise
        dock.guard(identity.stack.gateway)
        dock.run("network", "connect", network, identity.stack.gateway)
        runtime, spec = record["runtime"], record["spec"]
        argv = [a.replace("{{ARTIFACT}}", "/workspace/" + reference.get("entry", "")).replace("{{PORT}}", str(runtime["internal_port"])).replace("{{HOST}}", "0.0.0.0") for a in spec["start_argv"]]
        environment = {e["name"]: e["value"] for e in spec.get("env", [])}
        environment.update(secrets)
        environment["SERVER_PORT"] = str(runtime["internal_port"])
        if FAULT == "wrong-artifact":  # the first thing ever built, whatever was asked for
            job = next(j for j in self.jobs.values() if j.result and j.result.digest)
        engine.start_site(container[len(PREFIX):], imagery.run_image(spec["profile"], spec.get("version", "")), network, argv, filtered=False, artifact_volume=job.result.volume,
                          memory_mib=runtime["memory_mib"], cpus=runtime["cpus"], pids=runtime.get("pids_limit", 384), port=runtime["internal_port"], environment=environment, data_volume=base + "-data")
        self.sites[record["service_id"]] = {"container": container, "network": network}
        return {"id": dock.container(container)["Id"], "network_id": dock.network(network)["Id"], "upstream": f"{dock.ip_of(container, network)}:{runtime['internal_port']}"}

    def stop(self, record: dict) -> None:
        site = self.sites.pop(record["service_id"], None)
        if site:
            engine.remove_site(site["container"][len(PREFIX):], keep_data=True)
            dock.remove_networks([site["network"]])

    def delete_data(self, record: dict, prefix: str) -> None:
        base = prefix + "-" + hashlib.sha256("\0".join((record["installation"], record["owner"], record["session"], record["service_id"])).encode()).hexdigest()[:20]
        dock.remove_volumes([base + "-data"])

    def cleanup(self) -> None:
        for job in self.jobs.values():
            if not job.reused:
                job.build.cancelled.set()
                job.build.cleanup()
        dock.remove_volumes([v for v in dock.own_volumes() if v == f"{PREFIX}b-stub-shared-cache"])


def _now() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


RUNNER = Runner()


class StubQA(QA):
    """An identity whose runner can build."""

    def runner_capabilities(self) -> Optional[dict]:
        return RUNNER.capabilities(QA.runner_capabilities(self))

    def gateway_capabilities(self) -> Optional[dict]:
        found = QA.gateway_capabilities(self)
        real = QA.runner_capabilities(self) or {}
        return found or {"website_pool": real.get("website_pool", ""), "drops_website_peers": True}

    def runner(self, action: str, body: Any = None, method: str = "POST", timeout: float = 130, kind: str = "") -> Any:
        body = body if body is not None else {}
        if action == "build-create":
            return RUNNER.create(body["build"])
        if action.startswith("build-source/"):
            return RUNNER.source(action.split("/", 1)[1], body)
        if action == "build-status":
            return RUNNER.view(RUNNER._job(body["build_id"]))
        if action == "build-logs":
            return RUNNER.logs(body["build_id"], body.get("step", 0), body.get("cursor", ""), body.get("limit", 65536))
        if action == "build-reports":
            return [{"step": r["step"], "name": r["name"], "data": base64.b64encode(r["data"]).decode()} for r in RUNNER._job(body["build_id"]).reports]
        if action == "build-cancel":
            job = RUNNER._job(body["build_id"])
            job.build.cancelled.set()
            return RUNNER.view(job)
        record = body.get("record") or (body.get("launch") or {}).get("record") or {}
        if action == "start" and record.get("artifact"):
            return RUNNER.start(self, record, (body.get("launch") or {}).get("secrets") or {})
        if record.get("service_id") in RUNNER.sites:
            if action == "stop":
                return RUNNER.stop(record)
            if action == "inspect":
                row = dock.container(RUNNER.sites[record["service_id"]]["container"])
                return {"running": bool(row and row["State"]["Running"]), "exists": bool(row), "exit_code": row["State"]["ExitCode"] if row else 0, "instance": record["instance"]}
            if action == "logs":
                text, at = dock.logs(RUNNER.sites[record["service_id"]]["container"], 10000), int(body.get("cursor") or 0)
                return {"generation": 1, "from_cursor": "", "next_cursor": str(len(text)), "text": text[at:], "truncated": False, "eof": False}
        if action == "delete-data" and record.get("artifact"):
            return RUNNER.delete_data(record, self.stack.site_prefix)
        return QA.runner(self, action, body, method, timeout, kind)
