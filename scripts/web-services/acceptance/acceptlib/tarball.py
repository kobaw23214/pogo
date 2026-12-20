"""Source trees as tar archives: real modification times, execute bits, owner 1000."""
from __future__ import annotations

import fnmatch
import hashlib
import io
import os
import tarfile
import time
from pathlib import Path
from typing import Iterator, Optional

# What an import leaves out (docs/design/web-services.md 3.5), and what a person's checkout may hold.
SKIPPED = {".git", "node_modules", "target", ".venv", "venv", "__pycache__", "dist", "dist-test", "deps", "deps-test", "reports", "data", ".DS_Store"}


class Tree:
    """An in-memory project: path → (bytes, executable). Paths use forward slashes."""

    def __init__(self, files: Optional[dict[str, tuple[bytes, bool]]] = None) -> None:
        self.files: dict[str, tuple[bytes, bool]] = dict(files or {})

    @classmethod
    def read(cls, root: Path, skip: Optional[set[str]] = None) -> "Tree":
        skip = SKIPPED if skip is None else skip
        tree = cls()
        for folder, dirs, names in os.walk(root):
            dirs[:] = sorted(d for d in dirs if d not in skip)
            for name in sorted(names):
                path = Path(folder) / name
                if name in skip or path.is_symlink() or not path.is_file():
                    continue
                tree.files[path.relative_to(root).as_posix()] = (path.read_bytes(), bool(path.stat().st_mode & 0o111))
        return tree

    def copy(self) -> "Tree":
        return Tree(self.files)

    def text(self, path: str) -> str:
        return self.files[path][0].decode("utf-8")

    def write(self, path: str, data, executable: bool = False) -> "Tree":
        self.files[path] = (data.encode("utf-8") if isinstance(data, str) else bytes(data), executable)
        return self

    def replace(self, path: str, old: str, new: str) -> "Tree":
        before = self.text(path)
        if before.count(old) != 1:
            raise ValueError(f"{path} holds {before.count(old)} copies of {old!r}, expected one")
        return self.write(path, before.replace(old, new), self.files[path][1])

    def add(self, other: "Tree", under: str = "") -> "Tree":
        for path, value in other.files.items():
            self.files[f"{under}/{path}" if under else path] = value
        return self

    def matching(self, pattern: str) -> Iterator[str]:
        for path in sorted(self.files):
            if fnmatch.fnmatch(path, pattern):
                yield path

    def size(self) -> int:
        return sum(len(data) for data, _ in self.files.values())

    def ordered(self) -> list[str]:
        """Paths in the order a directory walk visits them, which is the order of the host's snapshots."""
        return sorted(self.files, key=lambda path: path.split("/"))

    def digest(self, marked: bool = True) -> str:
        """The digest of a build's source as the host computes it (snapshot.go): names, sizes, contents and, when
        marked, whether a file can be executed. Not times. Without the mark it is the digest of a website's snapshot."""
        total = hashlib.sha256()
        for path in self.ordered():
            data, executable = self.files[path]
            total.update(digest_line(path, data, executable and marked))
        return total.hexdigest()

    def tar(self, uid: int = 1000, mtime: Optional[float] = None, root: bool = True) -> bytes:
        when = int(time.time() if mtime is None else mtime)
        buffer = io.BytesIO()
        with tarfile.open(fileobj=buffer, mode="w", format=tarfile.PAX_FORMAT) as archive:
            if root:
                archive.addfile(_folder(".", uid, when))
            made: set[str] = set()
            for path in self.ordered():
                parts = path.split("/")[:-1]
                for depth in range(1, len(parts) + 1):
                    folder = "/".join(parts[:depth])
                    if folder not in made:
                        made.add(folder)
                        archive.addfile(_folder(folder, uid, when))
                data, executable = self.files[path]
                info = tarfile.TarInfo(path)
                info.size, info.mode, info.uid, info.gid, info.mtime = len(data), 0o755 if executable else 0o644, uid, uid, when
                archive.addfile(info, io.BytesIO(data))
        return buffer.getvalue()


def digest_line(path: str, data: bytes, executable: bool) -> bytes:
    return f"{path}\0{len(data)}\0{hashlib.sha256(data).hexdigest()}{chr(0) + 'x' if executable else ''}\n".encode()


def _folder(name: str, uid: int, when: int) -> tarfile.TarInfo:
    info = tarfile.TarInfo(name)
    info.type, info.mode, info.uid, info.gid, info.mtime = tarfile.DIRTYPE, 0o755, uid, uid, when
    return info


def control_tar(files: dict[str, bytes]) -> bytes:
    """Root-owned, read-only files for a control volume."""
    buffer = io.BytesIO()
    when = int(time.time())
    with tarfile.open(fileobj=buffer, mode="w") as archive:
        archive.addfile(_folder(".", 0, when))
        for name, data in sorted(files.items()):
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.uid, info.gid, info.mtime = len(data), 0o444, 0, 0, when
            archive.addfile(info, io.BytesIO(data))
    return buffer.getvalue()


def untar(data: bytes) -> dict[str, tuple[bytes, int]]:
    """Regular files in a tar: name → (bytes, mode)."""
    files: dict[str, tuple[bytes, int]] = {}
    with tarfile.open(fileobj=io.BytesIO(data)) as archive:
        for member in archive:
            if member.isfile():
                files[member.name] = (archive.extractfile(member).read(), member.mode)
    return files
