#!/usr/bin/env python3
"""B3 删掉相关对话。"""
import uuid

from common import *
from acceptlib import units
from acceptlib.units import result_json


def started(item: Item, client: units.Client, talk: units.Conversation | None = None, name: str = "site") -> tuple[units.Conversation, str]:
    """A website an Agent started in a conversation: the conversation and the service id."""
    talk = talk or client.conversation()
    talk.send([{"tool": "write", "args": {"path": f"{name}/app.py", "content": fixture("legacy-python").text("app.py")}},
               {"tool": "web_service", "args": {"action": "start", "operation_id": f"start-{name}", "name": name, "project_root": name, "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/health"}}])
    talk.wait()
    results = talk.results()
    service = result_json(results[-1]).get("service_id", "") if len(results) == 2 else ""
    last: dict = {}

    def ready() -> bool:
        last.update(client.ask("GET", f"/api/sessions/{talk.id}/web-services/{service}"))
        return last.get("state") == "ready"

    up = bool(service) and dock.wait_for(ready, 60)
    said = f"状态 {last.get('state')} {last.get('last_error') or ''}" if service else (results[-1][:200] if results else f"没有工具结果，缺 {talk.missing()}")
    item.need("对话里的 Agent 启动了一个网站", bool(up), "" if up else said, "产品")
    return talk, service


def session_address(client: units.Client, talk: units.Conversation, service: str) -> str:
    return client.ask("POST", f"/api/sessions/{talk.id}/web-services/{service}/previews", {"operation_id": "open-" + uuid.uuid4().hex[:12]})["preview_url"]


def volumes(client: units.Client, service: str) -> list[str]:
    return [v for v in dock.own_volumes() if v.startswith(client.stack.site_prefix) and dock.labels("volume", v).get("pogo.web.service") == service]


def is_result(volume: str) -> bool:
    """Whether a volume is a build's result: the host drops those in its next round, a minute apart (design 4.7)."""
    return "-build-" in volume and volume.endswith("-out")


def today(item: Item) -> None:
    """今天：删对话就删网站"""
    client = units.client(item, product(), "b03t", gate=False)
    item.cleanup(client.cleanup)
    talk, service = started(item, client)
    samples.add_note(fetcher(session_address(client, talk, service)), "要没了")
    label, kept = [row["Name"].lstrip("/") for row in qa.service_containers(client.stack, service)], volumes(client, service)
    item.check("对照：看得到网站的容器和卷", len(label) == 1 and len(kept) >= 2, f"容器 {label}，{len(kept)} 个卷", "探测", control=True)
    talk.delete()
    gone = dock.wait_for(lambda: not any(dock.container(n) for n in label), 30)
    left = volumes(client, service)
    item.check("对照：今天删掉对话，网站和数据一起删掉", bool(gone) and not left, f"容器 {label}，还剩的卷 {left}", "产品", control=True)


def kept(item: Item) -> None:
    """留下来的服务不跟对话走"""
    client = units.client(item, product(), "b03")
    talk, service = started(item, client)
    unit = client.keep(talk.id, service)
    address = client.address(unit)
    fetch = fetcher(address)
    samples.add_note(fetch, "删对话之前")
    container = client.container(unit)
    status, rows = client.api("GET", f"/api/sessions/{talk.id}/web-services")
    listed = [row["service_id"] for row in (rows or {}).get("services") or []] if status == 200 else []
    item.check("对话里不再列出它", status == 200 and service not in listed, f"{status} {listed}", "产品")
    talk.delete()
    item.check("对话删掉了", client.api("GET", f"/api/sessions/{talk.id}")[0] == 404, "", "产品")
    item.check("服务还在列表里", any(row["id"] == unit for row in client.list()), "", "产品")
    after = client.container(unit)
    item.check("没有因此重启", after["Id"] == container["Id"] and after["State"]["StartedAt"] == container["State"]["StartedAt"], "", "产品")
    item.check("还能访问，地址没变", client.address(unit) == address and fetch("/health")[0] == 200, "", "产品")
    item.check("数据在", samples.notes(fetch) == ["删对话之前"], str(samples.notes(fetch)), "产品")
    client.action(unit, "restart")
    running = client.wait_running(unit, 120)
    item.check("没有对话也能重启，地址、数据不变", running.ok and client.address(unit) == address and samples.notes(fetcher(address)) == ["删对话之前"], running.why, "产品")
    source = units.unzip(client.export(unit, "source"))
    item.check("源码也在：导出来和对话里写的一样", source.files.get("app.py", (b"", False))[0] == fixture("legacy-python").files["app.py"][0], "、".join(sorted(source.files))[:120], "产品")
    running, there = client.container(unit)["Name"].lstrip("/"), volumes(client, service)
    client.ask("DELETE", f"/api/web-units/{unit}")
    gone = dock.wait_for(lambda: client.api("GET", f"/api/web-units/{unit}")[0] == 404 and not dock.container(running), 60)
    left = [v for v in volumes(client, service) if not is_result(v)]
    item.check("删掉这个服务，容器、数据一起没了", bool(gone) and len(there) >= 2 and not left, f"原来 {len(there)} 个卷，还剩 {left}", "产品")
    dock.wait_for(lambda: not volumes(client, service), 150, 2)
    left = volumes(client, service)
    item.check("它的构建结果在下一轮维护里也没了", not left, f"原来 {len([v for v in there if is_result(v)])} 份，还剩 {left}", "产品")


def body(item: Item) -> None:
    item.part(today)
    item.part(kept)


if __name__ == "__main__":
    main("B3", "删掉相关对话", "项目、数据都在", body)
