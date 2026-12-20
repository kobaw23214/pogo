#!/usr/bin/env python3
"""D4 接口：服务单元只有自己的账号碰得到。"""
from common import *
from acceptlib import units

FILE = {"base": 1, "note": "别人改的", "files": [{"path": "app.py", "content": "print('not mine')\n"}]}


def every_way(unit: str, build: str) -> list[tuple[str, str, object]]:
    """Each route that names a unit, the way its owner would call it."""
    at = f"/api/web-units/{unit}"
    rows = [("GET", path, None) for path in ("", "/config", "/versions", "/versions/1", "/versions/1/files", "/versions/1/files?path=app.py", "/versions/1/diff?base=1", "/export", "/export?kind=source&version=1", "/logs", "/usage",
                                             "/builds", f"/builds/{build}", f"/builds/{build}/logs?step=1", "/requests", "/data/backups", "/data/backups/x")]
    rows += [("POST", path, {}) for path in ("/start", "/stop", "/restart", "/open", "/versions/1/activate", f"/builds/{build}/cancel", "/requests/x/accept", "/requests/x/decline", "/data/backup", "/data/backups", "/data/restore")]
    rows += [("POST", "/versions", FILE), ("PATCH", "", {"agent": "ag_" + "0" * 24}), ("PATCH", "/config", {"resources": {"memory_mib": 256}}), ("PATCH", "/config", {"env": {"APP_MODE": "theirs"}, "name": "theirs"}), ("PUT", "/secrets/API_TOKEN", {"value": "theirs"}), ("DELETE", "/secrets/API_TOKEN", None), ("DELETE", "/data/backups/x", None),
             ("DELETE", "", None)]
    return [(method, at + path, body) for method, path, body in rows]


def body(item: Item) -> None:
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "d04")
    other = units.Client(product(), "admin", "d04")  # an administrator is another account like any other
    item.cleanup(other.cleanup)
    project = samples.set_manifest(fixture("legacy-python"), {"schema": 1, "name": "mine", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health", "env": [{"name": "API_TOKEN", "secret": True}]})
    unit = client.import_project(project, name="d04", start=True)
    running = client.wait_running(unit, 120)
    item.need("自己的一个服务在跑", running.ok, running.why, "产品")
    client.set_secret(unit, "API_TOKEN", "mine-" + "x" * 20)
    before, config, container = client.get(unit), client.config(unit), client.container(unit)["Id"]
    build, wrong, missing, tried = "bld_" + "0" * 32, [], [], 0
    for method, path, sent in every_way(unit, build):
        status, value = other.api(method, path, sent)
        if units.no_route(status, value):
            missing.append(f"{method} {path.removeprefix('/api/web-units/' + unit)}")
            continue
        tried += 1
        if status != 404 or units.pick(value, "code", default="") not in ("NOT_FOUND", ""):
            wrong.append(f"{method} {path.removeprefix('/api/web-units/' + unit) or '/'} → {status} {str(value)[:80]}")
    item.check(f"别的账号（管理员也算）经每一条接口碰它：都当作没有（试了 {tried} 条）", tried >= 20 and not wrong, "；".join(wrong[:4]), "产品")
    # The owner reads what there is: the routes that name a build or a backup that does not exist are left out.
    read = [path for method, path, _ in every_way(unit, build) if method == "GET" and "/builds" not in path and "/backups/x" not in path and not any(path.endswith(m.split(" ", 1)[1]) for m in missing)]
    blind = [f"{path} {status}" for path in read if (status := client.raw("GET", path)[0]) in (401, 403, 404, 405)]
    item.check(f"对照：同样的 {len(read)} 条读的接口，自己去读都有", len(read) >= 8 and not blind, "；".join(blind), "探测", control=True)
    if missing:
        item.note("还没有的接口，这次没试", "、".join(missing), "产品")
    listed = [row["id"] for row in other.ask("GET", "/api/web-units")["units"]] + [row["id"] for row in other.ask("GET", f"/api/web-units?agent={client.agent()}")["units"]]
    item.check("别的账号的列表里没有它，指明挂在哪个 Agent 上也没有", unit not in listed, "", "产品")
    import_by_another(item, client, other, unit)
    nobody = wire.call("GET", client.stack.origin + f"/api/web-units/{unit}")[0]
    item.check("没登录：401", nobody == 401, str(nobody), "产品")
    after = client.get(unit)
    same = all(after[key] == before[key] for key in ("name", "state", "current_version", "latest_version", "generation")) and client.config(unit)["env"] == config["env"]
    item.check("试完以后它一点没变，没有重启", same and client.container(unit)["Id"] == container and next(s for s in client.config(unit)["secrets"] if s["name"] == "API_TOKEN")["set"], f"{after['name']} {after['state']} 第 {after['latest_version']} 版", "产品")


def import_by_another(item: Item, client: units.Client, other: units.Client, unit: str) -> None:
    """别人的来源标记、别人的导入凭据"""
    package = client.export(unit, "source")
    status, checked = other.check_zip(package)
    item.check("别的账号导入我导出的包：当作新建，不认作更新我的服务", status == 200 and checked["mode"] == "new" and "unit" not in checked, f"{status} {units.pick(checked, 'mode', default='')}", "产品")
    if status == 200:
        other.discard(checked)
    status, value = other.check_zip(package, unit=unit)
    item.check("别的账号指明要更新我的服务：当作没有", status == 404, f"{status} {units.pick(value, 'code', default='')}", "产品")
    status, mine = client.check_zip(package)
    item.need("自己再导入一遍，拿到凭据", status == 200 and mine["mode"] == "update", str(status), "产品")
    for label, method, path in (("确认", "POST", f"/api/web-units/import/{mine['token']}/confirm"), ("丢掉", "DELETE", f"/api/web-units/import/{mine['token']}")):
        status, value = other.api(method, path, {"mode": "update"} if method == "POST" else None)
        item.check(f"别的账号拿着我的导入凭据来{label}：没有用", status in (404, 410), f"{status} {units.pick(value, 'code', default='')}", "产品")
    item.check("我的凭据还在", client.api("DELETE", f"/api/web-units/import/{mine['token']}")[0] == 204, "", "产品")


main("D4", "接口：服务单元只有自己的账号碰得到", "别的账号一律当作没有", body)
