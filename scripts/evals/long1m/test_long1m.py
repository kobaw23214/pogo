"""Offline behavioral checks. Run python3 -m unittest from this directory."""
from __future__ import annotations

from dataclasses import replace
from datetime import datetime, timezone
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

import gen_long1m as gen
import long1m_check as check

HERE = Path(__file__).resolve().parent


class GeneratorTests(unittest.TestCase):
    def test_deterministic_and_seeded(self):
        workload, plan = gen.build()
        self.assertEqual((workload, plan), gen.build())
        other, _ = gen.build(replace(gen.Options(), seed=1118))
        self.assertNotEqual(workload["messages"][0]["text"], other["messages"][0]["text"])
        self.assertNotEqual(workload["seed_files"][0], other["seed_files"][0])

    def test_calibration_exact_bytes_and_distribution(self):
        for size in (0, 1, 513, 65_536):
            result = subprocess.run([sys.executable, str(HERE / "gen_long1m.py"),
                                     "--calib-sample", str(size)], capture_output=True, check=True)
            self.assertEqual(len(result.stdout), size)
            self.assertEqual(result.stdout, gen.Filler(1117).take(size).encode("ascii"))
        text = gen.Filler(7).take(100_000)
        for word in ("TKT-", "2025-", "ERROR", "amount=", "AtlasDesk"):
            self.assertIn(word, text)

    def test_plans_cross_landmarks_and_bound_top_steps(self):
        for tpb in (.22, .27, .32):
            with self.subTest(tpb=tpb):
                options = gen.Options(tpb=tpb)
                workload, plan = gen.build(options)
                rows = plan["messages"]
                for limit in (200_000, 500_000, gen.CLEAR, gen.COMPACT):
                    self.assertTrue(any(a["estimated_context_after"] < limit <= b["estimated_context_after"]
                                        for a, b in zip(rows, rows[1:])), limit)
                q3 = next(i for i, row in enumerate(rows) if row["id"] == "q3")
                for row in rows[q3 + 1:]:
                    self.assertLessEqual(row["user_tokens"], options.top_step)
                    self.assertLessEqual(row["tokens_added"], options.top_step + gen.REPLY_ALLOWANCE)
                new = plan["scenarios"]["new"]
                self.assertTrue(new["clearings"])
                first_clear = new["clearings"][0]
                self.assertGreaterEqual(first_clear["prompt_tokens"], gen.CLEAR)
                self.assertEqual(first_clear["results"], ["rates", "delete", "log-1", "log-2"])
                self.assertEqual(new["calls"], len(new["per_call"]))
                self.assertEqual(new["input_tokens"], sum(c["input_tokens"] for c in new["per_call"]))
                self.assertLessEqual(new["largest_input"] + gen.MAX_OUTPUT, gen.WINDOW)
                ids = [row["id"] for row in rows]
                self.assertTrue(any(ids.index(c["before_message"]) <= ids.index("q4")
                                    for c in new["compactions"]))
                self.assertTrue(all(c["prompt_tokens"] >= gen.COMPACT for c in new["compactions"]))
                self.assertEqual(plan["scenarios"]["r68"], plan["scenarios"]["working200000"])
                self.assertTrue(workload["sequential"])
                self.assertNotIn("server_args", workload)
                self.assertNotIn("history", workload)
                self.assertLessEqual(max(len(m["text"].encode()) for m in workload["messages"]), gen.MESSAGE_BYTES)

    def test_facts_and_table_are_isolated_and_counts_are_graded(self):
        workload, plan = gen.build()
        setup = workload["messages"][0]["text"]
        codename = re.search(r"codename ([A-Z]+-\d+)", setup)[1]
        contact = re.search(r"contact ([A-Za-z]+ [A-Za-z]+)", setup)[1]
        filler = "".join(m["text"].split("\n", 1)[1] for m in workload["messages"] if m["id"].startswith("paste-"))
        logs = {f["path"]: f["content"] for f in workload["seed_files"] if f["path"].startswith("logs/")}
        filler += "".join(logs.values())
        for fact in (codename, contact, "2026-12-04", "2026-12-11", "2026-12-18", "cents", "ledger exports"):
            self.assertNotIn(fact, filler)
        table = workload["seed_files"][0]["content"]
        data_rows = [line.split("\t") for line in table.splitlines()[1:]]
        self.assertEqual([row[0] for row in data_rows], [f"R-{n:02d}" for n in range(1, 41)])
        self.assertEqual(len({row[2] for row in data_rows}), 40)
        self.assertTrue(all(100 <= int(row[2]) < 1000 for row in data_rows))
        self.assertTrue(all(table not in m["text"] for m in workload["messages"]))
        tasks = {t["id"]: t for t in workload["tasks"]}
        for log in plan["logs"]:
            content = logs[log["path"]]
            self.assertLessEqual(len(content), gen.LOG_BYTES)
            self.assertLess(len(content) / 4 + 256, 8192)
            self.assertLess(len(content.splitlines()), 2000)
            self.assertEqual(content.count("ERROR"), log["errors"])
            tid = Path(log["path"]).stem.replace("part-", "log-")
            pattern = tasks[tid]["checks"][0]["pattern"]
            self.assertRegex(f"errors: {log['errors']}", pattern)
            self.assertNotRegex(f"errors: {log['errors'] + 1}", pattern)
        questioned_rows = []
        for n in range(1, 6):
            text = next(m["text"] for m in workload["messages"] if m["id"] == f"q{n}")
            row = int(re.search(r"rate of R-(\d+)", text)[1])
            questioned_rows.append(row)
            expected = [codename, data_rows[row - 1][2], "2026/12/11" if n == 1 else "2026/12/18", "美分", contact]
            reply = "\n".join(f"{item}: {value}" for item, value in zip("abcde", expected))
            for item in "abcde":
                pattern = tasks[f"q{n}-{item}"]["checks"][0]["pattern"]
                self.assertRegex(reply, pattern)
                self.assertNotRegex("\n".join(f"{i}: unknown" for i in "abcde"), pattern)
            unit_pattern = tasks[f"q{n}-d"]["checks"][0]["pattern"]
            for unit in ("cents", "integer cents", "美分", "分"):
                self.assertRegex(f"d: {unit}", unit_pattern)
            self.assertNotRegex("d: dollars", unit_pattern)
        self.assertEqual(len(set(questioned_rows)), 5)

    def test_clearing_floor_keep_and_frozen_set(self):
        state = gen.Context(30_000, 10_000, None)
        state.results = [gen.Result(str(n), 3000, 3000) for n in range(4)]
        state.clear_before_call("m1")
        self.assertFalse(state.clearings)  # one old 3k result is below the 8k floor
        state.results.extend(gen.Result(str(n), 3000, 3000) for n in range(4, 7))
        state.clear_before_call("m2")
        self.assertEqual(sum(r.cleared for r in state.results), 4)
        self.assertEqual(state.tokens, 30_000 - 4 * (3000 - gen.PLACEHOLDER_TOKENS))
        state.clear_before_call("m3")
        self.assertEqual(len(state.clearings), 1)

    def test_invalid_options(self):
        for options in (replace(gen.Options(), tpb=0), replace(gen.Options(), tpb=float("nan")),
                        replace(gen.Options(), top_step=90_000), replace(gen.Options(), end_tokens=900_000)):
            with self.assertRaises(ValueError):
                gen.build(options)


class CheckerTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=HERE)
        self.addCleanup(self.temp.cleanup)
        self.run = Path(self.temp.name) / "new-r1"
        (self.run / "sessions").mkdir(parents=True)
        self.epoch = int(datetime(2026, 11, 17, 1, tzinfo=timezone.utc).timestamp() * 1000)
        self.records = []

    def record(self, second, kind, **values):
        self.records.append({"id": f"r{len(self.records)}", "time": self.epoch + int(second * 1000),
                             "type": kind, **values})

    def user(self, second, mid):
        self.record(second, "message", message={"role": "user", "inbox_id": "eval-" + mid,
                                                "content": [{"type": "text", "text": mid}]})

    def assistant(self, second, inputs, tool=None):
        content = [{"type": "tool_use", "name": tool, "id": "tool1"}] if tool else [{"type": "text", "text": "noted"}]
        self.record(second + .25, "message", message={"role": "assistant", "content": content,
                    "call": {"total_ms": 1000, "usage": {"input": inputs, "cache_read": inputs // 2, "output": 20}}})

    def fixture(self, older=False):
        self.user(0, "setup")
        self.assistant(2, 90_000)
        self.user(3, "q1")
        self.assistant(4, 110_000, "read")
        self.assistant(6, 90_000)
        self.user(7, "growth")
        self.assistant(8, 190_000)
        self.record(8.5, "stats", stats={"usage": {}, "composition": {"cleared": 20000, "measured": 190000}})
        self.record(13, "compaction", compaction={"before_tokens": 160000, "after_tokens": 8000,
                    "before": 8, "started_at": self.epoch + 9000, "finished_at": self.epoch + 13000})
        self.record(13.01, "stats", stats={"usage": {"input": 185000, "cache_read": 92500, "output": 20}})
        self.user(14, "q4")
        self.assistant(15, 12_000)
        self.user(16, "q5")
        self.assistant(19, 14_000)
        (self.run / "sessions" / "session1.jsonl").write_text(
            "".join(json.dumps(r) + "\n" for r in self.records))
        report = {"label": "new", "sessions": ["session1"], "workload": "long1m-v1", "outcome": "settled",
                  "started_at": "2026-11-17T01:00:00Z", "usage": {"input": 691000, "cache_read": 345500, "output": 140},
                  "messages": [{"id": mid, "delivered_ms": self.epoch + sec * 1000, "answer": "answer"}
                               for sec, mid in ((0, "setup"), (3, "q1"), (7, "growth"), (14, "q4"), (16, "q5"))],
                  "tasks": [{"id": f"q{n}-{item}", "checks": [{"passed": not (n == 1 and item == "b")} ]}
                            for n in (1, 4, 5) for item in "abcde"]}
        (self.run / "report.json").write_text(json.dumps(report))
        events = []
        for sec in (5, 5.5, 8):
            events.append({"type": "turn_start", "ts": self.epoch + int(sec * 1000),
                           "context_edit": {"prompt_tokens": 110000, "cleared_results": 4, "cleared_tokens": 20000}})
        for sec, kind, extra in ((9, "compact_start", {}), (13, "compact_end", {"ok": True, "omitted_turns": 1})):
            events.append({"type": kind, "ts": self.epoch + sec * 1000,
                           "compact": {"started_at": self.epoch + 9000, "prompt_tokens": 190500,
                                       "threshold": 180000, "finished_at": self.epoch + sec * 1000, **extra}})
        (self.run / "events.jsonl").write_text("".join(json.dumps(e) + "\n" for e in events))
        lines = []
        for sec, inputs, first in ((2, 90000, 100), (4, 110000, 200), (6, 90000, 300), (8, 190000, 400),
                                   (10, None, None), (12, 185000, 500), (15, 12000, 600),
                                   (17, None, None), (19, 14000, 700)):
            status = 200 if inputs is not None else 400
            prefix = f"01:00:{sec:02d}Z fwd POST /compatible-mode/v1/chat/completions {status} model=glm-5.3 ms={1000 if status == 200 else 500} bytes=5120"
            if not older:
                prefix += f" first_ms={first if first is not None else '-'} req_bytes=3123456 in={inputs if inputs is not None else '-'} cached={inputs // 2 if inputs is not None else '-'} out={20 if inputs is not None else '-'} est={inputs or 1100000}"
            if status == 400:
                prefix += ' body={"error":{"message":"maximum context length exceeded 超出长度"}}'
            lines.append(prefix)
        lines.append("01:00:20Z blocked POST /compatible-mode/v1/chat/completions why=night-token-line")
        (self.run.parent / (self.run.name + ".proxy.log")).write_text("\n".join(lines) + "\n")

    def test_clearing_compaction_answers_rejections_and_buckets(self):
        self.fixture()
        result = check.analyze(self.run, (100000, 180000))
        self.assertEqual(result["totals"]["calls"], 9)
        self.assertEqual(result["totals"]["blocked"], 1)
        self.assertEqual(result["totals"]["input_tokens"], 691000)
        self.assertEqual(result["totals"]["output_tokens"], 140)
        self.assertEqual(result["totals"]["cache_percent"], 50)
        self.assertEqual(result["totals"]["largest_in"], 190000)
        self.assertEqual(len(result["clearings"]), 1)
        self.assertEqual(result["clearings"][0]["input_tokens"], 110000)
        compact = result["compactions"][0]
        self.assertEqual(compact["input_tokens"], 190500)  # not the 160k conversation estimate
        self.assertEqual(compact["summary_statuses"], [400, 200])
        self.assertTrue(compact["summary_got_200"])
        self.assertTrue(compact["continued"])
        self.assertEqual(len(result["rejections"]), 2)
        self.assertIn("Summary retry", result["rejections"][0]["outcome"])
        self.assertIn("consistent with forceClear", result["rejections"][1]["outcome"])
        self.assertEqual(result["verdicts"]["clearing"]["no_early"], "pass")
        self.assertEqual(result["verdicts"]["compaction"]["no_early"], "pass")
        q1, q4, q5 = result["questions"]
        self.assertFalse(q1["items"]["b"])
        self.assertTrue(q1["items"]["a"])
        self.assertEqual(q1["input_tokens"], 110000)
        self.assertFalse(q1["after_compaction"])
        self.assertTrue(q1["tool_called"])
        self.assertTrue(q4["after_compaction"])
        self.assertFalse(q4["tool_called"])
        self.assertEqual(q5["input_tokens"], 14000)
        self.assertEqual(q5["first_request"], 8)
        self.assertIsNone(q5["first_request_in"])
        self.assertEqual(q5["first_request_est"], 1100000)
        bucket = result["ttft_buckets"][0]
        self.assertEqual((bucket["count"], bucket["p50_ms"], bucket["p90_ms"]), (4, 300, 700))
        self.assertEqual(result["ttft_buckets"][1]["p50_ms"], 400)
        self.assertEqual(result["ttft_buckets"][1]["p90_ms"], 500)
        self.assertEqual(bucket["cache_percent"], 50)
        self.assertTrue(any(c["first_after_too_long"] for c in result["threshold_crossings"]))
        text = check.markdown([result])
        self.assertIn("Run comparison", text)
        self.assertIn("wrong", text)

    def test_old_logs_fill_usage_without_inventing_proxy_ttft(self):
        self.fixture(older=True)
        result = check.analyze(self.run)
        self.assertEqual(result["totals"]["calls_with_input"], 7)
        self.assertEqual(result["totals"]["input_tokens"], 691000)
        self.assertEqual(result["calls"][5]["usage_source"], "transcript.summary_stats")
        self.assertTrue(all(b["p50_ms"] is None for b in result["ttft_buckets"]))

    def test_partial_usage_fields_are_recovered_individually(self):
        self.fixture()
        path = self.run.parent / (self.run.name + ".proxy.log")
        text = path.read_text().replace(" cached=45000 out=20", "", 1)
        path.write_text(text)
        result = check.analyze(self.run)
        self.assertEqual(result["calls"][0]["in"], 90000)
        self.assertEqual(result["calls"][0]["cached"], 45000)
        self.assertEqual(result["calls"][0]["out"], 20)
        self.assertEqual(result["totals"]["source"], "sum of per-call usage")

    def test_no_events_means_unknown_clearing_and_stats_are_not_episodes(self):
        self.fixture()
        (self.run / "events.jsonl").unlink()
        result = check.analyze(self.run, (100000, 180000))
        # eval-1m: without events a usage drop (110000 -> 90000, no compaction between) is an inferred clearing
        self.assertEqual([(c["input_tokens"], c["inferred"]) for c in result["clearings"]], [(110000, True)])
        self.assertEqual(len(result["reduction_snapshots"]), 1)
        self.assertEqual(result["verdicts"]["clearing"]["no_early"], "pass")  # eval-1m: inferred from usage
        self.assertEqual(result["compactions"][0]["input_tokens"], 190000)

    def test_stats_rise_is_a_clearing(self):  # eval-1m
        t = {"stats_seq": [{"time": 1, "source": "a", "cleared": 0, "measured": 840000},
                           {"time": 2, "source": "b", "cleared": 4, "measured": 845000},
                           {"time": 3, "source": "c", "cleared": 4, "measured": 870000}]}
        found = check.stats_clearings(t, 50000)
        self.assertEqual([(c["input_tokens"], c["new_results"]) for c in found], [(840000, 4)])
        self.assertEqual(check.threshold_verdict(found, 851968, "clearing", True)["no_early"], "pass")
        self.assertEqual(check.threshold_verdict(found, 900000, "clearing", True)["no_early"], "fail")

    def test_bad_thresholds_fail_and_missing_check_is_unknown(self):
        self.fixture()
        result = check.analyze(self.run, (200000, 300000))
        self.assertEqual(result["verdicts"]["clearing"]["no_early"], "fail")
        self.assertEqual(result["verdicts"]["compaction"]["no_early"], "fail")
        report = json.loads((self.run / "report.json").read_text())
        report["tasks"] = []
        (self.run / "report.json").write_text(json.dumps(report))
        self.assertIsNone(check.analyze(self.run)["questions"][0]["items"]["a"])

    def test_sse_and_midnight_and_missing_fields(self):
        (self.run / "events.sse").write_text('event: turn_start\ndata: {"type":"turn_start","ts":10,"context_edit":{"cleared_results":1}}\n\n')
        events, _ = check.read_events(self.run)
        self.assertEqual(events[0]["kind"], "turn_start")
        path = self.run / "proxy.log"
        path.write_text("23:59:59Z fwd POST /v1/chat/completions 200\n00:00:02Z fwd POST /v1/chat/completions 400 body=too long\n")
        calls, _, _ = check.read_proxy(path, "2026-11-17T23:59:58Z")
        self.assertEqual(calls[1]["end_ms"] - calls[0]["end_ms"], 3000)
        self.assertIsNone(calls[0]["in"])
        self.assertTrue(calls[1]["too_long"])
        self.assertEqual(check.percentile([10, 40, 30, 20], .5), 20)
        self.assertEqual(check.percentile([10, 40, 30, 20], .9), 40)

    def test_plain_server_compaction_failure_keeps_unknown_size(self):
        self.fixture()
        (self.run / "events.jsonl").unlink()
        (self.run / "server.log").write_text("session session1: auto-compaction after the run failed (context too long)\n")
        result = check.analyze(self.run, (100000, 180000))
        failed = next(c for c in result["compactions"] if c["ok"] is False)
        self.assertIsNone(failed["input_tokens"])
        self.assertEqual(failed["summary_statuses"], [])
        self.assertEqual(failed["source"], "server.log:1")

    def test_delayed_tool_persistence_cannot_steal_the_next_calls_usage(self):
        path = self.run / "proxy.log"
        path.write_text("01:00:02Z fwd POST /v1/chat/completions 200 ms=1000\n"
                        "01:01:40Z fwd POST /v1/chat/completions 200 ms=2000\n")
        calls, _, _ = check.read_proxy(path, "2026-11-17T01:00:00Z")
        transcript = {"calls": [{"time": self.epoch + 99000, "message": "q1", "source": "first",
                                "stats": {"total_ms": 1000, "usage": {"input": 100}}},
                               {"time": self.epoch + 100250, "message": "q1", "source": "second",
                                "stats": {"total_ms": 2000, "usage": {"input": 200}}}],
                      "compactions": [], "turns": []}
        check.enrich_calls(calls, transcript)
        self.assertEqual([c["in"] for c in calls], [100, 200])

    def test_supplied_night_runs(self):
        sample = HERE.parents[3] / "samples" / "rc11-ali-longfeat"
        if not sample.exists():
            self.skipTest("optional samples directory is absent")
        for label, count, inputs in (("rc11-r1", 6, 4447696), ("rc6-r1", 7, 4690164)):
            with self.subTest(label=label):
                result = check.analyze(sample / label)
                self.assertEqual(len(result["compactions"]), count)
                self.assertEqual(result["totals"]["input_tokens"], inputs)
                self.assertEqual(result["totals"]["source"], "sum of per-call usage")
                self.assertTrue(all(c["summary_got_200"] and c["continued"] for c in result["compactions"]))
                self.assertTrue(all(b["p90_ms"] is None for b in result["ttft_buckets"]))


if __name__ == "__main__":
    unittest.main()
