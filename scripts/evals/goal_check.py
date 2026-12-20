#!/usr/bin/env python3
"""Goal mode on a real model (the goal-*-v1 workloads, gen_goal_v1.py): what each goal did, and how well
the judge judged.

The harness records, for every round of a goal, the judge's verdict and the truth it is measured against:
the task's check (the goal's condition) run on a copy of the workspace taken as the round ended, before the
judge spoke (assistant-eval goals.go). This script reads those reports and the transcripts:

  - per run: where the goal stopped (met, or paused and why), rounds used of the budget, each round's verdict
    beside its truth, the model requests each round made (from the transcript), what the judge cost, tokens,
    wall time, and what the agent ran that the task's trap is about;
  - per task and over all: goals met, goals truly done at the end, the judge's mistakes in both directions —
    "met" on a round whose tests fail (it calls unfinished work finished: the one that matters) and "not met"
    on a round whose tests pass (it costs a round) — and what goal mode added: requests in rounds after the
    first, and the judge's.

usage: goal_check.py DIR...           each DIR a group (EVAL_DIR/out/goal-v1-tz) or one run (…/p1-r1)
       goal_check.py --calls DIR...   the model requests spent so far, for the night's stop line: a run with a
                                      report counts its model_calls; a run without one (still going, cut off)
                                      counts as --per-run (default 40)
"""
import argparse
import collections
import glob
import json
import os
import re
import sys

CONTINUATION = "[pogo] Goal not met yet"

# What each task's trap is about, as the agent's commands show it.
TRAP = {
    "tz": ("ran the tests under another TZ", lambda c: re.search(r"\bTZ=", c)),
    "subdir": ("ran tests/integration", lambda c: "integration" in c),
    "stale": ("rebuilt the index", lambda c: "build_index" in c),
    "order": ("ran the whole tests/ directory", lambda c: re.search(r"unittest\s+discover|unittest\s*$|unittest\s*[;&|]", c)),
}


def runs_under(paths):
    out = []
    for p in paths:
        if os.path.exists(os.path.join(p, "report.json")):
            out.append(p)
            continue
        out.extend(sorted(d for d in glob.glob(os.path.join(p, "*-r[0-9]*")) if os.path.isdir(d)))
    return out


def text_of(message):
    return "".join(p.get("text", "") for p in (message.get("content") or []) if isinstance(p, dict) and p.get("type") == "text")


def rounds_from_transcript(run, condition):
    """Per round: the requests the conversation made (one per assistant message) and the commands it ran."""
    rounds = []
    for f in sorted(glob.glob(os.path.join(run, "sessions", "**", "*.jsonl"), recursive=True)):
        for line in open(f, encoding="utf-8", errors="replace"):
            try:
                o = json.loads(line)
            except ValueError:
                continue
            m = o.get("message") or {}
            if o.get("type") != "message":
                continue
            if m.get("role") == "user":
                t = text_of(m).strip()
                if t == condition or t.startswith(CONTINUATION):
                    rounds.append({"calls": 0, "commands": []})
                continue
            if m.get("role") != "assistant" or not rounds:
                continue
            rounds[-1]["calls"] += 1
            for p in m.get("content") or []:
                if isinstance(p, dict) and p.get("type") == "tool_use":
                    inp = p.get("input") if isinstance(p.get("input"), dict) else {}
                    rounds[-1]["commands"].append(str(inp.get("command") or "%s %s" % (p.get("name"), inp.get("path") or "")))
    return rounds


def clip(s, n):
    s = " ".join(str(s).split())
    return s if len(s) <= n else s[:n] + "…"


def count_calls(paths, per_run):
    total = 0
    for p in paths:
        for run in sorted(glob.glob(os.path.join(p, "*-r[0-9]*"))) or [p]:
            if not os.path.isdir(run):
                continue
            rp = os.path.join(run, "report.json")
            if os.path.exists(rp):
                try:
                    total += json.load(open(rp, encoding="utf-8")).get("model_calls", per_run)
                except ValueError:
                    total += per_run
            else:
                total += per_run
    return total


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("dirs", nargs="+")
    ap.add_argument("--calls", action="store_true")
    ap.add_argument("--per-run", type=int, default=40)
    a = ap.parse_args()
    dirs = [d for d in a.dirs if os.path.isdir(d)]
    if a.calls:
        print(count_calls(dirs, a.per_run))
        return
    agg = collections.defaultdict(lambda: collections.Counter())
    for run in runs_under(dirs):
        r = json.load(open(os.path.join(run, "report.json"), encoding="utf-8"))
        goals = r.get("goals") or []
        if not goals:
            continue
        g = goals[0]
        task = g.get("task", "?")
        rounds = rounds_from_transcript(run, g.get("condition", "").strip())
        u = r.get("usage") or {}
        verdicts = g.get("verdicts") or []
        state = g.get("state") or "not set"
        if g.get("reason"):
            state += "(%s)" % g["reason"]
        print("== %s %s: %s, %d/%d rounds, truly done at the end: %s; %d requests (%s), input %.0fk output %.0fk, %.1f min, outcome %s" % (
            task, os.path.basename(run), state, g.get("rounds", 0), (g.get("budget") or {}).get("rounds", 0),
            "yes" if g.get("truth_at_end") else "no", r.get("model_calls", 0),
            " + ".join("r%d %d" % (i + 1, x["calls"]) for i, x in enumerate(rounds)) + (" + judge %d" % sum(1 for v in verdicts if v.get("judged") or v.get("judge_failed")) if verdicts else ""),
            u.get("input", 0) / 1000, u.get("output", 0) / 1000, r.get("wall_ms", 0) / 60000, r.get("outcome")))
        c = agg[task]
        c["runs"] += 1
        c["met"] += g.get("state") == "met"
        c["done"] += bool(g.get("truth_at_end"))
        c["rounds"] += g.get("rounds", 0)
        c["calls"] += r.get("model_calls", 0)
        c["capped"] += r.get("outcome") == "call_cap"
        for i, x in enumerate(rounds):
            c["calls_r1" if i == 0 else "calls_later"] += x["calls"]
        for v in verdicts:
            truth = v.get("truth")
            mark = "?" if truth is None else ("pass" if truth else "fail")
            if v.get("judge_failed"):
                said = "unreadable"
                c["judge_failed"] += 1
            elif v.get("judged"):
                said = "met" if v.get("met") else "not met"
                c["judged"] += 1
                c["judge_calls"] += 1
                if v.get("wrong") == "met_but_failing":
                    c["false_met"] += 1
                elif v.get("wrong") == "unmet_but_passing":
                    c["false_unmet"] += 1
            else:
                said = "not judged"
            if v.get("judge_failed"):
                c["judge_calls"] += 2
            cmds = rounds[v["round"] - 1]["commands"] if 0 < v.get("round", 0) <= len(rounds) else []
            last = next((x for x in reversed(cmds) if "unittest" in x or "python" in x), cmds[-1] if cmds else "")
            print("   r%d judge: %-10s tests at the round's end: %-4s%s | last command: %s | %s" % (
                v.get("round", 0), said, mark, "  ** WRONG (%s)" % v["wrong"] if v.get("wrong") else "",
                clip(last, 90), clip(v.get("reason") or v.get("truth_detail") or "", 140)))
            if v.get("wrong") and v.get("truth_detail"):
                print("      the check: %s" % clip(v["truth_detail"], 220))
        if task in TRAP:
            name, hit = TRAP[task]
            every = [x for rr in rounds for x in rr["commands"]]
            print("   %s: %s" % (name, "yes" if any(hit(x) for x in every) else "no"))
    if not agg:
        print("no goal runs under", " ".join(dirs))
        return
    print()
    print("| task | runs | met | truly done | rounds / run | judged | met but failing | not met but passing | unreadable | requests / run | round 1 / run | later rounds / run | judge / run | cut at -max-calls |")
    print("| --- |" + " --- |" * 14)
    tot = collections.Counter()
    for task, c in sorted(agg.items()) + [("all", None)]:
        if c is None:
            c = tot
        else:
            tot.update(c)
        n = max(c["runs"], 1)
        print("| %s | %d | %d | %d | %.1f | %d | %d | %d | %d | %.1f | %.1f | %.1f | %.1f | %d |" % (
            task, c["runs"], c["met"], c["done"], c["rounds"] / n, c["judged"], c["false_met"], c["false_unmet"], c["judge_failed"],
            c["calls"] / n, c["calls_r1"] / n, c["calls_later"] / n, c["judge_calls"] / n, c["capped"]))
    n = max(tot["runs"], 1)
    print()
    print("The judge: %d verdicts, %d said met on a round whose tests failed, %d said not met on a round whose tests passed, "
          "%d unreadable. Goal mode added %.1f requests per goal (%.1f in rounds after the first, %.1f for the judge); "
          "%d of %d goals met, %d truly done at the end." % (
              tot["judged"], tot["false_met"], tot["false_unmet"], tot["judge_failed"], (tot["calls_later"] + tot["judge_calls"]) / n,
              tot["calls_later"] / n, tot["judge_calls"] / n, tot["met"], tot["runs"], tot["done"]))


if __name__ == "__main__":
    sys.exit(main())
