#!/usr/bin/env python3
"""Runs acceptance items one after another and prints the verdicts.

    run.py                 everything
    run.py A               phase one (A), two (B) or three (C), or interfaces beyond the table (D)
    run.py A9 B2 c03       only these

Each item is a program of its own in checks/, and can be run by itself. Logs, a
JSON file and a Markdown table go to the output directory (ACCEPT_OUT).
"""
from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

from acceptlib import report, stack  # noqa: E402
from acceptlib.settings import PREFIX, out_dir  # noqa: E402

# The longest an item may take before it counts as stuck (seconds).
LIMITS = {"A1": 5400, "A2": 5400, "B10": 3600, "C4": 7200}


def scripts() -> dict[str, Path]:
    found = {}
    for path in sorted((HERE / "checks").glob("[abcd][0-9][0-9].py")):
        found[path.stem[0].upper() + str(int(path.stem[1:]))] = path
    return found


def chosen(words: list[str]) -> list[tuple[str, Path]]:
    rows, every = [], scripts()
    if not words:
        return list(every.items())
    for word in words:
        word = re.sub(r"^([abcd])0*(\d)", r"\1\2", word.lower().removesuffix(".py")).upper()
        match = [(code, path) for code, path in every.items() if code == word or (len(word) == 1 and code.startswith(word))]
        if not match:
            raise SystemExit(f"没有 {word} 这一条")
        rows += [row for row in match if row not in rows]
    return rows


def main() -> int:
    items = chosen([a for a in sys.argv[1:] if not a.startswith("-")])
    stamp = time.strftime("%Y%m%d-%H%M%S")
    folder = out_dir() / f"run-{stamp}"
    folder.mkdir(parents=True)
    up = [s.name for s in (stack.core(), stack.product()) if s.is_up()]
    print(f"环境（{PREFIX}*）：{'、'.join(up) or '一套都没起（多数会跳过，先跑 ./up.sh --stack all）'}；结果在 {folder}\n", flush=True)
    results = []
    for code, path in items:
        target = folder / f"{path.stem}.json"
        log = folder / f"{path.stem}.log"
        started = time.monotonic()
        with open(log, "w", encoding="utf-8") as out:
            process = subprocess.Popen([sys.executable, str(path)], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env={**os.environ, "ACCEPT_RESULT": str(target), "PYTHONUNBUFFERED": "1"},
                                       cwd=path.parent, text=True, encoding="utf-8", errors="replace")
            stuck = threading.Timer(LIMITS.get(code, 2400), process.kill)
            stuck.start()
            for line in process.stdout:
                print(line, end="", flush=True)
                out.write(line)
            process.wait()
            stuck.cancel()
        if target.exists():
            row = json.loads(target.read_text())
        else:
            row = {"code": code, "what": path.read_text().splitlines()[1].strip('"'), "expect": "", "result": report.FAIL, "reason": f"脚本没有跑完（退出码 {process.returncode}，看 {log}）", "checks": [],
                   "seconds": round(time.monotonic() - started, 1)}
        results.append(row)
    (folder / "results.json").write_text(json.dumps(results, ensure_ascii=False, indent=1))
    lines = ["| 编号 | 做什么 | 结果 | 为什么 | 用时 |", "| --- | --- | --- | --- | --- |"]
    lines += [f"| {r['code']} | {r['what']} | {r['result']} | {r['reason'].replace('|', '/')} | {r['seconds']:.0f} 秒 |" for r in results]
    (folder / "summary.md").write_text("\n".join(lines) + "\n")
    print("\n" + "=" * 24 + " 汇总 " + "=" * 24)
    for r in results:
        print(f"{r['code']:<4} {r['result']}  {r['what']}{'：' + r['reason'] if r['reason'] else ''}")
    counts = {kind: sum(1 for r in results if r["result"] == kind) for kind in (report.PASS, report.FAIL, report.SKIP)}
    print("、".join(f"{kind} {n}" for kind, n in counts.items()) + f"（共 {len(results)} 条；{folder}）")
    return 1 if counts[report.FAIL] else 0


if __name__ == "__main__":
    sys.exit(main())
