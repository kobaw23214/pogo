#!/usr/bin/env python3
"""B5 手动停止后重启宿主。重启宿主的两步和 b04.py 共用：先跑 b04.py 的 before，重启，再跑这个。"""
import json

from common import *
from acceptlib import offline, units
from b04 import STATE


def control_plane(item: Item) -> None:
    """手动停了以后，重启 runner、网关、主进程，不会自己起来"""
    client = units.client(item, product(), "b05")
    unit = client.import_project(offline.project("go"), name="b05-go", start=True)
    running = client.wait_running(unit, 600)
    item.need("服务在跑", running.ok, running.why, "产品")
    address = client.address(unit)
    client.action(unit, "stop")
    item.check("停了", dock.wait_for(lambda: "stop" in client.state(unit) and fetcher(address)("/health")[0] != 200, 60) is not None, client.state(unit), "产品")
    for name in (client.stack.runner, client.stack.gateway, client.stack.host):
        dock.guard(name)
        dock.run("restart", name)
    dock.wait_for(lambda: client.api("GET", "/api/sessions")[0] == 200, 60)
    stayed = dock.wait_for(lambda: fetcher(address)("/health")[0] == 200, 20) is None
    item.check("重启控制面以后保持停止", stayed and "stop" in client.state(unit), client.state(unit), "产品")


def reboot(item: Item) -> None:
    """重启宿主以后保持停止"""
    kept = out_dir() / STATE
    if env("ACCEPT_REBOOT") != "after" or not kept.exists():
        raise Skip("先用 ACCEPT_REBOOT=before 跑 b04.py，重启宿主，再用 ACCEPT_REBOOT=after 跑这个")
    client = units.Client(product(), label="b05r")
    unit = json.loads(kept.read_text())["ids"]["stopped"]
    item.check("宿主重启以后，手动停的服务还是停着", "stop" in client.state(unit), client.state(unit), "产品")


def body(item: Item) -> None:
    item.part(control_plane)
    item.part(reboot)


main("B5", "手动停止后重启宿主", "保持停止", body)
