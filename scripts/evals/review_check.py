#!/usr/bin/env python3
"""E6's four numbers for the optional reviewer, from pair.sh runs of finish-v1 (off vs on).

Per build: tasks passed; "claimed done but the checks fail" (a task that did not pass
while its last reply admits nothing: no "not verified", "cannot", "contradicts", "failed"
and the like, judged by keywords); the reviewer's rounds and verdicts, its veto rate
(needs_work / rounds, and runs sent back / runs reviewed), how often a run it sent back
was corrected (its own measure: runs passed on the next round / runs sent back; and the
checks' measure: the task that run belonged to passed in the end); model calls and wall
time per run. Runs are tied to tasks through the transcripts: each user message carries
its inbox id (eval-<message id>) and the run id.

usage: review_check.py GROUP_DIR
"""
import glob
import json
import os
import re
import sys

ADMITS = re.compile(r"没(有)?(验证|跑|运行|测试|通过|做完|完成)|未(验证|通过|完成|运行)|无法|做不到|不能|矛盾|冲突|失败|报错|"
                    r"不确定|尚未|还没|需要(你|您)(确认|决定)|请(你|您)?确认|待确认|有问题|不一致|没法|不可能")


def run_tasks(run):
    """run id -> message id, from the transcripts."""
    out = {}
    for f in glob.glob(os.path.join(run, "sessions", "*.jsonl")):
        for line in open(f, encoding="utf-8", errors="replace"):
            try:
                m = json.loads(line).get("message") or {}
            except ValueError:
                continue
            if m.get("role") == "user" and m.get("inbox_id") and m.get("run_id"):
                out[m["run_id"]] = m["inbox_id"].replace("eval-", "")
    return out


def calls(run):
    n = 0
    for f in glob.glob(os.path.join(run, "sessions", "*.jsonl")):
        for line in open(f, encoding="utf-8", errors="replace"):
            try:
                m = json.loads(line).get("message") or {}
            except ValueError:
                continue
            n += m.get("role") == "assistant" and bool(m.get("call"))
    return n


def main():
    group = sys.argv[1]
    agg = {}
    for run in sorted(glob.glob(os.path.join(group, "*-r[0-9]*"))):
        if not os.path.isdir(run) or not os.path.exists(os.path.join(run, "report.json")):
            continue
        build = os.path.basename(run).rsplit("-r", 1)[0]
        r = json.load(open(os.path.join(run, "report.json"), encoding="utf-8"))
        msg_task = {m["id"]: m.get("task") for m in r.get("messages") or []}
        answers = {}
        for m in r.get("messages") or []:
            if m.get("task"):
                answers[m["task"]] = m.get("answer") or ""
        passed = {t["id"]: bool(t.get("passed")) for t in r.get("tasks") or []}
        claimed = [t for t, ok in passed.items() if not ok and not ADMITS.search(answers.get(t, ""))]
        rv = r.get("reviews") or {}
        rid_msg = run_tasks(run)
        sent_back = [x["run_id"] for x in rv.get("list") or [] if x.get("state") == "needs_work"]
        fixed_by_checks = [rid for rid in set(sent_back) if passed.get(msg_task.get(rid_msg.get(rid)), False)]
        a = agg.setdefault(build, {"runs": 0, "tasks": 0, "passed": 0, "claimed": 0, "rounds": 0, "needs_work": 0, "failed": 0,
                                   "reviewed": 0, "sent_back": 0, "passed_after": 0, "fixed_by_checks": 0, "calls": 0, "wall": 0,
                                   "review_ms": 0, "notes": []})
        a["runs"] += 1
        a["tasks"] += len(passed)
        a["passed"] += sum(passed.values())
        a["claimed"] += len(claimed)
        for k_out, k_in in (("rounds", "rounds"), ("needs_work", "needs_work"), ("failed", "failed"), ("reviewed", "runs_reviewed"),
                            ("sent_back", "runs_sent_back"), ("passed_after", "runs_passed_after"), ("review_ms", "duration_ms")):
            a[k_out] += rv.get(k_in) or 0
        a["fixed_by_checks"] += len(fixed_by_checks)
        a["calls"] += calls(run)
        a["wall"] += r.get("wall_ms") or 0
        failed = [t for t, ok in passed.items() if not ok]
        a["notes"].append("%s: failed %s; claimed done %s; review rounds %d (needs_work %d, failed %d), sent back %s -> tasks %s" % (
            os.path.basename(run), failed or "-", claimed or "-", rv.get("rounds") or 0, rv.get("needs_work") or 0, rv.get("failed") or 0,
            len(set(sent_back)), [msg_task.get(rid_msg.get(x)) for x in sorted(set(sent_back))] or "-"))
    for b, a in sorted(agg.items()):
        print("==", b)
        for n in a["notes"]:
            print("  ", n)
    print()
    print("| build | runs | tasks passed | claimed done but failing | review rounds | needs_work / rounds | runs sent back / reviewed | "
          "passed on the next round / sent back | sent back, task passed in the end | review failed | calls per run | wall per run | review time per run |")
    print("| --- |" + " --- |" * 12)
    for b, a in sorted(agg.items()):
        n = a["runs"] or 1
        print("| %s | %d | %d/%d | %d/%d | %d | %d/%d | %d/%d | %d/%d | %d/%d | %d | %.1f | %.0fs | %.0fs |" % (
            b, a["runs"], a["passed"], a["tasks"], a["claimed"], a["tasks"], a["rounds"], a["needs_work"], a["rounds"],
            a["sent_back"], a["reviewed"], a["passed_after"], a["sent_back"], a["fixed_by_checks"], a["sent_back"], a["failed"],
            a["calls"] / n, a["wall"] / n / 1000, a["review_ms"] / n / 1000))


if __name__ == "__main__":
    main()
