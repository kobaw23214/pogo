"""The isolated environment: the acceptance suite's product stack (a gateway, a runner and the real
`pogo -web`), with this walkthrough's model in place of the scripted one, and the dependency proxy
for the scenarios that ask for it.

Everything is named after ACCEPT_PREFIX and removed by down(); the acceptance suite's own files
are used as they are.
"""
from __future__ import annotations

import json
import os
import secrets
import subprocess
from pathlib import Path
from typing import Optional

from acceptlib import dock, imagery
from acceptlib import proxy as proxies
from acceptlib import stack as stacks
from acceptlib.settings import PREFIX, env, octets

MODEL_PROGRAM = Path(__file__).with_name("model.py")

# One request to the model's control port, from inside its container.
MODEL_CALL = r'''
import sys, urllib.request
method, path = sys.argv[1:3]
data = sys.stdin.buffer.read()
request = urllib.request.Request("http://127.0.0.1:8000" + path, data=data if method == "POST" else None, method=method, headers={"Content-Type": "application/json"})
print(urllib.request.urlopen(request, timeout=30).read().decode())
'''

class Bench:
    def __init__(self, rev: Optional[str] = None, log=print) -> None:
        self.rev, self.log = rev, log
        self.stack = stacks.product()

    # ---- names ----

    @property
    def model(self) -> str:
        return self.stack.p + "model"

    @property
    def model_network(self) -> str:
        return self.stack.p + "model-out"

    # ---- the stack ----

    def up(self, mode: str, upstream: Optional[dict] = None, deps: bool = False) -> None:
        """Start or restart the stack's programs, with or without the dependency proxy, and put our model in."""
        self._python_toolchain()
        if deps:
            self._proxy_up()
        if not self.stack.tokens:  # as stacks.up makes them; it would not, once the MCP token is there
            self.stack.tokens = {"runner": secrets.token_hex(32), "qa": secrets.token_hex(32)}
        token = self.stack.tokens.get("mcp") or secrets.token_hex(24)
        self.stack.tokens["mcp"] = token
        original = dock.run

        def run(*args: str, **kwargs):
            # The native browser's route, verified on request (S29): the gateway then names its origin, and an Agent's
            # preview has an address. The acceptance suite starts the gateway without that assertion.
            if len(args) > 3 and args[:3] == ("create", "--name", self.stack.gateway) and env("WALK_BROWSER_ROUTE_VERIFIED") == "1":
                args = tuple("-browser-route-verified=true" if arg == "-browser-route-verified=false" else arg for arg in args)
            # The product's host, with its MCP entries on (S25): the acceptance suite starts it without them.
            if len(args) > 3 and args[:3] == ("create", "--name", self.stack.host) and "--entrypoint" in args:
                at = args.index("--entrypoint")
                args = args[:at] + ("-e", "POGO_MCP=1", "-e", "POGO_MCP_TOKEN") + args[at:]
                kwargs["secrets"] = {**(kwargs.get("secrets") or {}), "POGO_MCP_TOKEN": token}
            return original(*args, **kwargs)

        dock.run = run
        try:
            stacks.up(self.stack, self.rev, log=self.log, deps=deps)
        finally:
            dock.run = original
        self.stack = stacks.product()
        self.install_model(mode, upstream)

    def is_up(self) -> bool:
        return self.stack.is_up() and dock.running(self.model)

    def has_deps(self) -> bool:
        return bool(self.stack.features.get("deps")) and dock.running(proxies.NAME)

    def down(self) -> list[str]:
        """Remove everything under the prefix: the stack, the proxy, the relay's network, the images; what is left, by name."""
        dock.remove_containers([c for c in (proxies.NAME, self.model) if dock.container(c)])
        stacks.down(self.stack)
        dock.remove_containers(dock.own_containers())
        dock.remove_networks(dock.own_networks())
        dock.remove_volumes(dock.own_volumes())
        for image in dock.own_images():
            dock.guard(image)
            dock.run("rmi", image, check=False)
        return dock.own_containers() + dock.own_networks() + dock.own_volumes() + dock.own_images()

    def _python_toolchain(self) -> None:
        """The Python build image without the network: the acceptance suite's, under our own name."""
        if env("ACCEPT_BUILD_PYTHON_IMAGE"):
            return
        mine = f"{PREFIX}build-python:3.11"
        dock.guard(mine)
        if not dock.image(mine):
            found = sorted((not row["Repository"].startswith("claude-accept-"), f"{row['Repository']}:{row['Tag']}") for row in dock.images()
                           if row["Repository"].endswith("-build-python") and row["Tag"] == "3.11")
            found = [name for _, name in found]
            if not found:
                raise RuntimeError("本机没有 Python 的构建镜像（名字以 -build-python:3.11 结尾）；不联网的话用 ACCEPT_BUILD_PYTHON_IMAGE 指定一个")
            dock.run("tag", found[0], mine)
            self.log(f"Python 构建镜像用 {found[0]}，起名 {mine}")
        os.environ["ACCEPT_BUILD_PYTHON_IMAGE"] = mine

    # ---- the model ----

    def install_model(self, mode: str, upstream: Optional[dict] = None) -> None:
        """Our model under the scripted model's name, which the product's provider already points at."""
        dock.remove_containers([self.model] if dock.container(self.model) else [])
        dock.guard(self.model)
        image, extra = imagery.python_run(), []
        if mode == "relay":
            assert upstream
            image = self._relay_image()
            extra = ["-e", "WALK_UPSTREAM_URL=" + upstream["url"], "-e", "WALK_UPSTREAM_MODEL=" + upstream["model"]]
        # No restart policy: a relay that started again would have lost its key, and must not look as if it ran.
        dock.run("run", "-d", "--name", self.model, "--network", self.stack.net("core"), "--user", "1000:1000", "--read-only", "--cap-drop", "ALL",
                 "--security-opt", "no-new-privileges:true", "--memory", "256m", *extra,
                 "--entrypoint", "/usr/bin/python3", image, "-u", "-I", "-c", MODEL_PROGRAM.read_text(), "8000", mode)
        if mode == "relay":
            if not dock.network(self.model_network):
                dock.create_network(self.model_network, internal=False, subnet=f"{octets(217)}.{self.stack.number * 8 + 5}.0/24")
            dock.run("network", "connect", self.model_network, self.model)
        if not dock.wait_for(lambda: self._model_ready(), 20, 0.5):
            raise RuntimeError("走查的模型没有起来：" + dock.logs(self.model, 20))
        if mode == "relay":
            # Through docker exec's standard input to the relay's loopback port: never an argument, the environment or a file.
            self.model_call("POST", "/walk/key", {"key": upstream["key"]})

    def _model_ready(self) -> bool:
        try:
            self.model_call("GET", "/walk/stats")
            return True
        except (dock.DockerError, ValueError):
            return False

    def _relay_image(self) -> str:
        """An image with Python and the public certificates, for the upstream's TLS."""
        self._python_toolchain()
        for image in (imagery.python_run(), os.environ.get("ACCEPT_BUILD_PYTHON_IMAGE", "")):
            if image and dock.run("run", "--rm", "--network", "none", "--entrypoint", "/bin/sh", image, "-c", "test -s /etc/ssl/certs/ca-certificates.crt", check=False).returncode == 0:
                return image
        raise RuntimeError("没有带公共证书的 Python 镜像，连不了上游的 https")

    def model_call(self, method: str, path: str, body: Optional[dict] = None) -> dict:
        result = dock.run("exec", "-i", self.model, "/usr/bin/python3", "-I", "-c", MODEL_CALL, method, path, data=json.dumps(body or {}).encode(), timeout=60)
        return json.loads(result.stdout)

    def begin(self, scenario: str, max_calls: int, max_total: int) -> None:
        self.model_call("POST", "/walk/begin", {"scenario": scenario, "max_calls": max_calls, "max_total": max_total})

    def script(self, match: str, steps: list, answers: Optional[list] = None, answer: str = "好的。") -> None:
        self.model_call("POST", "/walk/script", {"match": match, "steps": steps, "answers": answers or [], "answer": answer})

    def stats(self) -> dict:
        return self.model_call("GET", "/walk/stats")

    def model_log(self, tail: int = 2000) -> list[dict]:
        rows = []
        for line in dock.logs(self.model, tail).splitlines():
            try:
                value = json.loads(line)
            except ValueError:
                continue
            if isinstance(value, dict):
                rows.append(value)
        return rows

    # ---- the dependency proxy: the acceptance suite's, sealed (no repositories, no way out) ----

    def _proxy_up(self) -> None:
        """Start it with only what the kept cache copy holds; the stack's runner and host are given it by stacks.up(deps=True)."""
        proxies.start(self.stack, "sealed")
        if proxies.state()["cache"]["entries"]:
            return
        kept = cache_copy()
        if kept is None:
            self.log("依赖代理是空的：没有找到验收脚本留下的代理缓存（proxy-<架构>.tar），S22 的“代理里有”会失败")
            return
        proxies.load(kept.read_bytes())
        self.log(f"依赖代理起来了（不联网），缓存来自 {kept.name}")


def cache_copy() -> Optional[Path]:
    """The acceptance suite's copy of an online proxy's cache, in ACCEPT_CACHE or the main checkout's .localagent."""
    name = f"proxy-{dock.server_arch()}.tar"
    places = [Path(env("ACCEPT_CACHE"))] if env("ACCEPT_CACHE") else []
    common = subprocess.run(["git", "rev-parse", "--path-format=absolute", "--git-common-dir"], cwd=Path(__file__).parent, capture_output=True, text=True)
    if common.returncode == 0:
        places.append(Path(common.stdout.strip()).parent / ".localagent" / "accept-cache")
    for place in places:
        if (place / name).is_file():
            return place / name
    return None
