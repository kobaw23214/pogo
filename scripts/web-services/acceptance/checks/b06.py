#!/usr/bin/env python3
"""B6 Agent 改一处代码，构建、测试、提交。"""
import json
import time

from common import *
from acceptlib import offline, units


def ready(item: Item, client: units.Client, name: str) -> str:
    unit = client.import_project(offline.project("go"), name=name, start=False)
    why = units.agent_cannot(client)
    item.need("对话里的 Agent 能取出源码、构建、测试、提交", not why, why, "工具")
    client.action(unit, "start")
    running = client.wait_running(unit, 600)
    item.need("服务在跑，是第一版", running.ok, running.why, "产品")
    return unit


def proposed(item: Item, client: units.Client, unit: str, talk: units.Conversation, tree: Tree, file: str, note: str, test: bool = True) -> tuple[dict, dict]:
    """Let the Agent change one file and propose; the confirmation it stops at, and the proposal as it was sent."""
    steps = units.change_steps(client, unit, file, tree.text(file), note, test)
    talk.send(steps)
    talk.wait(600)
    gates, results = talk.brief().get("gates") or [], talk.results()
    for index, text in enumerate(results):
        print(f"        {steps[index]['args'].get('action', steps[index]['tool'])} → {' '.join(text.split())[:160]}")
    item.need("Agent 取出源码、改、构建、测试，然后停在换版的确认上，只有这一张", [g["tool"] for g in gates] == [units.SWAP_CARD] and len(results) >= len(steps) - 1, f"{[g['tool'] for g in gates]}，工具结果 {len(results)} 个，缺 {talk.missing()}", "产品")
    return gates[0], steps[-1]


def accepted(item: Item) -> None:
    """不确认不换版；确认后换成新版"""
    client = units.client(item, product(), "b06")
    unit = ready(item, client, "b06-go")
    address, fetch, number = client.address(unit), fetcher(client.address(unit)), client.current_version(unit)
    samples.add_note(fetch, "换版之前")
    talk = client.conversation()
    stream = None if report.STUB else units.Stream(client, talk.id).start()
    item.cleanup(stream.stop if stream else lambda: None)
    gate, asked = proposed(item, client, unit, talk, samples.second_version("go", offline.project("go")), "main.go", "改成第二版")
    time.sleep(5)
    item.check("没有确认，还是旧版", client.current_version(unit) == number and '"version":"1"' in fetch("/api/info")[1].replace(" ", ""), fetch("/api/info")[1][:80], "产品")
    listed = client.requests(unit)
    asked_for = listed[0] if listed else {}
    tests = asked_for.get("tests") or {}
    item.check("换版申请列得出来：还没定，是哪一版、基于哪一版、说了什么", len(listed) == 1 and (asked_for["state"], asked_for["service_version"], asked_for["based_on"], asked_for["message"]) == ("pending", number + 1, number, "改成第二版"), str(listed)[:240], "产品")
    item.check("申请里写着改了哪个文件、这份源码的测试结果", asked_for.get("changes") == [{"path": "main.go", "status": "modified"}] and tests.get("passed", 0) > 0 and tests.get("failed") == 0, f"{asked_for.get('changes')} {tests}"[:200], "产品")
    if stream:
        card = next((e for e in stream.of("gate_request") if e.get("gate_id") == gate["gate_id"]), {})
        shown = card.get("args") if isinstance(card.get("args"), dict) else json.loads(card.get("args") or "{}")
        item.check("对话里那张卡上写的和申请一样", (shown.get("service_id"), shown.get("service_version"), shown.get("message"), shown.get("request_id")) == (unit, number + 1, "改成第二版", asked_for.get("id")) and shown.get("changes") == asked_for.get("changes"), str(shown)[:240], "产品")
    talk.decide(gate["gate_id"], True)
    talk.wait(300)
    client.wait_settled(unit, 300)
    fetch = fetcher(client.address(unit))
    up = dock.wait_for(lambda: '"version":"2"' in fetch("/api/info")[1].replace(" ", ""), 120)
    item.check("确认以后换成了新版", bool(up) and client.current_version(unit) == number + 1, f"第 {client.current_version(unit)} 版", "产品")
    item.check("地址不变，数据在", client.address(unit) == address and samples.notes(fetch) == ["换版之前"], str(samples.notes(fetch)), "产品")
    told = units.result_json(talk.results()[-1])
    item.check("告诉 Agent 的和真的一样：接受了、存成第几版、换上了", (told.get("state"), told.get("service_version"), told.get("based_on")) == ("accepted", number + 1, number) and (told.get("build") or {}).get("state") == "succeeded", str(told)[:240], "产品")
    kept = len(client.versions(unit))
    talk.send([asked])
    talk.wait(120)
    again = units.result_json(talk.results()[-1]) if talk.results() else {}
    item.check("同一次提交再发一遍：不再问，答的和刚才一样，没有多出一版", talk.gate() is None and (again.get("state"), again.get("service_version")) == ("accepted", number + 1) and len(client.versions(unit)) == kept, str(again)[:240], "产品")
    item.check("申请记着是谁、什么时候接受的", [(r["state"], r.get("decided_by"), bool(r.get("decided_at"))) for r in client.requests(unit)] == [("accepted", client.account, True)], str(client.requests(unit))[:200], "产品")


def declined(item: Item) -> None:
    """不同意就不换"""
    client = units.client(item, product(), "b06d")
    unit = ready(item, client, "b06-declined")
    number, fetch = client.current_version(unit), fetcher(client.address(unit))
    talk = client.conversation()
    gate, _ = proposed(item, client, unit, talk, samples.second_version("go", offline.project("go")), "main.go", "改成第二版")
    talk.decide(gate["gate_id"], False)
    talk.wait(120)
    client.wait_settled(unit, 60)
    item.check("不同意，还是旧版", client.current_version(unit) == number and '"version":"1"' in fetch("/api/info")[1].replace(" ", ""), "", "产品")
    told = units.result_json(talk.results()[-1])
    item.check("告诉 Agent 没有换", told.get("state") == "declined" and "build" not in told, str(told)[:240], "产品")
    item.check("申请记成拒绝，那一版留着", [r["state"] for r in client.requests(unit)] == ["declined"] and [v["number"] for v in client.versions(unit)] == [number + 1, number], "", "产品")


def decided_in_the_panel(item: Item) -> None:
    """在面板里定：对话里的卡跟着没了，Agent 知道结果"""
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "b06p")
    unit = ready(item, client, "b06-panel")
    number, address = client.current_version(unit), client.address(unit)
    talk = client.conversation()
    proposed(item, client, unit, talk, samples.second_version("go", offline.project("go")), "main.go", "改成第二版")
    waiting = client.requests(unit)[0]
    other = units.account_client(product(), "admin", "b06o")
    item.cleanup(other.cleanup)
    status = other.api("POST", f"/api/web-units/{unit}/requests/{waiting['id']}/accept", {})[0]
    item.check("别的账号（管理员也算）定不了我的", status == 404 and client.requests(unit)[0]["state"] == "pending", str(status), "产品")
    told = client.decide(unit, waiting["id"], True)
    item.check("在面板里点换上：回答里是定了的申请", told["request"]["state"] == "accepted", str(told.get("request"))[:160], "产品")
    talk.wait(300)
    client.wait_settled(unit, 300)
    said = units.result_json(talk.results()[-1])
    item.check("对话里的卡没了，Agent 知道接受了、换上了", talk.gate() is None and said.get("state") == "accepted" and (said.get("build") or {}).get("state") == "succeeded", str(said)[:200], "产品")
    item.check("换成了新版，地址不变", client.current_version(unit) == number + 1 and client.address(unit) == address and '"version":"2"' in fetcher(address)("/api/info")[1].replace(" ", ""), f"第 {client.current_version(unit)} 版", "产品")
    try:
        client.decide(unit, waiting["id"], False)
        item.check("定了的再点：拒绝", False, "居然接受了", "产品")
    except Failed as error:
        item.check("定了的再点：拒绝，说明现在是什么", error.status == 409 and error.code == "REQUEST_DECIDED" and error.details.get("state") == "accepted", f"{error.code} {error.details}", "产品")


def refused(said: str) -> bool:
    """Whether a tool's result says that the call was not taken."""
    return any(mark in said.lower() for mark in ("was not executed", "does not accept", '"error"', "error:"))


def limits(item: Item) -> None:
    """Agent 改不了资源、密钥、连到外面"""
    client = units.client(item, product(), "b06l")
    unit = ready(item, client, "b06-limits")
    service, before = units.service_of(client, unit), client.config(unit)
    talk = client.conversation()
    for text, step in (("资源上限", units.tool_step("restart", service, replacement_spec={"project_root": "x", "profile": "go-web", "start_argv": ["{{ARTIFACT}}"], "resources": {"memory_mib": 4096}})),
                       ("密钥的值", units.tool_step("propose", unit, project_root="x", message="x", secrets={"API_TOKEN": "x"}))):
        talk.send([step])
        talk.wait(60)
        results = talk.results()
        item.check(f"Agent 改不了{text}", bool(results) and refused(results[-1]), str(results[-1:])[:160], "产品")
    after = client.config(unit)
    item.check("试完以后资源、密钥一点没变", all(after.get(key) == before.get(key) for key in ("resources", "secrets", "env")), str(after)[:200], "产品")


def body(item: Item) -> None:
    for part in (accepted, declined, decided_in_the_panel, limits):
        item.part(part)


if __name__ == "__main__":
    main("B6", "Agent 改一处代码，构建、测试、提交", "用户不确认不换版；确认后换成新版", body)
