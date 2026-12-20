"""The samples with their dependencies inside, so that they build without any network (A2).

This is the one form of "preset dependencies" every project can have today:
go mod vendor, a wheel directory, an npm cache, a Maven repository. Downloading
them needs the network once; the result is kept in the cache directory.
"""
from __future__ import annotations

import io
import tarfile
from pathlib import Path

from . import dock, engine, imagery, samples
from .settings import cache_dir
from .tarball import Tree

# What to run with the network, which directory it leaves, and how the build
# reads that directory instead of the network.
_GO = {"prepare": [{"toolchain": "go", "argv": ["go", "mod", "vendor"]}], "keep": ["vendor"], "build": None, "test": None}
_PYTHON = {
    "prepare": [{"toolchain": "python", "argv": ["python3", "-m", "pip", "download", "-q", "--only-binary", ":all:", "-d", "wheels", "-r", "requirements-dev.txt"]}],
    "keep": ["wheels"],
    "build": [{"toolchain": "python", "argv": ["python3", "-m", "pip", "install", "--no-compile", "--no-index", "--find-links", "wheels", "--target", "deps", "-r", "requirements.txt"]}],
    "test": [{"toolchain": "python", "argv": ["python3", "-m", "pip", "install", "--no-compile", "--no-index", "--find-links", "wheels", "--target", "deps-test", "-r", "requirements-dev.txt"]},
             {"toolchain": "python", "argv": ["python3", "run_tests.py"], "report": "reports/*.xml"}],
}
_NODE = {
    "prepare": [{"toolchain": "node", "argv": ["npm", "ci", "--cache", "/src/npm-cache"]}], "keep": ["npm-cache"],
    "build": [{"toolchain": "node", "argv": ["npm", "ci", "--offline", "--cache", "npm-cache"]}, {"toolchain": "node", "argv": ["npm", "run", "build"]},
              {"toolchain": "node", "argv": ["npm", "prune", "--omit=dev", "--offline", "--cache", "npm-cache"]}],
    "test": [{"toolchain": "node", "argv": ["npm", "ci", "--offline", "--cache", "npm-cache"]}, {"toolchain": "node", "argv": ["npm", "test"], "report": "reports/*.xml"}],
}
_MAVEN_PREPARE = [{"toolchain": "java", "argv": ["mvn", "-B", "-q", "-Dmaven.repo.local=/src/maven-repo", "-DskipTests", "package"]},
                  {"toolchain": "java", "argv": ["mvn", "-B", "-q", "-Dmaven.repo.local=/src/maven-repo", "test"]}]
_MAVEN_BUILD = {"toolchain": "java", "argv": ["mvn", "-B", "-o", "-Dmaven.repo.local=maven-repo", "-DskipTests", "package"]}
_MAVEN_TEST = {"toolchain": "java", "argv": ["mvn", "-B", "-o", "-Dmaven.repo.local=maven-repo", "test"], "report": "target/surefire-reports/*.xml"}
_JAVA = {"prepare": _MAVEN_PREPARE, "keep": ["maven-repo"], "build": [_MAVEN_BUILD], "test": [_MAVEN_TEST]}
_MIXED = {
    "prepare": [{"toolchain": "node", "workdir": "frontend", "argv": ["npm", "ci", "--cache", "/src/frontend/npm-cache"]},
                {"toolchain": "node", "workdir": "frontend", "argv": ["npm", "run", "build"]}, *_MAVEN_PREPARE],
    "keep": ["frontend/npm-cache", "maven-repo"],
    "build": [{"toolchain": "node", "workdir": "frontend", "argv": ["npm", "ci", "--offline", "--cache", "npm-cache"]},
              {"toolchain": "node", "workdir": "frontend", "argv": ["npm", "run", "build"]}, _MAVEN_BUILD],
    "test": [{"toolchain": "node", "workdir": "frontend", "argv": ["npm", "test"], "report": "reports/*.xml"}, _MAVEN_TEST],
}
PLAN = {"go": _GO, "python": _PYTHON, "node": _NODE, "java": _JAVA, "mixed": _MIXED}

# What a sample's dependencies do not depend on, so that a change of these never downloads them again.
_DOCUMENTS = ("pogo-web.json", "README.md", ".env.example")
# Downloads that were kept when the key was made of those as well: the key now, the key then.
_EARLIER = {"2e57fed08f2178ed": "d0eb598e6f2a0653", "6b3e576b16ef8d92": "387995a946f912b3", "48e5738e2ecebb4b": "74af9db6b7db56a8", "9feaab8a87a10201": "b4817db3c44b72ba",
            "a7fbb1eae1ce1517": "c8557076d932865c"}

# Per-machine leftovers of the tools themselves; not dependencies.
_NOISE = ("_remote.repositories", "resolver-status.properties", ".lastUpdated")


def _read(work: engine.Build, folder: str) -> Tree:
    holder = work.key + "-read"
    dock.guard(holder)
    dock.remove_containers([holder])
    dock.run("create", "--name", holder, "--network", "none", "--mount", f"type=volume,src={work.source},dst=/src,volume-nocopy,readonly",
             "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-c", "pass")
    try:
        data = dock.get_archive(holder, "/src/" + folder)
    finally:
        dock.remove_containers([holder])
    tree, prefix = Tree(), folder.rsplit("/", 1)[0] + "/" if "/" in folder else ""
    with tarfile.open(fileobj=io.BytesIO(data)) as archive:
        for member in archive:
            if member.isfile() and not member.name.endswith(_NOISE) and "/_logs/" not in member.name and "/_cacache/tmp/" not in member.name:
                tree.files[prefix + member.name] = (archive.extractfile(member).read(), bool(member.mode & 0o111))
    return tree


def _kept(name: str, base: Tree) -> Path:
    """Where a sample's downloaded dependencies are, or would be."""
    code = base.copy()
    for document in _DOCUMENTS:
        code.files.pop(document, None)
    key = code.digest(marked=False)[:16]
    found = [cache_dir() / f"offline-{name}-{k}-{dock.server_arch()}.tar" for k in (key, _EARLIER.get(key, key))]
    return next((path for path in found if path.exists()), found[0])


def project(name: str, log=print) -> Tree:
    """The sample, its dependencies inside, and a manifest that uses only them."""
    base, plan = samples.tree(name), PLAN[name]
    kept = _kept(name, base)
    if kept.exists():
        dependencies = Tree()
        with tarfile.open(kept) as archive:
            for member in archive:
                if member.isfile():
                    dependencies.files[member.name] = (archive.extractfile(member).read(), bool(member.mode & 0o111))
    else:
        log(f"    （下载 {samples.TITLE[name]} 样例的依赖，只有第一次需要）")
        work = engine.Build(f"offline-{name}")
        work.prepare(base.tar())
        try:
            result = work.run(plan["prepare"], None, engine.Limits(seconds=1200), network="bridge")
            if not result.ok:
                raise RuntimeError(f"准备离线依赖没有成功：{result.message}")
            dependencies = Tree()
            for folder in plan["keep"]:
                dependencies.add(_read(work, folder))
        finally:
            work.cleanup()
        kept.write_bytes(dependencies.tar(root=False))
    manifest = samples.manifest(base)
    for purpose in ("build", "test"):
        if plan[purpose]:
            manifest[purpose] = plan[purpose]
    return samples.set_manifest(base.copy().add(dependencies), manifest)
