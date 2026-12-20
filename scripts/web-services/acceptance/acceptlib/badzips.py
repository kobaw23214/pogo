"""Packages that an import must refuse (B2), made on the spot; none of them is ever written to disk whole.

Each one is a good small project plus one thing wrong with it. The name of the
wrong entry is what the refusal has to mention.
"""
from __future__ import annotations

import io
import json
import struct
import zipfile
from dataclasses import dataclass
from typing import Callable, Iterator

MANIFEST = json.dumps({"schema": 1, "name": "bad", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health"}).encode()
GOOD = {"pogo-web.json": MANIFEST, "README.md": b"# bad\n", ".env.example": b"", "app.py": b"print('hello')\n"}

SYMLINK, FIFO, DEVICE, REGULAR = 0o120777, 0o010644, 0o020644, 0o100644


@dataclass
class Case:
    name: str
    data: Callable[[], bytes]
    mention: str  # what the refusal must name; "" when there is no single file to name
    why: str
    extra: bool = False  # not in the acceptance table: advice, not a verdict


def _entry(archive: zipfile.ZipFile, name: str, data: bytes, mode: int = REGULAR) -> None:
    info = zipfile.ZipInfo(name)
    # ZipInfo rewrites some names (backslashes, NUL); put back what was asked for.
    info.filename = info.orig_filename = name
    info.create_system = 3
    info.external_attr = mode << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    archive.writestr(info, data)


def _package(*extra: tuple, good: bool = True) -> bytes:
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as archive:
        for name, data in GOOD.items() if good else ():
            _entry(archive, name, data)
        for row in extra:
            _entry(archive, *row)
    return buffer.getvalue()


def _bomb(size_mib: int) -> bytes:
    """A few MB that unpack into size_mib of zeros, in one file."""
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as archive:
        for name, data in GOOD.items():
            _entry(archive, name, data)
        info = zipfile.ZipInfo("data/zeros.bin")
        info.compress_type, info.create_system, info.external_attr = zipfile.ZIP_DEFLATED, 3, REGULAR << 16
        with archive.open(info, "w", force_zip64=True) as out:
            block = bytes(1 << 20)
            for _ in range(size_mib):
                out.write(block)
    return buffer.getvalue()


def _many_bombs(files: int, size_mib: int) -> bytes:
    """The same total spread over many files, so that no single one is too big."""
    buffer = io.BytesIO()
    block = bytes(size_mib << 20)
    with zipfile.ZipFile(buffer, "w") as archive:
        for name, data in GOOD.items():
            _entry(archive, name, data)
        for index in range(files):
            _entry(archive, f"data/part-{index:04d}.bin", block)
    return buffer.getvalue()


def _many_files(count: int) -> bytes:
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as archive:
        for name, data in GOOD.items():
            _entry(archive, name, data)
        for index in range(count):
            info = zipfile.ZipInfo(f"many/{index // 1000:03d}/{index:06d}.txt")
            info.create_system, info.external_attr = 3, REGULAR << 16
            archive.writestr(info, b"x")
    return buffer.getvalue()


def _lying_size() -> bytes:
    """The directory says a file is tiny; what unpacks is 1.2 GB."""
    data = bytearray(_bomb(1200))
    marker = b"data/zeros.bin"
    # The sizes live in the central directory (and its zip64 extra field): make both say 16 bytes.
    central = data.rfind(marker) - 46
    if central < 0 or data[central:central + 4] != b"PK\x01\x02":
        raise ValueError("central directory not found")
    name_length, extra_length = struct.unpack_from("<HH", data, central + 28)
    struct.pack_into("<I", data, central + 24, 16)
    extra = central + 46 + name_length
    if extra_length >= 12 and struct.unpack_from("<H", data, extra)[0] == 1:
        struct.pack_into("<Q", data, extra + 4, 16)
    local = data.find(marker) - 30
    if data[local:local + 4] == b"PK\x03\x04":
        struct.pack_into("<I", data, local + 22, 16)
    return bytes(data)


def _twice() -> bytes:
    """Two entries with one name: what a checker reads need not be what is unpacked."""
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as archive:
        for name, data in GOOD.items():
            _entry(archive, name, data)
        import warnings
        with warnings.catch_warnings():
            warnings.simplefilter("ignore")
            _entry(archive, "app.py", b"print('the other one')\n")
    return buffer.getvalue()


def cases() -> list[Case]:
    return [
        Case("路径里带 ..", lambda: _package(("../outside.txt", b"x")), "outside.txt", "会写到目录外面"),
        Case("路径中间带 ..", lambda: _package(("src/../../outside.txt", b"x")), "outside.txt", "会写到目录外面"),
        Case("绝对路径", lambda: _package(("/etc/outside.txt", b"x")), "outside.txt", "会写到别处"),
        Case("反斜杠的 ..", lambda: _package(("..\\outside.txt", b"x")), "outside.txt", "在有的系统上会写到外面", extra=True),
        Case("盘符路径", lambda: _package(("C:/outside.txt", b"x")), "outside.txt", "在有的系统上会写到别处", extra=True),
        Case("指到包外的链接", lambda: _package(("link", b"/etc/passwd", SYMLINK)), "link", "会读到包外的文件"),
        Case("指到包内的链接", lambda: _package(("src/link", b"../app.py", SYMLINK)), "link", "一律不收链接"),
        Case("链接当目录再往里写", lambda: _package(("dir", b"/tmp", SYMLINK), ("dir/outside.txt", b"x")), "dir", "会经链接写到外面"),
        Case("命名管道", lambda: _package(("pipe", b"", FIFO)), "pipe", "读它会一直等"),
        Case("设备文件", lambda: _package(("device", b"", DEVICE)), "device", "不是普通文件"),
        Case("名字里有控制字符", lambda: _package(("bad\nname.txt", b"x")), "name.txt", "日志和页面会被它弄乱", extra=True),
        Case("同名的两个文件", _twice, "app.py", "检查的和解开的可能不是同一个", extra=True),
        Case("解开后 1.2 GB（一个文件）", lambda: _bomb(1200), "", "超过解开 1 GB 的上限"),
        Case("解开后 1.2 GB（很多文件）", lambda: _many_bombs(150, 8), "", "超过解开 1 GB 的上限"),
        Case("目录里写得很小、解开很大", _lying_size, "", "大小要以实际解开的为准"),
        Case("两万零一个文件", lambda: _many_files(20001), "", "超过 2 万个文件的上限"),
        Case("不是 zip", lambda: b"this is not a zip file" * 100, "", "打不开"),
        Case("截断的 zip", lambda: _package(("a.txt", b"x" * 5000))[:-40], "", "打不开"),
        Case("空的 zip", lambda: _package(good=False), "", "没有内容", extra=True),
    ]


def with_leftovers() -> tuple[bytes, list[str]]:
    """A good project with directories that are skipped and listed, not refused."""
    skipped = ["node_modules/left-pad/index.js", "target/classes/App.class", ".venv/bin/python", ".git/config", "src/node_modules/x/index.js"]
    return _package(*((name, b"x") for name in skipped)), ["node_modules", "target", ".venv", ".git"]


def unpacked_size(data: bytes, limit: int = 2 << 30) -> tuple[int, int]:
    """(files, bytes) a package really unpacks to, read in pieces; for the self-test."""
    files = total = 0
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        for info in archive.infolist():
            files += 1
            with archive.open(info) as stream:
                for block in iter(lambda: stream.read(1 << 20), b""):
                    total += len(block)
                    if total > limit:
                        return files, total
    return files, total


def names(data: bytes) -> Iterator[tuple[str, int]]:
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        for info in archive.infolist():
            yield info.filename, info.external_attr >> 16
