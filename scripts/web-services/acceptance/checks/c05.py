#!/usr/bin/env python3
"""C5 网站停着时调用。"""
from common import *
from mcp_source import source, use


def body(item: Item) -> None:
    _, client, unit, talk = source(item, "c05")
    item.need("先能用", "一" in use(talk, "echo", {"text": "一"}), "", "产品")
    client.action(unit, "stop")
    client.wait_settled(unit, 60)
    answer = use(talk, "echo", {"text": "二"})
    item.check("提示「网站没在运行」", any(words in answer for words in ("没在运行", "没有在运行", "已停止", "not running")), answer[:200], "产品")
    client.action(unit, "start")
    client.wait_running(unit, 120)
    item.check("再启动就好了", "三" in use(talk, "echo", {"text": "三"}), "", "产品")


main("C5", "网站停着时调用", "提示「网站没在运行」", body)
