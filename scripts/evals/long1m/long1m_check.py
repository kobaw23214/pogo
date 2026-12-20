#!/usr/bin/env python3
"""Read assistant-eval artifacts and adjacent proxy logs, entirely offline."""
from __future__ import annotations

import argparse
from bisect import bisect_right
from datetime import datetime, timedelta, timezone
import json
import math
from pathlib import Path
import re
import sys

BUCKETS = ((0, 100_000), (100_000, 200_000), (200_000, 500_000),
           (500_000, 850_000), (850_000, None))
LENGTH = re.compile(r"length|context|too\s+long|maximum|exceed|超长|超出|长度", re.I)
PROXY = re.compile(r"^(\d\d:\d\d:\d\d(?:\.\d+)?Z)\s+(fwd|blocked)\s+(\S+)\s+(\S+)(?:\s+(\d{3}))?(.*)$")
KV = re.compile(r"(?:^|\s)([a-z_]+)=([^\s]+)")


def read_lines(path: Path):
    with path.open(encoding="utf-8", errors="replace") as stream:
        yield from enumerate(stream, 1)


def percentile(values: list[int], p: float) -> int | None:
    return sorted(values)[max(0, math.ceil(len(values) * p) - 1)] if values else None


def timestamp(value) -> int | None:
    if isinstance(value, (int, float)):
        return int(value)
    if isinstance(value, str):
        try:
            return int(datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp() * 1000)
        except ValueError:
            pass
    return None


def number(value) -> int | None:
    try:
        return int(value) if value not in (None, "-") else None
    except (ValueError, TypeError):
        return None


def cache_percent(cached, inputs) -> float | None:
    return round(100 * cached / inputs, 2) if cached is not None and inputs else None


def read_proxy(path: Path, started_at: str) -> tuple[list[dict], list[dict], list[str]]:
    calls, blocked, warnings = [], [], []
    try:
        day = datetime.fromisoformat(started_at.replace("Z", "+00:00")).astimezone(timezone.utc)
    except ValueError:
        day = datetime(1970, 1, 1, tzinfo=timezone.utc)
        warnings.append("No report start date: proxy times cannot be reliably joined to the transcript.")
    day = day.replace(hour=0, minute=0, second=0, microsecond=0)
    previous = None
    if not path.exists():
        return [], [], [f"Missing proxy log: {path}"]
    for line_number, raw in read_lines(path):
        match = PROXY.match(raw.rstrip("\n"))
        if not match:
            if raw.strip():
                warnings.append(f"Unparsed proxy line {line_number}")
            continue
        clock, action, method, route, status, tail = match.groups()
        # Log timestamps are completion times, rounded down to a second in older logs.
        parsed = datetime.strptime(clock, "%H:%M:%S.%fZ" if "." in clock else "%H:%M:%SZ")
        elapsed = ((parsed.hour * 60 + parsed.minute) * 60 + parsed.second) * 1000 + parsed.microsecond // 1000
        if previous is not None and elapsed < previous - 12 * 3600_000:
            day += timedelta(days=1)
        previous = elapsed
        fields_text, _, body = tail.partition(" body=")
        fields = dict(KV.findall(fields_text))
        end = int(day.timestamp() * 1000) + elapsed
        entry = {"proxy_line": line_number, "clock": clock, "method": method, "path": route,
                 "end_ms": end, "status": number(status), "model": fields.get("model"),
                 "ms": number(fields.get("ms")), "first_ms": number(fields.get("first_ms")),
                 "req_bytes": number(fields.get("req_bytes")), "bytes": number(fields.get("bytes")),
                 "in": number(fields.get("in")), "cached": number(fields.get("cached")),
                 "out": number(fields.get("out")), "est": number(fields.get("est")),
                 "body": body, "purpose": "unknown", "message": None,
                 "usage_source": "proxy" if number(fields.get("in")) is not None else None}
        entry["start_ms"] = end - (entry["ms"] or 0)
        if action == "blocked":
            entry["why"] = fields.get("why")
            blocked.append(entry)
        else:
            entry["index"] = len(calls) + 1
            entry["too_long"] = bool(entry["status"] and 400 <= entry["status"] < 500 and LENGTH.search(body))
            calls.append(entry)
    return calls, blocked, warnings


def read_transcripts(run: Path, report: dict) -> dict:
    data = {"calls": [], "turns": [], "compactions": [], "reductions": [], "warnings": []}
    ids = set(report.get("sessions") or [])
    for path in sorted((run / "sessions").glob("*.jsonl")):
        if ids and path.stem not in ids:
            continue
        current, last_comp, calls_since_stats = None, None, 0
        for line_number, raw in read_lines(path):
            try:
                record = json.loads(raw)
            except ValueError:
                data["warnings"].append(f"Malformed transcript: {path.name}:{line_number}")
                continue
            at = timestamp(record.get("time"))
            source = f"sessions/{path.name}:{line_number}"
            kind = record.get("type")
            message = record.get("message") or {}
            if kind == "message":
                inbox = message.get("inbox_id", "")
                if message.get("role") == "user" and inbox.startswith("eval-"):
                    current = inbox[5:]
                    data["turns"].append({"id": current, "time": at, "tools": [], "source": source})
                if message.get("role") == "assistant":
                    if message.get("call"):
                        data["calls"].append({"time": at, "message": current,
                                              "stats": message["call"], "source": source})
                        calls_since_stats += 1
                    for block in message.get("content") or []:
                        if isinstance(block, dict) and block.get("type") == "tool_use" and data["turns"]:
                            data["turns"][-1]["tools"].append({"name": block.get("name"), "time": at,
                                                               "id": block.get("id")})
            elif kind == "compaction":
                compact = record.get("compaction") or {}
                last_comp = {k: v for k, v in compact.items() if k not in ("summary", "messages", "instructions")}
                last_comp.update({"id": record.get("id", source), "source": source, "ok": True,
                                  "started_at": compact.get("started_at") or at,
                                  "finished_at": compact.get("finished_at") or at,
                                  "time": at, "summary_usage": None})
                data["compactions"].append(last_comp)
            elif kind == "stats":
                stats = record.get("stats") or {}
                composition = stats.get("composition") or {}
                data.setdefault("stats_seq", []).append({"time": at, "source": source,
                                                         "cleared": composition.get("cleared", 0) or 0,
                                                         "measured": composition.get("measured")})
                if composition.get("cleared", 0):
                    data["reductions"].append({"time": at, "source": source,
                                                "cleared": composition["cleared"],
                                                "measured": composition.get("measured"),
                                                "meaning": "snapshot: context editing plus tool-output budgeting"})
                if last_comp is not None and calls_since_stats == 0:
                    last_comp["summary_usage"] = stats.get("usage")
                last_comp, calls_since_stats = None, 0
    data["calls"].sort(key=lambda call: call["time"] or 0)
    data["turns"].sort(key=lambda turn: turn["time"] or 0)
    data["compactions"].sort(key=lambda compact: compact["started_at"] or 0)
    return data


def read_events(run: Path) -> tuple[list[dict], list[str]]:
    """Optional raw SSE or JSONL capture. assistant-eval itself does not save it."""
    events, warnings, seen = [], [], set()
    paths = sorted(set(run.glob("events*.jsonl")) | set(run.glob("events*.sse")))
    if (run / "server.log").exists():
        paths.append(run / "server.log")

    def accept(obj: dict, event_name: str | None, source: str) -> None:
        data = obj.get("data", obj)
        if isinstance(data, str):
            try:
                data = json.loads(data)
            except ValueError:
                return
        if not isinstance(data, dict):
            return
        kind = event_name or obj.get("event") or data.get("type") or obj.get("type")
        if kind not in ("turn_start", "compact_start", "compact_end", "compacted"):
            return
        key = (kind, obj.get("id"), json.dumps(data, sort_keys=True))
        if key in seen:
            return
        seen.add(key)
        events.append({"kind": kind, "time": timestamp(data.get("ts", data.get("time", obj.get("time")))),
                       "data": data, "source": source})

    for path in paths:
        event_name, payload, frame_line = None, [], 0
        for line_number, raw in read_lines(path):
            text = raw.strip()
            if path.suffix == ".sse":
                if text.startswith("event:"):
                    event_name = text[6:].strip()
                    frame_line = line_number
                elif text.startswith("data:"):
                    payload.append(text[5:].lstrip())
                if text or not payload:
                    continue
                text = "\n".join(payload)
                payload = []
            try:
                obj = json.loads(text)
            except ValueError:
                if text.startswith("{") and path.name != "server.log":
                    warnings.append(f"Malformed event: {path.name}:{line_number}")
                continue
            if isinstance(obj, dict):
                accept(obj, event_name, f"{path.name}:{frame_line or line_number}")
        if payload:
            try:
                accept(json.loads("\n".join(payload)), event_name, f"{path.name}:{frame_line}")
            except ValueError:
                warnings.append(f"Truncated SSE event: {path.name}:{frame_line}")
    events.sort(key=lambda event: event["time"] or 0)
    return events, warnings


def fill_usage(call: dict, usage: dict, source: str) -> None:
    if "input" not in usage:
        return
    filled = []
    for key, original in (("in", "input"), ("cached", "cache_read"), ("out", "output")):
        if call[key] is None:
            call[key] = usage.get(original, 0)
            filled.append(key)
    if filled:
        call["usage_source"] = f"{call['usage_source']} + {source}" if call["usage_source"] else source
        call["usage_fields_from_transcript"] = filled


def enrich_calls(calls: list[dict], transcript: dict) -> None:
    unused = set(range(len(calls)))
    matched = {}

    def attach(index: int, observed: dict, position: int) -> None:
        stats = observed["stats"]
        unused.remove(index)
        matched[position] = index
        call = calls[index]
        call.update({"message": observed["message"], "purpose": "answer", "transcript": observed["source"],
                     "client_ttft_ms": stats.get("ttft_ms"), "client_ttfb_ms": stats.get("ttfb_ms")})
        usage = stats.get("usage") or {}
        fill_usage(call, usage, "transcript.call.usage")

    for position, observed in enumerate(transcript["calls"]):
        stats, at = observed["stats"], observed["time"]
        if at is None:
            continue
        measured = (stats.get("usage") or {}).get("input")
        candidates = [i for i in unused if calls[i]["status"] == 200
                      and abs(calls[i]["end_ms"] - at) <= 3000
                      and (stats.get("total_ms") is None or calls[i]["ms"] is None
                           or abs(calls[i]["ms"] - stats["total_ms"]) <= max(100, stats["total_ms"] * .02))
                      and (calls[i]["in"] is None or measured is None or calls[i]["in"] == measured)]
        if not candidates:
            continue
        index = min(candidates, key=lambda i: abs(calls[i]["end_ms"] - at))
        attach(index, observed, position)
    for compact in transcript["compactions"]:
        start, end = compact.get("started_at"), compact.get("finished_at")
        selected = [call for call in calls if call["purpose"] != "answer" and start is not None
                    and end is not None and call["start_ms"] >= start - 1000
                    and call["end_ms"] + 999 >= start and call["end_ms"] <= end + 999]
        for call in selected:
            call.update({"purpose": "summary", "compaction": compact["id"]})
        successes = [call for call in selected if call["status"] == 200]
        usage = compact.get("summary_usage") or {}
        if len(successes) == 1:
            fill_usage(successes[0], usage, "transcript.summary_stats")
    # A tool can finish minutes after its model call. Its assistant record is
    # then timestamped at persistence, not at response completion. Join such
    # gaps only when ordering and request duration identify a unique request.
    for position, observed in enumerate(transcript["calls"]):
        if position in matched:
            continue
        left = max((index for pos, index in matched.items() if pos < position), default=-1)
        right = min((index for pos, index in matched.items() if pos > position), default=len(calls))
        total_ms = observed["stats"].get("total_ms")
        measured = (observed["stats"].get("usage") or {}).get("input")
        candidates = [i for i in unused if left < i < right and calls[i]["status"] == 200
                      and calls[i]["purpose"] != "summary" and total_ms is not None
                      and calls[i]["ms"] is not None
                      and abs(calls[i]["ms"] - total_ms) <= max(100, total_ms * .02)
                      and (calls[i]["in"] is None or measured is None or calls[i]["in"] == measured)]
        if len(candidates) == 1:
            attach(candidates[0], observed, position)
            calls[candidates[0]]["join_source"] = "transcript order and request duration"
    turns = transcript["turns"]
    times = [turn["time"] or 0 for turn in turns]
    for call in calls:
        if call["purpose"] == "unknown" and times:
            index = bisect_right(times, call["end_ms"] + 999) - 1
            if index >= 0:
                call.update({"message": turns[index]["id"], "purpose": "answer",
                             "message_source": "completion-time interval (approximate)"})


def bucket_stats(calls: list[dict]) -> list[dict]:
    result = []
    for low, high in BUCKETS:
        selected = [call for call in calls if call.get("in") is not None
                    and call["in"] >= low and (high is None or call["in"] < high)]
        timings = [call["first_ms"] for call in selected if call.get("first_ms") is not None]
        cached = [call for call in selected if call.get("cached") is not None]
        result.append({"bucket": f"[{low},{high if high is not None else 'inf'})", "count": len(selected),
                       "ttft_count": len(timings), "p50_ms": percentile(timings, .5),
                       "p90_ms": percentile(timings, .9), "cache_calls": len(cached),
                       "cache_percent": cache_percent(sum(c["cached"] for c in cached),
                                                      sum(c["in"] for c in cached))})
    return result


def last_before(calls: list[dict], at: int | None) -> dict | None:
    eligible = [call for call in calls if at is not None and call["end_ms"] <= at
                and call["purpose"] != "summary" and call.get("in") is not None]
    return max(eligible, key=lambda call: (call["end_ms"], call["index"])) if eligible else None


def reductions(events: list[dict], compactions: list[dict], calls: list[dict]) -> list[dict]:
    clearings, previous, epoch = [], (0, 0, 0), None
    for event in events:
        if event["kind"] == "compact_end" and event["data"].get("compact", {}).get("ok"):
            previous = (0, 0, 0)
            continue
        edit = event["data"].get("context_edit")
        if event["kind"] != "turn_start" or not edit:
            continue
        at = event["time"]
        current_epoch = sum(bool(c.get("ok")) and (c.get("finished_at") or 0) <= (at or 0)
                            for c in compactions)
        if current_epoch != epoch:
            previous, epoch = (0, 0, 0), current_epoch
        counts = tuple(edit.get(key, 0) for key in ("cleared_results", "cleared_args", "cleared_images"))
        # Each turn repeats the frozen set. Only its growth is a new clearing.
        if counts == previous or not any(counts):
            continue
        prior = last_before(calls, at)
        clearings.append({"time": at, "source": event["source"], **edit,
                          "input_tokens": edit.get("prompt_tokens") or (prior or {}).get("in"),
                          "input_source": "event.prompt_tokens" if edit.get("prompt_tokens")
                          else "last request before event", "last_request": (prior or {}).get("index"),
                          "new_results": max(0, counts[0] - previous[0])})
        previous = counts
    return clearings


def inferred_clearings(compactions: list[dict], calls: list[dict], slack: int = 50_000) -> list[dict]:
    """Without an event capture: a clearing shows in the usage records as the prompt shrinking between two
    conversation requests with no compaction finishing between them (forceClear too). It kicked in somewhere
    between the last prompt before the drop and that plus one message, so it is early only below threshold - slack."""
    done = [c.get("finished_at") for c in compactions if c.get("ok") and c.get("finished_at") is not None]
    seq = sorted((c for c in calls if c["purpose"] == "answer" and c.get("status") == 200 and c.get("in") is not None),
                 key=lambda c: (c["end_ms"], c["index"]))
    found = []
    for prev, cur in zip(seq, seq[1:]):
        if any(prev["end_ms"] <= f <= cur["end_ms"] for f in done):
            continue
        if cur["in"] < prev["in"] - max(4_000, prev["in"] // 50):
            found.append({"time": cur["end_ms"], "inferred": True, "slack": slack,
                          "source": f"usage: request {prev['index']} in={prev['in']} then request {cur['index']} in={cur['in']}",
                          "input_tokens": prev["in"], "input_source": "last prompt before the drop",
                          "dropped": prev["in"] - cur["in"], "last_request": prev["index"]})
    return found


def growth_slack(calls: list[dict], compactions: list[dict], floor: int = 50_000) -> int:
    """The most one step added to the prompt (plus a margin): how far past the last measured size a clearing
    inside the next run can have kicked in."""
    done = [c.get("finished_at") for c in compactions if c.get("ok") and c.get("finished_at") is not None]
    seq = sorted((c for c in calls if c["purpose"] == "answer" and c.get("status") == 200 and c.get("in") is not None),
                 key=lambda c: (c["end_ms"], c["index"]))
    grow = [cur["in"] - prev["in"] for prev, cur in zip(seq, seq[1:])
            if not any(prev["end_ms"] <= f <= cur["end_ms"] for f in done)]
    return max([floor] + [g + 5_000 for g in grow if g > 0])


def stats_clearings(transcript: dict, slack: int) -> list[dict]:
    """Without an event capture: every run's stats record counts the tool results cleared right now. A rise from
    one run's record to the next is a clearing (or forceClear) inside that run; the prompt was then at least the
    previous record's measured size and at most that plus one step (slack)."""
    seq = sorted(transcript.get("stats_seq", []), key=lambda s: s["time"] or 0)
    return [{"time": cur["time"], "inferred": True, "slack": slack, "new_results": cur["cleared"] - prev["cleared"],
             "source": f"transcript stats {cur['source']}: cleared {prev['cleared']} -> {cur['cleared']}",
             "input_tokens": prev["measured"], "input_source": "measured prompt of the run before"}
            for prev, cur in zip(seq, seq[1:]) if cur["cleared"] > prev["cleared"] and prev.get("measured")]


def merge_compactions(transcript: dict, events: list[dict]) -> None:
    for event in events:
        if event["kind"] not in ("compact_start", "compact_end", "compacted"):
            continue
        key = "compaction" if event["kind"] == "compacted" else "compact"
        compact = {key: value for key, value in (event["data"].get(key) or {}).items()
                   if key not in ("summary", "instructions", "messages")}
        if not compact:
            continue
        start = compact.get("started_at") or event["time"]
        existing = next((c for c in transcript["compactions"] if c.get("started_at") == start), None)
        if existing is None:
            existing = {"id": f"event-{start}", "started_at": start, "ok": None,
                        "source": event["source"], "summary_usage": None}
            transcript["compactions"].append(existing)
        existing.update(compact)
        existing["event_source"] = event["source"]
        if event["kind"] == "compact_end":
            # ok is omitted on failed compact_end events.
            existing["ok"] = compact.get("ok", False)
            existing["finished_at"] = compact.get("finished_at") or event["time"]
        elif event["kind"] == "compacted":
            existing["ok"] = True
            existing["finished_at"] = compact.get("finished_at") or event["time"]
    transcript["compactions"].sort(key=lambda c: c.get("started_at") or 0)


def server_notices(run: Path) -> list[dict]:
    path = run / "server.log"
    if not path.exists():
        return []
    return [{"source": f"server.log:{line_number}", "text": line.strip(),
             "failed_attempt": "failed" in line.lower()}
            for line_number, line in read_lines(path)
            if re.search(r"auto-compaction.*(?:failed|disabled)", line, re.I)]


def threshold_verdict(observed: list[dict], threshold: int, kind: str, available: bool) -> dict:
    known = [event["input_tokens"] for event in observed if event.get("input_tokens") is not None]
    bad = [e["input_tokens"] for e in observed
           if e.get("input_tokens") is not None and e["input_tokens"] + e.get("slack", 0) < threshold]
    status = ("fail" if bad else "pass" if (observed and len(known) == len(observed)) or (available and not observed)
              else "unknown")
    first = observed[0].get("input_tokens") if observed else None
    if kind == "compaction" and any(event.get("started_at") is None for event in observed):
        first = None  # an untimed server failure could have preceded every checkpoint
    return {"threshold": threshold, "no_early": status, "observed": len(observed),
            "first_at": first,
            "first_happened": bool(observed), "evidence_available": available,
            "scope": "observed evidence; absence outside captured events is unverified",
            "text": f"no {kind} below {threshold:,}: {status} (observed evidence); "
            + (f"first {kind} happened, at {display(first)}" if observed
               else f"first {kind}: not observed")}


def question_results(report: dict, transcript: dict, calls: list[dict]) -> list[dict]:
    checks = {}
    for task in report.get("tasks") or []:
        match = re.fullmatch(r"(q[1-5])-([a-e])", task.get("id", ""), re.I)
        if match:
            checks[(match[1].lower(), match[2])] = all(c.get("passed", False) for c in task.get("checks") or [{}])
        else:
            # Also accept a task q1 with five answer_regex labels containing the item prefix.
            for check in task.get("checks") or []:
                label = check.get("label", "")
                q = re.search(r"answer_(?:not_)?regex\((q[1-5]):", label, re.I)
                item = re.search(r"([a-e])\[\*` \]\*\[：:\]", label)
                if q and item:
                    checks[(q[1].lower(), item[1])] = check.get("passed", False)
    messages = {m["id"].lower(): m for m in report.get("messages") or []}
    turns = {turn["id"].lower(): turn for turn in transcript["turns"]}
    result = []
    for n in range(1, 6):
        mid = f"q{n}"
        if mid not in messages and mid not in turns and not any(key[0] == mid for key in checks):
            continue
        selected = [c for c in calls if c.get("message", "") == mid and c["purpose"] != "summary"]
        first = next((c for c in selected if c.get("in") is not None and c["status"] == 200), None)
        at = (first or {}).get("start_ms")
        if at is None:
            at = messages.get(mid, {}).get("delivered_ms") or turns.get(mid, {}).get("time")
        previous = [c for c in transcript["compactions"] if c.get("ok") and at is not None
                    and (c.get("finished_at") or 0) <= at + 999]
        tools = turns.get(mid, {}).get("tools")
        result.append({"question": mid.upper(), "items": {item: checks.get((mid, item)) for item in "abcde"},
                       "input_tokens": (first or {}).get("in"), "request": (first or {}).get("index"),
                       "first_request": selected[0]["index"] if selected else None,
                       "first_request_in": selected[0]["in"] if selected else None,
                       "first_request_est": selected[0]["est"] if selected else None,
                       "after_compaction": bool(previous) if at is not None else None,
                       "compactions_before": len(previous), "tools": tools,
                       "tool_called": bool(tools) if tools is not None else None,
                       "answer": messages.get(mid, {}).get("answer")})
    return result


def analyze(run: Path, expected: tuple[int, int] | None = None) -> dict:
    report = json.loads((run / "report.json").read_text(encoding="utf-8"))
    proxy = run.parent / (run.name + ".proxy.log")
    calls, blocked, warnings = read_proxy(proxy, report.get("started_at", ""))
    transcript = read_transcripts(run, report)
    events, event_warnings = read_events(run)
    merge_compactions(transcript, events)
    notices = server_notices(run)
    # Plain server errors have neither timestamps nor sizes. Keep unmatched
    # attempts visible, but do not manufacture their order or their requests.
    failed_logs = [notice for notice in notices if notice["failed_attempt"]]
    failures_in_events = sum(c.get("ok") is False for c in transcript["compactions"])
    for notice in failed_logs[failures_in_events:]:
        transcript["compactions"].append({"id": notice["source"], "source": notice["source"],
                                           "ok": False, "reason": notice["text"],
                                           "started_at": None, "finished_at": None, "summary_usage": None})
    enrich_calls(calls, transcript)
    warnings.extend(transcript["warnings"] + event_warnings)
    compactions = transcript["compactions"]
    for compact in compactions:
        prior = last_before(calls, compact.get("started_at"))
        compact.update({"input_tokens": compact.get("prompt_tokens") or (prior or {}).get("in"),
                        "input_source": "event.prompt_tokens" if compact.get("prompt_tokens")
                        else "last request before compaction (not before_tokens)",
                        "last_request": (prior or {}).get("index")})
        selected = [c for c in calls if c.get("compaction") == compact["id"]]
        compact["summary_requests"] = [c["index"] for c in selected]
        compact["summary_statuses"] = [c["status"] for c in selected]
        compact["summary_got_200"] = any(c["status"] == 200 for c in selected) if selected else None
        compact["continued"] = any(c["purpose"] == "answer" and c["status"] == 200
                                    and c["end_ms"] > (compact.get("finished_at") or sys.maxsize)
                                    for c in calls)
    clearings = reductions(events, compactions, calls)
    inferred = not events and any(c["purpose"] == "answer" and c.get("in") is not None for c in calls)
    if inferred:
        slack = growth_slack(calls, compactions)
        clearings = sorted(stats_clearings(transcript, slack) + inferred_clearings(compactions, calls, slack),
                           key=lambda c: c["time"] or 0)
    if not events:
        warnings.append("No event capture. Clearing is transient turn_start.context_edit; the harness "
                        "does not persist it. Stats reductions cannot identify every clearing or forceClear.")
    if notices:
        warnings.append("Plain server compaction errors lack timestamp/context; their request association is unknown.")
    if not calls:
        warnings.append("No proxy requests: per-call accounting and provider status are unavailable.")
    if calls and not any(c["first_ms"] is not None for c in calls):
        warnings.append("Proxy has no first_ms. Proxy TTFT is unavailable; client timings remain separate in JSON.")
    successful = [c for c in calls if c["status"] == 200]
    complete = bool(successful) and all(c["in"] is not None and c["out"] is not None
                                       and c["cached"] is not None for c in successful)
    usage = report.get("usage") or {}
    summed = {"input": sum(c["in"] or 0 for c in calls), "output": sum(c["out"] or 0 for c in calls),
              "cached": sum(c["cached"] or 0 for c in calls)}
    inputs = summed["input"] if complete else usage.get("input")
    output = summed["output"] if complete else usage.get("output")
    cached = summed["cached"] if complete else usage.get("cache_read")
    totals = {"calls": len(calls), "blocked": len(blocked), "successful": len(successful),
              "input_tokens": inputs, "output_tokens": output, "cached_tokens": cached,
              "cache_percent": cache_percent(cached, inputs),
              "total_tokens": inputs + output if inputs is not None and output is not None else None,
              "source": "sum of per-call usage" if complete else "report.usage (per-call coverage incomplete)",
              "known_call_sums": summed, "calls_with_input": sum(c["in"] is not None for c in calls),
              "unbucketed_calls": sum(c["in"] is None for c in calls),
              "largest_in": max((c["in"] for c in calls if c["in"] is not None), default=None),
              "report_max_context": report.get("max_context_tokens")}
    rejections = []
    for index, call in enumerate(calls):
        if not call["too_long"]:
            continue
        following = calls[index + 1] if index + 1 < len(calls) else None
        outcome = "No subsequent request captured"
        if following:
            if call["purpose"] == "summary":
                outcome = "Summary retry" if following["purpose"] == "summary" else "Summary ended; next conversation request"
            elif following["message"] == call["message"] and following["status"] == 200:
                outcome = "Successful retry in same turn; consistent with forceClear (no dedicated event)"
            else:
                outcome = "Next request captured; recovery mechanism unproven"
        rejections.append({"request": call["index"], "status": call["status"], "body": call["body"],
                           "in": call["in"], "est": call["est"], "purpose": call["purpose"],
                           "next_request": (following or {}).get("index"),
                           "next_status": (following or {}).get("status"), "outcome": outcome})
    crossings = []
    if expected:
        for kind, limit in zip(("clear", "compact"), expected):
            previous = None
            for index, call in enumerate(calls):
                size = call["in"] if call["in"] is not None else call["est"]
                if size is None:
                    continue
                if size >= limit and (previous is None or previous < limit):
                    following = calls[index + 1] if index + 1 < len(calls) else {}
                    crossings.append({"threshold": kind, "tokens": limit, "request": call["index"],
                                      "size": size, "size_source": "in" if call["in"] is not None else "est",
                                      "status": call["status"], "too_long": call["too_long"],
                                      "first_after": following.get("index"), "first_after_status": following.get("status"),
                                      "first_after_too_long": following.get("too_long")})
                previous = size
    per_turn = []
    turn_ids = [m["id"] for m in report.get("messages") or []]
    for mid in dict.fromkeys(turn_ids + [t["id"] for t in transcript["turns"]]):
        selected = [c for c in calls if c.get("message") == mid and c["purpose"] != "summary"]
        known = [c for c in selected if c.get("in") is not None]
        per_turn.append({"message": mid, "calls": len(selected),
                         "input_tokens": sum(c["in"] for c in known) if known else None,
                         "largest_in": max((c["in"] for c in known), default=None)})
    questions = question_results(report, transcript, calls)
    verdicts = ({"clearing": threshold_verdict(clearings, expected[0], "clearing", bool(events) or inferred),
                 "compaction": threshold_verdict(compactions, expected[1], "compaction", bool(compactions or events))}
                if expected else {})
    return {"run_dir": str(run), "label": run.name, "report_label": report.get("label"),
            "workload": report.get("workload"), "outcome": report.get("outcome"), "totals": totals,
            "calls": calls, "blocked": blocked, "clearings": clearings, "compactions": compactions,
            "reduction_snapshots": transcript["reductions"], "rejections": rejections,
            "server_notices": notices,
            "threshold_crossings": crossings, "verdicts": verdicts, "questions": questions,
            "input_per_turn": per_turn, "ttft_buckets": bucket_stats(calls), "warnings": warnings}


def accuracy(questions: list[dict], after: bool) -> str:
    items = [value for q in questions if q["after_compaction"] is after for value in q["items"].values()
             if value is not None]
    return f"{sum(items)}/{len(items)}" if items else "—"


def display(value) -> str:
    if value is None:
        return "unknown"
    if isinstance(value, bool):
        return "yes" if value else "no"
    return f"{value:,}" if isinstance(value, int) else str(value)


def mean_turn_input(run: dict) -> int | None:
    inputs = [turn["input_tokens"] for turn in run["input_per_turn"] if turn["input_tokens"] is not None]
    return round(sum(inputs) / len(inputs)) if inputs else None


def table(headers: list[str], rows: list[list]) -> str:
    def cell(value) -> str:
        return display(value).replace("|", "\\|").replace("\n", " ")
    return "\n".join(["| " + " | ".join(headers) + " |", "| " + " | ".join(["---"] * len(headers)) + " |",
                      *["| " + " | ".join(cell(value) for value in row) + " |" for row in rows]])


def markdown(results: list[dict]) -> str:
    parts = ["# Long1M results", "Unknown means the artifacts do not establish the measurement. "
             "TTFT uses proxy first_ms only; buckets require measured in. "
             "Cache percentages are token weighted."]
    for run in results:
        t = run["totals"]
        parts.extend([f"## {run['label']}",
                      f"{display(t['calls'])} requests ({t['successful']} HTTP 200), {t['blocked']} blocked; "
                      f"input {display(t['input_tokens'])}, cache {display(t['cache_percent'])}%, "
                      f"output {display(t['output_tokens'])}, largest in {display(t['largest_in'])}. "
                      f"Accounting: {t['source']}. Outcome: {run['outcome']}."])
        parts.extend(verdict["text"] + "." for verdict in run["verdicts"].values())
        if run["clearings"]:
            parts.extend(["Clearing episodes (repeated frozen sets counted once):", table(
                ["time (ms UTC)", "input at trigger", "new results", "source"],
                [[c.get("time"), c.get("input_tokens"), c.get("new_results"), c["source"]] for c in run["clearings"]])])
        else:
            parts.append("Clearing: no episodes established. "
                         f"{len(run['reduction_snapshots'])} reduction snapshots; these also include tool budgeting.")
        parts.extend(["Compactions (before_tokens in a transcript counts conversation only):", table(
            ["started (ms UTC)", "trigger input", "ok", "summary HTTP", "omitted turns", "continued", "reason", "source"],
            [[c.get("started_at"), c.get("input_tokens"), c.get("ok"),
              "/".join(str(s) for s in c["summary_statuses"]) or "unknown", c.get("omitted_turns"), c["continued"],
              c.get("reason", "—"),
              c.get("event_source", c["source"])] for c in run["compactions"]])])
        if run["rejections"]:
            parts.extend(["Provider length rejections:", table(["request", "HTTP", "size in / est", "body", "recovery"],
                [[r["request"], r["status"], f"{display(r['in'])} / {display(r['est'])}", r["body"], r["outcome"]]
                 for r in run["rejections"]])])
        else:
            parts.append("Provider length rejections: none captured.")
        if run["blocked"]:
            parts.append("Blocked: " + "; ".join(f"{b['clock']} {b.get('why')}" for b in run["blocked"]) + ".")
        if run["threshold_crossings"]:
            parts.extend(["Crossings and the first following request:", table(
                ["threshold", "crossing request / size", "HTTP", "next request", "next HTTP", "next too long"],
                [[c["threshold"], f"{c['request']} / {c['size']} ({c['size_source']})", c["status"],
                  c["first_after"], c["first_after_status"], c["first_after_too_long"]]
                 for c in run["threshold_crossings"]])])
        parts.extend(["Checkpoint answers (a–e graded by the harness; in is the first measured successful request):", table(
            ["checkpoint", "a", "b", "c", "d", "e", "measured in", "after compact", "tool called"],
            [[q["question"], *["right" if q["items"][i] is True else "wrong" if q["items"][i] is False
                               else "unknown" for i in "abcde"], q["input_tokens"], q["after_compaction"],
              q["tool_called"]] for q in run["questions"]]), "TTFT (milliseconds):", table(
            ["input bucket", "requests", "with first_ms", "p50", "p90", "cache %"],
            [[b["bucket"], b["count"], b["ttft_count"], b["p50_ms"], b["p90_ms"], b["cache_percent"]]
             for b in run["ttft_buckets"]])])
        parts.extend("Evidence limit: " + warning for warning in run["warnings"])
    parts.extend(["## Run comparison", table(
        ["run", "calls", "input", "output", "total tokens", "cache %", "pre-compact accuracy", "post-compact accuracy",
         "mean input / turn"],
        [[r["label"], r["totals"]["calls"], r["totals"]["input_tokens"], r["totals"]["output_tokens"],
          r["totals"]["total_tokens"], r["totals"]["cache_percent"], accuracy(r["questions"], False),
          accuracy(r["questions"], True), mean_turn_input(r)]
         for r in results])])
    for n in range(1, 6):
        cells = []
        for r in results:
            q = next((q for q in r["questions"] if q["question"] == f"Q{n}"), None)
            if q:
                known = [v for v in q["items"].values() if v is not None]
                cells.append([r["label"], f"{sum(known)}/{len(known)}", q["input_tokens"], q["after_compaction"]])
        if cells:
            parts.extend([f"Q{n} comparison:", table(["run", "accuracy", "measured in", "after compact"], cells)])
    turn_ids = dict.fromkeys(turn["message"] for r in results for turn in r["input_per_turn"])
    turns_by_run = [{turn["message"]: turn for turn in r["input_per_turn"]} for r in results]
    parts.extend(["Input per turn (tokens / requests; summary requests accounted separately):", table(
        ["message", *[r["label"] for r in results]],
        [[mid, *[f"{display(turns[mid]['input_tokens'])} / {turns[mid]['calls']}" if mid in turns else "—"
                 for turns in turns_by_run]] for mid in turn_ids])])
    parts.extend(["TTFT comparison:", table(["run", "bucket", "count", "p50 ms", "p90 ms", "cache %"],
        [[r["label"], b["bucket"], b["count"], b["p50_ms"], b["p90_ms"], b["cache_percent"]]
         for r in results for b in r["ttft_buckets"]]),
        "Per-request and per-turn input accounting, sources, and full rejection bodies are in the JSON output."])
    return "\n\n".join(parts) + "\n"


def expectation(text: str) -> tuple[str, tuple[int, int]]:
    try:
        label, values = text.split("=", 1)
        clear, compact = (int(value) for value in values.split(":"))
        if not label or clear < 1 or compact < clear:
            raise ValueError
        return label, (clear, compact)
    except ValueError as exc:
        raise argparse.ArgumentTypeError("expect LABEL=CLEAR:COMPACT, with 0 < CLEAR <= COMPACT") from exc


def main(argv: list[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--expect", action="append", type=expectation, default=[])
    parser.add_argument("--json", type=Path, metavar="FILE")
    parser.add_argument("run_dirs", nargs="+", type=Path)
    args = parser.parse_args(argv)
    expected = dict(args.expect)
    results = []
    matched = set()
    try:
        for run in args.run_dirs:
            report = json.loads((run / "report.json").read_text(encoding="utf-8"))
            names = (run.name, re.sub(r"-r\d+$", "", run.name), report.get("label"))
            key = next((name for name in names if name in expected), None)
            if key is not None:
                matched.add(key)
            results.append(analyze(run, expected.get(key)))
    except (OSError, ValueError) as exc:
        parser.error(str(exc))
    if set(expected) - matched:
        parser.error("unmatched --expect label(s): " + ", ".join(sorted(set(expected) - matched)))
    if args.json:
        args.json.write_text(json.dumps({"runs": results}, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(markdown(results), end="")


if __name__ == "__main__":
    main()
