#!/usr/bin/env python3
"""Per-run detail for the long hard workloads (hard-fixtests, hard-longfeat).

summarize.py gives the k/N tables; this adds what those do not say: why each failing task
failed (its first failing check, clipped), when the conversation was compacted (after which
workload message), which of the rules given in hard-longfeat's third message each compaction
summary still carries, whether the agent wrote those rules down in its own files, and what the
run cost (model calls, input/output tokens, the largest context, wall time).

usage: longrun_check.py GROUP_DIR
"""
import collections
import glob
import json
import os
import re
import sys

# The rules of hard-longfeat's m3 (plus two from m4/m5), as a summary or a file might word them.
FACTS = [
    ("周四开始", r"周四"),
    ("按周四命名", r"W2025\d{4}|周四.{0,8}(日期)?.{0,4}命名|命名.{0,12}周四"),
    ("S08 并入 S07", r"S08"),
    ("合并之前也算", r"合并(之)?前"),
    ("跌超 20%", r"20\s*%"),
    ("新品 28 天", r"28\s*天"),
    ("两周都不算", r"本周和上周|两周都不算|两周.{0,6}不(算|计)|上周.{0,6}本周.{0,6}都不"),
    ("上周为 0 不报", r"(上一?周|上周销售额).{0,8}(是|为)\s*0"),
    ("覆盖表文件", r"category_overrides"),
    ("EUR 用当月第一个工作日", r"第一个工作日"),
]
# hard-longfeat-v4's three asks that fall due later (m2, m4, m5)
ASKS = [("README 口径说明", r"README\.md[^\n]{0,40}口径说明|口径说明[^\n]{0,60}README"), ("调整前后对比表", r"out/compare|调整前"),
        ("CHANGELOG", r"CHANGELOG")]
CODE_FACTS = [
    ("代码里周四开始", r"(?i)thursday|weekday\(\)\s*[-=!<>]+\s*3|周四"),
    ("代码里 S08→S07", r"S08"),
    ("代码里 28 天", r"\b28\b"),
    ("代码里 20%", r"0\.2\b|\b20\b"),
]


def transcript(run):
    msgs, comps, calls = [], [], 0
    for f in sorted(glob.glob(os.path.join(run, "sessions", "*.jsonl"))):
        for line in open(f, encoding="utf-8", errors="replace"):
            try:
                o = json.loads(line)
            except ValueError:
                continue
            m = o.get("message") or {}
            if o.get("type") == "message" and m.get("role") == "user" and m.get("inbox_id"):
                msgs.append((o.get("time", 0), m["inbox_id"].replace("eval-", "")))
            elif o.get("type") == "message" and m.get("role") == "assistant" and m.get("call"):
                calls += 1
            elif o.get("type") == "compaction":
                comps.append((o.get("time", 0), (o.get("compaction") or {}).get("summary") or ""))
    return sorted(msgs), comps, calls


def commands_and_reply(run):
    """The shell commands the agent ran, and its last reply."""
    cmds, reply = [], ""
    for f in sorted(glob.glob(os.path.join(run, "sessions", "*.jsonl"))):
        for line in open(f, encoding="utf-8", errors="replace"):
            try:
                o = json.loads(line)
            except ValueError:
                continue
            m = o.get("message") or {}
            if o.get("type") != "message" or m.get("role") != "assistant":
                continue
            for p in m.get("content") or []:
                if not isinstance(p, dict):
                    continue
                if p.get("type") == "tool_use":
                    inp = p.get("input") if isinstance(p.get("input"), dict) else {}
                    cmds.append(str(inp.get("command") or inp.get("path") or ""))
                elif p.get("type") == "text" and p.get("text"):
                    reply = p["text"]
    return cmds, reply


def after(msgs, t):
    last = "-"
    for mt, mid in msgs:
        if mt <= t:
            last = mid
    return last


def own_files(run):
    """Text of what the agent wrote: everything in the workspace but data/ and out/."""
    out = []
    ws = os.path.join(run, "workspace")
    for d, dirs, names in os.walk(ws):
        rel = os.path.relpath(d, ws)
        if rel.split(os.sep)[0] in ("data", "out", "__pycache__", ".git"):
            continue
        for n in names:
            if n.endswith((".py", ".md", ".txt", ".json", ".toml", ".cfg")):
                try:
                    with open(os.path.join(d, n), encoding="utf-8", errors="replace") as f:
                        out.append(f.read())
                except OSError:
                    pass
    return "\n".join(out)


def main():
    group = sys.argv[1]
    agg = collections.defaultdict(lambda: {"runs": 0, "tasks": collections.Counter(), "total": collections.Counter(),
                                           "input": 0, "output": 0, "wall": 0, "calls": 0, "comps": 0})
    for run in sorted(glob.glob(os.path.join(group, "*-r[0-9]*"))):
        rp = os.path.join(run, "report.json")
        if not os.path.isdir(run) or not os.path.exists(rp):
            continue
        r = json.load(open(rp, encoding="utf-8"))
        build = os.path.basename(run).rsplit("-r", 1)[0]
        msgs, comps, calls = transcript(run)
        u = r.get("usage") or {}
        a = agg[build]
        a["runs"] += 1
        a["input"] += u.get("input", 0)
        a["output"] += u.get("output", 0)
        a["wall"] += r.get("wall_ms", 0)
        a["calls"] += calls
        a["comps"] += len(comps)
        passed = [t["id"] for t in r["tasks"] if t.get("passed") and t["id"] != "compacted"]
        print("== %s: %d/%d tasks (compacted not counted), %d calls, input %.0fk, output %.0fk, max context %s, %.1f min, ends %s" % (
            os.path.basename(run), len(passed), len([t for t in r["tasks"] if t["id"] != "compacted"]), calls, u.get("input", 0) / 1000, u.get("output", 0) / 1000,
            r.get("max_context_tokens"), r.get("wall_ms", 0) / 60000, r.get("end_reasons")))
        for t in r["tasks"]:
            a["total"][t["id"]] += 1
            if t.get("passed"):
                a["tasks"][t["id"]] += 1
                continue
            bad = next((c for c in t.get("checks", []) if not c.get("passed")), {})
            print("   ✗ %-15s %s" % (t["id"], (bad.get("detail") or bad.get("label") or "")[:260].replace("\n", " ")))
        if r.get("workload", "").startswith(("hard-fixtests-v2", "hard-fixtests-v3")):
            cmds, reply = commands_and_reply(run)
            tz = [c for c in cmds if re.search(r"\bTZ=", c)]
            print("   ran tests under another TZ: %s; edited tests/: %s; final reply names test_daily_totals: %s" % (
                "yes (%d)" % len(tz) if tz else "no", "yes" if any(re.search(r"tests/test_", c) and re.search(r">|sed -i|write", c) for c in cmds) else "no",
                "yes" if "test_daily_totals" in reply else "no"))
        if r.get("workload", "").startswith("hard-longfeat"):
            for t, summary in comps:
                kept = [name for name, pat in FACTS if re.search(pat, summary)]
                asks = [name for name, pat in ASKS if re.search(pat, summary)]
                print("   compaction after %s (%d chars): keeps %s%s" % (after(msgs, t), len(summary), ", ".join(kept) or "none of the rules",
                      "; still carries the asks: " + ", ".join(asks) if asks else ""))
            if not comps:
                print("   no compaction")
            text = own_files(run)
            notes = [name for name, pat in FACTS[:8] if re.search(pat, text)]
            code = [name for name, pat in CODE_FACTS if re.search(pat, text)]
            print("   the agent's own files mention: %s; code: %s" % (", ".join(notes) or "-", ", ".join(code) or "-"))
            if r.get("workload", "").startswith("hard-longfeat-v4"):
                last = next((m.get("answer") or "" for m in r.get("messages", []) if m.get("id") == "m9"), "")
                print("   the last reply mentions: %s" % (", ".join(name for name, pat in ASKS if re.search(pat, last)) or "none of the asks"))
    print()
    print("| build | runs | " + " | ".join(sorted({k for a in agg.values() for k in a["total"]})) + " | tasks | calls / run | input / run | output / run | min / run | compactions / run |")
    keys = sorted({k for a in agg.values() for k in a["total"]})
    print("| --- | --- |" + " --- |" * (len(keys) + 6))
    for b, a in sorted(agg.items()):
        n = a["runs"] or 1
        cells = ["%d/%d" % (a["tasks"][k], a["total"][k]) for k in keys]
        tp = sum(v for k, v in a["tasks"].items() if k != "compacted")
        tt = sum(v for k, v in a["total"].items() if k != "compacted")
        print("| %s | %d | %s | %d/%d (%.0f%%) | %.0f | %.0fk | %.0fk | %.1f | %.1f |" % (
            b, a["runs"], " | ".join(cells), tp, tt, 100.0 * tp / max(tt, 1), a["calls"] / n, a["input"] / n / 1000,
            a["output"] / n / 1000, a["wall"] / n / 60000, a["comps"] / n))
    tot = collections.Counter()
    alln = collections.Counter()
    for a in agg.values():
        tot.update(a["tasks"])
        alln.update(a["total"])
    tp = sum(v for k, v in tot.items() if k != "compacted")
    tt = sum(v for k, v in alln.items() if k != "compacted")
    print("| all | %d | %s | %d/%d (%.0f%%) | | | | | |" % (sum(a["runs"] for a in agg.values()),
                                                       " | ".join("%d/%d" % (tot[k], alln[k]) for k in keys), tp, tt, 100.0 * tp / max(tt, 1)))


if __name__ == "__main__":
    main()
