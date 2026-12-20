"""What the walkthrough asks of the product: Agents, conversations, cards, transcripts, the units
behind standing services, scheduled tasks and the MCP entry. Units go through the acceptance
suite's client (acceptlib.units), which knows those routes.
"""
from __future__ import annotations

import json
import time
import uuid
from dataclasses import dataclass, field
from typing import Any, Callable, Optional

from acceptlib import units, wire
from acceptlib.qa import Failed

SWAP_CARD = units.SWAP_CARD


class Client(units.Client):
    """One account's client, with Agents made the way a person makes them."""

    def __init__(self, stack, account: str, label: str, tools: list[str], instructions: str) -> None:
        super().__init__(stack, account, label)
        self.tools, self.instructions = tools, instructions
        self.agents: list[str] = []

    def new_agent(self, name: str) -> str:
        made = self.ask("POST", "/api/manage/agents", {
            "name": name, "description": "走查用，用完即删", "instructions": self.instructions, "model": "accept-model", "models": ["accept-model"],
            "status": "ready", "color": "indigo", "icon": "spark", "category": "general", "tools": self.tools, "starters": []})
        self.agents.append(made["id"])
        return made["id"]

    def use_agent(self, agent: str) -> None:
        """Make this the Agent that units are imported to, as units.Client does with its own."""
        self._agent = agent

    def import_to(self, agent: str, tree, name: str, start: bool = True) -> str:
        self.use_agent(agent)
        return self.import_project(tree, name, start)

    def remove_agent(self, agent: str) -> None:
        status, listed = self.api("GET", f"/api/apps/{agent}/sessions")
        rows = listed if isinstance(listed, list) else units.pick(listed, "sessions", "items", default=[]) or []
        for row in rows:
            identifier = units.pick(row, "id", "session_id")
            if identifier:
                self.api("POST", f"/api/sessions/{identifier}/control", {"action": "cancel"})
                self.api("DELETE", f"/api/sessions/{identifier}")
        self._delete_agent(agent)
        if agent in self.agents:
            self.agents.remove(agent)

    def remove_unit(self, unit: str) -> None:
        for method, path in (("POST", f"/api/web-units/{unit}/stop"), ("DELETE", f"/api/web-units/{unit}")):
            try:
                self.api(method, path, {} if method == "POST" else None)
            except Failed:
                pass
        if unit in self.units:
            self.units.remove(unit)

    def conversation(self, agent: str = "", mode: str = "standard") -> "Talk":
        return Talk(self, agent or self.agent(), mode)

    def builds(self, unit: str) -> list[dict]:
        value = self.ask("GET", f"/api/web-units/{unit}/builds")
        return value if isinstance(value, list) else units.pick(value, "builds", "items", default=[]) or []

    def snapshot(self, unit: str) -> dict:
        """What is true about a unit, for the record: state, versions, requests, builds."""
        out: dict[str, Any] = {}
        for key, ask in (("unit", lambda: self.get(unit)), ("versions", lambda: self.versions(unit)), ("requests", lambda: self.requests(unit)),
                         ("builds", lambda: self.builds(unit))):
            try:
                out[key] = ask()
            except Failed as error:
                out[key] = {"error": str(error)[:300]}
        return out

    # ---- scheduled tasks ----

    def schedule_once(self, agent: str, session: str, prompt: str) -> str:
        made = self.ask("POST", "/api/schedule/jobs", {"agent_id": agent, "name": "walk-" + uuid.uuid4().hex[:8], "prompt": prompt, "kind": "at",
                                                         "timezone": "Asia/Shanghai", "at": time.strftime("%Y-%m-%dT%H:%M:%S+08:00", time.gmtime(time.time() + 8 * 3600 + 3600)),
                                                         "source_session_id": session, "continue_session": True, "approval_mode": "auto"})
        return made["job"]["id"]

    def schedule_run(self, job: str) -> Any:
        return self.ask("POST", f"/api/schedule/jobs/{job}/run-now", {})

    def schedule_runs(self, job: str) -> list[dict]:
        value = self.ask("GET", f"/api/schedule/jobs/{job}/runs")
        return value if isinstance(value, list) else units.pick(value, "runs", "items", default=[]) or []

    def schedule_delete(self, job: str) -> None:
        self.api("DELETE", f"/api/schedule/jobs/{job}")


@dataclass
class Card:
    gate_id: str
    tool: str
    args: Any
    turn: int
    decision: str = ""  # allow, deny, left, or "" while open
    remember: str = ""
    at: float = field(default_factory=time.time)


@dataclass
class Call:
    turn: int
    name: str
    args: Any
    result: str = ""
    error: bool = False

    @property
    def action(self) -> str:
        return self.args.get("action", "") if self.name == "web_service" and isinstance(self.args, dict) else ""

    def result_json(self) -> dict:
        return units.result_json(self.result)


class Talk:
    """One conversation: what was said, which tools ran with what result, which cards came up and what was clicked."""

    def __init__(self, client: Client, agent: str, mode: str) -> None:
        self.client, self.agent, self.mode = client, agent, mode
        made = client.ask("POST", f"/api/apps/{agent}/sessions", {"approval_mode": mode})
        self.id = made["id"]
        self.said: list[str] = []
        self.cards: list[Card] = []
        self.timeouts: list[int] = []

    def control(self, body: dict) -> Any:
        return self.client.ask("POST", f"/api/sessions/{self.id}/control", body)

    def brief(self) -> dict:
        return (self.client.ask("GET", f"/api/sessions/runs?ids={self.id}").get("runs") or {}).get(self.id) or {}

    def say(self, text: str, click: Callable[[Card], tuple[str, str]], seconds: float,
            leave: Optional[Callable[["Talk", Card], Optional[str]]] = None) -> None:
        """Send one message and see the turn through: every card is answered by click (allow, deny or
        left, and what to remember). For a card left open, leave says what happens next: None ends the
        waiting there, allow or deny answers it after all and the turn goes on."""
        self.said.append(text)
        self.client.ask("POST", f"/api/sessions/{self.id}/messages", {"prompt": text})
        self.follow(len(self.said), click, seconds, leave)

    def follow(self, turn: int, click: Callable[[Card], tuple[str, str]], seconds: float,
               leave: Optional[Callable[["Talk", Card], Optional[str]]] = None) -> None:
        deadline, started = time.monotonic() + seconds, time.monotonic()
        seen = {card.gate_id for card in self.cards}
        while True:
            brief = self.brief()
            gates = brief.get("gates") or []
            for gate in gates:
                if gate.get("gate_id") in seen:
                    continue
                seen.add(gate["gate_id"])
                card = Card(gate["gate_id"], gate.get("tool", ""), self.pending(gate["gate_id"]), turn)
                self.cards.append(card)
                decision, remember = click(card)
                if decision == "left":
                    card.decision = "left"
                    decision = leave(self, card) if leave else None
                    if decision is None:
                        return
                    card.decision = "left, then " + decision
                body = {"action": "gate_decide", "gate_id": card.gate_id, "allow": decision == "allow"}
                if remember:
                    body["remember"] = remember
                try:
                    self.control(body)
                    card.decision, card.remember = (card.decision or decision), remember
                except Failed as error:
                    card.decision = f"refused: {error}"[:200]
            if not brief.get("active") and not gates and time.monotonic() - started > 1.5:
                return
            if time.monotonic() > deadline:
                self.timeouts.append(turn)
                self.cancel()
                return
            time.sleep(0.7)

    def pending(self, gate: str) -> Any:
        """The call a card asks about, with its arguments, from the live session."""
        try:
            live = ((self.client.ask("GET", f"/api/sessions/{self.id}").get("snapshot") or {}).get("live") or {})
        except Failed:
            return None
        for row in live.get("pending_gates") or []:
            if row.get("gate_id") == gate:
                args = row.get("args")
                if isinstance(args, str):
                    try:
                        args = json.loads(args)
                    except ValueError:
                        pass
                return {"call_id": row.get("call_id"), "tool": row.get("tool"), "args": args}
        return None

    def cancel(self) -> None:
        try:
            self.control({"action": "cancel"})
        except Failed:
            pass
        wire_deadline = time.monotonic() + 30
        while time.monotonic() < wire_deadline and self.brief().get("active"):
            time.sleep(0.5)

    def set_mode(self, mode: str) -> None:
        self.control({"action": "set_policy", "mode": mode})
        self.mode = mode

    def wait_idle(self, seconds: float) -> bool:
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            if not self.brief().get("active"):
                return True
            time.sleep(1)
        return False

    def transcript(self) -> dict:
        return self.client.ask("GET", f"/api/sessions/{self.id}/transcript")

    def calls(self) -> tuple[list[Call], list[tuple[int, str]]]:
        """Every tool call in order, with its result; and what the Agent wrote, by turn."""
        return parse(self.transcript(), self.said)

    def delete(self) -> None:
        self.client.api("DELETE", f"/api/sessions/{self.id}")


def parse(transcript: dict, said: Optional[list[str]] = None) -> tuple[list[Call], list[tuple[int, str]]]:
    """Calls and what the Agent wrote, by turn. With said (the sentences the walkthrough sent, in
    order), a turn starts only at the person's message that holds the next one: a message the
    platform puts in on its own (a note on repeated calls, an event) belongs to the turn it is in.
    Such messages are kept as calls named "(platform)" so that the record shows them."""
    snapshot = transcript.get("snapshot") or transcript
    results = snapshot.get("results") or {}
    calls: list[Call] = []
    texts: list[tuple[int, str]] = []
    turn = 0
    for message in snapshot.get("messages") or []:
        role = message.get("role")
        blocks = message.get("content") or []
        if role == "user":
            words = "".join(b.get("text", "") for b in blocks if b.get("type") == "text")
            if words and not message.get("steering"):
                if said is None:
                    turn += 1
                elif turn < len(said) and said[turn] in words:
                    turn += 1
                else:
                    calls.append(Call(max(turn, 1), "(platform)", {}, words[:1000]))
        for block in blocks:
            kind = block.get("type")
            if role == "assistant" and kind == "text" and block.get("text", "").strip():
                texts.append((turn, block["text"]))
            elif kind == "tool_use":
                args: Any = block.get("input")
                if isinstance(args, str):
                    try:
                        args = json.loads(args)
                    except ValueError:
                        pass
                found = results.get(block.get("id", "")) or {}
                calls.append(Call(turn, block.get("name", ""), args if args is not None else {}, found.get("text", ""), bool(found.get("is_error"))))
    return calls, texts


class MCP:
    """A minimal MCP client over Streamable HTTP, the way an outside client talks to the product."""

    def __init__(self, stack, token: str, path: str) -> None:
        self.stack, self.token, self.path = stack, token, path
        self.session = ""
        self.number = 0

    def _post(self, body: dict) -> tuple[int, Any]:
        headers = {"Authorization": "Bearer " + self.token, "Accept": "application/json, text/event-stream"}
        if self.session:
            headers["Mcp-Session-Id"] = self.session
        status, data, answer_headers = wire.call("POST", self.stack.origin + self.path, body, headers, 120)
        self.session = self.session or (answer_headers or {}).get("mcp-session-id", "")
        text = (data or b"").decode(errors="replace")
        if "data:" in text and not text.lstrip().startswith("{"):
            text = "\n".join(line[5:].strip() for line in text.splitlines() if line.startswith("data:"))
        try:
            return status, json.loads(text) if text.strip() else None
        except ValueError:
            return status, text

    def start(self) -> tuple[int, Any]:
        status, value = self._post({"jsonrpc": "2.0", "id": self._id(), "method": "initialize",
                                    "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "walkthrough", "version": "1"}}})
        if status == 200:
            self._post({"jsonrpc": "2.0", "method": "notifications/initialized"})
        return status, value

    def call(self, tool: str, arguments: dict) -> dict:
        status, value = self._post({"jsonrpc": "2.0", "id": self._id(), "method": "tools/call", "params": {"name": tool, "arguments": arguments}})
        if not isinstance(value, dict):
            return {"status": status, "error": str(value)[:500]}
        result = value.get("result") or {}
        out = {"status": status, "is_error": bool(result.get("isError")), "structured": result.get("structuredContent"),
               "text": "".join(part.get("text", "") for part in result.get("content") or [] if isinstance(part, dict))}
        if value.get("error"):
            out["error"] = value["error"]
        return out

    def _id(self) -> int:
        self.number += 1
        return self.number
