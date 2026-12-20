#!/usr/bin/env python3
"""D2 接口：保存平台设置之前的预览。"""
from common import *
from acceptlib import offline, units
from b03 import started

PREVIEW = "/api/web-services/settings/preview"
SETTINGS = "/api/web-services/settings"


def body(item: Item) -> None:
    if report.STUB:
        raise Skip("替身没有这一段")
    admin = units.Client(product(), "admin", "d02")
    item.cleanup(admin.cleanup)
    client = units.client(item, product(), "d02", gate=False)
    item.cleanup(client.cleanup)
    state = admin.ask("GET", SETTINGS)["state"]
    before = state["settings"]
    item.cleanup(lambda: admin.ask("PUT", SETTINGS, before))
    status, value = admin.api("POST", PREVIEW, before)
    item.need("有预览的接口", not units.no_route(status, value), f"没有这个接口：POST {PREVIEW}（{status}）" if units.no_route(status, value) else "", "产品")
    item.check("什么都不改：什么都不会重启，也没有服务超过上限", status == 200 and value["restarts"] == [] and value["over_limit"] == [] and value["effects"] == {"immediate": [], "restart_required": []}, f"{status} {str(value)[:200]}", "产品")
    item.check("回答里有会存成的样子和填好默认值的上限", value.get("settings") == before and value.get("limits") == state["limits"] and value.get("build_limits") == state.get("build_limits"), f"{value.get('limits')} {value.get('build_limits')}", "产品")
    for label, who, sent, expected in (("普通账号", client, before, (401, 403)), ("不合规矩的设置", admin, {**before, "memory_mib": -1}, (400,)), ("多一个不认识的字段", admin, {**before, "no_such_field": 1}, (400,))):
        status, value = who.api("POST", PREVIEW, sent)
        item.check(f"{label}：拒绝", status in expected, f"{status} {units.pick(value, 'code', 'error', default='')}"[:120], "产品")
    item.part(restarts, admin, client, before)
    item.part(ceilings, admin, client, before)
    after = admin.ask("GET", SETTINGS)["state"]["settings"]
    item.check("预览了这么多次，设置还是原来的", after == before, "", "产品")


def restarts(item: Item, admin: units.Client, client: units.Client, before: dict) -> None:
    """会重启哪些：预览列的和保存真重启的一样"""
    talk, one = started(item, client)
    _, two = started(item, client, talk, "site-two")
    ids = {service: qa.service_containers(client.stack, service)[0]["Id"] for service in (one, two)}
    wanted = {**before, "memory_mib": before["memory_mib"] + 64}
    preview = admin.ask("POST", PREVIEW, wanted)
    rows = {row["service_id"]: row for row in preview["restarts"]}
    mine = {service: rows.get(service) for service in (one, two)}
    item.check("改默认内存：列出会重启的对话网站，写明从多少到多少", all(mine.values()) and all(row["changes"] == [{"field": "memory_mib", "from": before["memory_mib"], "to": wanted["memory_mib"]}] and row["session"] == talk.id and not row.get("unit") for row in mine.values()),
               str([(r or {}).get("changes") for r in mine.values()]), "产品")
    item.check("说明这一项要重启才生效", preview["effects"]["restart_required"] == ["memory_mib"], str(preview["effects"]), "产品")
    item.check("预览本身没有重启任何东西", all(qa.service_containers(client.stack, s)[0]["Id"] == ids[s] for s in ids), "", "产品")
    saved = admin.ask("PUT", SETTINGS, wanted)
    restarted = {row["service_id"] for row in saved.get("restarted") or []}
    item.check("保存真重启的，和预览列的一样", restarted == set(rows), f"预览 {len(rows)} 个，保存 {len(restarted)} 个", "产品")
    changed = dock.wait_for(lambda: all((lambda now: now and now[0]["Id"] != ids[s] and now[0]["HostConfig"]["Memory"] >> 20 == wanted["memory_mib"])(qa.service_containers(client.stack, s)) for s in ids), 90)
    item.check("两个网站都换成了新的内存", bool(changed), "", "产品")
    admin.ask("PUT", SETTINGS, before)
    dock.wait_for(lambda: all((lambda now: now and now[0]["HostConfig"]["Memory"] >> 20 == before["memory_mib"])(qa.service_containers(client.stack, s)) for s in ids), 90)


def ceilings(item: Item, admin: units.Client, client: units.Client, before: dict) -> None:
    """调低上限：列出碰到它的服务"""
    if not client.has():
        raise Skip(units.NOT_THERE)
    unit = client.import_project(offline.project("go"), name="d02-go", start=True)
    running = client.wait_running(unit, 600)
    item.need("有一个常驻服务在跑", running.ok, running.why, "产品")
    client.configure(unit, {"resources": {"memory_mib": 700, "cpus": 1.5}})
    running = client.wait_running(unit, 120)
    service = client.get(unit)["service_id"]
    container = client.container(unit)["Id"]
    item.need("它自己设了 700 MiB、1.5 核", running.ok, running.why, "产品")
    lowered = {**before, "max_memory_mib": 640, "max_cpus": 1}
    preview = admin.ask("POST", PREVIEW, lowered)
    row = next((r for r in preview["over_limit"] if r["service_id"] == service), {})
    excess = {e["field"]: (e["own"], e["running"], e["limit"]) for e in row.get("excess") or []}
    item.check("列出它：自己设了多少、正在用多少、上限会是多少", row.get("unit") == unit and not row.get("session") and excess == {"memory_mib": (700, 700, 640), "cpus": (1.5, 1.5, 1)}, str(excess) or "没有列出来", "产品")
    item.check("写明保存不会马上重启它（下次启动才按上限）", row.get("restarted") is False and service not in {r["service_id"] for r in preview["restarts"]}, str(row.get("restarted")), "产品")
    item.check("没有碰到上限的不列", not [r for r in admin.ask("POST", PREVIEW, {**before, "max_memory_mib": 1024})["over_limit"] if r["service_id"] == service], "", "产品")
    admin.ask("PUT", SETTINGS, lowered)
    item.check("存了以后它照原样跑，没有重启", client.container(unit)["Id"] == container, "", "产品")
    client.action(unit, "restart")
    running = client.wait_running(unit, 120)
    memory = client.container(unit)["HostConfig"]["Memory"] >> 20
    item.check("下次启动按上限给", running.ok and memory == 640, f"{memory} MiB {running.why}", "产品")
    item.check("原来就超着的不再列（不是这次保存造成的）", not [r for r in admin.ask("POST", PREVIEW, lowered)["over_limit"] if r["service_id"] == service], "", "产品")
    admin.ask("PUT", SETTINGS, before)


main("D2", "接口：保存平台设置之前的预览", "只算不存；列出的就是保存会重启的和超过上限的", body)
