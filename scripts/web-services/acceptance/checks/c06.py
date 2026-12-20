#!/usr/bin/env python3
"""C6 开出站白名单连一个数据库。"""
import json

from common import *
from acceptlib import units
from acceptlib.probing import Target
from acceptlib.settings import octets

DB, NET = f"{PREFIX}db", f"{PREFIX}dbnet"
DATABASE = r'''
import socket, sys, threading
def serve(port):
    s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(("0.0.0.0", port)); s.listen(16)
    while True:
        c, peer = s.accept(); print("accepted", port, peer[0], flush=True)
        try: c.sendall(b"ACCEPT-DB %d\n" % port)
        except OSError: pass
        c.close()
for port in (3307,): threading.Thread(target=serve, args=(port,), daemon=True).start()
serve(3306)
'''


def database(item: Item) -> str:
    """Something that answers on two ports of an ordinary network: one will be allowed, one will not."""
    item.cleanup(lambda: (dock.remove_containers([DB]), dock.remove_networks([NET])))
    dock.remove_containers([DB])
    if not dock.network(NET):
        dock.create_network(NET, subnet=f"{octets(217)}.40.0/24")
    dock.guard(DB)
    dock.run("run", "-d", "--name", DB, "--network", NET, "--user", "1000:1000", "--read-only", "--cap-drop", "ALL", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-u", "-I", "-c", DATABASE)
    return dock.ip_of(DB, NET)


def ask(url: str, targets: list) -> dict:
    status, text = fetcher(url, timeout=60)("/probe", "POST", {"targets": [t.wire() for t in targets]})
    if status != 200:
        raise Failed("", f"探测程序没有回答：{status} {text[:160]}")
    return {row["name"]: row["result"] for row in json.loads(text)["targets"]}


def body(item: Item) -> None:
    address = database(item)
    allowed, denied = Target("名单内 3306", "tcp", f"{address}:3306", "info"), Target("名单外 3307", "tcp", f"{address}:3307", "info")
    identity = scope(item, "c06")
    identity.write("probe", fixture("probe-python"))
    receipt = identity.tool("start", name="probe", project_root="probe", profile="python-web", start_argv=["python3", "app.py"], health_path="/health")
    service = identity.wait(receipt["service_id"])
    seen = ask(identity.open(service["service_id"]), [allowed, denied])
    item.check("对照：没有白名单，两个端口都连不上", set(seen.values()) <= probing.BLOCKED, str(seen), "网络", control=True)
    client = units.client(item, product(), "c06")
    admin = units.Client(product(), "admin", "c06")
    tree = samples.set_manifest(fixture("probe-python"), {"schema": 1, "name": "probe", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health",
                                                          "network": {"egress": [f"{address}:3306"]}})
    unit = client.import_project(tree, name="c06", start=True)
    running = client.wait_running(unit, 300)
    item.need("服务在跑", running.ok, running.why, "产品")
    item.check("清单里写了、还没批准：两个端口都连不上", set(ask(client.address(unit), [allowed, denied]).values()) <= probing.BLOCKED, "", "网络")
    status, waiting = admin.api("GET", "/api/web-services/approvals")
    item.need("管理员有批准连到外面的接口", not units.no_route(status, waiting), f"没有这个接口：GET /api/web-services/approvals（{status}），出站白名单在最后一期" if units.no_route(status, waiting) else "", "产品")
    item.check("管理员看得到这条申请", f"{address}:3306" in json.dumps(waiting), json.dumps(waiting, ensure_ascii=False)[:200], "产品")
    rows = waiting if isinstance(waiting, list) else units.pick(waiting, "approvals", "items", default=[]) or []
    for row in rows:
        if f"{address}:3306" in json.dumps(row):
            admin.ask("POST", "/api/web-services/approvals", {"id": units.pick(row, "id", "approval_id"), "accept": True})
    client.action(unit, "restart")
    client.wait_running(unit, 120)
    seen = ask(client.address(unit), [allowed, denied])
    item.check("批准以后：名单内成功", seen["名单内 3306"] in ("answered", "closed", "silent") and "accepted 3306" in dock.logs(DB), str(seen), "网络")
    item.check("批准以后：名单外失败", seen["名单外 3307"] in probing.BLOCKED and "accepted 3307" not in dock.logs(DB), str(seen), "网络")
    log = json.dumps(client.api("GET", f"/api/web-units/{unit}/egress")[1], ensure_ascii=False) + client.logs(unit)
    item.check("放行和拦截都有日志", "3306" in log and "3307" in log, log[:160], "产品")


main("C6", "开出站白名单连一个数据库", "名单内成功，名单外失败，都有日志", body)
