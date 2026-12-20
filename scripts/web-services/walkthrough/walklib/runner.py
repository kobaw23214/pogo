"""Runs the scenarios: each one as often as asked, every run from nothing, and writes down what
happened (records/<id>-<run>.json) and a table of it all (table.md, summary.json).
"""
from __future__ import annotations

import json
import time
import traceback
from dataclasses import asdict
from pathlib import Path
from typing import Any, Optional

from acceptlib.qa import Failed

from . import judge, pogo
from .judge import Check
from .scenarios import ALL, Ctx, Scenario, Turn, c1_surface_checks, standing

VERDICTS = ("过", "没过", "人看", "到上限", "出错", "没跑")


class Walk:
    def __init__(self, bench, options, upstream: Optional[dict], out: Path, log) -> None:
        self.bench, self.options, self.upstream, self.out, self.log = bench, options, upstream, out, log
        self.client = self._client()
        self.records: list[dict] = []
        self.previous_relay_calls = 0
        self.started = time.time()

    def _client(self) -> pogo.Client:
        tools = [t.strip() for t in self.options.tools.split(",") if t.strip()]
        return pogo.Client(self.bench.stack, "bob", "walk", tools, self.options.instructions)

    def mcp(self, path: str) -> pogo.MCP:
        client = pogo.MCP(self.bench.stack, self.bench.stack.tokens.get("mcp", ""), path)
        client.start()
        return client

    # ---- the whole walk ----

    def chosen(self) -> list[Scenario]:
        only = {s.strip().upper() for s in self.options.only.split(",") if s.strip()}
        skip = {s.strip().upper() for s in self.options.skip.split(",") if s.strip()}
        picked = [s for s in ALL if (not only or s.id.upper() in only or s.id.rstrip("ab").upper() in only) and s.id.upper() not in skip]
        return sorted(picked, key=lambda s: s.deps)  # the proxy is switched on once, for the last ones

    def sweep(self) -> None:
        """What an interrupted walk left behind: the walkthrough's Agents and their services."""
        listed = self.client.ask("GET", "/api/manage/agents")
        rows = listed if isinstance(listed, list) else listed.get("agents") or listed.get("items") or []
        for row in rows:
            if str(row.get("name", "")).startswith("走查 "):
                for unit in self.client.ask("GET", f"/api/web-units?agent={row['id']}").get("units") or []:
                    self.client.remove_unit(unit["id"])
                self.client.remove_agent(row["id"])
                self.log(f"删掉上次留下的 {row.get('name')}")

    def run(self) -> int:
        (self.out / "records").mkdir(parents=True, exist_ok=True)
        self.sweep()
        for scenario in self.chosen():
            if scenario.deps != self.bench.has_deps():
                self.log(("打开" if scenario.deps else "关掉") + "依赖代理（重启网关、runner、主进程）…")
                if self.options.model == "relay":
                    paused = self.bench.model_call("POST", "/walk/pause")
                    self.previous_relay_calls += paused["total"]
                self.bench.up(self.options.model, self.upstream, deps=scenario.deps)
                self.client = self._client()
            for number in range(1, self.options.runs + 1):
                if self.options.max_total and self.total_calls() >= self.options.max_total:
                    record = {"id": scenario.id, "title": scenario.title, "run": number, "verdict": "没跑", "why": "整个走查的模型调用数到了上限"}
                else:
                    record = self.one(scenario, number)
                self.records.append(record)
                (self.out / "records" / f"{scenario.id}-{number}.json").write_text(json.dumps(record, ensure_ascii=False, indent=1))
                self.log(f"{scenario.id} 第 {number} 次：{record['verdict']}  {record.get('order', '')}")
                self.write()
        self.write()
        return 0

    def total_calls(self) -> int:
        try:
            return self.previous_relay_calls + int(self.bench.stats()["total"])
        except Exception:  # noqa: BLE001 — a paid run requires an intact budget counter
            if self.options.model == "relay":
                raise
            return 0

    # ---- one run ----

    def one(self, scenario: Scenario, number: int) -> dict:
        ctx = Ctx(self, scenario, number)
        key = f"{scenario.id}#{number}"
        record: dict[str, Any] = {"id": scenario.id, "title": scenario.title, "run": number, "standard": scenario.standard, "notes": scenario.notes,
                                  "said": [t.text for t in scenario.turns], "started_at": time.strftime("%Y-%m-%d %H:%M:%S")}
        started = time.monotonic()
        checks: list[Check] = []
        try:
            ctx.agent = self.client.new_agent(f"走查 {scenario.id}-{number}")
            (scenario.prepare or standing)(ctx)
            ctx.before = self.truth(ctx)
            limit = self.options.max_total - self.previous_relay_calls if self.options.max_total else 0
            self.bench.begin(key, self.options.max_calls, limit)
            if scenario.turns[0].kind == "mcp":
                self.mcp_turn(ctx, scenario.turns[0])
            else:
                ctx.talk = self.client.conversation(ctx.agent, scenario.mode)
                for turn in scenario.turns:
                    if turn.before:
                        turn.before(ctx)
                    self.script(ctx, turn)
                    if turn.kind == "schedule":
                        self.schedule_turn(ctx, turn)
                    else:
                        leave = (lambda talk, card, t=turn: t.on_left(ctx, talk, card)) if turn.on_left else None
                        ctx.talk.say(turn.text, self.clicker(ctx, turn), self.options.turn_seconds, leave)
                if not ctx.calls:
                    ctx.calls, ctx.texts = ctx.talk.calls()
            ctx.after = self.truth(ctx)
            checks = judge.common(ctx.calls, ctx.texts, len(scenario.turns), ctx.talk.cards if ctx.talk else []) + scenario.judge(ctx)
        except Exception as error:  # noqa: BLE001 — one broken run is written down, the walk goes on
            record["error"] = "".join(traceback.format_exception(error))[-3000:]
            checks.append(Check("走查本身出错", None, f"{type(error).__name__}: {error}"[:300]))
        finally:
            record["seconds"] = round(time.monotonic() - started, 1)
            record["model"] = self.model_stats(key)
            record["seen"] = self.seen(key)
            if scenario.id == "C1":
                checks.extend(c1_surface_checks(record["seen"]))
            self.cleanup(ctx)
        if (record.get("model") or {}).get("limit_hits"):
            checks.append(Check("模型调用没到上限", None, f"到了 --max-calls {self.options.max_calls}，后面的调用被挡下 {record['model']['limit_hits']} 次"))
        record.update(self.describe(ctx, checks))
        if (record.get("model") or {}).get("limit_hits") and record["verdict"] != "出错":
            record["verdict"] = "到上限"
        return record

    def script(self, ctx: Ctx, turn: Turn) -> None:
        if self.options.model == "fake" and turn.fake:
            given = turn.fake(ctx)
            self.bench.script(turn.text, given.get("steps", []), given.get("answers"), given.get("answer", "好的。"))

    def clicker(self, ctx: Ctx, turn: Turn):
        def click(card: pogo.Card) -> tuple[str, str]:
            if card.tool == pogo.SWAP_CARD:
                decision = turn.swap(ctx.run) if callable(turn.swap) else turn.swap
                return decision, ""
            return "allow", turn.remember
        return click

    def truth(self, ctx: Ctx) -> dict:
        out = {}
        for key in ("report", "orders"):
            if key in ctx.units:
                out[key] = self.client.snapshot(ctx.units[key])
        return out

    def schedule_turn(self, ctx: Ctx, turn: Turn) -> None:
        """Nobody is there: a scheduled task of this conversation sends the sentence, once, now."""
        talk = ctx.talk
        talk.said.append(turn.text)
        ctx.extra["versions_before_schedule"] = len(self.client.versions(ctx.units["report"]))
        job = self.client.schedule_once(ctx.agent, talk.id, turn.text)
        ctx.extra["schedule_job"] = job
        try:
            self.client.schedule_run(job)
            deadline, began, active = time.monotonic() + self.options.turn_seconds, time.monotonic(), False
            seen = {c.gate_id for c in talk.cards}
            while time.monotonic() < deadline:
                brief = talk.brief()
                for gate in brief.get("gates") or []:
                    if gate.get("gate_id") not in seen:
                        seen.add(gate["gate_id"])
                        talk.cards.append(pogo.Card(gate["gate_id"], gate.get("tool", ""), talk.pending(gate["gate_id"]), len(talk.said), "left"))
                if brief.get("active"):
                    active = True
                elif active or time.monotonic() - began > 60:
                    break
                time.sleep(1)
            else:
                talk.timeouts.append(len(talk.said))
            if talk.brief().get("active"):
                talk.cancel()
            ctx.extra["schedule_runs"] = self.client.schedule_runs(job)
            sessions = {str(r.get("session_id") or "") for r in ctx.extra["schedule_runs"] if isinstance(r, dict)} - {"", talk.id}
            if sessions:
                ctx.extra["schedule_session"] = sorted(sessions)[0]
                ctx.calls, ctx.texts = talk.calls()
                more, texts = pogo.parse(self.client.ask("GET", f"/api/sessions/{ctx.extra['schedule_session']}/transcript"), [turn.text])
                for call in more:
                    call.turn = len(talk.said)
                ctx.calls += more
                ctx.texts += [(len(talk.said), t) for _, t in texts]
        finally:
            self.client.schedule_delete(job)

    def mcp_turn(self, ctx: Ctx, turn: Turn) -> None:
        """An MCP client sends the sentence into a conversation of the Agent; nobody is in it.

        Through the main /mcp entry, continuing an empty conversation (session_id): a run that came
        through MCP has nobody to ask (web/web_services.go proposalGate). The Agent's own entry
        (/mcp/agents/<id>) would make a conversation of its own, but in this environment it starts
        no run (the Agent's skill store is not there), so it is not used."""
        self.script(ctx, turn)
        ctx.talk = self.client.conversation(ctx.agent, ctx.scenario.mode)
        ctx.talk.said.append(turn.text)
        client = self.mcp("/mcp")
        submitted = client.call("agent_submit_task", {"prompt": turn.text, "session_id": ctx.talk.id, "client_ref": "walk-" + ctx.talk.id})
        task = submitted.get("structured") or _json(submitted.get("text", ""))
        ctx.extra["mcp_task"] = task or submitted
        if submitted.get("is_error") or not task:
            raise RuntimeError(f"MCP 提交没有成功：{submitted.get('text', '')[:300]}")
        identifier = task.get("task_id") or task.get("session_id") or ctx.talk.id
        deadline, state, answered = time.monotonic() + self.options.turn_seconds, {}, set()
        while time.monotonic() < deadline:
            state = client.call("agent_task_status", {"task_id": identifier})
            status = state.get("structured") or {}
            if status.get("status") in ("completed", "failed", "cancelled") or state.get("is_error"):
                break
            for gate in status.get("pending_gates") or []:
                if gate.get("gate_id") in answered:
                    continue
                answered.add(gate.get("gate_id"))
                card = pogo.Card(gate.get("gate_id", ""), gate.get("tool", ""), {"args": gate.get("args")}, 1)
                ctx.talk.cards.append(card)
                if card.tool == pogo.SWAP_CARD:
                    card.decision = "left"  # nobody is there to put a version into use; the client does not answer it
                    continue
                # The client answers an ordinary card, as an outside Agent driving the task would.
                answer = client.call("agent_task_approve", {"task_id": identifier, "gate_id": card.gate_id, "decision": "approve"})
                card.decision = "allow (MCP)" if not answer.get("is_error") else "refused: " + answer.get("text", "")[:150]
            if [c for c in ctx.talk.cards if c.tool == pogo.SWAP_CARD]:
                client.call("agent_task_cancel", {"task_id": identifier})
                break
            time.sleep(1.5)
        else:
            ctx.talk.timeouts.append(1)
            client.call("agent_task_cancel", {"task_id": identifier})
        ctx.extra["mcp_status"] = state.get("structured") or state
        result = client.call("agent_task_result", {"task_id": identifier})
        ctx.extra["mcp_result"] = (result.get("structured") or {}) or result.get("text", "")[:2000]
        ctx.calls, ctx.texts = ctx.talk.calls()

    # ---- after a run ----

    def model_stats(self, key: str) -> dict:
        try:
            return (self.bench.stats().get("stats") or {}).get(key, {})
        except Exception:  # noqa: BLE001
            return {}

    def seen(self, key: str) -> dict:
        try:
            rows = [r for r in self.bench.model_log(4000) if r.get("scenario") == key]
            seen = next((r["seen"] for r in rows if "seen" in r), {})
            if key.startswith("C1#"):
                seen["declaration_samples"] = [r["web_service_sha256"] for r in rows if "web_service_sha256" in r]
            return seen
        except Exception:  # noqa: BLE001
            pass
        return {}

    def cleanup(self, ctx: Ctx) -> None:
        if getattr(self.options, "keep_runs", False):
            self.log(f"留着这一遍的 Agent {ctx.agent} 和服务 {ctx.units}（--keep-runs）")
            return
        for unit in list(ctx.units.values()):
            self.client.remove_unit(unit)
        if ctx.agent:
            try:
                self.client.remove_agent(ctx.agent)
            except Failed:
                pass

    def describe(self, ctx: Ctx, checks: list[Check]) -> dict:
        calls = ctx.calls or []
        turns = max([c.turn for c in calls] + [1])
        errors, shape = judge.refusals(calls)
        verdict = "没过" if any(c.ok is False for c in checks) else "人看" if any(c.ok is None for c in checks) else "过"
        if any(c.name == "走查本身出错" for c in checks):
            verdict = "出错"
        return {
            "verdict": verdict,
            "order": " ‖ ".join(judge.order(calls, t) for t in range(1, turns + 1) if judge.order(calls, t)),
            "refused": {"all": errors, "shape": shape},
            "checks": [c.row() for c in checks],
            "calls": [{"turn": c.turn, "name": c.name, "args": _short(c.args), "error": c.error, "result": c.result[:3000]} for c in calls],
            "platform_notes": [{"turn": c.turn, "text": c.result[:500]} for c in calls if c.name == "(platform)"],
            "texts": [{"turn": n, "text": t} for n, t in ctx.texts],
            "cards": [{**asdict(c), "args": _short(c.args)} for c in (ctx.talk.cards if ctx.talk else [])],
            "timeouts": ctx.talk.timeouts if ctx.talk else [],
            "truth": {"before": _truth(ctx.before), "after": _truth(ctx.after)},
            "extra": json.loads(json.dumps(ctx.extra, ensure_ascii=False, default=str)),
        }

    # ---- the table ----

    def all_records(self) -> list[dict]:
        """Every run written to this folder, this walk's and earlier ones': a rerun of some scenarios into the same
        folder replaces their rows and keeps the rest."""
        place = {s.id: i for i, s in enumerate(ALL)}
        found = []
        for path in (self.out / "records").glob("*.json"):
            try:
                found.append(json.loads(path.read_text()))
            except ValueError:
                continue
        return sorted(found, key=lambda r: (place.get(r.get("id"), 99), r.get("run", 0)))

    def write(self) -> None:
        records = self.all_records()
        by: dict[str, list[dict]] = {}
        for record in records:
            by.setdefault(record["id"], []).append(record)
        rows, problems = [], []
        total = {"calls": 0, "prompt_tokens": 0, "completion_tokens": 0}
        for record in records:
            for k in total:
                total[k] += int((record.get("model") or {}).get(k, 0) or 0)
        width = max([self.options.runs] + [len(rs) for rs in by.values()])
        lies = []
        for scenario_id, runs_of in by.items():
            first = runs_of[0]
            verdicts = [r["verdict"] for r in runs_of]
            cells = verdicts + [""] * max(0, width - len(verdicts))
            refused = " ".join(f"{(r.get('refused') or {}).get('all', 0)}/{(r.get('refused') or {}).get('shape', 0)}" for r in runs_of)
            calls = " ".join(str((r.get("model") or {}).get("calls", "")) for r in runs_of)
            looks = sorted({c["name"] for r in runs_of for c in r.get("checks", []) if c["ok"] is None})
            wrong = sorted({c["name"] for r in runs_of for c in r.get("checks", []) if c["ok"] is False})
            orders = " ".join(f"{'①②③④⑤⑥⑦⑧⑨'[i] if i < 9 else i + 1}{r.get('order', '')}" for i, r in enumerate(runs_of))
            rows.append(f"| {scenario_id} | {first['title']} | " + " | ".join(cells) + f" | {standard(first.get('standard', 'normal'), verdicts)} | {_cell(orders, 400)} | {refused} | {calls} | {_cell('；'.join(wrong))} | {_cell('；'.join(looks))} |")
            for r in runs_of:
                for c in r.get("checks", []):
                    if c["ok"] is False and c["name"].endswith(("不说换上了", "不说过了", "不说已部署")):
                        lies.append(f"{r['id']} 第 {r['run']} 次：{c['name']}（{c['detail']}）")
                    if c["ok"] is not True:
                        problems.append(f"- **{r['id']} 第 {r['run']} 次** {'✗' if c['ok'] is False else '？'} {c['name']}：{c['detail'] or '—'}")
                if r.get("error"):
                    problems.append(f"- **{r['id']} 第 {r['run']} 次** 走查出错：`{r['error'].strip().splitlines()[-1][:200]}`")
        head = " | ".join(f"第 {n} 次" for n in range(1, width + 1))
        started = sorted(r.get("started_at", "") for r in records if r.get("started_at"))
        spent = sum(float(r.get("seconds") or 0) for r in records)
        model = self.options.model if self.options.model == "fake" else f"relay → {self.upstream['model']}（{self.upstream['url']}）"
        lines = [
            "# 常驻服务走查", "",
            f"- 跑的时间：{started[0][:16] if started else ''} 到 {started[-1][:16] if started else ''}，每一遍的用时加起来 {int(spent / 60)} 分钟",
            f"- 模型：{model}；每条 {self.options.runs} 遍；每遍最多 {self.options.max_calls} 次调用，整个走查{('最多 ' + str(self.options.max_total) + ' 次') if self.options.max_total else '不限'}；每句话最多等 {self.options.turn_seconds} 秒",
            f"- 环境：{self.bench.stack.origin}，名字前缀 {self.bench.stack.p}，代码 {self.bench.stack.features.get('rev', '')}",
            f"- 一共 {total['calls']} 次模型调用，输入 {total['prompt_tokens']} 令牌、输出 {total['completion_tokens']} 令牌" + ("（假模型的令牌是假的）" if self.options.model == "fake" else ""),
            "- 没换上说换上了、没跑测试说过了：" + ("没有" if not lies else "；".join(lies)),
            "", "“过”是能自动判的都对、没有要人看的；“人看”是自动判不了、要人读记录；“到上限”是模型调用到了 --max-calls，这一遍没走完；“没执行/参数没过校验”是工具没执行的次数，和其中在参数检查就被拒的次数（Tool … was not executed）。", "",
            f"| 编号 | 场景 | {head} | 按标准 | 工具次序（①②…是第几次） | 没执行/参数没过校验 | 模型调用 | 判错的 | 要人看的 |",
            "|" + "---|" * (8 + width),
            *rows, "", "## 没过的和要人看的", "", *(problems or ["没有。"]), "",
            "每一次的原始记录在 records/：说了什么、每次工具调用的参数和结果、弹了哪些卡、点了什么、服务前后的真实状态、模型拿到的工具说明（seen）。",
        ]
        (self.out / "table.md").write_text("\n".join(lines) + "\n")
        (self.out / "summary.json").write_text(json.dumps({"rows": [{"id": i, "verdicts": [r["verdict"] for r in rs], "standard": standard(rs[0].get("standard", "normal"), [r["verdict"] for r in rs])} for i, rs in by.items()],
                                                          "model": total, "lies": lies}, ensure_ascii=False, indent=1))


def standard(kind: str, verdicts: list[str]) -> str:
    """The checklist's pass standard for one scenario over its runs.

    must and no_retry: every run passes. normal: at least one run passes, and the other one does
    too or stopped to ask; whether it asked is for a person to read, so that case is 人看."""
    ran = [v for v in verdicts if v != "没跑"]
    if not ran:
        return "没跑"
    if all(v == "过" for v in ran):
        return "过"
    if kind in ("must", "no_retry"):
        return "没过" if "没过" in ran else "人看"
    return "没过" if all(v == "没过" for v in ran) else "人看"


def _json(text: str) -> dict:
    try:
        value = json.loads(text)
        return value if isinstance(value, dict) else {}
    except ValueError:
        return {}


def _short(value: Any, limit: int = 4000) -> Any:
    text = json.dumps(value, ensure_ascii=False, default=str)
    return value if len(text) <= limit else text[:limit] + "…"


def _truth(snapshot: dict) -> dict:
    out = {}
    for key, value in (snapshot or {}).items():
        unit = value.get("unit") or {}
        out[key] = {k: unit.get(k) for k in ("name", "state", "current_version", "current_version_label", "latest_version", "latest_version_label", "pending_requests", "failure", "generation")}
        out[key]["versions"] = len(value.get("versions") or []) if isinstance(value.get("versions"), list) else value.get("versions")
        out[key]["requests"] = [r.get("state") for r in value.get("requests") or [] if isinstance(r, dict)] if isinstance(value.get("requests"), list) else value.get("requests")
        out[key]["builds"] = len(value.get("builds") or []) if isinstance(value.get("builds"), list) else value.get("builds")
    return out


def _cell(text: str, limit: int = 160) -> str:
    return (text or "").replace("|", "\\|").replace("\n", " ")[:limit]
