"""Where things are and what may be changed from the environment."""
from __future__ import annotations

import os
import platform
import re
from pathlib import Path

ACCEPTANCE = Path(__file__).resolve().parents[1]
POGO = ACCEPTANCE.parents[2]
TESTDATA = POGO / "testdata" / "web-services"
SAMPLES = TESTDATA / "samples"
FIXTURES = TESTDATA / "fixtures"

# Ports the suite must never use, whatever is asked of it.
FORBIDDEN_PORTS = {19770, 19771}

# The first word after the prefix in every name the suite gives anything.
KINDS = frozenset(("admin b build canary check config control core db dbnet delivery edge flags gateway gobuild gocache gomod helper home init "
                   "model names open pogo preset product proxy registry run runner search selftest site upgrade workspaces").split())


def env(name: str, fallback: str = "") -> str:
    return os.environ.get(name, "").strip() or fallback


def checked_prefix(text: str) -> str:
    """The prefix, or an exit that says what is wrong with it.

    Two suites may run side by side, and one's prefix may begin with the
    other's ("claude-x-" and "claude-x-two-"). A name counts as a suite's own
    only when one of KINDS follows the prefix, and no prefix has one of them as
    a later word of its own: so neither suite ever takes the other's objects
    for its own.
    """
    if not re.fullmatch(r"claude-(?:[a-z0-9]+-)+", text) or len(text) > 40:
        raise SystemExit(f"ACCEPT_PREFIX 是 {text!r}：要以 claude- 开头、以 - 结尾，中间是小写字母、数字和单个的连字符，最长 40 个字符")
    taken = sorted(set(text[:-1].split("-")[2:]) & KINDS)
    if taken:
        raise SystemExit(f"ACCEPT_PREFIX 是 {text!r}：第二个词以后不能有 {'、'.join(taken)}，验收脚本自己用这些词给东西起名字")
    return text


# Every container, volume, network and image this suite creates starts with this.
PREFIX = checked_prefix(env("ACCEPT_PREFIX", "claude-accept-"))


def own(name: str) -> bool:
    """Whether a Docker object is this suite's, by its name."""
    return name.startswith(PREFIX) and re.split("[-:]", name[len(PREFIX):], maxsplit=1)[0] in KINDS


def shift() -> int:
    """Which set of ports and networks: 0 unless another suite runs at the same time."""
    text = env("ACCEPT_SHIFT", "0")
    if text not in ("0", "1", "2", "3"):
        raise SystemExit(f"ACCEPT_SHIFT 是 {text!r}：只能是 0 到 3")
    return int(text)


def port(name: str, fallback: int) -> int:
    return int(env(name, str(fallback + 100 * shift())))


def octets(second: int) -> str:
    """The first two octets of one of the suite's own networks."""
    return f"10.{second + 10 * shift()}"


def out_dir() -> Path:
    """Logs, summaries and caches. Outside the repository; safe to delete."""
    base = env("ACCEPT_OUT")
    path = Path(base) if base else Path("/private/tmp" if platform.system() == "Darwin" else "/tmp") / PREFIX.rstrip("-")
    path.mkdir(parents=True, exist_ok=True, mode=0o700)
    return path.resolve()


def cache_dir() -> Path:
    """Downloaded dependencies for the offline builds (A2). Large; kept between runs."""
    path = Path(env("ACCEPT_CACHE")) if env("ACCEPT_CACHE") else out_dir() / "cache"
    path.mkdir(parents=True, exist_ok=True, mode=0o700)
    return path.resolve()
