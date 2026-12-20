"""The result of one acceptance item: 通过, 没过 or 跳过, and why."""
from __future__ import annotations

import json
import os
import sys
import time
import traceback
from dataclasses import dataclass, field
from typing import Callable

PASS, FAIL, SKIP, NOTE = "通过", "没过", "跳过", "提示"
STUB = os.environ.get("ACCEPT_STUB") == "1"
# To run some parts of a script again: their function names, separated by commas.
ONLY = [name for name in os.environ.get("ACCEPT_PART", "").split(",") if name]
EXIT = {PASS: 0, FAIL: 1, SKIP: 3}


class Skip(Exception):
    """The item, or the rest of it, cannot be judged here; the text says why."""


class Stop(Exception):
    """A check failed that the following ones depend on; the reason is already recorded."""


@dataclass
class Check:
    text: str
    result: str
    detail: str = ""
    layer: str = ""
    control: bool = False


@dataclass
class Item:
    code: str
    what: str
    expect: str
    checks: list[Check] = field(default_factory=list)
    started: float = field(default_factory=time.monotonic)
    cleanups: list[Callable[[], None]] = field(default_factory=list)
    inside: int = 0

    # ---- recording ----

    def check(self, text: str, ok: bool, detail: str = "", layer: str = "", control: bool = False) -> bool:
        """Record one check. A control check is about today's behaviour, not about the item's own demand."""
        return self._add(Check(text, PASS if ok else FAIL, detail, layer, control)) == PASS

    def need(self, text: str, ok: bool, detail: str = "", layer: str = "") -> None:
        """A check the rest depends on."""
        if not self.check(text, ok, detail, layer):
            raise Stop()

    def skip(self, text: str, reason: str, layer: str = "") -> None:
        self._add(Check(text, SKIP, reason, layer))

    def note(self, text: str, detail: str = "", layer: str = "") -> None:
        """Something worth saying that decides nothing."""
        self._add(Check(text, NOTE, detail, layer))

    def _add(self, check: Check) -> str:
        self.checks.append(check)
        mark = {PASS: "✓", FAIL: "✗", SKIP: "–", NOTE: "!"}[check.result]
        where = f"[{check.layer}] " if check.layer else ""
        also = "（对照）" if check.control else ""
        detail = f"：{check.detail}" if check.detail else ""
        print(f"    {mark} {where}{check.text}{also}{detail}", flush=True)
        return check.result

    def cleanup(self, action: Callable[[], None]) -> None:
        self.cleanups.append(action)

    def part(self, body: Callable[..., None], *arguments) -> None:
        """One half of an item: whatever stops it, the other half is still judged."""
        title = (body.__doc__ or body.__name__).strip().splitlines()[0]
        if not self.inside and ONLY and body.__name__ not in ONLY:
            self.skip(title, "这次没有跑（ACCEPT_PART）")
            return
        self.inside += 1
        try:
            body(self, *arguments)
        except Stop:
            pass
        except Skip as skip:
            self.skip(title, str(skip))
        except Exception as error:
            self.check(title, False, f"{type(error).__name__}: {error}")
            if os.environ.get("ACCEPT_TRACE"):
                traceback.print_exc()
        finally:
            self.inside -= 1

    # ---- verdict ----

    @property
    def result(self) -> str:
        results = {c.result for c in self.checks}
        if FAIL in results:
            return FAIL
        main = [c for c in self.checks if not c.control and c.result != NOTE]
        if main and all(c.result == SKIP for c in main):
            return SKIP
        return PASS if PASS in results else SKIP

    @property
    def reason(self) -> str:
        if self.result == PASS:
            skipped = [c for c in self.checks if c.result == SKIP]
            return f"其中 {len(skipped)} 项跳过：" + "；".join(_first(f"{c.text}（{c.detail}）") for c in skipped) if skipped else ""
        rows = [c for c in self.checks if c.result == self.result]
        texts: list[str] = []
        for c in rows:
            text = _first(c.detail or c.text)
            if text not in texts:
                texts.append(text)
        more = f"（另有 {len(texts) - 2} 项）" if len(texts) > 2 else ""
        return "；".join(texts[:2]) + more

    def record(self) -> dict:
        return {"stub": STUB, "code": self.code, "what": self.what, "expect": self.expect, "result": self.result, "reason": self.reason,
                "seconds": round(time.monotonic() - self.started, 1), "checks": [vars(c) for c in self.checks]}


def _first(text: str, limit: int = 160) -> str:
    text = " ".join(str(text).split())
    return text if len(text) <= limit else text[:limit - 1] + "…"


def main(code: str, what: str, expect: str, body: Callable[[Item], None]) -> None:
    """Run one item as a program: prints every check and the verdict, and exits 0, 1 or 3."""
    item = Item(code, what, expect)
    if STUB:
        print("（构建用的是替身：下面的结果只说明脚本能用，不算验收）", flush=True)
    print(f"{code} {what} —— 应当：{expect}", flush=True)
    try:
        body(item)
    except Skip as skip:
        item.skip("这一条", str(skip))
    except Stop:
        pass
    except KeyboardInterrupt:
        item.check("这一条", False, "被中断")
    except Exception as error:  # a script's own failure must never look like a pass
        item.check("脚本没有跑完", False, f"{type(error).__name__}: {error}")
        traceback.print_exc()
    finally:
        for action in reversed(item.cleanups):
            try:
                action()
            except Exception as error:
                print(f"    （清理时：{type(error).__name__}: {error}）", flush=True)
    if not item.checks:
        item.skip("这一条", "没有任何一项能判断")
    tail = f"：{item.reason}" if item.reason else ""
    print(f"  → {item.code} {'（替身）' if STUB else ''}{item.result}{tail}", flush=True)
    target = os.environ.get("ACCEPT_RESULT")
    if target:
        with open(target, "w", encoding="utf-8") as file:
            json.dump(item.record(), file, ensure_ascii=False, indent=1)
    sys.exit(EXIT[item.result])
