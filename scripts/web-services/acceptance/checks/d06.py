#!/usr/bin/env python3
"""D6 接口：停掉全部用新网络的服务（退回老版本以前用）。"""
import time

from common import *
from acceptlib import units
from b03 import session_address, started

PAGE = "/api/web-services/network"


def body(item: Item) -> None:
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "d06")
    admin = units.Client(product(), "admin", "d06")
    item.cleanup(admin.cleanup)
    status, value = admin.api("GET", PAGE)
    item.need("有这个接口", status == 200, f"没有这个接口：GET {PAGE}（{status}）" if units.no_route(status, value) else f"{status} {value}"[:160], "产品")
    project = samples.set_manifest(fixture("legacy-python"), {"schema": 1, "name": "d06", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health"})
    unit = client.import_project(project, name="d06", start=True)
    running = client.wait_running(unit, 120)
    item.need("有一个常驻服务在跑", running.ok, running.why, "产品")
    talk, site = started(item, client)
    mine = {client.get(unit)["service_id"]: unit, site: ""}
    addresses = {"unit": client.address(unit), "site": session_address(client, talk, site)}
    for address in addresses.values():
        samples.add_note(fetcher(address), "停之前")
    listed = admin.ask("GET", PAGE)["services"]
    rows = {row["service_id"]: row for row in listed}
    item.check("列出来的有常驻服务、也有对话里的网站，写明是谁的、叫什么、在不在跑", set(mine) <= set(rows) and all(rows[s].get("unit", "") == u and rows[s]["owner"] and rows[s]["name"] and rows[s]["state"] == "ready" for s, u in mine.items()),
               str([rows.get(s) for s in mine])[:240], "产品")
    for method, path in (("GET", PAGE), ("POST", PAGE + "/stop")):
        status, _ = client.api(method, path, {} if method == "POST" else None)
        item.check(f"不是管理员：{method} 403，什么都没停", status == 403 and all(fetcher(a)("/health")[0] == 200 for a in addresses.values()), str(status), "产品")
    told = admin.ask("POST", PAGE + "/stop", {}, timeout=120)
    item.check("全部停下，说得出停了几个、哪个没停成", told["stopped"] == len(listed) and told["failed"] == [], f"列出 {len(listed)} 个，{told}", "产品")
    item.check("停完再看：一个都没有", admin.ask("GET", PAGE)["services"] == [], "", "产品")
    left = [row["Name"] for service in mine for row in qa.service_containers(client.stack, service)]
    states = (client.get(unit)["state"], client.ask("GET", f"/api/sessions/{talk.id}/web-services/{site}")["state"])
    item.check("容器都没了，状态是停着", not left and states == ("stopped", "stopped"), f"{left} {states}", "产品")
    time.sleep(8)
    item.check("主进程不会自己把它们拉起来", not [row for service in mine for row in qa.service_containers(client.stack, service)], "", "产品")
    client.action(unit, "start")
    running = client.wait_running(unit, 120)
    client.ask("POST", f"/api/sessions/{talk.id}/web-services/{site}/restart", {"operation_id": "restart-d06"})
    up = dock.wait_for(lambda: client.ask("GET", f"/api/sessions/{talk.id}/web-services/{site}")["state"] == "ready", 60)
    item.check("人再点启动、重启：起得来，地址不变，数据在", running.ok and bool(up) and client.address(unit) == addresses["unit"] and session_address(client, talk, site) == addresses["site"]
               and all(samples.notes(fetcher(a)) == ["停之前"] for a in addresses.values()), running.why, "产品")


if __name__ == "__main__":
    main("D6", "接口：停掉全部用新网络的服务", "管理员一次停完，停不下的说得清；不自己起来；再起地址、数据不变", body)
