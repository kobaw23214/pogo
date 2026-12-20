"""The product stack's host: the real `pogo -web` of this checkout, two test accounts and a scripted model."""
from __future__ import annotations

import hashlib
import json
import secrets
from pathlib import Path
from typing import Optional

from . import binaries, dock, imagery, wire
from .settings import PREFIX, env
from .tarball import Tree

HOME = "/home/pogo"
ACCOUNTS = ("admin", "bob")


def base_image() -> str:
    """The newest local Pogo image: it has the shell, the sandbox and the account the main program expects."""
    given = env("ACCEPT_POGO_IMAGE")
    if given:
        return given
    found = []
    for row in dock.images("reference=pogo"):
        reference = f"{row['Repository']}:{row['Tag']}"
        detail = dock.image(reference) if "<none>" not in reference else None
        if detail and detail.get("Architecture") == dock.server_arch() and row["Tag"].startswith(("local-", "offline-")):
            found.append((detail.get("Created", ""), reference))
    if not found:
        raise imagery.Missing("本机没有 pogo 的镜像（pogo:local-* 或 pogo:offline-*），可以用 ACCEPT_POGO_IMAGE 指定")
    return max(found)[1]


def _helper(image: str, *args: str, text: str = "") -> dict:
    """One of the program's own print-and-exit helpers; the JSON line it prints last."""
    dock.guard(PREFIX + "helper")
    out = dock.run("run", "--rm", "-i", "--name", PREFIX + "helper", "--network", "none", "--entrypoint", "pogo", image, *args, data=text.encode()).stdout.decode()
    return json.loads([line for line in out.strip().splitlines() if line.startswith("{")][-1])


def start(stack, rev: Optional[str], log, deps: bool = False) -> None:
    image = binaries.product_image(base_image(), rev)
    model = stack.p + "model"
    home = stack.vol("home")
    fresh = dock.volume(home) is None
    if fresh:
        dock.own_volume_for(home, 1000, imagery.python_run())
    if fresh or "accounts" not in stack.tokens:
        users = []
        stack.tokens["accounts"] = {}
        for name in ACCOUNTS:
            token, password = _helper(image, "-gen-token")["token"], secrets.token_hex(16)
            users.append({"username": name, "hash": _helper(image, "-hash-password", text=password + "\n")["hash"], "token": token, **({"admin": True} if name == "admin" else {})})
            stack.tokens["accounts"][name] = token
        files = Tree()
        files.write(".pogo/users.json", json.dumps({"users": users}, indent=1))
        files.write(".pogo/providers.json", json.dumps({
            "default": "accept-model",
            "providers": {"accept": {"base_url": f"http://{model}:8000/v1", "key_env": "ACCEPT_MODEL_KEY", "allow_insecure_http": True}},
            "models": [{"id": "accept-model", "provider": "accept", "context_window": 200000, "max_tokens": 8192}]}, indent=1))
        files.write("workspace/README.md", "# 验收用的工作区\n")
        _load(stack, home, files.tar(root=False))
    dock.remove_containers([c for c in (model,) if dock.container(c)])
    dock.guard(model)
    script = (Path(__file__).resolve().parent / "scripted_model.py").read_text()
    dock.run("run", "-d", "--name", model, "--network", stack.net("core"), "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--restart", "unless-stopped",
             "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-u", "-I", "-c", script, "8000")
    dock.guard(stack.host)
    # Stack state is private to the harness. The product receives only the digest.
    stack.tokens.setdefault("agent_delete", secrets.token_hex(32))
    delete_digest = hashlib.sha256(stack.tokens["agent_delete"].encode()).hexdigest()
    managed = []
    if deps:
        from . import proxy
        managed = ["-v", f"{proxy.ADMIN_VOLUME}:/run/pogo-web/deps", "-e", "POGO_WEB_SERVICE_DEPS_URL=unix:/run/pogo-web/deps/admin.sock", "-e", "POGO_WEB_SERVICE_DEPS_TOKEN_FILE=/run/pogo-web/deps/token"]
    dock.run("create", "--name", stack.host, "--init", "--user", "1000:1000", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--memory", "2g", "--cpus", "2",
             "--pids-limit", "512", "--restart", "unless-stopped", "--tmpfs", "/tmp:size=512m,exec", "--network", stack.net("core"),
             "-v", f"{home}:{HOME}", "-v", f"{stack.vol('admin')}:/run/pogo-web/admin", "-v", f"{stack.vol('registry')}:/run/pogo-web/registry",
             "-e", "POGO_AGENT_DELETE_KEY_SHA256=" + delete_digest,
             "-e", "HOME=" + HOME, "-e", f"POGO_USERS_FILE={HOME}/.pogo/users.json", "-e", "ACCEPT_MODEL_KEY=x", "-e", "POGO_HOST_PRIVATE_DIRS=/run/pogo-web",
             "-e", "POGO_WEB_SERVICE_ENABLED=1", "-e", "POGO_WEB_SERVICE_ROOT=/run/pogo-web/registry", "-e", f"POGO_WEB_SERVICE_INSTALLATION={stack.installation}",
             "-e", f"POGO_WEB_SERVICE_RUNNER_URL=http://{stack.runner}:9090", "-e", "POGO_WEB_SERVICE_RUNNER_TOKEN", "-e", "POGO_WEB_SERVICE_GATEWAY_SOCKET=/run/pogo-web/admin/control.sock",
             *managed, "--entrypoint", "pogo", image, "-web", "-listen", "0.0.0.0:7777", "-C", f"{HOME}/workspace", secrets={"POGO_WEB_SERVICE_RUNNER_TOKEN": stack.tokens["runner"]})
    dock.run("network", "connect", stack.net("control"), stack.host)
    dock.run("start", stack.host)
    headers = {"Authorization": "Bearer " + stack.tokens["accounts"]["admin"]}
    if not dock.wait_for(lambda: wire.call("GET", stack.origin + "/api/sessions", headers=headers)[0] == 200, 60):
        raise RuntimeError("主进程没有起来：" + dock.logs(stack.host, 30))


def _load(stack, volume: str, data: bytes) -> None:
    loader = stack.p + "home-load"
    dock.remove_containers([loader])
    dock.run("create", "--name", loader, "--network", "none", "-v", f"{volume}:{HOME}", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-c", "pass")
    try:
        dock.put_archive(loader, HOME, data)
    finally:
        dock.remove_containers([loader])
