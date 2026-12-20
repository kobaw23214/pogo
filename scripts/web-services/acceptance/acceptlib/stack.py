"""The isolated environment: a gateway, a runner and a host of their own.

Two independent stacks can be up at once:

    core      gateway + runner + pogo-web-check (the tool, the runner's wire
              contract and the gateway's management actions)
    product   gateway + runner + the real pogo -web with a scripted model
              (the pages' API, accounts, conversations)

They share nothing with a running Pogo: names, volumes, networks, ports, tokens
and the website address pool are the suite's own.
"""
from __future__ import annotations

import json
import os
import re
import secrets
import socket
from dataclasses import dataclass, field
from pathlib import Path
from typing import Optional

from . import binaries, dock, imagery
from .settings import FORBIDDEN_PORTS, PREFIX, env, octets, out_dir, port

ADMIN, REGISTRY, STATE, CONFIG = "/run/pogo-web/admin", "/run/pogo-web/registry", "/var/lib/pogo-web-runner", "/etc/pogo-web"


@dataclass
class Stack:
    name: str
    number: int
    host_kind: str
    port: int = 0
    tokens: dict = field(default_factory=dict)
    features: dict = field(default_factory=dict)

    @property
    def p(self) -> str:
        return PREFIX if self.name == "core" else f"{PREFIX}{self.name}-"

    # names
    @property
    def gateway(self) -> str: return self.p + "gateway"
    @property
    def runner(self) -> str: return self.p + "runner"
    @property
    def host(self) -> str: return self.p + self.host_kind
    @property
    def site_prefix(self) -> str: return self.p + "site"
    @property
    def installation(self) -> str: return self.p.rstrip("-")
    @property
    def pool(self) -> str: return env(f"ACCEPT_POOL_{self.name.upper()}", f"{octets(214 + self.number)}.0.0/16")
    @property
    def preview_port(self) -> int: return self.port + 1
    @property
    def origin(self) -> str: return f"http://127.0.0.1:{self.port}"
    @property
    def preview_origin(self) -> str: return f"http://127.0.0.1:{self.preview_port}"
    @property
    def state_file(self) -> Path: return out_dir() / f"stack-{self.name}.json"

    def net(self, kind: str) -> str: return f"{self.p}{kind}"
    def vol(self, kind: str) -> str: return f"{self.p}{kind}"

    # ---- state shared between up and the scripts ----

    def save(self) -> None:
        self.state_file.touch(mode=0o600, exist_ok=True)
        self.state_file.write_text(json.dumps({"tokens": self.tokens, "features": self.features, "port": self.port}))
        os.chmod(self.state_file, 0o600)

    def load(self) -> "Stack":
        if self.state_file.exists():
            data = json.loads(self.state_file.read_text())
            self.tokens, self.features = data["tokens"], data["features"]
        return self

    def is_up(self) -> bool:
        return self.state_file.exists() and all(dock.running(c) for c in (self.gateway, self.runner, self.host))


def core() -> Stack:
    stack = Stack("core", 0, "check", port=port("ACCEPT_PORT", 29770))
    return _checked(stack)


def product() -> Stack:
    stack = Stack("product", 1, "pogo", port=port("ACCEPT_PRODUCT_PORT", 29780))
    return _checked(stack)


def upgrade() -> Stack:
    """A core stack of its own, started from an older build and then upgraded (A11)."""
    stack = Stack("upgrade", 2, "check", port=port("ACCEPT_UPGRADE_PORT", 29790))
    return _checked(stack)


def _checked(stack: Stack) -> Stack:
    if {stack.port, stack.preview_port} & FORBIDDEN_PORTS:
        raise dock.Refused(f"端口 {stack.port}、{stack.preview_port} 里有正在运行的 Pogo 用的端口")
    return stack.load()


def _free(port: int) -> bool:
    with socket.socket() as s:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            s.bind(("127.0.0.1", port))
            return True
        except OSError:
            return False


def _flags(image: str, command: str) -> set[str]:
    """The options a program of this build accepts, read from its own usage text."""
    result = dock.run("run", "--rm", "--name", PREFIX + "flags", "--network", "none", "--entrypoint", command, image, "-h", check=False)
    return set(re.findall(r"^\s+-([a-z][a-z0-9-]*)", (result.stdout + result.stderr).decode(errors="replace"), re.M))


# Names the profile registry option could have; the first one the runner knows is used.
REGISTRY_FLAGS = ("profiles", "profile-registry", "registry", "profiles-file", "registry-file", "profile-file")


ABSENT_IMAGE = "sha256:" + "0" * 64


def registry(java: str = "yes") -> dict:
    """The profile registry (docs/design/web-services.md 3.1) of a runner: what an installation wrote
    (ACCEPT_REGISTRY_FILE), or else one made of what this machine has.

    java: yes, no (not listed) or broken (listed with a run image that is not there).
    """
    given = env("ACCEPT_REGISTRY_FILE")
    if given:
        document = json.loads(Path(given).read_text())
        rows = document["profiles"] if isinstance(document, dict) else document
    else:
        rows = _made(java)
    if java == "no":
        rows = [entry for entry in rows if entry["profile"] != "java-web"]
    if java == "broken":
        for entry in rows:
            if entry["profile"] == "java-web":
                entry["run_image"] = ABSENT_IMAGE
    return {"profiles": rows}


def _made(java: str) -> list[dict]:
    rows = []

    def row(profile: str, version: str, run: str, toolchain: Optional[str], **more) -> None:
        entry = {"profile": profile, "version": version, "run_image": imagery.pinned(run), "supervisor_python": "/usr/bin/python3",
                 "arch": dock.server_arch(), **more}
        if toolchain:
            entry["build_image"] = imagery.pinned(imagery.toolchain(toolchain))
        rows.append(entry)

    def attempt(*args, **kwargs) -> None:
        try:
            row(*args, **kwargs)
        except imagery.Missing:
            pass

    attempt("python-web", "3.11", imagery.python_run(), "python", run_commands=["python3"], build_commands=["python3", "pip"],
            default_build=[["python3", "-m", "pip", "install", "--no-compile", "--target", "deps", "-r", "requirements.txt"]],
            default_test=[["python3", "-m", "pytest"]], default_start=["python3", "app.py"])
    try:
        attempt("node-web", "24", imagery.node_run(), "node", run_commands=["node"], build_commands=["npm", "node", "pnpm"],
                default_build=[["npm", "ci"], ["npm", "run", "build"]], default_test=[["npm", "test"]], default_start=["node", "app.js"])
    except imagery.Missing:
        pass
    attempt("go-web", "1.26", imagery.python_run(), "go", run_commands=["{{ARTIFACT}}"], build_commands=["go"],
            default_build=[["go", "build", "-trimpath", "-o", "app", "."]], default_test=[["go", "test", "-json", "./..."]], default_start=["{{ARTIFACT}}"])
    if java != "no":
        for version in ("17", "21"):
            try:
                attempt("java-web", version, imagery.java_run(version), "java", run_commands=["java"], build_commands=["mvn"],
                        default_build=[["mvn", "-B", "-DskipTests", "package"]], default_test=[["mvn", "-B", "test"]], default_start=["java", "-jar", "{{ARTIFACT}}"],
                        default_env={"JAVA_TOOL_OPTIONS": "-XX:MaxRAMPercentage=60 -Djava.io.tmpdir=/data/.tmp"}, port_env=["SERVER_PORT"], default_pids=384)
            except imagery.Missing:
                pass
    return rows


def up(stack: Stack, rev: Optional[str] = None, java: str = "yes", log=print, images: Optional[dict] = None, preset: bool = False, deps: bool = False) -> Stack:
    """Build and start a stack. On a stack that is already up, replace its programs and keep everything else.

    images may name a gateway and a runner image to use instead of building them.
    preset gives every build the dependencies an administrator imported (preset.py),
    deps the dependency proxy, which must be running (proxy.py).
    """
    replacing = dock.volume(stack.vol("registry")) is not None
    if not replacing:
        for number in (stack.port, stack.preview_port):
            if not _free(number):
                raise RuntimeError(f"端口 {number} 已经被占用；别的线也在跑的话，用 ACCEPT_PREFIX 和 ACCEPT_SHIFT 换一套（README）")
    log(f"构建网关、runner、{stack.host_kind}（{rev or '当前检出'}）…")
    control = binaries.control_image(rev)
    # An installation's own gateway and runner, when this checkout is asked for.
    installed = {role: env(f"ACCEPT_{role.upper()}_IMAGE") for role in ("gateway", "runner")} if not rev else {}
    chosen = {**{role: image for role, image in installed.items() if image}, **(images or {})}
    gateway_image, runner_image = chosen.get("gateway", control), chosen.get("runner", control)
    gateway_flags, runner_flags = _flags(gateway_image, "pogo-web-gateway"), _flags(runner_image, "pogo-web-runner")
    if not stack.tokens:
        stack.tokens = {"runner": secrets.token_hex(32), "qa": secrets.token_hex(32)}
    # A gateway that began with one public port keeps it: the addresses people hold are on that port.
    single = stack.features.get("single_port", "preview-listen" not in gateway_flags) if replacing else "preview-listen" not in gateway_flags
    stack.features = {"single_port": single, "gateway_flags": sorted(gateway_flags), "runner_flags": sorted(runner_flags), "rev": rev or "checkout", "control_image": control, "java": java, "preset": preset, "deps": deps}

    base = imagery.python_run()
    if not replacing:
        subnets = {"edge": 0, "core": 1, "control": 2}
        for kind, offset in subnets.items():
            dock.create_network(stack.net(kind), internal=kind != "edge", subnet=f"{octets(217)}.{stack.number * 8 + offset}.0/24")
        for kind in ("admin", "registry", "workspaces"):
            dock.own_volume_for(stack.vol(kind), 1000, base)
        for kind in ("runner-state", "config"):
            dock.create_volume(stack.vol(kind))
        dock.run("run", "--rm", "--name", stack.p + "init", "--network", "none", "--user", "0:0", "--cap-drop", "ALL", "--cap-add", "FOWNER", "--cap-add", "CHOWN",
                 "-v", f"{stack.vol('admin')}:{ADMIN}", "-v", f"{stack.vol('registry')}:{REGISTRY}", "-v", f"{stack.vol('runner-state')}:{STATE}",
                 "--entrypoint", "/bin/sh", base, "-ec", f"chown 1000:1000 {ADMIN} {REGISTRY}; chmod 0700 {ADMIN} {REGISTRY} {STATE}")

    # Removing before starting, in the order that leaves the sites alone.
    dock.remove_containers([c for c in (stack.host, stack.runner, stack.gateway) if dock.container(c)])
    _start_gateway(stack, gateway_image, gateway_flags)
    _start_runner(stack, runner_image, runner_flags, java, preset, deps)
    if stack.host_kind == "check":
        _start_check(stack, control)
    else:
        from . import product as product_host
        product_host.start(stack, rev, log, deps)
    stack.save()
    _more_sites(stack)
    log(f"{stack.name} 起来了：{stack.origin}（网站在 {stack.preview_origin}；名字以 {stack.p} 开头）")
    return stack


def reconfigure(item, make, **wanted) -> None:
    """Restart a stack's programs (same build) another way, and put it back when the item is over."""
    running = make()
    rev = None if running.features.get("rev") == "checkout" else running.features.get("rev")
    before = {"java": running.features.get("java", "yes"), "preset": running.features.get("preset", False), "deps": running.features.get("deps", False)}
    after = {**before, **wanted}
    if after == before:
        return
    up(running, rev, log=lambda _: None, **after)
    item.cleanup(lambda: up(make(), rev, log=lambda _: None, **before))


def _more_sites(stack: Stack) -> None:
    """Room for what one script starts; how many websites a person may have is not what is judged here."""
    from . import wire
    more = {"max_per_session": 8, "max_per_user": 32, "max_total": 64}
    if stack.host_kind == "check":
        headers = {"Authorization": "Bearer " + stack.tokens["qa"]}
        status, data, _ = wire.call("POST", stack.origin + "/qa/settings", None, headers)
        if status == 200:
            wire.call("POST", stack.origin + "/qa/settings", {**wire.decode(data)["settings"], **more}, headers)
        return
    headers = {"Authorization": "Bearer " + stack.tokens["accounts"]["admin"]}
    status, data, _ = wire.call("GET", stack.origin + "/api/web-services/settings", None, headers)
    if status == 200:
        wire.call("PUT", stack.origin + "/api/web-services/settings", {**wire.decode(data)["state"]["settings"], **more}, headers)


def _start_gateway(stack: Stack, image: str, flags: set[str]) -> None:
    upstream = f"{stack.host}:7777"
    args = ["-listen", "0.0.0.0:19770", "-main-upstream", f"http://{upstream}", "-turn-address", upstream, "-main-hosts", f"127.0.0.1:{stack.port}",
            "-public-origin", stack.origin, "-preview-mode", "path", "-allow-http", "-browser-route-verified=false", "-admin-socket", f"{ADMIN}/control.sock",
            "-probe-address", "127.0.0.1:19770"]
    if not stack.features["single_port"]:
        # Two public listeners, so that both can be held to the same rules.
        args += ["-preview-listen", "0.0.0.0:19771", "-preview-origin", stack.preview_origin, "-preview-probe-address", "127.0.0.1:19771"]
    if "website-pool" in flags:
        args += ["-website-pool", stack.pool]
    dock.guard(stack.gateway)
    dock.run("create", "--name", stack.gateway, "--user", "1000:1000", "--init", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
             "--memory", "256m", "--cpus", "1", "--pids-limit", "128", "--restart", "unless-stopped", "--network", f"name={stack.net('edge')},gw-priority=100",
             "-p", f"127.0.0.1:{stack.port}:19770", "-p", f"127.0.0.1:{stack.preview_port}:19771", "-v", f"{stack.vol('admin')}:{ADMIN}",
             "--entrypoint", "pogo-web-gateway", image, *args)
    dock.run("network", "connect", stack.net("core"), stack.gateway)
    dock.run("start", stack.gateway)
    if not dock.wait_for(lambda: dock.run("exec", stack.gateway, "test", "-S", f"{ADMIN}/control.sock", check=False).returncode == 0, 20):
        raise RuntimeError("网关没有起来：" + dock.logs(stack.gateway, 20))


def _start_runner(stack: Stack, image: str, flags: set[str], java: str, preset: bool, deps: bool) -> None:
    args = ["-listen", "0.0.0.0:9090", "-docker-api", dock.API, "-image", imagery.pinned(imagery.python_run()), "-python", "/usr/bin/python3",
            "-gateway-container", stack.gateway, "-installation", stack.installation, "-prefix", stack.site_prefix, "-state-dir", STATE]
    try:
        args += ["-node-image", imagery.pinned(imagery.node_run()), "-node", "/usr/local/bin/node", "-node-python", "/usr/bin/python3"]
    except imagery.Missing:
        pass
    if "website-pool" in flags:
        args += ["-website-pool", stack.pool]
    mounts = ["-v", f"{stack.vol('runner-state')}:{STATE}", "-v", f"{stack.vol('config')}:{CONFIG}:ro", "-v", env("ACCEPT_DOCKER_SOCKET", "/var/run/docker.sock") + ":/var/run/docker.sock"]
    flag = next((f for f in REGISTRY_FLAGS if f in flags), "")
    stack.features["registry_flag"] = flag
    if flag:
        _write_config(stack, "profiles.json", json.dumps(registry(java), indent=1))
        args += [f"-{flag}", f"{CONFIG}/profiles.json"]
    if preset:
        from .preset import volume
        args += ["-dependencies-volume", volume()]
    if deps:
        from . import proxy
        args += ["-dependency-proxy", proxy.NAME, "-build-pool", proxy.build_pool(stack)]
    args += env("ACCEPT_RUNNER_ARGS").split()
    dock.guard(stack.runner)
    dock.run("run", "-d", "--name", stack.runner, "--network", stack.net("control"), "--user", "0:0", "--init", "--read-only", "--cap-drop", "ALL",
             "--security-opt", "no-new-privileges:true", "--memory", "512m", "--cpus", "2", "--pids-limit", "256", "--restart", "unless-stopped", *mounts, "-e", "POGO_WEB_RUNNER_TOKEN",
             "--entrypoint", "pogo-web-runner", image, *args, secrets={"POGO_WEB_RUNNER_TOKEN": stack.tokens["runner"]})
    # 401 before anything else is read proves the listener is ready.
    ready = "exec 3<>/dev/tcp/127.0.0.1/9090; printf 'GET / HTTP/1.0\\r\\n\\r\\n' >&3; head -1 <&3 | grep -q ' 401 '"
    if not dock.wait_for(lambda: dock.run("exec", stack.runner, "/bin/bash", "-c", ready, check=False).returncode == 0, 20):
        raise RuntimeError("runner 没有起来：" + dock.logs(stack.runner, 20))


def _write_config(stack: Stack, name: str, text: str) -> None:
    """Place one file in the configuration volume (root-owned, mounted read-only into the runner)."""
    from .tarball import control_tar
    loader = stack.p + "config-load"
    dock.remove_containers([loader])
    dock.run("create", "--name", loader, "--network", "none", "-v", f"{stack.vol('config')}:{CONFIG}", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-c", "pass")
    try:
        dock.put_archive(loader, CONFIG, control_tar({name: text.encode()}))
    finally:
        dock.remove_containers([loader])


def _start_check(stack: Stack, image: str) -> None:
    from . import wire
    dock.guard(stack.host)
    dock.run("create", "--name", stack.host, "--user", "1000:1000", "--init", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
             "--memory", "512m", "--cpus", "1", "--pids-limit", "128", "--tmpfs", "/tmp", "--network", stack.net("core"), "--restart", "unless-stopped",
             "-v", f"{stack.vol('admin')}:{ADMIN}", "-v", f"{stack.vol('registry')}:{REGISTRY}", "-v", f"{stack.vol('workspaces')}:/qa/workspaces",
             "-e", "POGO_WEB_RUNNER_TOKEN", "-e", "POGO_WEB_QA_TOKEN", "-e", f"POGO_WEB_SERVICE_ROOT={REGISTRY}", "-e", f"POGO_WEB_SERVICE_INSTALLATION={stack.installation}",
             "-e", f"POGO_WEB_SERVICE_RUNNER_URL=http://{stack.runner}:9090", "-e", f"POGO_WEB_SERVICE_GATEWAY_SOCKET={ADMIN}/control.sock",
             "-e", "POGO_WEB_QA_WORKSPACE=/qa/workspaces", "--entrypoint", "pogo-web-check", image,
             secrets={"POGO_WEB_RUNNER_TOKEN": stack.tokens["runner"], "POGO_WEB_QA_TOKEN": stack.tokens["qa"]})
    dock.run("network", "connect", stack.net("control"), stack.host)
    dock.run("start", stack.host)
    if not dock.wait_for(lambda: wire.call("GET", stack.origin + "/health")[0] == 200, 30):
        raise RuntimeError("验收小程序没有起来：" + dock.logs(stack.host, 20))


def down(stack: Stack) -> None:
    """Remove everything of one stack. The runner goes first, so that it repairs nothing meanwhile."""
    dock.remove_containers([c for c in (stack.runner, stack.host, stack.gateway) if dock.container(c)])
    parts = ("gateway", "runner", "check", "pogo", "model", "site-", "edge", "core", "control", "admin", "registry", "workspaces", "runner-state", "config", "home", "init", "flags")

    def mine(name: str) -> bool:
        return name.startswith(stack.p) and name[len(stack.p):].startswith(parts)

    dock.remove_containers([c for c in dock.own_containers() if mine(c)])
    dock.remove_networks([n for n in dock.own_networks() if mine(n)])
    dock.remove_volumes([v for v in dock.own_volumes() if mine(v)])
    stack.state_file.unlink(missing_ok=True)
