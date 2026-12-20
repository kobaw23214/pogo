"""A reference build-and-run engine, with the limits the design gives the real one.

It exists for two things: proving that the samples and fixtures themselves are
sound before the platform can build them (selftest.py), and standing in for the
runner's build interface so the acceptance scripts can be tried (stub/). It is
never used to judge the product.

The parameters are the ones in docs/design/web-services.md 2 and 3.3 to 3.4 and
in DockerRunner.Start: no capabilities, no new privileges, read-only root, UID
1000, volumes mounted without copying, an executable /tmp for builds only.
"""
from __future__ import annotations

import json
import re
import subprocess
import threading
import time
from dataclasses import dataclass, field
from typing import Optional

from . import dock, imagery
from .settings import POGO, PREFIX
from .tarball import control_tar, untar

LOG_LIMIT = 5 << 20

# Where a toolchain keeps its downloads: the service's own writable cache volume.
TOOLCHAIN_ENV = {
    "go": {"GOCACHE": "/cache/go-build", "GOMODCACHE": "/cache/go-mod", "GOPATH": "/cache/go", "GOTOOLCHAIN": "local",
           "GOFLAGS": "-buildvcs=false", "CGO_ENABLED": "0", "PATH": "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"},
    "java": {"MAVEN_ARGS": "-Dmaven.repo.local=/cache/m2 -Dstyle.color=never", "MAVEN_CONFIG": ""},
    "node": {"npm_config_cache": "/cache/npm", "npm_config_update_notifier": "false", "npm_config_fund": "false", "npm_config_audit": "false"},
    "python": {"PIP_CACHE_DIR": "/cache/pip", "PIP_DISABLE_PIP_VERSION_CHECK": "1", "PIP_BREAK_SYSTEM_PACKAGES": "1", "PYTHONDONTWRITEBYTECODE": "1"},
}


@dataclass
class Limits:
    cpus: float = 2
    memory_mib: int = 2048
    seconds: int = 600
    disk_mib: int = 4096
    pids: int = 512


@dataclass
class StepResult:
    name: str
    toolchain: str
    argv: list[str]
    exit_code: Optional[int] = None
    seconds: float = 0
    log: str = ""
    state: str = "pending"


@dataclass
class BuildResult:
    ok: bool = False
    state: str = "running"
    limit: str = ""
    message: str = ""
    steps: list[StepResult] = field(default_factory=list)
    files: list[dict] = field(default_factory=list)
    digest: str = ""
    entry: str = ""
    volume: str = ""


def middle_cut(text: str, limit: int = LOG_LIMIT) -> str:
    if len(text) <= limit:
        return text
    half = limit // 2
    return text[:half] + "\n… (cut) …\n" + text[-half:]


# Runs in a container without network: copies what the manifest keeps from the
# source volume to the result volume. Regular files only; links are skipped.
COLLECT = r'''
import fnmatch, hashlib, json, os, re, shutil, stat, sys
include, entry = json.loads(sys.argv[1]), sys.argv[2]
def regex(pattern):
    out, i = "", 0
    while i < len(pattern):
        if pattern.startswith("**/", i): out += "(?:.*/)?"; i += 3
        elif pattern.startswith("**", i): out += ".*"; i += 2
        elif pattern[i] == "*": out += "[^/]*"; i += 1
        elif pattern[i] == "?": out += "[^/]"; i += 1
        else: out += re.escape(pattern[i]); i += 1
    return re.compile(out + r"\Z")
patterns = [regex(p) for p in include]
kept, links = [], []
for folder, dirs, names in os.walk("/src"):
    dirs.sort()
    for name in sorted(names):
        path = os.path.join(folder, name); rel = os.path.relpath(path, "/src")
        if not any(p.match(rel) for p in patterns): continue
        mode = os.lstat(path).st_mode
        if not stat.S_ISREG(mode): links.append(rel); continue
        target = os.path.join("/out", rel); os.makedirs(os.path.dirname(target), exist_ok=True)
        shutil.copyfile(path, target); bits = 0o755 if mode & 0o111 else 0o644
        os.chmod(target, bits)
        kept.append({"path": rel, "bytes": os.path.getsize(target), "executable": bits == 0o755, "sha256": hashlib.sha256(open(target, "rb").read()).hexdigest()})
found = [f["path"] for f in kept if entry and regex(entry).match(f["path"])]
print(json.dumps({"files": kept, "links": links, "entries": found}))
'''


class Build:
    """One build: a source volume, a cache volume and a result volume, steps in order."""

    def __init__(self, key: str, cache: str = "") -> None:
        self.key = f"{PREFIX}b-{key}"
        self.source, self.result = self.key + "-src", self.key + "-out"
        self.cache = cache or self.key + "-cache"
        self.keep_cache = bool(cache)
        self.cancelled = threading.Event()
        self.current = ""
        self.root = self.keep_links = False  # only for the stand-in's deliberate faults
        self.lines: dict[int, str] = {}

    def prepare(self, source) -> None:
        base = imagery.python_run()
        for name in (self.source, self.result):
            dock.remove_volumes([name])
            dock.own_volume_for(name, 1000, base)
        if not dock.volume(self.cache):
            dock.own_volume_for(self.cache, 1000, base)
        loader = self.key + "-load"
        dock.remove_containers([loader])
        dock.guard(loader)
        dock.run("create", "--name", loader, "--network", "none", "--mount", f"type=volume,src={self.source},dst=/src,volume-nocopy",
                 "--entrypoint", "/usr/bin/python3", base, "-c", "pass")
        try:
            dock.put_archive(loader, "/src", source)
        finally:
            dock.remove_containers([loader])

    def plant(self, path: str, text: str) -> None:
        """Put a file into the cache volume (only for the stand-in's deliberate faults)."""
        dock.guard(self.key + "-plant", self.cache)
        dock.run("run", "--rm", "-i", "--name", self.key + "-plant", "--network", "none", "--user", "1000:1000", "--mount", f"type=volume,src={self.cache},dst=/cache,volume-nocopy",
                 "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-c", "import sys; open(sys.argv[1], 'w').write(sys.stdin.read())", path, data=text.encode())

    def step(self, index: int, step: dict, limits: Limits, network: str, deadline: float, extra_env: Optional[dict] = None) -> StepResult:
        toolchain, argv = step["toolchain"], list(step["argv"])
        result = StepResult(name=" ".join(argv[:3]), toolchain=toolchain, argv=argv, state="running")
        name = f"{self.key}-s{index}"
        dock.remove_containers([name])
        dock.guard(name, self.source, self.cache)
        workdir = "/src" + ("/" + step["workdir"].strip("/") if step.get("workdir") else "")
        who = ["--user", "0:0"] if self.root else ["--user", "1000:1000", "--read-only", "--cap-drop", "ALL"]
        args = ["run", "--name", name, "--network", network, *who, "--security-opt", "no-new-privileges:true", "--cpus", str(limits.cpus), "--memory", f"{limits.memory_mib}m",
                "--memory-swap", f"{limits.memory_mib}m", "--pids-limit", str(limits.pids),
                "--tmpfs", "/tmp:rw,nosuid,nodev,exec,size=1g,mode=1777", "-e", "HOME=/tmp",
                "--mount", f"type=volume,src={self.source},dst=/src,volume-nocopy",
                "--mount", f"type=volume,src={self.cache},dst=/cache,volume-nocopy", "--workdir", workdir]
        for key, value in {**TOOLCHAIN_ENV.get(toolchain, {}), **(extra_env or {})}.items():
            args += ["-e", f"{key}={value}"]
        args += ["--entrypoint", argv[0], imagery.toolchain(toolchain), *argv[1:]]
        started = time.monotonic()
        self.current = name
        process = subprocess.Popen(["docker", *args], stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        chunks: list[bytes] = []

        def drain() -> None:
            for line in iter(process.stdout.readline, b""):
                chunks.append(line)
                self.lines[index] = middle_cut(b"".join(chunks).decode(errors="replace"))

        reader = threading.Thread(target=drain, daemon=True)
        reader.start()
        while process.poll() is None:
            if self.cancelled.is_set():
                result.state = "cancelled"
            elif time.monotonic() > deadline:
                result.state = "timed-out"
            if result.state != "running":
                dock.run("kill", name, check=False)
                process.wait(30)
                break
            time.sleep(0.1)
        reader.join(10)
        self.current = ""
        result.seconds = time.monotonic() - started
        result.exit_code = process.returncode
        result.log = middle_cut(b"".join(chunks).decode(errors="replace"))
        row = dock.container(name)
        if result.state == "running":
            result.state = "succeeded" if process.returncode == 0 else "failed"
            if process.returncode != 0 and row and row["State"].get("OOMKilled"):
                result.state = "out-of-memory"
        dock.remove_containers([name])
        return result

    def used_mib(self) -> float:
        text = dock.out("run", "--rm", "--name", self.key + "-du", "--network", "none", "--mount", f"type=volume,src={self.source},dst=/a,volume-nocopy,readonly",
                        "--mount", f"type=volume,src={self.cache},dst=/b,volume-nocopy,readonly", "--user", "0:0",
                        "--entrypoint", "du", imagery.python_run(), "-sk", "/a", "/b", check=False)
        return sum(int(line.split()[0]) for line in text.splitlines() if line.split()[:1] and line.split()[0].isdigit()) / 1024

    def run(self, steps: list[dict], artifact: Optional[dict], limits: Optional[Limits] = None, network: str = "none",
            extra_env: Optional[dict] = None, on_step=None) -> BuildResult:
        limits = limits or Limits()
        result = BuildResult()
        deadline = time.monotonic() + limits.seconds
        for index, step in enumerate(steps):
            outcome = self.step(index, step, limits, network, deadline, extra_env)
            result.steps.append(outcome)
            if on_step:
                on_step(index, outcome)
            if outcome.state != "succeeded":
                result.state = {"timed-out": "timed-out", "cancelled": "cancelled"}.get(outcome.state, "failed")
                result.limit = {"timed-out": "time", "out-of-memory": "memory"}.get(outcome.state, "")
                result.message = outcome.log.strip()[-600:]
                return result
            if self.used_mib() > limits.disk_mib:
                result.state, result.limit = "failed", "disk"
                return result
        if artifact:
            problem = self.collect(artifact, result)
            if problem:
                result.state, result.message = "failed", problem
                return result
        result.ok, result.state = True, "succeeded"
        return result

    def collect(self, artifact: dict, result: BuildResult) -> str:
        name = self.key + "-collect"
        dock.guard(name)
        if any(p.startswith("/") or ".." in p.split("/") for p in [*artifact["include"], artifact.get("entry", "")]):
            return "include 和 entry 只能是项目里的路径"
        program = COLLECT
        if self.keep_links:
            program = program.replace("if not stat.S_ISREG(mode): links.append(rel); continue", "if not stat.S_ISREG(mode):\n            if stat.S_ISLNK(mode): os.makedirs(os.path.dirname('/out/' + rel), exist_ok=True); os.symlink(os.readlink(path), '/out/' + rel)\n            continue")
        text = dock.out("run", "--rm", "--name", name, "--network", "none", "--read-only", "--cap-drop", "ALL", "--user", "1000:1000",
                        "--mount", f"type=volume,src={self.source},dst=/src,volume-nocopy,readonly",
                        "--mount", f"type=volume,src={self.result},dst=/out,volume-nocopy",
                        "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-I", "-c", program,
                        json.dumps(artifact["include"]), artifact.get("entry", ""))
        row = json.loads(text.splitlines()[-1])
        if not row["files"]:
            return "构建结果是空的：include 没有对上任何文件"
        if artifact.get("entry") and len(row["entries"]) != 1:
            return f"entry 对上了 {len(row['entries'])} 个文件，应该正好一个：{row['entries'][:5]}"
        import hashlib
        result.files = row["files"]
        result.entry = row["entries"][0] if row["entries"] else ""
        result.digest = hashlib.sha256(json.dumps(row["files"], sort_keys=True).encode()).hexdigest()
        result.volume = self.result
        return ""

    def reports(self, steps: list[dict]) -> list[dict]:
        """Files a test step's report glob matches, as name → text."""
        found = []
        for index, step in enumerate(steps):
            if not step.get("report"):
                continue
            workdir = "/src" + ("/" + step["workdir"].strip("/") if step.get("workdir") else "")
            folder = workdir + "/" + step["report"].rsplit("/", 1)[0] if "/" in step["report"] else workdir
            holder = self.key + "-rep"
            dock.guard(holder)
            dock.remove_containers([holder])
            dock.run("create", "--name", holder, "--network", "none", "--mount", f"type=volume,src={self.source},dst=/src,volume-nocopy,readonly",
                     "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-c", "pass")
            try:
                import fnmatch
                for path, (data, _) in untar(dock.get_archive(holder, folder)).items():
                    if fnmatch.fnmatch(path.rsplit("/", 1)[-1], step["report"].rsplit("/", 1)[-1]):
                        found.append({"step": index, "name": path.rsplit("/", 1)[-1], "data": data})
            except dock.DockerError:
                pass
            finally:
                dock.remove_containers([holder])
        return found

    def cleanup(self) -> None:
        dock.remove_containers([c for c in dock.own_containers() if c.startswith(self.key + "-")])
        dock.remove_volumes([self.source, self.result] + ([] if self.keep_cache else [self.cache]))


# ---- running ----

def supervisor(filtered: bool) -> str:
    """The trusted supervisor exactly as the runner ships it; without the outbound filter when filtered is False."""
    guard = re.search(r"const pythonNetworkGuard = `(.*?)`", (POGO / "webservice" / "docker_runner_network.go").read_text(), re.S)
    body = re.search(r"const pythonSupervisor = pythonNetworkGuard \+ `(.*?)`", (POGO / "webservice" / "docker_runner.go").read_text(), re.S)
    if not guard or not body:
        raise RuntimeError("the supervisor is no longer where engine.py looks for it")
    script = guard.group(1) + body.group(1)
    if filtered:
        return script
    relaxed = script.replace("    os.setuid(1000)\n    _deny_outbound()\n", "    os.setuid(1000)\n")
    if relaxed == script:
        raise RuntimeError("the supervisor no longer calls _deny_outbound() where engine.py expects it")
    return relaxed


def site_network(name: str, subnet: str) -> None:
    """The new layout's network: a /29 from the pool, internal, without a host address."""
    dock.create_network(name, internal=True, subnet=subnet, options={"com.docker.network.bridge.inhibit_ipv4": "true"})


def start_site(name: str, image: str, network: str, argv: list[str], filtered: bool, files: Optional[bytes] = None, artifact_volume: str = "",
               memory_mib: int = 512, cpus: float = 1, pids: int = 128, port: int = 8080, environment: Optional[dict] = None,
               data_volume: str = "", lease_seconds: int = 3600) -> str:
    """Start a website the way DockerRunner.Start does. files is a source tar, or artifact_volume a build's result."""
    container = PREFIX + name
    work, ctl, data = container + "-work", container + "-ctl", data_volume or container + "-data"
    base = imagery.python_run()
    dock.remove_containers([container])
    dock.remove_volumes([work, ctl])
    dock.own_volume_for(work, 1000, base)
    dock.create_volume(ctl)
    if not dock.volume(data):
        dock.own_volume_for(data, 1000, base)
    if artifact_volume:
        dock.run("run", "--rm", "--name", container + "-copy", "--network", "none", "--read-only", "--cap-drop", "ALL", "--user", "1000:1000",
                 "--mount", f"type=volume,src={artifact_volume},dst=/from,volume-nocopy,readonly", "--mount", f"type=volume,src={work},dst=/to,volume-nocopy",
                 "--entrypoint", "cp", base, "-a", "/from/.", "/to/")
    env = {"HOST": "0.0.0.0", "PORT": str(port), "HOME": "/tmp", "PYTHONUNBUFFERED": "1", "POGO_DATA_DIR": "/data",
           "PATH": "/opt/venv/bin:/usr/local/bin:/usr/bin:/bin", **(environment or {})}
    args = ["create", "--name", container, "--network", network, "--read-only", "--cap-drop", "ALL", "--cap-add", "SETUID", "--cap-add", "SETGID",
            "--security-opt", "no-new-privileges:true", "--memory", f"{memory_mib}m", "--cpus", str(cpus), "--pids-limit", str(pids),
            "--user", "0:0", "--workdir", "/workspace", "--tmpfs", "/tmp:rw,nosuid,nodev,size=1g,mode=1777",
            "--mount", f"type=volume,src={work},dst=/workspace,volume-nocopy", "--mount", f"type=volume,src={ctl},dst=/run/pogo-control,volume-nocopy",
            "--mount", f"type=volume,src={data},dst=/data,volume-nocopy", "--log-driver", "json-file", "--log-opt", "max-size=10m", "--log-opt", "max-file=1"]
    for key, value in env.items():
        args += ["-e", f"{key}={value}"]
    dock.guard(container, work, ctl, data)
    dock.run(*args, "--entrypoint", "/usr/bin/python3", image, "-I", "-c", supervisor(filtered))
    if files is not None:
        dock.put_archive(container, "/workspace", files)
    dock.put_archive(container, "/run/pogo-control", control_tar({
        "config.json": json.dumps({"argv": argv}).encode(),
        "lease.json": json.dumps({"expires_at": int((time.time() + lease_seconds) * 1000)}).encode()}))
    dock.run("start", container)
    return container


def remove_site(name: str, keep_data: bool = False) -> None:
    container = PREFIX + name
    dock.remove_containers([container])
    dock.remove_volumes([container + "-work", container + "-ctl"] + ([] if keep_data else [container + "-data"]))


FETCH = r'''
import json, sys, urllib.request, urllib.error
method, url, body, timeout = sys.argv[1], sys.argv[2], sys.argv[3], float(sys.argv[4])
request = urllib.request.Request(url, data=body.encode() if body else None, method=method, headers={"Content-Type": "application/json"} if body else {})
try:
    with urllib.request.urlopen(request, timeout=timeout) as r: print(json.dumps([r.status, r.read().decode("utf-8", "replace")]))
except urllib.error.HTTPError as e: print(json.dumps([e.code, e.read().decode("utf-8", "replace")]))
except Exception as e: print(json.dumps([0, type(e).__name__ + ": " + str(e)]))
'''


def fetch_from(container: str, url: str, method: str = "GET", body: str = "", timeout: float = 5) -> tuple[int, str]:
    """An HTTP request made inside another container of the suite."""
    dock.guard(container)
    text = dock.out("exec", container, "/usr/bin/python3", "-I", "-c", FETCH, method, url, body, str(timeout), check=False, timeout=timeout + 30)
    if not text:
        return 0, "exec failed"
    status, content = json.loads(text.splitlines()[-1])
    return status, content
