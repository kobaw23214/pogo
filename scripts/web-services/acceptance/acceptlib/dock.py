"""A thin layer over the docker command and the Docker socket.

Anything that creates, changes or removes goes through guard(): a name that is
not the suite's own (settings.own) is refused before docker is called.
"""
from __future__ import annotations

import http.client
import io
import json
import os
import socket
import subprocess
import time
import urllib.parse
from functools import lru_cache
from typing import Any, Iterable, Optional, Union

from .settings import env, own


API = env("ACCEPT_DOCKER_API", "1.48")


class DockerError(RuntimeError):
    pass


class Refused(RuntimeError):
    """The suite was about to touch something that is not its own."""


def guard(*names: str) -> None:
    for name in names:
        if not own(name) or any(c in name for c in " /\\*?"):
            raise Refused(f"{name!r} is not one of the suite's own Docker objects")


def run(*args: str, check: bool = True, data: Optional[bytes] = None, timeout: float = 900, secrets: Optional[dict[str, str]] = None) -> subprocess.CompletedProcess:
    """secrets become environment variables of the docker command, for `-e NAME`: never arguments."""
    try:
        result = subprocess.run(["docker", *args], input=data, capture_output=True, timeout=timeout, env={**os.environ, **secrets} if secrets else None)
    except subprocess.TimeoutExpired as error:
        raise DockerError(f"docker {' '.join(args[:3])}… did not finish in {timeout:.0f} s") from error
    if check and result.returncode != 0:
        raise DockerError(f"docker {' '.join(args[:4])}… → {result.returncode}: {result.stderr.decode(errors='replace').strip()[-700:]}")
    return result


def out(*args: str, check: bool = True, timeout: float = 900) -> str:
    return run(*args, check=check, timeout=timeout).stdout.decode(errors="replace").strip()


# ---- reading (any object) ----

def inspect(kind: str, name: str) -> Optional[dict]:
    result = run(kind, "inspect", name, check=False)
    if result.returncode != 0:
        return None
    rows = json.loads(result.stdout)
    return rows[0] if rows else None


def container(name: str) -> Optional[dict]:
    return inspect("container", name)


def image(name: str) -> Optional[dict]:
    return inspect("image", name)


def network(name: str) -> Optional[dict]:
    return inspect("network", name)


def volume(name: str) -> Optional[dict]:
    return inspect("volume", name)


def labels(kind: str, name: str) -> dict:
    """An object's labels; Docker says null for none, and the object may be gone."""
    row = inspect(kind, name) or {}
    return (row.get("Config") or row).get("Labels") or {}


def running(name: str) -> bool:
    row = container(name)
    return bool(row and row["State"]["Running"])


def ip_of(name: str, on: str) -> str:
    row = container(name)
    endpoint = ((row or {}).get("NetworkSettings", {}).get("Networks") or {}).get(on) or {}
    return endpoint.get("IPAddress", "")


@lru_cache(maxsize=1)
def server_arch() -> str:
    arch = out("version", "--format", "{{.Server.Arch}}")
    return {"aarch64": "arm64", "x86_64": "amd64"}.get(arch, arch)


def images(*filters: str) -> list[dict]:
    args = ["images", "--no-trunc", "--format", "{{json .}}"]
    for f in filters:
        args += ["--filter", f]
    return [json.loads(line) for line in out(*args).splitlines() if line.strip()]


def logs(name: str, tail: int = 200) -> str:
    result = run("logs", "--tail", str(tail), name, check=False)
    return (result.stdout + result.stderr).decode(errors="replace")


# ---- listing and removing the suite's own objects ----

def own_containers() -> list[str]:
    names = out("ps", "-a", "--format", "{{.Names}}", check=False).split()
    return sorted(n for n in names if own(n))


def own_volumes() -> list[str]:
    names = out("volume", "ls", "--format", "{{.Name}}", check=False).split()
    return sorted(n for n in names if own(n))


def own_networks() -> list[str]:
    names = out("network", "ls", "--format", "{{.Name}}", check=False).split()
    return sorted(n for n in names if own(n))


def own_images() -> list[str]:
    names = out("images", "--format", "{{.Repository}}:{{.Tag}}", check=False).split()
    return sorted(n for n in names if own(n))


def remove_containers(names: Iterable[str]) -> None:
    names = list(names)
    guard(*names)
    if names:
        run("rm", "-f", *names, check=False)


def remove_volumes(names: Iterable[str]) -> None:
    names = list(names)
    guard(*names)
    for name in names:
        run("volume", "rm", "-f", name, check=False)


def remove_networks(names: Iterable[str]) -> None:
    for name in names:
        guard(name)
        row = network(name)
        for attached in ((row or {}).get("Containers") or {}).values():
            run("network", "disconnect", "-f", name, attached["Name"], check=False)
        run("network", "rm", name, check=False)


# ---- creating ----

def create_network(name: str, internal: bool = False, subnet: str = "", options: Optional[dict[str, str]] = None) -> None:
    guard(name)
    args = ["network", "create"]
    if internal:
        args.append("--internal")
    if subnet:
        args += ["--subnet", subnet]
    for key, value in (options or {}).items():
        args += ["-o", f"{key}={value}"]
    run(*args, name)


def create_volume(name: str) -> None:
    guard(name)
    run("volume", "create", name)


def own_volume_for(name: str, uid: int, image_ref: str) -> None:
    """Create a volume whose root belongs to uid, the way the runner's initializer does it."""
    create_volume(name)
    run("run", "--rm", "--name", f"{name}-init", "--network", "none", "--read-only", "--cap-drop", "ALL", "--cap-add", "CHOWN",
        "--user", "0:0", "--mount", f"type=volume,src={name},dst=/v,volume-nocopy",
        "--entrypoint", "/usr/bin/python3", image_ref, "-I", "-c", f"import os; os.chown('/v', {uid}, {uid})")


# ---- the archive API ----

def _socket_path() -> str:
    host = os.environ.get("DOCKER_HOST", "") or out("context", "inspect", "-f", "{{.Endpoints.docker.Host}}", check=False)
    return host[len("unix://"):] if host.startswith("unix://") else "/var/run/docker.sock"


class _Connection(http.client.HTTPConnection):
    def connect(self) -> None:
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(_socket_path())


def put_archive(name: str, target: str, data: Union[bytes, "os.PathLike[str]"]) -> None:
    """PUT /containers/{id}/archive?copyUIDGID=false, the call the runner makes.

    `docker cp` rewrites the root entry's owner; this keeps the archive's own.
    """
    guard(name)
    if isinstance(data, (bytes, bytearray)):
        body, size = io.BytesIO(data), len(data)
    else:
        body, size = open(data, "rb"), os.path.getsize(data)
    connection = _Connection("localhost", timeout=300)
    try:
        connection.request("PUT", f"/v{API}/containers/{name}/archive?copyUIDGID=false&path={urllib.parse.quote(target, safe='')}",
                           body=body, headers={"Content-Type": "application/x-tar", "Content-Length": str(size)})
        response = connection.getresponse()
        text = response.read()
        if response.status != 200:
            raise DockerError(f"archive PUT {name}:{target} → {response.status} {text[:300]!r}")
    finally:
        connection.close()
        body.close()


def get_archive(name: str, source: str) -> bytes:
    """A tar of one path inside a container (running or not)."""
    connection = _Connection("localhost", timeout=300)
    try:
        connection.request("GET", f"/v{API}/containers/{name}/archive?path={urllib.parse.quote(source, safe='')}")
        response = connection.getresponse()
        data = response.read()
        if response.status != 200:
            raise DockerError(f"archive GET {name}:{source} → {response.status} {data[:300]!r}")
        return data
    finally:
        connection.close()


def wait_for(condition, seconds: float, every: float = 0.25) -> Any:
    """Poll until condition() is truthy; its value, or None when time runs out."""
    deadline = time.monotonic() + seconds
    while True:
        value = condition()
        if value:
            return value
        if time.monotonic() >= deadline:
            return None
        time.sleep(every)
