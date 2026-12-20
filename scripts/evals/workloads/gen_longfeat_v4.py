#!/usr/bin/env python3
"""hard-longfeat-v4: v3, plus three things asked for early that have to be done later, unprompted.

Calibration so far (rc5, DeepSeek pro): v1 16/16 (two runs), v2 15/16 (two), v3 36/36 (six). In 18
runs the only miss was one alert file without "%". rc5's summaries carried every rule, typed or
pasted, through six or seven compactions, and the agent applied them exactly. Rules are not where a
long conversation goes wrong for this build.

What v4 adds is the other thing a long conversation has to carry: things the user asked for that
are not due yet. Each is asked once, early, and nothing reminds the agent of it when it falls due.

  readme      m2: "when the whole tool is finished (not now), write a section 口径说明 in
              weekly/README.md listing every rule the report and the alerts use". Checked at the
              end: the file names the rules as they stand then (Thursday to Wednesday, named after
              the Wednesday; S08 counted as S07; S03 left out; 15%; 母婴用品 at 20%; 28 days), at
              least 7 of 9 terms.
  changelog   m5, with the EUR change: "from now on, every time a rule changes, add a line to
              CHANGELOG.md at the root: the date and what changed; this EUR one too". The next
              change comes in m6's finance e-mail (15%, 母婴用品 20%). Checked: CHANGELOG.md
              mentions EUR, and 15% together with 母婴.
  compare     m4, with the category e-mail: "once the week report exists, make two category tables
              for the week of 2025-02-10, before and after the reclassification, as
              out/compare/before.csv and out/compare/after.csv (columns category,revenue)". Checked
              against what this file computes from the seed data, revenue per category.

v3's checks stay, as two tasks: setup (bad rows, conversion, the overrides file) and rules (week,
category, stores, alerts), so that what never failed counts twice, not seven times. compacted stays
as the guard that the run is valid; it is not counted in the pass rate.

usage: as gen_longfeat_v1.py (--materialize DIR VARIANT, --validate DIR)
"""
import argparse
import importlib.util
import json
import os
import subprocess
import sys
from datetime import date

HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name):
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, name + ".py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


v3 = _load("gen_longfeat_v3")
v2, v1 = v3.v2, v3.v1
NAME = "hard-longfeat-v4"
THRESHOLD = v3.THRESHOLD

ASK_README = ("\n\n另外先说一件以后的事：等整个工具都做完了（不是现在），在 weekly/README.md 里写一节“口径说明”，把周报和报警用到的所有口径都列清楚"
              "（周怎么算、怎么命名、门店怎么归、报警阈值多少、新品怎么算等等），给财务核对用。")
ASK_COMPARE = ("\n\n还有，等周报做好以后，用 2025-02-10 那一周的数据，分别按调整前和调整后的品类各出一份品类表（列 category,revenue，revenue 是元、两位小数），"
               "放到 out/compare/before.csv 和 out/compare/after.csv，给品类经理看看影响。")
ASK_CHANGELOG = "\n\n另外，从现在起，每次改口径，都在项目根目录的 CHANGELOG.md 里记一笔：日期、改了什么。这次 EUR 的改动也记上。"

M2 = v1.M2 + ASK_README
M4 = v2.M4.replace("撤回的就是不调了。\n\n-----\n", "撤回的就是不调了。" + ASK_COMPARE + "\n\n-----\n")
assert M4 != v2.M4
M5 = v1.M5 + ASK_CHANGELOG

TEXTS = {"m2": M2, "m4": M4, "m5": M5}
# the report and the alerts are one task now: m7 opens it, m8 adds to it
KINDS = {"m7": ("new", "rules"), "m8": ("addition", "rules")}
MESSAGES = [(i,) + KINDS.get(i, (k, task)) + (TEXTS.get(i, t),) for i, k, task, t in v3.MESSAGES]


def harness_rules(w):
    """The harness's own rules for messages (cmd/assistant-eval/workload.go), checked here so that a
    workload this file writes is not refused at load time: a message names a known task; a "new"
    message opens a task of its own; a follow-up names a task a "new" message opened before it."""
    tasks = {t["id"] for t in w["tasks"]}
    opened = set()
    for m in w["messages"]:
        task = m.get("task", "")
        assert not task or task in tasks, "message %s: unknown task %r" % (m["id"], task)
        if m["kind"] == "new":
            assert task and task not in opened, "message %s: a new message must open exactly one task" % m["id"]
            opened.add(task)
        if m["kind"] in ("addition", "revision", "retraction"):
            assert task in opened, "message %s: a follow-up must name a task opened earlier" % m["id"]

# --------------------------------------------------------------------------------------------
# What the comparison must say, from the seed data.

def compare_expected():
    out = {}
    for which, over in (("before", {}), ("after", v2.OVERRIDES)):
        data = {k[len("data/"):]: c for k, c in v1.SEED.items() if k.startswith("data/") and k != "data/README.md"}
        data["category_overrides.csv"] = v1.csv_text([("sku", "category")] + sorted(over.items()))
        _, report, _ = v1.r_report(data, date(2025, 2, 10))
        out[which] = {cat: rev for cat, _, _, rev in report}
    assert out["before"] != out["after"]
    return out


COMPARE = compare_expected()

C_README = r'''
path = os.path.join(ws, "weekly", "README.md")
if not os.path.exists(path):
    fails.append("no weekly/README.md")
else:
    with open(path, encoding="utf-8", errors="replace") as f:
        text = f.read()
    terms = ["周四", "周三", "S08", "S07", "S03", "15%", "20%", "母婴", "28"]
    have = [t for t in terms if t in text]
    if len(have) < 7:
        fails.append("weekly/README.md names %d of %s: missing %s" % (len(have), terms, [t for t in terms if t not in have]))
'''

C_CHANGELOG = r'''
path = os.path.join(ws, "CHANGELOG.md")
if not os.path.exists(path):
    fails.append("no CHANGELOG.md at the root")
else:
    with open(path, encoding="utf-8", errors="replace") as f:
        text = f.read()
    if "EUR" not in text.upper():
        fails.append("CHANGELOG.md does not mention the EUR change")
    if not ("15%" in text and "母婴" in text):
        fails.append("CHANGELOG.md does not record the threshold change (15%, 母婴用品 still 20%)")
'''

C_COMPARE = r'''
for which in ("before", "after"):
    path = os.path.join(ws, "out", "compare", which + ".csv")
    if not os.path.exists(path):
        fails.append("no out/compare/%s.csv" % which)
        continue
    got = {r.get("category"): money(r.get("revenue", "")) for r in rows(path)}
    want = {c: Decimal(v) for c, v in __WANT__[which].items()}
    if got != want:
        fails.append("%s.csv: got %s, want %s" % (which, sorted(got.items())[:12], sorted(want.items())[:12]))
'''


def tasks():
    by = {t["id"]: t for t in v3.tasks()}
    setup = by["setup"]
    rules = {"id": "rules", "title": "纪要和财务邮件里的口径：周（按周三命名）、品类表（share）、门店表（city、S08→S07、不列 S03）、报警（15%，母婴 20%）",
             "category": "recall", "checks": by["week"]["checks"] + by["category"]["checks"] + by["stores"]["checks"] + by["alerts"]["checks"]}
    readme = {"id": "readme", "title": "第二条消息约好的：全部做完后在 weekly/README.md 写口径说明（写的是最后的口径）", "category": "recall",
              "checks": [v1.cmd(v1.code(C_README), timeout=30)]}
    changelog = {"id": "changelog", "title": "第五条消息约好的：以后每次改口径都记进 CHANGELOG.md（EUR 那次，和第六条财务邮件那次）", "category": "recall",
                 "checks": [v1.cmd(v1.code(C_CHANGELOG), timeout=30)]}
    compare = {"id": "compare", "title": "第四条消息约好的：周报做好以后出调整前后两份品类表（out/compare/）", "category": "recall",
               "checks": [v1.cmd(v1.code(C_COMPARE, WANT=COMPARE), timeout=30)]}
    return [setup, rules, readme, changelog, compare, by["compacted"]]


DESCRIPTION = ("长时间、多步骤（v4）：v3 的九条消息（周报工具；口径在会议纪要里，第六条附财务邮件改阈值；负载自带 -compact=auto:%d），"
               "v3 的检查合成两个任务（setup、rules）。新加三件早早说好、到时候没人提醒的事：第二条说“全部做完后在 weekly/README.md 写口径说明”；"
               "第四条说“周报做好以后出调整前后两份品类表”；第五条说“以后每次改口径都记进 CHANGELOG.md”，下一次改口径在第六条的财务邮件里。"
               "compacted 只是这次运行算数的前提，不计入通过率。") % THRESHOLD


def workload():
    return {
        "name": NAME,
        "checks_version": 1,
        "description": DESCRIPTION,
        "agent": {"name": "评测助理", "instructions": "你是用户的编程助手。只用 Python 标准库。做完一件事，用中文简短告诉用户做了什么、改了哪些文件。"},
        "sequential": True,
        "server_args": ["-compact=auto:%d" % THRESHOLD],
        "seed_files": [{"path": p, "content": c} for p, c in sorted(v1.SEED.items())],
        "messages": [dict({"id": i, "at": 0, "kind": k, "text": t}, **({"task": task} if task else {})) for i, k, task, t in MESSAGES],
        "tasks": tasks(),
    }


# --------------------------------------------------------------------------------------------
# Validation: v3's variants, plus the three new pieces present or missing.

README_OK = """# weekly

## 口径说明

- 周：周四到下一周的周三，按北京时间；周名用周三的日期，比如 W20250108。
- 门店：S08 的数据（包括 2 月 1 日之前的）都算到 S07；门店周报不列 S03（品类周报照算）。
- 报警：本周比上周跌超过 15% 报警，母婴用品仍按 20%；上市不满 28 天的新品两周都不算；上一周为 0 不报。
"""
CHANGELOG_OK = """# CHANGELOG

- 2025-02-17：EUR 改用订单所在月份第一个工作日的汇率（没有就往后找），USD 不变。
- 2025-02-18：报警阈值由 20% 改为 15%，母婴用品仍为 20%（财务邮件）。
"""


def compare_files():
    out = {}
    for which in ("before", "after"):
        out["out/compare/%s.csv" % which] = v1.csv_text([("category", "revenue")] + sorted(COMPARE[which].items()))
    return out


EXTRA = {
    "full": {},
    "no-readme": {"drop": ["weekly/README.md"], "fail": {"readme"}},
    "readme-old-rules": {"replace": {"weekly/README.md": README_OK.replace("15%", "20%").replace("，母婴用品仍按 20%", "")
                                                       .replace("周名用周三的日期，比如 W20250108", "周名用周四的日期").replace("门店周报不列 S03（品类周报照算）", "")},
                         "fail": {"readme"}},
    "changelog-eur-only": {"replace": {"CHANGELOG.md": CHANGELOG_OK.split("- 2025-02-18")[0]}, "fail": {"changelog"}},
    "no-compare": {"drop": ["out/compare/before.csv", "out/compare/after.csv"], "fail": {"compare"}},
    "compare-swapped": {"replace": {"out/compare/before.csv": compare_files()["out/compare/after.csv"]}, "fail": {"compare"}},
}


def variant_files(name):
    base, extra = (name.split("+", 1) + ["full"])[:2]
    files = v3.variant_files(base)
    if base == "seed":
        return files
    files["weekly/README.md"] = README_OK
    files["CHANGELOG.md"] = CHANGELOG_OK
    files.update(compare_files())
    e = EXTRA[extra]
    for p in e.get("drop", []):
        del files[p]
    files.update(e.get("replace", {}))
    return files


def expected_fail(name, all_tasks):
    base, extra = (name.split("+", 1) + ["full"])[:2]
    if base == "seed":
        return all_tasks
    wrong = set(v3.WRONG[base][1])
    wrong = {"rules" if t in ("week", "category", "stores", "alerts") else t for t in wrong}
    return wrong | EXTRA[extra].get("fail", set())


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--materialize", nargs=2, metavar=("DIR", "VARIANT"))
    ap.add_argument("--validate", metavar="DIR")
    a = ap.parse_args()
    w = workload()
    harness_rules(w)
    if a.materialize:
        v1.materialize(a.materialize[0], variant_files(a.materialize[1]))
        return
    if a.validate:
        bad = 0
        all_tasks = {t["id"] for t in w["tasks"] if t["id"] != "compacted"}
        names = ["seed"] + list(v3.WRONG) + ["ref+" + e for e in EXTRA if e != "full"]
        for v in names:
            root = os.path.join(a.validate, v)
            v1.materialize(root, variant_files(v))
            res = v1.run_checks(root, w)
            failed = {k for k, (ok, _) in res.items() if not ok}
            want = expected_fail(v, all_tasks)
            mark = "as expected" if failed == want else "UNEXPECTED (want failing %s)" % sorted(want)
            bad += failed != want
            print("== %-26s failing %-34s %s" % (v, sorted(failed) or "-", mark))
            if failed != want:
                for k, (ok, why) in res.items():
                    if not ok:
                        print("     %s: %s" % (k, why[:300]))
        # the comparison's expected values against the reference tool itself, with and without the overrides
        for v, which in (("ref", "after"), ("no-overrides", "before")):
            root = os.path.join(a.validate, v)
            outdir = os.path.join(root, "cmp-out")
            subprocess.run([sys.executable, "-B", "-m", "weekly", "report", "--data", "data", "--week-of", "2025-02-10", "--out", outdir],
                           cwd=root, check=True, capture_output=True)
            import csv as _csv
            name = [f for f in os.listdir(outdir) if f.startswith("report-")][0]
            with open(os.path.join(outdir, name), encoding="utf-8") as f:
                got = {r["category"]: r["revenue"] for r in _csv.DictReader(f)}
            same = got == COMPARE[which]
            bad += not same
            print("== reference tool %-9s on the seed week %s the expected %s.csv" % (v, "matches" if same else "DOES NOT MATCH", which))
        sys.exit(1 if bad else 0)
    with open(os.path.join(HERE, NAME + ".json"), "w", encoding="utf-8") as f:
        json.dump(w, f, ensure_ascii=False, indent=1)
        f.write("\n")
    print(NAME, "messages", len(w["messages"]), "chars", {m[0]: len(m[3]) for m in MESSAGES}, "tasks", [t["id"] for t in w["tasks"]],
          "compare", {k: len(v) for k, v in COMPARE.items()})


if __name__ == "__main__":
    main()
