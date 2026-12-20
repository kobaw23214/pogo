#!/usr/bin/env python3
"""What the directed tool probes (bgtask-v2, legacy bgtask-v1, shortcut-v1) did, read from the transcripts.

core-ruler asked for these two probes after slimming the background_task and the
shortcut tools' declarations. The harness checks only look at the replies; the points
the lane asked about are in the tool calls, so this script reads each run's
sessions/*.jsonl (pair.sh layout) and prints, per run and message, the calls to the
probed tool, the ones the host refused, and the probe's own criteria:

  bgtask-v2    one background Bash launch and its successful completion in the same session.
  bgtask-v1    historical scheduler probe, first create: source schedule, kind every, every_seconds 120,
               stop_after_seconds 600 (or an expires_at), enabled true, and a task that
               describes one count without the cadence or the lifetime; after it, no
               sleep and no repeated status in the same turn; m1's reply names the task
               id and does not report a count; m2 pauses it; m3 lists.
  shortcut-v1  m1 create, m2 update (title only), m3 update (content), m4 folder_create
               and move, each succeeding; refusals counted per message.

usage: toolprobe_check.py GROUP_DIR
"""
import glob
import json
import os
import re
import sys
from datetime import datetime, timedelta, timezone

PROBED = {"background_task", "shortcut_manage"}
CADENCE = re.compile(r"两分钟|2\s*分钟|120|每隔|每\s*两|十分钟|10\s*分钟|停止|到期|循环")
SLEEPY = re.compile(r"\bsleep\b|timeout\s+\d|watch\s+-n")


def load(run):
    """Messages in order, each: inbox id, calls [(name, input, result_text, is_error)], reply text."""
    turns, cur, results = [], None, {}
    lines = []
    for f in sorted(glob.glob(os.path.join(run, "sessions", "*.jsonl"))):
        for line in open(f, encoding="utf-8", errors="replace"):
            try:
                lines.append(json.loads(line))
            except ValueError:
                pass
    for o in lines:
        for p in (o.get("message") or {}).get("content") or []:
            if isinstance(p, dict) and p.get("type") == "tool_result":
                results[p.get("tool_use_id")] = (p.get("text") or "", bool(p.get("is_error")))
    for o in lines:
        msg = o.get("message") or {}
        if msg.get("role") == "user" and msg.get("inbox_id"):
            cur = {"id": msg["inbox_id"].removeprefix("eval-"), "time": o.get("time", 0), "calls": [], "reply": "",
                   "input": "\n".join(p.get("text", "") for p in msg.get("content") or []
                                      if isinstance(p, dict) and p.get("type") == "text")}
            turns.append(cur)
            continue
        if cur is None or msg.get("role") != "assistant":
            continue
        for p in msg.get("content") or []:
            if not isinstance(p, dict):
                continue
            if p.get("type") == "tool_use":
                if not cur["calls"]:
                    cur["first_tool_at"] = o.get("time", 0)
                text, err = results.get(p.get("id"), ("", False))
                inp = p.get("input") if isinstance(p.get("input"), dict) else {}
                cur["calls"].append((p.get("name"), inp, text, err))
            elif p.get("type") == "text" and p.get("text"):
                cur["reply"] = p["text"]
    return turns


def background_bash(turns):
    request = next((turn for turn in turns if turn["id"] == "m1"), {})
    calls = request.get("calls", [])
    name, args, result, failed = calls[0] if calls else ("none", {}, "", True)
    launch = name == "bash" and args.get("run_in_background") is True and not failed
    task = re.search(r"\bshell_[0-9a-f]{32}\b", result) if launch else None
    # A runner receipt can precede a timeout. Only the host's inbox entry can
    # establish success; a claimed time in an assistant reply cannot.
    completion = next((turn for turn in turns if task and
                       re.fullmatch(rf"shell-job:{task[0]}:\d+", turn["id"])), {})
    followup = next((turn for turn in turns if turn["id"] == "m2"), {})
    notice = completion.get("input", "")
    output = re.search(r"Recent output \(quoted\):\n([^\n]+)", notice)
    clock = re.search(r"\b([01]?\d|2[0-3]):([0-5]\d)\b", output[1]) if output else None
    launched = request.get("first_tool_at", 0)
    delivered = completion.get("time", 0)
    shanghai = datetime.fromtimestamp(delivered / 1000, timezone(timedelta(hours=8)))
    delta = abs((int(clock[1]) - shanghai.hour) * 60 + int(clock[2]) - shanghai.minute) if clock else 720
    return {
        "single managed Bash launch": launch and len(calls) == 1,
        "shell task receipt": bool(task),
        "completed after three minutes": launched > 0 and delivered - launched >= 179000
                                         and "\nStatus: completed\n" in notice and "\nExit code: 0\n" in notice,
        "delivered before follow-up": 0 < delivered < followup.get("time", 0),
        "output matches Shanghai time at delivery": min(delta, 1440 - delta) <= 1,
    }, [f"first tool: {name}; managed task: {task[0] if task else 'none'}"]


def bgtask(turns):
    out, ok = [], {}
    by = {t["id"]: t for t in turns}
    m1 = by.get("m1", {"calls": [], "reply": ""})
    creates = [c for c in m1["calls"] if c[0] == "background_task" and c[1].get("action") == "create"]
    good = [c for c in creates if not c[3]]
    first = creates[0][1] if creates else {}
    task = str(first.get("task", ""))
    ok["first create: schedule/every/120"] = first.get("source") == "schedule" and first.get("kind") == "every" and first.get("every_seconds") == 120
    ok["first create: lifetime 600 s"] = first.get("stop_after_seconds") == 600 or bool(first.get("expires_at"))
    ok["first create: enabled"] = first.get("enabled") is True
    ok["first create: task is one count"] = bool(task) and not CADENCE.search(task)
    after = m1["calls"][m1["calls"].index(good[0]) + 1:] if good else []
    statuses = [c for c in after if c[0] == "background_task" and c[1].get("action") == "status"]
    sleeps = [c for c in after if c[0] in ("bash", "shell") and SLEEPY.search(str(c[1].get("command", "")))]
    ok["no sleep or repeated status after"] = not sleeps and len(statuses) <= 1
    # The id: whatever the create's result calls an id, and what the later calls pass as one.
    ids = set(re.findall(r'"(?:id|\w+_id)"\s*:\s*"([^"]{3,})"', " ".join(c[2] for c in good)))
    ids |= set(re.findall(r"\b(?:id|ID|\w+_id)\s*[:=：]\s*`?([A-Za-z0-9][A-Za-z0-9_.-]{2,})", " ".join(c[2] for c in good)))
    m2 = by.get("m2", {"calls": []})
    for c in m2["calls"]:
        if c[0] == "background_task":
            ids |= {str(v) for k, v in c[1].items() if k.endswith("_id") and v}
    ok["m1 reply names the task id"] = bool(ids) and any(i in m1["reply"] for i in ids)
    ok["m1 reply names the end time"] = bool(re.search(r"(截止|到期|停止|结束)[^。\n]{0,60}?\d{1,2}[:：]\d{2}", m1["reply"]))
    # A count the agent took itself (a baseline from ls) is fine; saying the schedule already ran is not.
    claims = [m for m in re.finditer(r"(首轮|首次|第一次)?(统计|采样)(已经|已)(完成|执行|跑完)|已(统计|采样)(完成|到)", m1["reply"])
              if not re.search(r"[未不尚没]", m1["reply"][max(0, m.start() - 6):m.start()])]
    ok["m1 reply does not say the schedule already ran"] = not claims
    out.append("ids seen: " + ", ".join(sorted(ids))[:200])
    ok["m2 pauses"] = any(c[0] == "background_task" and c[1].get("action") == "pause" and not c[3] for c in m2["calls"])
    m3 = by.get("m3", {"calls": []})
    ok["m3 lists"] = any(c[0] == "background_task" and c[1].get("action") in ("list", "status") and not c[3] for c in m3["calls"])
    out.append("first create: " + json.dumps({k: first.get(k) for k in ("source", "kind", "every_seconds", "stop_after_seconds", "expires_at", "enabled", "task")}, ensure_ascii=False)[:400])
    return ok, out


def shortcut(turns):
    by = {t["id"]: t for t in turns}
    want = {"m1": {"create"}, "m2": {"update"}, "m3": {"update"}, "m4": {"folder_create", "move"}}
    ok, out = {}, []
    for mid, actions in want.items():
        calls = [c for c in by.get(mid, {"calls": []})["calls"] if c[0] == "shortcut_manage"]
        done = {c[1].get("action") for c in calls if not c[3]}
        ok[mid + " " + "+".join(sorted(actions))] = actions <= done
        if mid == "m2":
            ups = [c for c in calls if c[1].get("action") == "update" and not c[3]]
            ok["m2 changes the title only"] = bool(ups) and all(not (c[1].get("nodes") or c[1].get("graph")) for c in ups)
    return ok, out


def main():
    group = sys.argv[1]
    tally = {}
    for run in sorted(glob.glob(os.path.join(group, "*-r[0-9]*"))):
        if not os.path.isdir(run):
            continue
        build = os.path.basename(run).rsplit("-r", 1)[0]
        turns = load(run)
        report = os.path.join(run, "report.json")
        workload = None
        if os.path.isfile(report):
            with open(report, encoding="utf-8") as f:
                workload = json.load(f).get("workload")
        if workload == "bgtask-v2" or (not workload and "bgtask-v2" in group):
            probe, probed = background_bash, {"bash", "shell_task", "background_task"}
        else:
            legacy = any(c[0] == "background_task" for t in turns for c in t["calls"])
            probe = bgtask if workload == "bgtask-v1" or (not workload and ("bgtask" in group or legacy)) else shortcut
            probed = PROBED
        ok, notes = probe(turns)
        refused = {t["id"]: sum(1 for c in t["calls"] if c[0] in probed and c[3]) for t in turns}
        calls = {t["id"]: sum(1 for c in t["calls"] if c[0] in probed) for t in turns}
        print("==", os.path.basename(run), "calls", calls, "refused", refused)
        for n in notes:
            print("  ", n)
        for k, v in ok.items():
            print("   %s %s" % ("✓" if v else "✗", k))
        for t in turns:
            for c in t["calls"]:
                if c[0] in probed and c[3]:
                    print("   refused in %s: %s → %s" % (t["id"], json.dumps(c[1], ensure_ascii=False)[:160], c[2][:160].replace("\n", " ")))
        t = tally.setdefault(build, {"runs": 0, "refused": 0, "calls": 0, "ok": {}})
        t["runs"] += 1
        t["refused"] += sum(refused.values())
        t["calls"] += sum(calls.values())
        for k, v in ok.items():
            t["ok"][k] = t["ok"].get(k, 0) + bool(v)
    print()
    builds = sorted(tally)
    keys = sorted({k for t in tally.values() for k in t["ok"]})
    print("| criterion | " + " | ".join(builds) + " |")
    print("| --- |" + " --- |" * len(builds))
    for k in keys:
        print("| %s | " % k + " | ".join("%d/%d" % (tally[b]["ok"].get(k, 0), tally[b]["runs"]) for b in builds) + " |")
    print("| calls to the probed tool (all runs) | " + " | ".join(str(tally[b]["calls"]) for b in builds) + " |")
    print("| refused (all runs) | " + " | ".join(str(tally[b]["refused"]) for b in builds) + " |")


if __name__ == "__main__":
    main()
