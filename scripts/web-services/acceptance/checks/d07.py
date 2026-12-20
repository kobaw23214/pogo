#!/usr/bin/env python3
"""D7 需求 R6.10：服务的数据能备份、下载、上传、恢复、删（按单元线的接口，六条路由）。"""
import time

from common import *
from acceptlib import units

FIRST, SECOND = "备份之前写的", "备份之后写的"


def app(**manifest) -> Tree:
    tree = fixture("legacy-python")
    return samples.set_manifest(tree, {"schema": 1, "name": "data", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health", **manifest})


def backup(client: units.Client, base: str, operation: str = "") -> tuple[int, dict]:
    """Make a backup; one that takes long answers 202, and the same operation is waited for."""
    body = {"operation_id": operation} if operation else {}
    for _ in range(20):
        status, value = client.api("POST", base + "backup", body, timeout=120)
        if status != 202:
            break
        body = {"operation_id": value["operation_id"]}
    return status, value


def running_service(item: Item, client: units.Client, name: str) -> str:
    unit = client.import_project(app(), name=name, start=True)
    up = client.wait_running(unit, 120)
    item.need(f"服务 {name} 在跑", up.ok, up.why, "产品")
    return unit


def restore(item: Item, client: units.Client, unit: str, backup: str, start: bool = False) -> dict:
    """Ask for a restore and wait until it is over; a busy machine that has not finished measuring gets another try."""
    base = f"/api/web-units/{unit}/data/"
    for _ in range(3):
        status, value = client.api("POST", base + "restore", {"backup_id": backup, "start": start})
        item.need("恢复被接受", status == 202, f"{status} {str(value)[:200]}", "产品")
        operation = value["restore"]["operation_id"]
        last: dict = {}

        def over() -> bool:
            last.clear()
            last.update(client.ask("GET", base + "backups").get("restore") or {})
            return last.get("operation_id") == operation and last.get("state") != "restoring"

        dock.wait_for(over, 180, 0.5)
        if "still being measured" not in str(last.get("error")):
            return last
        item.note("机器忙，runner 的用量还没量完，再来一次", str(last.get("error"))[:120], "runner")
        client.api("DELETE", base + "backups/" + last["previous_id"])
    return last


def made(item: Item) -> None:
    """做一份、下载、恢复、再恢复回去"""
    client = units.client(item, product(), "d07")
    unit = running_service(item, client, "d07-data")
    base = f"/api/web-units/{unit}/data/"
    address, service = client.address(unit), client.get(unit)["service_id"]
    notes = lambda: samples.notes(fetcher(address))
    samples.add_note(fetcher(address), FIRST)
    status, value = backup(client, base, "d07-1")
    if status == 409 and value.get("code") == "FEATURE_UNAVAILABLE":
        item.need("这个平台能备份", False, value["error"], "runner")
    item.need("做一份备份", status == 201 and value["backup"]["kind"] == "made" and value["backup"]["files"] > 0, f"{status} {str(value)[:200]}", "产品")
    first = value["backup"]["id"]
    again = backup(client, base, "d07-1")[1]["backup"]["id"]
    item.check("同一个操作号再来一次：还是那一份", again == first, "", "产品")
    item.check("备份时服务照跑，没重启", client.get(unit)["generation"] == 1 and fetcher(address)("/health")[0] == 200, "", "产品")
    samples.add_note(fetcher(address), SECOND)
    status, archive = client.raw("GET", base + "backups/" + first)
    item.check("下载得到一个 tar：里面有备份时的数据，没有之后写的", status == 200 and len(archive) % 512 == 0 and FIRST.encode() in archive and SECOND.encode() not in archive, f"{status} {len(archive)} 字节", "产品")

    started = time.monotonic()
    last = restore(item, client, unit, first)
    client.wait_settled(unit, 60)
    item.check("恢复以后只有备份时的数据，地址和服务编号不变", last.get("state") == "restored" and last.get("started") and notes() == [FIRST] and client.get(unit)["service_id"] == service and client.address(unit) == address,
               f"{last.get('state')} {notes()} {time.monotonic() - started:.1f} 秒", "产品")
    listed = client.ask("GET", base + "backups")["backups"]
    item.check("恢复前的数据自动留了一份", [b["kind"] for b in listed] == ["replaced", "made"] and listed[0]["id"] == last.get("previous_id"), str([(b["kind"], b["id"]) for b in listed]), "产品")
    back = restore(item, client, unit, last["previous_id"])
    client.wait_settled(unit, 60)
    item.check("用那一份恢复回去：两条都在", back.get("state") == "restored" and notes() == [FIRST, SECOND], f"{back.get('state')} {notes()}", "产品")
    elsewhere(item, client, unit, first, archive)
    stopped(item, client, unit, first, notes)
    limits(item, client, unit, base)
    others(item, client, base, first)
    deleted(item, client, unit, service)


def elsewhere(item: Item, client: units.Client, unit: str, first: str, archive: bytes) -> None:
    """下载下来的备份传到另一个服务上用"""
    other = running_service(item, client, "d07-other")
    for _ in range(2):
        status, value = client.api("POST", f"/api/web-units/{other}/data/backups", archive, "application/x-tar", 120)
        if status != 503:
            break
        item.note("runner 一时没存下（机器忙），再传一次", str(value)[:160], "runner")
        time.sleep(10)
    item.need("上传到另一个服务", status == 201 and value["backup"]["kind"] == "uploaded", f"{status} {str(value)[:200]}", "产品")
    last = restore(item, client, other, value["backup"]["id"])
    client.wait_settled(other, 60)
    item.check("另一个服务里恢复出同样的数据", samples.notes(fetcher(client.address(other))) == [FIRST], str(last.get("state")), "产品")
    status, value = client.api("GET", f"/api/web-units/{other}/data/backups/{first}")
    item.check("经另一个服务拿不到这个服务的备份", status == 404 and value.get("code") == "BACKUP_NOT_FOUND", f"{status} {str(value)[:120]}", "产品")
    base = f"/api/web-units/{unit}/data/"
    for label, sent in (("不是 tar 的东西", b"hello " * 300), ("断在文件中间的 tar", archive[:560])):
        status, value = client.api("POST", base + "backups", sent, "application/x-tar", 120)
        item.check(f"上传{label}：拒绝", status == 422 and value.get("code") == "BACKUP_INVALID", f"{status} {str(value)[:120]}", "产品")


def stopped(item: Item, client: units.Client, unit: str, first: str, notes) -> None:
    """停着的服务"""
    client.action(unit, "stop")
    client.wait_settled(unit, 60)
    last = restore(item, client, unit, first)
    item.check("停着的服务恢复以后还是停着", last.get("state") == "restored" and not last.get("started") and client.get(unit)["state"] == "stopped", str(last.get("state")), "产品")
    last = restore(item, client, unit, first, start=True)
    client.wait_running(unit, 60)
    item.check("要求启动就启动，数据对", last.get("state") == "restored" and last.get("started") and notes() == [FIRST], f"{last.get('state')} {notes()}", "产品")


def limits(item: Item, client: units.Client, unit: str, base: str) -> None:
    """份数上限，删"""
    for _ in range(6):
        if len(client.ask("GET", base + "backups")["backups"]) >= 5:
            break
        backup(client, base)
    status, value = backup(client, base)
    item.check("第六份被拒，说得出最老的是哪一份", status == 409 and value.get("code") == "QUOTA_EXCEEDED" and (value.get("details") or {}).get("limit") == 5, f"{status} {str(value)[:200]}", "产品")
    removed = [client.api("DELETE", base + "backups/" + b["id"])[0] for b in client.ask("GET", base + "backups")["backups"]]
    item.check("每一份都删得掉，删完是空的", bool(removed) and set(removed) == {204} and client.ask("GET", base + "backups")["backups"] == [], str(removed), "产品")


def others(item: Item, client: units.Client, base: str, first: str) -> None:
    """别的账号碰不到"""
    admin = units.Client(client.stack, "admin", "d07o")
    item.cleanup(admin.cleanup)
    answers = {}
    for method, path in (("GET", "backups"), ("POST", "backup"), ("POST", "backups"), ("GET", "backups/" + first), ("POST", "restore"), ("DELETE", "backups/" + first)):
        answers[f"{method} {path.replace(first, '<id>')}"] = admin.api(method, base + path, {} if method == "POST" else None)[0]
    item.check("别的账号（管理员也算）六条接口都当作没有", set(answers.values()) == {404}, str(answers), "产品")


def deleted(item: Item, client: units.Client, unit: str, service: str) -> None:
    """删服务，数据和备份也跟着没了"""
    backup(client, f"/api/web-units/{unit}/data/")
    # A build result may be shared with another service of the same source, and stays for that one.
    volumes = lambda: [v for v in dock.own_volumes() if dock.labels("volume", v).get("pogo.web.service") == service and not ("-build-" in v and v.endswith("-out"))]
    there = volumes()
    item.check("对照：删之前看得到这个服务的数据卷和备份的卷", any("-backup-" in v for v in there) and any("-backup-" not in v for v in there), "、".join(there)[:200], "探测", control=True)
    client.api("DELETE", f"/api/web-units/{unit}")
    dock.wait_for(lambda: client.api("GET", f"/api/web-units/{unit}")[0] == 404, 60)
    dock.wait_for(lambda: not volumes(), 90, 2)
    item.check("删掉服务，数据卷和备份的卷都没了", not volumes(), "、".join(volumes())[:200], "产品")


def body(item: Item) -> None:
    if report.STUB:
        raise Skip("替身没有这一段")
    item.part(made)


if __name__ == "__main__":
    main("D7", "需求 R6.10：数据备份和恢复", "能做、下载、上传、恢复、删；恢复前自动留一份；别人碰不到；删服务一起没", body)
