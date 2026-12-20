#!/usr/bin/env python3
"""C2 重启网站、换版、换网站端口后再跑。"""
from common import *
from mcp_source import project, source, use


def body(item: Item) -> None:
    admin, client, unit, talk = source(item, "c02")
    item.need("先能用", "一" in use(talk, "echo", {"text": "一"}), "", "产品")
    client.action(unit, "restart")
    client.wait_running(unit, 120)
    item.check("重启以后，不改配置，正常", "二" in use(talk, "echo", {"text": "二"}), "", "产品")
    number = client.new_version(unit, project().replace("app.py", 'VERSION = "1"', 'VERSION = "2"'), "第二版")
    client.activate(unit, number)
    client.wait_settled(unit, 300)
    item.check("换版以后，不改配置，正常", "三" in use(talk, "echo", {"text": "三"}), "", "产品")
    settings = admin.ask("GET", "/api/web-services/settings")["state"]["settings"]
    item.cleanup(lambda: admin.ask("PUT", "/api/web-services/settings", settings))
    admin.ask("PUT", "/api/web-services/settings", {**settings, "internal_port": settings["internal_port"] + 1})
    client.wait_running(unit, 180)
    item.check("换了服务端口以后，不改配置，正常", "四" in use(talk, "echo", {"text": "四"}), "", "产品")


main("C2", "重启网站、换版、换网站端口后再跑", "不改配置，正常", body)
