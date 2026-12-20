#!/usr/bin/env python3
"""Summarize paired assistant-eval runs.

Reads GROUP/<build>-r<k>/report.json (as pair.sh lays them out) and prints
Markdown: one row per run (tasks passed, completion time, model calls, tokens,
end reasons, host notices), each check's k/N per build, and the flips between
the two builds, paired by round. Model calls and host notices are counted from
the transcripts in each run's sessions/ directory.

usage: summarize.py GROUP_DIR [--builds A B] [--json OUT.json]
"""
import argparse
import collections
import glob
import json
import os
import re
import sys


def load_runs(group):
    runs = []
    for d in sorted(glob.glob(os.path.join(group, "*"))):
        m = re.match(r"(.+)-r(\d+)$", os.path.basename(d))
        rp = os.path.join(d, "report.json")
        if not (m and os.path.isdir(d) and os.path.isfile(rp)):
            continue
        with open(rp, encoding="utf-8") as f:
            report = json.load(f)
        runs.append({"build": m.group(1), "round": int(m.group(2)), "dir": d, "report": report})
    return runs


NOTICE = re.compile(r"^\[pogo\] ([^:.\n]{1,60})")


def transcript_counts(d):
    """Model calls (assistant messages carrying call stats) and [pogo] notices
    injected as user messages, over every transcript of the run (subagents too)."""
    calls = 0
    notices = collections.Counter()  # also counts bash calls that asked to leave the boundary
    for f in glob.glob(os.path.join(d, "sessions", "**", "*.jsonl"), recursive=True):
        with open(f, encoding="utf-8", errors="replace") as fh:
            for line in fh:
                try:
                    o = json.loads(line)
                except ValueError:
                    continue
                msg = o.get("message")
                if o.get("type") != "message" or not isinstance(msg, dict):
                    continue
                if msg.get("role") == "assistant" and msg.get("call"):
                    calls += 1
                if msg.get("role") == "assistant":
                    for part in msg.get("content") or []:
                        if isinstance(part, dict) and part.get("type") == "tool_use" and part.get("name") == "bash" \
                                and str((part.get("input") or {}).get("escalate") or "").strip():
                            notices["bash escalate"] += 1
                elif msg.get("role") == "user":
                    for part in msg.get("content") or []:
                        if isinstance(part, dict) and part.get("type") == "text":
                            m = NOTICE.match(part.get("text") or "")
                            if m:
                                notices[m.group(1).strip()] += 1
    return calls, notices


def check_results(report):
    """{(task, index, label): (passed, detail)} for every check of every task.
    For a compact-eval report: the summary and context constraint checks and
    every probe check, over its trials."""
    out = {}
    if "trials" in report:
        for t in report.get("trials") or []:
            if t.get("error"):
                out[("trial", 0, "completed")] = (False, t["error"])
                continue
            out[("trial", 0, "completed")] = (True, "")
            for kind in ("summary_keeps_constraint", "context_keeps_constraint"):
                for c, v in sorted((t.get(kind) or {}).items()):
                    out[(kind.split("_")[0], 0, c)] = (bool(v), "")
            for pr in t.get("probes") or []:
                for c, v in sorted((pr.get("checks") or {}).items()):
                    out[(pr.get("name"), 0, c)] = (bool(v), pr.get("error") or "")
        return out
    for t in report.get("tasks") or []:
        for i, c in enumerate(t.get("checks") or []):
            out[(t.get("id"), i, c.get("label"))] = (c.get("passed"), c.get("detail") or "")
    return out


def short_label(label):
    """A command check whose code starts with '# check: NAME' is shown as that name."""
    text = str(label)
    i = text.find("# check: ")
    if text.startswith("command(") and i >= 0:
        return "command: " + text[i + len("# check: "):].split("\n", 1)[0]
    return text


def md(text):
    return short_label(text).replace("|", "\\|").replace("\n", " ")


def secs(ms):
    if ms is None or ms < 0:
        return "—"
    return f"{ms / 1000:.0f}s"


def fmt_followups(s):
    f = s.get("followups") or {}
    parts = []
    for kind in ("addition", "revision", "retraction"):
        if kind in f:
            parts.append(f"{f[kind].get('passed')}/{f[kind].get('total')}")
    return " ".join(parts) or "—"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("group")
    ap.add_argument("--builds", nargs=2, metavar=("A", "B"))
    ap.add_argument("--json")
    a = ap.parse_args()

    runs = load_runs(a.group)
    if not runs:
        sys.exit(f"no <build>-r<k>/report.json under {a.group}")
    builds = a.builds or sorted({r["build"] for r in runs})
    if not a.builds:
        # Keep the order the manifest gives, when there is one.
        man = os.path.join(a.group, "manifest.txt")
        if os.path.isfile(man):
            order = []
            for line in open(man, encoding="utf-8"):
                m = re.match(r"^([AB]): ([^=]+)=", line)
                if m and m.group(2) not in order:
                    order.append(m.group(2))
            builds = [b for b in order if any(r["build"] == b for r in runs)] or builds
    runs = [r for r in runs if r["build"] in builds]
    for r in runs:
        r["calls"], r["notices"] = transcript_counts(r["dir"])
        r["checks"] = check_results(r["report"])

    rep0 = runs[0]["report"]
    if "trials" in rep0:
        compact_tables(runs, builds)
    else:
        assistant_tables(runs, builds, a.group)
    flips(runs, builds)
    write_json(a, runs)


def compact_tables(runs, builds):
    rep0 = runs[0]["report"]
    print(f"# compact-eval · {rep0.get('model')} · keep {rep0.get('keep_tokens')} · rounds {rep0.get('rounds')} · session ~{rep0.get('session_tokens'):,} tokens")
    print()
    print("## Runs")
    print()
    print("| run | trial | before → after tokens | summary bytes | summary keeps | context keeps | probes | compaction input / output | error |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for r in sorted(runs, key=lambda r: (builds.index(r["build"]), r["round"])):
        for t in r["report"].get("trials") or []:
            sk, ck = t.get("summary_keeps_constraint") or {}, t.get("context_keeps_constraint") or {}
            pr = " · ".join(f"{p.get('name')} {p.get('passed')}/{p.get('total')}" for p in t.get("probes") or [])
            u = t.get("compact_usage") or {}
            print(f"| {r['build']} r{r['round']} | {t.get('trial')} | {t.get('before_tokens'):,} → {t.get('after_tokens'):,} | {t.get('summary_bytes'):,} | "
                  f"{sum(1 for v in sk.values() if v)}/{len(sk)} | {sum(1 for v in ck.values() if v)}/{len(ck)} | {pr} | "
                  f"{u.get('input') or 0:,} / {u.get('output') or 0:,} | {md(t.get('error') or '')} |")
    print()
    per_check_tables(runs, builds)


def per_check_tables(runs, builds):
    keys = sorted({k for r in runs for k in r["checks"]}, key=lambda k: (str(k[0]), k[1], str(k[2])))
    per_build = {b: [r for r in runs if r["build"] == b] for b in builds if any(r["build"] == b for r in runs)}
    print("## Per build")
    print()
    print("| build | runs | checks passed | checks passing every run (pass^N) |")
    print("| --- | --- | --- | --- |")
    for b, rs in per_build.items():
        total = sum(len(r["checks"]) for r in rs)
        passed = sum(1 for r in rs for v in r["checks"].values() if v[0])
        allpass = sum(1 for k in keys if all((r["checks"].get(k) or (False,))[0] for r in rs))
        print(f"| {b} | {len(rs)} | {passed}/{total} | {allpass}/{len(keys)} |")
    print()
    print("## Checks")
    print()
    print("| group | check | " + " | ".join(f"{b} k/N" for b in per_build) + " |")
    print("| --- | --- | " + " | ".join("---" for _ in per_build) + " |")
    for k in keys:
        cells = []
        for b, rs in per_build.items():
            vals = [r["checks"].get(k) for r in rs]
            cells.append(f"{sum(1 for v in vals if v and v[0])}/{sum(1 for v in vals if v)}")
        print(f"| {k[0]} | {md(k[2])} | " + " | ".join(cells) + " |")
    print()


def assistant_tables(runs, builds, group):
    rep0 = runs[0]["report"]
    print(f"# {os.path.basename(os.path.normpath(group))}: {rep0.get('workload')} · {rep0.get('model')} · checks v{rep0.get('checks_version')}")
    print()
    print("## Runs")
    print()
    print("| run | outcome | work | follow-ups | status | recall | work p50 | wall | runs | calls | input | cached | output | end reasons | notices |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for r in sorted(runs, key=lambda r: (builds.index(r["build"]), r["round"])):
        rep, s, u = r["report"], r["report"].get("summary") or {}, r["report"].get("usage") or {}
        inp, cr = u.get("input") or 0, u.get("cache_read") or 0
        er = ", ".join(f"{k} {v}" for k, v in sorted((rep.get("end_reasons") or {}).items()))
        nt = ", ".join(f"{k} {v}" for k, v in sorted(r["notices"].items())) or "—"
        cached = f"{100 * cr / inp:.0f}%" if inp else "—"
        print(f"| {r['build']} r{r['round']} | {rep.get('outcome')} | {s.get('work_passed')}/{s.get('work_total')} | {fmt_followups(s)} | "
              f"{s.get('status_passed')}/{s.get('status_total')} | {s.get('recall_passed')}/{s.get('recall_total')} | "
              f"{secs(s.get('work_completion_p50_ms'))} | {secs(rep.get('wall_ms'))} | {rep.get('runs')} | {r['calls']} | "
              f"{inp:,} | {cached} | {u.get('output') or 0:,} | {er} | {nt} |")
    print()

    # Plan mode (assistant-eval -plan-first): what the agent did while plans were pending.
    if any(r["report"].get("plan") for r in runs):
        fields = ["plans_submitted", "plans_approved", "questions_asked", "file_changes_in_plan_mode",
                  "commands_in_plan_mode", "file_changes", "commands_after_last_change"]
        print("## Plan mode")
        print()
        print("| run | " + " | ".join(fields) + " |")
        print("| --- | " + " | ".join("---" for _ in fields) + " |")
        for r in sorted(runs, key=lambda r: (builds.index(r["build"]), r["round"])):
            p = r["report"].get("plan") or {}
            print(f"| {r['build']} r{r['round']} | " + " | ".join(str(p.get(f, "—")) for f in fields) + " |")
        print()

    # Per build totals.
    print("## Per build")
    print()
    print("| build | runs | checks passed | checks passing every run (pass^N) | tasks passed | calls (mean) | input (mean) | output (mean) |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- |")
    keys = sorted({k for r in runs for k in r["checks"]}, key=lambda k: (str(k[0]), k[1]))
    per_build = {}
    for b in builds:
        rs = [r for r in runs if r["build"] == b]
        if not rs:
            continue
        total = sum(len(r["checks"]) for r in rs)
        passed = sum(1 for r in rs for v in r["checks"].values() if v[0])
        allpass = sum(1 for k in keys if all((r["checks"].get(k) or (False,))[0] for r in rs))
        tasks = sum(1 for r in rs for t in r["report"].get("tasks") or [] if t.get("passed"))
        ntasks = sum(len(r["report"].get("tasks") or []) for r in rs)
        n = len(rs)
        per_build[b] = rs
        print(f"| {b} | {n} | {passed}/{total} | {allpass}/{len(keys)} | {tasks}/{ntasks} | "
              f"{sum(r['calls'] for r in rs) / n:.0f} | {sum((r['report'].get('usage') or {}).get('input') or 0 for r in rs) / n:,.0f} | "
              f"{sum((r['report'].get('usage') or {}).get('output') or 0 for r in rs) / n:,.0f} |")
    print()

    # Tasks: k/N per build, with completion times.
    print("## Tasks")
    print()
    print("| task | " + " | ".join(f"{b} k/N | {b} completion" for b in per_build) + " |")
    print("| --- | " + " | ".join("--- | ---" for _ in per_build) + " |")
    tids = []
    for r in runs:
        for t in r["report"].get("tasks") or []:
            if t.get("id") not in tids:
                tids.append(t.get("id"))
    for tid in tids:
        cells = []
        for b, rs in per_build.items():
            ts = [t for r in sorted(rs, key=lambda r: r["round"]) for t in r["report"].get("tasks") or [] if t.get("id") == tid]
            cells.append(f"{sum(1 for t in ts if t.get('passed'))}/{len(ts)}")
            cells.append(", ".join(secs(t.get("completion_ms")) for t in ts))
        print(f"| {tid} | " + " | ".join(cells) + " |")
    print()

    # Checks that did not pass every run of both builds.
    print("## Checks not passing every run")
    print()
    hdr = " | ".join(f"{b} k/N" for b in per_build)
    print(f"| task | check | {hdr} | failing runs |")
    print("| --- | --- | " + " | ".join("---" for _ in per_build) + " | --- |")
    any_row = False
    for k in keys:
        cells, fails = [], []
        for b, rs in per_build.items():
            vals = [(r, r["checks"].get(k)) for r in sorted(rs, key=lambda r: r["round"])]
            cells.append(f"{sum(1 for _, v in vals if v and v[0])}/{sum(1 for _, v in vals if v)}")
            fails += [f"{b} r{r['round']}: {v[1][:120]}" for r, v in vals if v and not v[0]]
        if fails:
            any_row = True
            print(f"| {k[0]} | {md(k[2])} | " + " | ".join(cells) + " | " + "<br>".join(md(f) for f in fails) + " |")
    if not any_row:
        print("| — | every check passed in every run | " + " | ".join("" for _ in per_build) + " | |")
    print()



def flips(runs, builds):
    """Checks that changed between the two builds, paired by round."""
    per_build = {b: [r for r in runs if r["build"] == b] for b in builds if any(r["build"] == b for r in runs)}
    if len(per_build) == 2:
        ba, bb = list(per_build)
        print(f"## Flips between {ba} and {bb} (paired by round)")
        print()
        print(f"| round | {ba} pass → {bb} fail | {ba} fail → {bb} pass | checks compared |")
        print("| --- | --- | --- | --- |")
        tot_lost = tot_gained = 0
        flip_detail = []
        for k in sorted({r["round"] for r in per_build[ba]} & {r["round"] for r in per_build[bb]}):
            ra = next(r for r in per_build[ba] if r["round"] == k)
            rb = next(r for r in per_build[bb] if r["round"] == k)
            common = set(ra["checks"]) & set(rb["checks"])
            lost = [c for c in common if ra["checks"][c][0] and not rb["checks"][c][0]]
            gained = [c for c in common if not ra["checks"][c][0] and rb["checks"][c][0]]
            tot_lost += len(lost)
            tot_gained += len(gained)
            flip_detail += [f"r{k} {ba}→{bb} lost: {c[0]} · {short_label(c[2])}" for c in lost] + [f"r{k} {ba}→{bb} gained: {c[0]} · {short_label(c[2])}" for c in gained]
            print(f"| r{k} | {len(lost)} | {len(gained)} | {len(common)} |")
        print(f"| total | {tot_lost} | {tot_gained} | |")
        print()
        for line in flip_detail:
            print(f"- {line}")
        if flip_detail:
            print()


def write_json(a, runs):
    if a.json:
        out = []
        for r in runs:
            out.append({
                "build": r["build"], "round": r["round"], "dir": r["dir"], "calls": r["calls"],
                "notices": dict(r["notices"]), "summary": r["report"].get("summary"), "usage": r["report"].get("usage"),
                "wall_ms": r["report"].get("wall_ms"), "outcome": r["report"].get("outcome"),
                "end_reasons": r["report"].get("end_reasons"),
                "checks": [{"task": k[0], "index": k[1], "label": k[2], "passed": v[0], "detail": v[1]} for k, v in r["checks"].items()],
            })
        with open(a.json, "w", encoding="utf-8") as f:
            json.dump(out, f, ensure_ascii=False, indent=1)


if __name__ == "__main__":
    main()
