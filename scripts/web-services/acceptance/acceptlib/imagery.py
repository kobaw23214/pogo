"""Which images to use. Anything can be set from the environment; nothing is pulled.

Two images are put together here from images already on the machine, the way
docs/design/web-services.md describes: a Java run image (the Python run image
plus a JRE) and a Python toolchain image (the Python run image plus pip).
"""
from __future__ import annotations

import io
import tarfile
from functools import lru_cache
from typing import Optional

from . import dock
from .settings import PREFIX, env


class Missing(RuntimeError):
    """An image the suite needs is not on this machine."""


def _labelled(profile: str, version: str = "") -> Optional[str]:
    """The newest local image of this architecture that declares the profile."""
    found = []
    for row in dock.images(f"label=io.pogo.web.profile={profile}"):
        reference = f"{row['Repository']}:{row['Tag']}"
        # Another suite's images inherit the labels of what they are made from, and go when it goes.
        if row["Repository"].startswith("claude-") or "<none>" in reference:
            continue
        detail = dock.image(reference)
        if not detail or detail.get("Architecture") != dock.server_arch():
            continue
        labels = (detail.get("Config") or {}).get("Labels") or {}
        if version and labels.get("io.pogo.web.version", version) != version:
            continue
        found.append((detail.get("Created", ""), reference))
    return max(found)[1] if found else None


def _need(reference: Optional[str], what: str, variable: str) -> str:
    if reference and dock.image(reference):
        return reference
    raise Missing(f"本机没有{what}（可以用环境变量 {variable} 指定）")


def pinned(reference: str) -> str:
    """The local image ID, which is how the runner wants its images named."""
    detail = dock.image(reference)
    if not detail:
        raise Missing(f"本机没有镜像 {reference}")
    return detail["Id"]


@lru_cache(maxsize=None)
def python_run() -> str:
    return _need(env("ACCEPT_PYTHON_IMAGE") or _labelled("python-web"), "带 io.pogo.web.profile=python-web 标签的 Python 运行镜像", "ACCEPT_PYTHON_IMAGE")


@lru_cache(maxsize=None)
def node_run() -> str:
    return _need(env("ACCEPT_NODE_IMAGE") or _labelled("node-web"), "带 io.pogo.web.profile=node-web 标签的 Node 运行镜像", "ACCEPT_NODE_IMAGE")


def _build(tag: str, dockerfile: str, network: bool = False) -> str:
    dock.guard(tag)
    if dock.image(tag):
        return tag
    context = io.BytesIO()
    with tarfile.open(fileobj=context, mode="w") as archive:
        info = tarfile.TarInfo("Dockerfile")
        info.size = len(dockerfile.encode())
        archive.addfile(info, io.BytesIO(dockerfile.encode()))
    args = ["build", "-q", "-t", tag]
    if not network:
        args += ["--network", "none"]
    dock.run(*args, "-", data=context.getvalue(), timeout=1800)
    return tag


@lru_cache(maxsize=None)
def java_run(version: str = "17") -> str:
    given = env(f"ACCEPT_JAVA{version}_RUN_IMAGE")
    if given:
        return _need(given, f"Java {version} 运行镜像", f"ACCEPT_JAVA{version}_RUN_IMAGE")
    product = _labelled("java-web", version)
    if product:
        return product
    jre = _need(env(f"ACCEPT_JRE{version}_IMAGE", f"eclipse-temurin:{version}-jre"), f"JRE {version} 镜像", f"ACCEPT_JRE{version}_IMAGE")
    return _build(f"{PREFIX}run-java:{version}", f"""FROM {jre} AS jre
FROM {python_run()}
USER root
COPY --from=jre /opt/java/openjdk /opt/java/openjdk
RUN ln -s /opt/java/openjdk/bin/java /usr/local/bin/java
LABEL io.pogo.web.profile="java-web" io.pogo.web.version="{version}" io.pogo.web.java="/usr/local/bin/java" io.pogo.web.python="/usr/bin/python3"
USER 1000:1000
""")


@lru_cache(maxsize=None)
def toolchain(name: str) -> str:
    """The image a build step of this toolchain runs in (the suite's own reference builds)."""
    if name == "go":
        return _need(env("ACCEPT_BUILD_GO_IMAGE", "golang:1.26-bookworm"), "Go 工具链镜像", "ACCEPT_BUILD_GO_IMAGE")
    if name == "node":
        return _need(env("ACCEPT_BUILD_NODE_IMAGE", "node:24-bookworm-slim"), "Node 工具链镜像", "ACCEPT_BUILD_NODE_IMAGE")
    if name == "java":
        return _need(env("ACCEPT_BUILD_JAVA_IMAGE", "maven:3.9-eclipse-temurin-17"), "Maven 工具链镜像", "ACCEPT_BUILD_JAVA_IMAGE")
    if name == "python":
        given = env("ACCEPT_BUILD_PYTHON_IMAGE")
        if given:
            return _need(given, "Python 工具链镜像", "ACCEPT_BUILD_PYTHON_IMAGE")
        # A few MB from the Debian mirror the run image already uses.
        return _build(f"{PREFIX}build-python:3.11", f"""FROM {python_run()}
USER root
RUN apt-get update && apt-get install -y --no-install-recommends python3-pip ca-certificates && rm -rf /var/lib/apt/lists/*
USER 1000:1000
""", network=True)
    raise ValueError(f"unknown toolchain {name!r}")


def run_image(profile: str, version: str = "") -> str:
    if profile in ("python-web", "go-web"):
        return python_run()
    if profile == "node-web":
        return node_run()
    if profile == "java-web":
        return java_run(version or "17")
    raise ValueError(f"unknown profile {profile!r}")
