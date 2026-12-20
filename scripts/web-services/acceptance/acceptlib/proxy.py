"""The dependency proxy (docs/design/web-services.md 3.3), run the way the deployment runs it.

One container serves both stacks: what one half of an item had fetched, the other
need not fetch again. It stays with its cache until the environment is removed, and
a copy of the cache stays with the other downloads (ACCEPT_CACHE), so that the public
repositories are asked once and not by every environment.

    online   the four public repositories of ACCEPT_REPOSITORIES, without accounts
    sealed   no repositories and no way out: only what is imported into it (A2)
"""
from __future__ import annotations

import json
import subprocess
from typing import Any, Optional

from . import binaries, dock, imagery
from .settings import PREFIX, cache_dir, env, octets

NAME = PREFIX + "proxy"
STATE, ADMIN = "/var/lib/pogo-web-deps", "/run/pogo-web-deps"
ADMIN_VOLUME = PREFIX + "proxy-admin"
STATES = {"online": PREFIX + "proxy-state", "sealed": PREFIX + "proxy-sealed-state"}
NETWORKS = {"online": (PREFIX + "proxy-out", False, 48), "sealed": (PREFIX + "proxy-sealed", True, 49)}  # C6 has .40
KINDS = ("maven", "go", "pypi", "npm")

REPOSITORIES = {
    "mirrors": {
        "maven": {"url": "https://maven.aliyun.com/repository/public"},
        "go": {"url": "https://goproxy.cn"},
        "pypi": {"url": "https://mirrors.aliyun.com/pypi/simple"},
        "npm": {"url": "https://registry.npmmirror.com", "file_hosts": ["cdn.npmmirror.com"]},
    },
    "official": {
        "maven": {"url": "https://repo.maven.apache.org/maven2"},
        "go": {"url": "https://proxy.golang.org"},
        "pypi": {"url": "https://pypi.org/simple", "file_hosts": ["files.pythonhosted.org"]},
        "npm": {"url": "https://registry.npmjs.org"},
    },
}

# One call of the management interface, from a container that has nothing but its socket.
CALL = r'''
import http.client, shutil, socket, sys
class Connection(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(900)
        self.sock.connect("/run/pogo-web-deps/admin.sock")
method, path, kind = sys.argv[1:4]
headers = {"Authorization": "Bearer " + open("/run/pogo-web-deps/token").read().strip()}
body = sys.stdin.buffer.read() if kind else None
if kind:
    headers["Content-Type"] = kind
connection = Connection("pogo-web-deps")
connection.request(method, path, body=body, headers=headers)
response = connection.getresponse()
sys.stderr.write("STATUS %d\n" % response.status)
shutil.copyfileobj(response, sys.stdout.buffer)
'''


def why_not(stack) -> str:
    """Why builds of a stack cannot be given the proxy; empty when they can."""
    if env("ACCEPT_REPOSITORIES", "mirrors") not in REPOSITORIES:
        return "没有依赖代理：ACCEPT_REPOSITORIES 说不联网"
    if "dependency-proxy" not in stack.features.get("runner_flags", []):
        return "没有依赖代理：这个 runner 没有 -dependency-proxy"
    if not binaries.has_proxy(_rev(stack)):
        return "没有依赖代理：这份代码里没有 cmd/pogo-web-deps"
    return ""


def _rev(stack) -> Optional[str]:
    return None if stack.features.get("rev") == "checkout" else stack.features.get("rev")


def build_pool(stack) -> str:
    """Where the networks of a stack's builds come from: half of a range of the suite's own for each."""
    return f"{octets(219)}.{128 if stack.number == 1 else 0}.0/17"


def mode() -> str:
    """online or sealed while it runs; empty otherwise."""
    row = dock.container(NAME)
    return row["Config"]["Labels"].get("accept.mode", "") if row and row["State"]["Running"] else ""


def start(stack, wanted: str, empty: bool = False) -> None:
    """Have the proxy of a stack's programs run in one of the two modes; with empty, as one that never had anything."""
    image = env("ACCEPT_PROXY_IMAGE") or binaries.proxy_image(_rev(stack))
    row = dock.container(NAME)
    if row and row["State"]["Running"] and row["Config"]["Labels"].get("accept.mode") == wanted and row["Image"] == imagery.pinned(image) and not empty:
        return
    dock.remove_containers([NAME] if row else [])
    if empty and dock.volume(STATES[wanted]):
        dock.remove_volumes([STATES[wanted]])
    network, internal, third = NETWORKS[wanted]
    if not dock.network(network):
        dock.create_network(network, internal=internal, subnet=f"{octets(217)}.{third}.0/24")
    for volume in (STATES[wanted], ADMIN_VOLUME):
        if not dock.volume(volume):
            dock.create_volume(volume)
            dock.run("run", "--rm", "--name", NAME + "-init", "--network", "none", "--user", "0:0", "--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "FOWNER",
                     "--mount", f"type=volume,src={volume},dst=/v,volume-nocopy", "--entrypoint", "/bin/sh", imagery.python_run(), "-ec", "chown 1000:1000 /v; chmod 0700 /v")
    pools = ",".join(dict.fromkeys((f"{octets(214)}.0.0/16", f"{octets(215)}.0.0/16", f"{octets(219)}.0.0/16")))
    dock.guard(NAME)
    dock.run("run", "-d", "--name", NAME, "--label", "accept.mode=" + wanted, "--network", network, "--user", "1000:1000", "--init", "--read-only", "--cap-drop", "ALL",
             "--security-opt", "no-new-privileges:true", "--sysctl", "net.ipv4.ip_forward=0", "--memory", "512m", "--cpus", "1", "--pids-limit", "128", "--restart", "unless-stopped",
             "-v", f"{STATES[wanted]}:{STATE}", "-v", f"{ADMIN_VOLUME}:{ADMIN}", "--entrypoint", "pogo-web-deps", image,
             "-listen", "0.0.0.0:8090", "-admin-listen", f"unix:{ADMIN}/admin.sock", "-admin-token-file", f"{ADMIN}/token", "-state-dir", STATE, "-forbid", pools, "-cache-mib", "4096")
    if not dock.wait_for(lambda: dock.run("exec", NAME, "pogo-web-deps", "-healthcheck", check=False).returncode == 0, 30):
        raise RuntimeError("依赖代理没有起来：" + dock.logs(NAME, 20))
    if wanted == "online":
        for kind, settings in repositories().items():
            status, data = call("PUT", f"/v1/repositories/{kind}", settings)
            if status != 200:
                raise RuntimeError(f"依赖代理不收 {kind} 的仓库地址：{status} {data[:200]!r}")
        kept = copy_path()
        if not state()["cache"]["entries"] and kept.exists() and env("ACCEPT_REPOSITORIES_FRESH") != "1":
            load(kept.read_bytes())


def repositories() -> dict[str, dict]:
    return REPOSITORIES[env("ACCEPT_REPOSITORIES", "mirrors")]


def use(item, wanted: str, *makes) -> None:
    """Run the rest of an item with the proxy given to every build of the stacks that are up."""
    from . import stack
    for make in makes:
        found = make()
        if found.is_up():
            start(found, wanted)
            stack.reconfigure(item, make, deps=True)


def call(method: str, path: str, body: Any = None, kind: str = "application/json") -> tuple[int, bytes]:
    data = body if isinstance(body, bytes) else json.dumps(body).encode() if body is not None else None
    dock.guard(NAME + "-call")
    result = dock.run("run", "--rm", "-i", "--name", NAME + "-call", "--network", "none", "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "-v", f"{ADMIN_VOLUME}:{ADMIN}",
                      "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-I", "-c", CALL, method, path, kind if data is not None else "", data=data or b"", timeout=1800)
    status = int(result.stderr.decode().split("STATUS ", 1)[1].split()[0])
    return status, result.stdout


def state() -> dict:
    """The repositories and the cache, once what is in it has been counted."""
    def asked() -> Optional[dict]:
        status, data = call("GET", "/v1/state")
        if status != 200:
            raise RuntimeError(f"依赖代理答 {status}：{data[:200]!r}")
        value = json.loads(data)
        return None if value["cache"].get("counting") else value
    found = dock.wait_for(asked, 30, 1)
    if not found:
        raise RuntimeError("依赖代理数不完自己的缓存")
    return found


def problems() -> list[dict]:
    status, data = call("GET", "/v1/problems")
    return json.loads(data) or [] if status == 200 else []


def usage(cache: dict) -> str:
    names = {"maven": "Maven", "go": "Go", "pypi": "PyPI", "npm": "npm"}
    return f"{cache['bytes'] / 1e6:.1f} MB、{cache['entries']} 个（" + "、".join(f"{names[k['kind']]} {k['entries']}" for k in cache["kinds"]) + "）"


def load(data: bytes) -> dict:
    """Import an exported cache."""
    status, answer = call("POST", "/v1/cache/import", data, "application/x-tar")
    if status != 200:
        raise RuntimeError(f"依赖代理不收这份缓存：{status} {answer[:300]!r}")
    return json.loads(answer)


def beside(program: str) -> subprocess.CompletedProcess:
    """A few lines of Python with the proxy's own network, whatever its image holds: in a container that shares it."""
    dock.guard(NAME + "-beside")
    return dock.run("run", "--rm", "--name", NAME + "-beside", "--network", "container:" + NAME, "--user", "1000:1000", "--read-only", "--cap-drop", "ALL",
                    "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-I", "-c", program, check=False, timeout=60)


def copy_path():
    """Where a copy of the online proxy's cache is kept for later environments."""
    return cache_dir() / f"proxy-{dock.server_arch()}.tar"


def keep() -> None:
    """Put a copy of the cache with the other downloads when it has grown."""
    status, data = call("GET", "/v1/cache/export")
    path = copy_path()
    if status == 200 and (not path.exists() or len(data) > path.stat().st_size):
        part = path.with_suffix(".part")
        part.write_bytes(data)
        part.replace(path)
