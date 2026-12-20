#!/usr/bin/env python3
"""B11 现有对话网站转成项目。"""
import json

from common import *
from acceptlib import units
from b03 import session_address, started


def body(item: Item) -> None:
    client = units.client(item, product(), "b11")
    talk, service = started(item, client)
    address = session_address(client, talk, service)
    fetch = fetcher(address)
    samples.add_note(fetch, "转之前")
    before = qa.service_containers(client.stack, service)[0]
    process = json.loads(fetch("/api/info")[1])["started"]
    data = [m["Name"] for m in before["Mounts"] if m["Destination"] == "/data"]
    unit = client.keep(talk.id, service)
    view = client.get(unit)
    item.check("服务编号不变", view["service_id"] == service, view["service_id"], "产品")
    item.check("写明是从对话里留下来的、哪一类、第几版", (view["origin"], view["profile"], view["current_version"]) == ("keep", "python-web", 1), f"{view['origin']} {view['profile']} 第 {view['current_version']} 版", "产品")
    item.check("地址不变，照常访问", client.address(unit) == address and fetch("/health")[0] == 200, "", "产品")
    item.check("数据不变", samples.notes(fetch) == ["转之前"], str(samples.notes(fetch)), "产品")
    after = dock.container(before["Name"].lstrip("/"))
    item.check("没有因此重启", bool(after) and after["Id"] == before["Id"] and after["State"]["StartedAt"] == before["State"]["StartedAt"] and json.loads(fetch("/api/info")[1])["started"] == process, "", "产品")
    item.check("在对话里停不了它了", client.api("POST", f"/api/sessions/{talk.id}/web-services/{service}/stop", {"operation_id": "stop-b11"})[0] == 404 and fetch("/health")[0] == 200, "", "产品")
    status, value = client.api("POST", f"/api/sessions/{talk.id}/web-services/{service}/keep", {})
    item.check("再留一次：拒绝，不会多出一个", status == 404 and len([row for row in client.list() if row["service_id"] == service]) == 1, f"{status} {units.pick(value, 'code', default='')}", "产品")
    other = units.account_client(product(), "admin", "b11")
    item.cleanup(other.cleanup)
    item.check("别的账号看不到它", other.api("GET", f"/api/web-units/{unit}")[0] == 404, "", "产品")
    client.action(unit, "restart")
    running = client.wait_running(unit, 120)
    now = client.container(unit) if running.ok else {"Mounts": []}
    item.check("重启以后还是原来的数据卷", running.ok and [m["Name"] for m in now["Mounts"] if m["Destination"] == "/data"] == data, running.why, "产品")
    item.check("重启以后地址、数据不变", client.address(unit) == address and samples.notes(fetcher(address)) == ["转之前"], str(samples.notes(fetcher(address))), "产品")
    if report.STUB:
        return  # the stand-in keeps a website as it is and has no next version for it
    changed = fixture("legacy-python").replace("app.py", 'VERSION = "1"', 'VERSION = "2"')
    number = client.new_version(unit, units.unzip(client.export(unit, "source")).write("app.py", changed.text("app.py")), "第二版")
    client.activate(unit, number)
    settled = client.wait_settled(unit, 180)
    info = fetcher(address)("/api/info")[1].replace(" ", "")
    item.check("能换版：换上第二版，地址、数据不变", settled["current_version"] == number and '"version":"2"' in info and samples.notes(fetcher(address)) == ["转之前"], f"{settled['state']} 第 {settled['current_version']} 版 {info[:60]}", "产品")


main("B11", "现有对话网站转成项目", "服务编号、地址、数据不变", body)
