"""Dependencies an administrator gives every build: a volume builds read and cannot change (A2).

The runner's -dependencies-volume is that volume; today only Maven reads it (its
maven directory is a repository). What goes in is what the samples' offline
builds need, and with ACCEPT_PRESET_MAVEN a Maven repository of this machine.
"""
from __future__ import annotations

from pathlib import Path

from . import dock, imagery, offline
from .settings import PREFIX, env
from .tarball import Tree

VOLUME = PREFIX + "preset"
LANGUAGES = {"java": "Maven"}


def why_not(language: str, flags: list[str] | None = None) -> str:
    """Why builds in a language cannot be given preset dependencies; empty when they can."""
    if language not in LANGUAGES:
        return "平台现在只有 Maven 的预置依赖（runner 的 -dependencies-volume），别的语言要等第三批"
    if flags is not None and "dependencies-volume" not in flags:
        return "这个 runner 没有 -dependencies-volume"
    return ""


def volume() -> str:
    """The volume, filled; made once and kept until the environment is removed."""
    if dock.volume(VOLUME):
        return VOLUME
    base = imagery.python_run()
    dock.own_volume_for(VOLUME, 1000, base)
    tree = Tree()
    for name in ("java", "mixed"):
        for path, value in offline.project(name).files.items():
            if path.startswith("maven-repo/"):
                tree.files["maven/" + path.removeprefix("maven-repo/")] = value
    loader = VOLUME + "-load"
    dock.remove_containers([loader])
    dock.guard(loader)
    dock.run("create", "--name", loader, "--network", "none", "--mount", f"type=volume,src={VOLUME},dst=/deps,volume-nocopy", "--entrypoint", "/usr/bin/python3", base, "-c", "pass")
    try:
        dock.put_archive(loader, "/deps", tree.tar(root=False))
    finally:
        dock.remove_containers([loader])
    given = env("ACCEPT_PRESET_MAVEN")
    if given:
        dock.run("run", "--rm", "--name", loader, "--network", "none", "--user", "0:0", "--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER",
                 "-v", f"{Path(given).resolve()}:/from:ro", "--mount", f"type=volume,src={VOLUME},dst=/deps,volume-nocopy", "--entrypoint", "/bin/sh", base,
                 "-ec", "cp -R /from/. /deps/maven/; chown -R 1000:1000 /deps/maven", timeout=1800)
    return VOLUME


def use(item, make) -> None:
    """Run the rest of an item with the preset dependencies given to every build of a stack."""
    from . import stack
    stack.reconfigure(item, make, preset=True)
