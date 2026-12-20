#!/usr/bin/env python3
"""C4 事件长连接挂 1 小时，中间重启一次网站。

默认只挂 3 分钟；ACCEPT_EVENT_MINUTES=60 是验收要的那一小时。
"""
import time

from common import *
from acceptlib import mcp
from mcp_source import NOT_SETTLED, site

MINUTES = float(env("ACCEPT_EVENT_MINUTES", "3"))


def through_the_gateway(item: Item) -> None:
    """经网关的长连接：中间重启，按游标续上"""
    identity, service, url = site(item, "c04")
    reader = mcp.EventReader(url).start()
    item.cleanup(reader.stop)
    item.need("连上了事件流", dock.wait_for(lambda: reader.connections, 10) is not None, "", "网关")
    sent: list[str] = []
    half, end = time.monotonic() + MINUTES * 30, time.monotonic() + MINUTES * 60
    restarted = False
    while time.monotonic() < end:
        sent += mcp.emit(url, 2, "一批")
        if not restarted and time.monotonic() > half:
            identity.tool("restart", service_id=service["service_id"])
            identity.wait(service["service_id"])
            restarted = True
        time.sleep(min(10, MINUTES * 3))
    sent += mcp.emit(url, 3, "最后")
    everything = mcp.emitted(url)
    reader.wait(len(everything), 30)
    item.check(f"对照：挂了 {MINUTES:g} 分钟、重启了一次，一个不丢、一个不重", reader.events == everything and len(everything) >= 5,
               f"发了 {len(everything)} 个，收到 {len(reader.events)} 个，重复 {len(reader.events) - len(set(reader.events))} 个，连过 {reader.connections} 次", "网关", control=True)
    item.check("对照：中间一直有心跳", reader.heartbeats > 0, str(reader.heartbeats), "网关", control=True)


def in_the_product(item: Item) -> None:
    """事件来源选我的服务"""
    if not env("ACCEPT_MCP_SOURCE"):
        item.check("事件来源能选“我的服务”", False, NOT_SETTLED, "产品")
        return
    item.skip("经事件来源触发工作流，挂满时间，不丢不重", "要等来源的接口定了，把上面这一段换成真的工作流绑定", "产品")


def body(item: Item) -> None:
    item.part(through_the_gateway)
    if MINUTES < 60:
        item.skip("挂满 1 小时", f"这次只挂了 {MINUTES:g} 分钟（ACCEPT_EVENT_MINUTES=60 跑满）", "网关")
    item.part(in_the_product)


main("C4", "事件长连接挂 1 小时，中间重启一次网站", "不丢事件、不重复", body)
