"""Builds the programs the isolated environment runs, from this checkout or from a commit."""
from __future__ import annotations

import hashlib
import io
import shutil
import subprocess
import tarfile
from pathlib import Path
from typing import Optional

from . import dock, imagery
from .settings import FIXTURES, POGO, PREFIX, out_dir

COMMANDS = {"pogo-web-gateway": "./cmd/pogo-web-gateway", "pogo-web-runner": "./cmd/pogo-web-runner", "pogo-web-check": "./cmd/pogo-web-check"}


def _go() -> bool:
    return shutil.which("go") is not None


def _compile(source: Path, package: str, target: Path) -> None:
    """CGO-free Linux binary for the Docker server's architecture."""
    target.parent.mkdir(parents=True, exist_ok=True)
    flags = ["-trimpath", "-ldflags", "-s -w"]
    if package.endswith("pogo-web-check") and not (source / "webservice" / "manager_builds.go").exists():
        flags += ["-tags", "acceptbaseline"]  # an old commit's Manager builds nothing (A11)
    if _go():
        import os
        environment = {**os.environ, "GOOS": "linux", "GOARCH": dock.server_arch(), "CGO_ENABLED": "0"}
        result = subprocess.run(["go", "build", *flags, "-o", str(target), package], cwd=source, env=environment, capture_output=True, timeout=1800)
        if result.returncode != 0:
            raise RuntimeError(f"go build {package}: {result.stderr.decode(errors='replace')[-2000:]}")
        return
    # No Go on this machine: use the toolchain image, with caches of its own.
    for name in ("gomod", "gocache"):
        dock.create_volume(PREFIX + name)
    dock.run("run", "--rm", "--name", PREFIX + "gobuild", "-e", "CGO_ENABLED=0", "-e", "GOCACHE=/gocache", "-e", "GOFLAGS=-buildvcs=false",
             "-v", f"{source}:/src:ro", "-v", f"{target.parent}:/out", "-v", f"{PREFIX}gomod:/go/pkg/mod", "-v", f"{PREFIX}gocache:/gocache",
             "-w", "/src", imagery.toolchain("go"), "go", "build", *flags, "-o", f"/out/{target.name}", package, timeout=1800)


def source_folder(rev: Optional[str]) -> Path:
    """Where pogo/ of a checkout, a directory or a commit that was built before is, without making a copy of it."""
    if not rev:
        return POGO
    if "/" in rev and (Path(rev) / "pogo" / "go.mod").exists():
        return Path(rev) / "pogo"
    return source_at(rev)


def source_at(rev: Optional[str]) -> Path:
    """pogo/ of this checkout, of a commit, or of a directory; the last two with this checkout's acceptance host laid over."""
    if not rev:
        return POGO
    if "/" in rev and (Path(rev) / "pogo" / "go.mod").exists():
        target = out_dir() / ("dir-" + hashlib.sha256(str(Path(rev).resolve()).encode()).hexdigest()[:12])
        shutil.rmtree(target, ignore_errors=True)
        shutil.copytree(Path(rev) / "pogo", target, symlinks=True, ignore=shutil.ignore_patterns("node_modules", ".git", "testdata"))
        shutil.copytree(POGO / "cmd" / "pogo-web-check", target / "cmd" / "pogo-web-check", dirs_exist_ok=True)
        return target
    repository = POGO.parent
    commit = subprocess.run(["git", "-C", str(repository), "rev-parse", "--verify", f"{rev}^{{commit}}"], capture_output=True, text=True, check=True).stdout.strip()
    target = out_dir() / f"src-{commit[:12]}"
    if not (target / "go.mod").exists():
        archive = subprocess.run(["git", "-C", str(repository), "archive", commit, "pogo/go.mod", "pogo/go.sum", "pogo"], capture_output=True, check=True).stdout
        staging = out_dir() / f"src-{commit[:12]}.part"
        shutil.rmtree(staging, ignore_errors=True)
        with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
            tar.extractall(staging, filter="data") if hasattr(tarfile, "data_filter") else tar.extractall(staging)
        shutil.rmtree(target, ignore_errors=True)
        (staging / "pogo").rename(target)
        shutil.rmtree(staging, ignore_errors=True)
    shutil.copytree(POGO / "cmd" / "pogo-web-check", target / "cmd" / "pogo-web-check", dirs_exist_ok=True)
    return target


def control_image(rev: Optional[str] = None) -> str:
    """One image with the gateway, the runner and the acceptance host. The tag names their content."""
    source = source_at(rev)
    folder = out_dir() / ("bin-" + (source.name if rev else "checkout"))
    for name, package in COMMANDS.items():
        _compile(source, package, folder / name)
    return _image(folder, list(COMMANDS), "control", imagery.python_run())


def product_image(base: str, rev: Optional[str] = None) -> str:
    """The main program over the newest local Pogo image, which has the rest of what it needs."""
    source = source_at(rev)
    folder = out_dir() / ("bin-" + (source.name if rev else "checkout"))
    _compile(source, ".", folder / "pogo")
    return _image(folder, ["pogo"], "pogo", base)


def _image(folder: Path, names: list[str], label: str, base: str, certificates: str = "") -> str:
    from_images = imagery.pinned(base) + (imagery.pinned(certificates) if certificates else "")
    digest = hashlib.sha256((from_images + "".join(hashlib.sha256((folder / n).read_bytes()).hexdigest() for n in names)).encode()).hexdigest()[:12]
    tag = f"{PREFIX}{label}:{digest}"
    dock.guard(tag)
    if dock.image(tag):
        return tag
    context = io.BytesIO()
    lines = [f"FROM {base}", "USER root"]
    if certificates:
        lines = [f"FROM {certificates} AS certificates", *lines, "COPY --from=certificates /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt"]
    with tarfile.open(fileobj=context, mode="w") as archive:
        for name in names:
            data = (folder / name).read_bytes()
            info = tarfile.TarInfo(name)
            info.size, info.mode = len(data), 0o755
            archive.addfile(info, io.BytesIO(data))
            lines.append(f"COPY {name} /usr/local/bin/{name}")
        text = ("\n".join(lines) + "\n").encode()
        info = tarfile.TarInfo("Dockerfile")
        info.size = len(text)
        archive.addfile(info, io.BytesIO(text))
    dock.run("build", "-q", "--network", "none", "-t", tag, "-", data=context.getvalue(), timeout=1800)
    return tag


def has_proxy(rev: Optional[str] = None) -> bool:
    """Whether this code has the dependency proxy at all."""
    return (source_folder(rev) / "cmd" / "pogo-web-deps").exists()


def proxy_image(rev: Optional[str] = None) -> str:
    """The dependency proxy, with public certificates from the Go toolchain's image: it needs nothing else."""
    source = source_at(rev)
    folder = out_dir() / ("bin-" + (source.name if rev else "checkout"))
    _compile(source, "./cmd/pogo-web-deps", folder / "pogo-web-deps")
    return _image(folder, ["pogo-web-deps"], "proxy", imagery.python_run(), certificates=imagery.toolchain("go"))


def probe() -> Path:
    """The probe fixture as a static Linux binary (for toolchains that cannot compile it)."""
    target = out_dir() / "bin-fixtures" / "probe"
    _compile(FIXTURES / "probe", ".", target)
    return target
