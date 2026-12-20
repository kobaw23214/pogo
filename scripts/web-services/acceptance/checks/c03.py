#!/usr/bin/env python3
"""C3 一个工具调用 60 秒才返回。"""
import time

from common import *
from acceptlib import mcp
from mcp_source import site, source, use


def today(item: Item) -> None:
    """今天：网关等 10 秒响应头就断"""
    _, _, url = site(item, "c03")
    client = mcp.Client(url)
    client.start()
    began = time.monotonic()
    status, text = client.tool("slow", {"seconds": 5}, timeout=60)
    item.check("对照：5 秒的调用能回来", status == 200 and "5 seconds" in text, f"{status}，{time.monotonic() - began:.1f} 秒", "网关", control=True)
    began = time.monotonic()
    status, _ = client.tool("slow", {"seconds": 20}, timeout=60)
    took = time.monotonic() - began
    item.check("对照：今天 20 秒的调用在 10 秒左右被断（502）", status == 502 and 8 <= took <= 14, f"{status}，{took:.1f} 秒", "网关", control=True)


def in_the_product(item: Item) -> None:
    """来源等得起 60 秒"""
    _, _, _, talk = source(item, "c03")
    began = time.monotonic()
    answer = use(talk, "slow", {"seconds": 60}, seconds=180)
    item.check("60 秒才返回的调用成功", "60 seconds" in answer, f"{time.monotonic() - began:.0f} 秒，{answer[:120]}", "产品")


def body(item: Item) -> None:
    item.part(today)
    item.part(in_the_product)


main("C3", "一个工具调用 60 秒才返回", "成功", body)
