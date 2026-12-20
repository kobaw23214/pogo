#!/usr/bin/env python3
"""C1 MCP 来源选「我的网站」，跑一条用到它的流程。"""
import json

from common import *
from acceptlib import mcp
from mcp_source import site, source, use


def today(item: Item) -> None:
    """夹具本身、以及今天经网关的样子"""
    _, _, url = site(item, "c01")
    client = mcp.Client(url, {"Authorization": "Bearer accept-mcp-token", "Cookie": "a=b"})
    item.check("对照：经访问地址，MCP 握手、工具都正常", client.start() and client.tool("echo", {"text": "你好"}) == (200, "你好"), "", "网关", control=True)
    status, text = client.tool("headers")
    seen = json.loads(text) if status == 200 else {}
    item.check("对照：会话号和协议头到得了服务", bool(seen.get("mcp-session-id")), str(seen)[:160], "网关", control=True)
    item.check("对照：今天经访问地址，Authorization 和 Cookie 到不了服务", not seen.get("authorization-sha256") and not seen.get("cookie"), str(seen)[:160], "网关", control=True)


def in_the_product(item: Item) -> None:
    """来源直接选我的服务"""
    _, _, _, talk = source(item, "c01")
    answer = use(talk, "echo", {"text": "从流程里来"})
    item.check("对话里用得到它的工具", "从流程里来" in answer, answer[:160], "产品")
    seen = use(talk, "headers", {})
    item.check("MCP 配置里填的 Authorization 传到了服务", '"authorization-sha256": ""' not in seen and "authorization-sha256" in seen, seen[:200], "产品")


def body(item: Item) -> None:
    item.part(today)
    item.part(in_the_product)


main("C1", "MCP 来源选「我的网站」，跑一条用到它的流程", "正常", body)
