#!/usr/bin/env python3
"""D8 需求 R6.6：服务起不来、自动退回、停下不再拉起、恢复数据被打断时通知主人，各一次。"""
import time

from common import *
from acceptlib import units


def app(version: str = "1") -> Tree:
    tree = fixture("legacy-python")
    if version != "1":
        tree.replace("app.py", 'VERSION = "1"', f'VERSION = "{version}"')
    return samples.set_manifest(tree, {"schema": 1, "name": "told", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health"})


def broken(version: str = "9") -> Tree:
    """Ends as soon as it starts."""
    return app(version).replace("app.py", "def load():\n", "import sys\nsys.exit(3)\n\n\ndef load():\n")


def dies_later() -> Tree:
    """Runs until it is asked to die; every start after that ends a second after it answers."""
    tree = app()
    tree.replace("app.py", 'VERSION = "1"\n', 'VERSION = "1"\nimport threading\n')
    tree.replace("app.py", "def load():\n", 'DIE = os.path.join(os.environ.get("POGO_DATA_DIR", "data"), "die")\nif os.path.exists(DIE):\n    threading.Timer(1.5, lambda: os._exit(3)).start()\n\n\ndef load():\n')
    return tree.replace("app.py", '        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")\n',
                        '        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")\n'
                        '        if self.path == "/die":\n            open(DIE, "w").close()\n            self.reply({}, 200)\n            threading.Timer(0.5, lambda: os._exit(3)).start()\n            return\n')


def listed(client: units.Client, unit: str) -> list[dict]:
    return [n for n in client.ask("GET", f"/api/web-units/notices?agent={client.agent()}")["notices"] if n["unit_id"] == unit]


def told(client: units.Client, unit: str, seconds: float) -> list[dict]:
    dock.wait_for(lambda: listed(client, unit), seconds, 0.5)
    return listed(client, unit)


def one(item: Item, text: str, rows: list[dict], kind: str, name: str, **more) -> None:
    ok = len(rows) == 1 and rows[0]["kind"] == kind and rows[0]["name"] == name and all(rows[0].get(k) == v for k, v in more.items()) and bool((rows[0].get("reason") or {}).get("code"))
    item.check(text, ok, str([{k: v for k, v in r.items() if k in ("kind", "version", "restored_version", "reason")} for r in rows])[:240], "产品")


def started(item: Item, client: units.Client, project: Tree, name: str) -> str:
    unit = client.import_project(project, name=name, start=True)
    up = client.wait_running(unit, 120)
    item.need(f"服务 {name} 起来了", up.ok, up.why, "产品")
    return unit


def rolled_back(item: Item, client: units.Client, ids: list) -> None:
    """换上起不来的一版，自动退回"""
    unit = started(item, client, app(), "d08-rolled")
    ids.append(unit)
    item.check("起来了不通知", listed(client, unit) == [], str(listed(client, unit))[:160], "产品")
    number = client.new_version(unit, broken(), "一启动就退出")
    begun = time.monotonic()
    client.activate(unit, number)
    rows = told(client, unit, 120)
    client.wait_settled(unit, 60)
    one(item, f"自动退回：通知一次，写了没起来的版本、退回到哪一版、为什么（{time.monotonic() - begun:.0f} 秒以后）", rows, "rolled-back", "d08-rolled", version=number, restored_version=1)
    client.action(unit, "stop")
    client.wait_settled(unit, 60)
    client.action(unit, "start")
    client.wait_running(unit, 120)
    item.check("人停了再启动：不多通知", len(listed(client, unit)) == 1, str(len(listed(client, unit))), "产品")


def never_started(item: Item, client: units.Client, ids: list) -> None:
    """第一版就起不来"""
    lone = client.import_project(broken("1"), name="d08-broken", start=True)
    ids.append(lone)
    rows = told(client, lone, 120)
    one(item, "第一版就起不来：通知一次，写了原因", rows, "gave-up", "d08-broken", version=1)


def keeps_dying(item: Item, client: units.Client, ids: list) -> None:
    """跑起来过，之后一直退出，平台不再拉起"""
    unit = started(item, client, dies_later(), "d08-dies")
    ids.append(unit)
    address = client.address(unit)
    status, _ = fetcher(address)("/die", "POST", "{}")
    item.need("让它退出", status == 200, str(status), "产品")
    begun = time.monotonic()
    rows = told(client, unit, 240)
    client.wait_settled(unit, 60)
    state = client.get(unit)["state"]
    one(item, f"停下不再拉起：通知一次，写了原因（{time.monotonic() - begun:.0f} 秒以后）", rows, "gave-up", "d08-dies")
    item.check("服务停着，状态说明了", state in ("failed", "interrupted") and bool(client.get(unit).get("last_error")), f"{state} {client.get(unit).get('last_error')}"[:200], "产品")


def restart_and_others(item: Item, client: units.Client, ids: list) -> None:
    """主进程重启以后不重复通知；别的账号看不到"""
    item.need("前面起过服务、收过通知", bool(ids), "", "产品")
    headers = {"Authorization": "Bearer " + client.stack.tokens["accounts"][client.account]}
    before = {unit: len(listed(client, unit)) for unit in ids}
    dock.guard(client.stack.host)
    dock.run("restart", "-t", "20", client.stack.host)
    item.need("主进程重启以后回来了", bool(dock.wait_for(lambda: wire.call("GET", client.stack.origin + "/api/sessions", headers=headers)[0] == 200, 90)), "", "产品")
    time.sleep(12)
    item.check("主进程重启以后没有重复通知", {unit: len(listed(client, unit)) for unit in ids} == before, f"原来 {list(before.values())}，现在 {[len(listed(client, u)) for u in ids]}", "产品")
    admin = units.Client(client.stack, "admin", "d08o")
    item.cleanup(admin.cleanup)
    theirs = [n["unit_id"] for n in admin.ask("GET", "/api/web-units/notices")["notices"]]
    item.check("对照：自己看得到这几条通知", all(before.values()), str(list(before.values())), "探测", control=True)
    item.check("别的账号（管理员也算）看不到", not set(theirs) & set(ids), str(len(theirs)), "产品")


def restore_cut_short(item: Item, client: units.Client) -> None:
    """恢复数据做到一半主进程重启"""
    big = app()
    big.replace("app.py", "ThreadingHTTPServer((os.environ.get",
                'BIG = os.path.join(os.environ.get("POGO_DATA_DIR", "data"), "big.bin")\nif os.environ.get("FILL") and not os.path.exists(BIG):\n    with open(BIG, "wb") as file:\n        for _ in range(int(os.environ["FILL"])):\n            file.write(os.urandom(1 << 20))\nThreadingHTTPServer((os.environ.get')
    manifest = samples.manifest(big)
    manifest["env"] = [{"name": "FILL", "value": "300"}]
    samples.set_manifest(big, manifest)
    unit = started(item, client, big, "d08-restore")
    base = f"/api/web-units/{unit}/data/"
    status, value = client.api("POST", base + "backup", {})
    if status == 409 and value.get("code") == "FEATURE_UNAVAILABLE":
        item.need("这个平台能备份", False, value["error"], "runner")
    if status == 202:
        dock.wait_for(lambda: client.ask("GET", base + "backups")["backups"], 120, 1)
    backups = client.ask("GET", base + "backups")["backups"]
    item.need("给大一点的数据做一份备份", bool(backups), f"{status} {str(value)[:160]}", "产品")
    status, value = client.api("POST", base + "restore", {"backup_id": backups[0]["id"], "start": True})
    item.need("恢复开始了", status == 202, f"{status} {str(value)[:160]}", "产品")
    dock.wait_for(lambda: (client.ask("GET", base + "backups").get("restore") or {}).get("state") == "restoring", 20, 0.2)
    time.sleep(0.5)
    dock.guard(client.stack.host)
    dock.run("restart", "-t", "20", client.stack.host)
    headers = {"Authorization": "Bearer " + client.stack.tokens["accounts"][client.account]}
    dock.wait_for(lambda: wire.call("GET", client.stack.origin + "/api/sessions", headers=headers)[0] == 200, 90)
    rows = told(client, unit, 90)
    after = client.ask("GET", base + "backups").get("restore") or {}
    if not rows and after.get("state") == "restored":
        item.note("重启赶在恢复做完以后，这一次没打断成", str(after.get("state")), "产品")
        raise Skip("没能在恢复做到一半时重启主进程（恢复太快）")
    one(item, "恢复被打断：通知一次，写了原因", rows, "restore-interrupted", "d08-restore")
    item.check("服务停着，不自己启动", client.get(unit)["state"] != "ready", client.get(unit)["state"], "产品")


def body(item: Item) -> None:
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "d08")
    ids: list = []
    for part in (rolled_back, never_started, keeps_dying):
        item.part(part, client, ids)
    item.part(restart_and_others, client, ids)
    item.part(restore_cut_short, client)


if __name__ == "__main__":
    main("D8", "需求 R6.6：起不来、退回、不再拉起、恢复被打断时通知主人", "各通知一次，写明哪个服务、哪一版、为什么；不重复，别人看不到", body)
