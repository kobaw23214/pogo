#!/usr/bin/env python3
"""D1 接口：在对话里看构建。

现在对话里的 Agent 还走不到构建（web_service 的 start 不收构建步骤），所以构建是从主进程自己的
记录里放进去的（acceptlib/planted.py）：主进程重启以后接着做，后面的都是真的。
"""
import json
import time

from common import *
from acceptlib import offline, planted, units
from b03 import started

PROGRAM = """package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	n, _ := strconv.Atoi(os.Args[1])
	for i := 1; i <= n; i++ {
		fmt.Printf("ACCEPT-LINE %d of %d\\n", i, n)
		time.Sleep(time.Second)
	}
}
"""
QUICK, SLOW = 12, 240


def lines(text: str) -> list[str]:
    return [line for line in text.splitlines() if line.startswith("ACCEPT-LINE")]


def in_a_conversation(item: Item) -> None:
    """对话里的网站的构建"""
    client = units.client(item, product(), "d01", gate=False)
    item.cleanup(client.cleanup)
    talk, one = started(item, client)
    _, two = started(item, client, talk, "site-two")
    base = f"/api/sessions/{talk.id}/web-services"
    status, value = client.api("GET", f"{base}/{one}/builds")
    item.need("有列构建的接口", not units.no_route(status, value), f"没有这个接口：GET …/builds（{status}）" if units.no_route(status, value) else "", "产品")
    item.check("没有构建的网站：空列表", (status, value) == (200, {"builds": []}), f"{status} {value}", "产品")
    talk.send([{"tool": "write", "args": {"path": f"buildme/{name}", "content": text}} for name, text in (("main.go", PROGRAM), ("go.mod", "module buildme\n\ngo 1.26\n"))])
    talk.wait(60)
    item.need("对话里写好了要构建的项目", len(talk.results()) == 2, str(talk.results())[:160], "产品")
    step = lambda n: [{"toolchain": "go", "argv": ["go", "run", ".", str(n)]}]
    quick = planted.order(client.stack, one, "buildme", step(QUICK), {"include": ["go.mod"]}, "go-web", "1.26")
    slow = planted.order(client.stack, two, "buildme", step(SLOW), {"include": ["go.mod"]}, "go-web", "1.26")
    container = qa.service_containers(client.stack, two)[0]["Id"]
    dock.guard(client.stack.host)
    dock.run("restart", client.stack.host)
    dock.wait_for(lambda: client.api("GET", "/api/sessions")[0] == 200, 60)
    stream = units.Stream(client, talk.id).start()
    item.cleanup(stream.stop)
    detail = lambda service, build: client.api("GET", f"{base}/{service}/builds/{build}")
    seen = dock.wait_for(lambda: (lambda row: row if row.get("state") == "building" else None)(detail(one, quick)[1] or {}), 60, 0.2)
    item.need("主进程重启以后接着构建，看得到它在跑", bool(seen), str(detail(one, quick))[:200], "产品")
    listed = client.api("GET", f"{base}/{one}/builds")[1]["builds"]
    item.check("列表里只有这个网站的构建", [row["build_id"] for row in listed] == [quick], str([row["build_id"] for row in listed]), "产品")
    read_by_cursor(item, client, f"{base}/{one}/builds/{quick}")
    over = dock.wait_for(lambda: (lambda row: row if row.get("state") in ("succeeded", "failed", "cancelled", "timed-out") else None)(detail(one, quick)[1]), 90, 0.4) or {}
    item.check("构建完了：状态、每一步的起止、结果都有", over.get("state") == "succeeded" and all(s["state"] == "succeeded" and s.get("finished_at") for s in over["steps"]) and bool((over.get("artifact") or {}).get("digest")), f"{over.get('state')} {[(s['kind'], s['state']) for s in over.get('steps', [])]}", "产品")
    text, pages, last = whole(client, f"{base}/{one}/builds/{quick}", 1)
    item.check("完了以后从头按游标读：一行不少、一行不重，读完说到头了", lines(text) == [f"ACCEPT-LINE {i} of {QUICK}" for i in range(1, QUICK + 1)] and last["eof"] is True and pages > 1, f"{len(lines(text))} 行，{pages} 页，eof={last['eof']}", "产品")
    refusals(item, client, talk, one, two, quick, slow, base)
    cancelling(item, client, base, two, slow, container)
    pushed(item, stream, one, quick, two, slow)
    everything = json.dumps([detail(one, quick)[1], detail(two, slow)[1], [e["web_service"] for e in stream.of("web_service_build_changed")]], ensure_ascii=False)
    of = planted.record(client.stack, one)
    found = [word for word in (of["owner"], of["workspace"], "\"workspace\"", "\"owner\"", "\"session\"") if word in everything]
    item.check("回答和推送里没有账号的内部键、工作区的路径", not found, "、".join(found), "产品")


def whole(client: units.Client, path: str, step: int) -> tuple[str, int, dict]:
    text, cursor, pages = "", "", 0
    while True:
        page = client.ask("GET", f"{path}/logs?step={step}&cursor={cursor}&limit_bytes=64")
        text, pages = text + page["text"], pages + 1
        if page["eof"] or not page["text"] or page["next_cursor"] == cursor or pages > 500:
            return text, pages, page
        cursor = page["next_cursor"]


def read_by_cursor(item: Item, client: units.Client, path: str) -> None:
    """边跑边读：每次接着上次的往下读"""
    text, cursor, grew, ended = "", "", 0, False
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        page = client.ask("GET", f"{path}/logs?step=1&cursor={cursor}")
        if page["text"]:
            text, grew = text + page["text"], grew + 1
        cursor, ended = page["next_cursor"] or cursor, page["eof"]
        time.sleep(0.5)
    got = lines(text)
    item.check("边跑边读输出：一次次接着往下长，没有重复，还没说到头", grew >= 3 and len(got) >= 3 and len(got) == len(set(got)) and not ended, f"读到 {len(got)} 行，长了 {grew} 次", "产品")


def refusals(item: Item, client: units.Client, talk: units.Conversation, one: str, two: str, quick: str, slow: str, base: str) -> None:
    """不该看到的、问得不对的"""
    logs = f"{base}/{one}/builds/{quick}/logs"
    for label, query in (("不写是哪一步", ""), ("不是数字的步", "?step=x"), ("没有输出的那一步（取源码）", "?step=0"), ("没有这一步", "?step=99"), ("一次要太多", "?step=1&limit_bytes=65537"), ("不是数字的 limit_bytes", "?step=1&limit_bytes=x")):
        status, value = client.api("GET", logs + query)
        item.check(f"取输出，{label}：400", status == 400, f"{status} {str(value)[:100]}", "产品")
    unknown = "bld_" + "0" * 32
    for label, path in (("没有这个构建", f"{base}/{one}/builds/{unknown}"), ("别的网站的构建", f"{base}/{one}/builds/{slow}"), ("没有这个网站", f"{base}/ws_{'0' * 32}/builds")):
        status, value = client.api("GET", path)
        item.check(f"{label}：404", status == 404, f"{status} {units.pick(value, 'code', default='')}", "产品")
    status, _ = client.api("POST", f"{base}/{one}/builds/{slow}/cancel", {})
    item.check("经别的网站取消它：404，照样在跑", status == 404 and client.api("GET", f"{base}/{two}/builds/{slow}")[1]["state"] not in ("cancelled",), str(status), "产品")
    other = client.conversation()
    status, _ = client.api("GET", f"/api/sessions/{other.id}/web-services/{one}/builds")
    item.check("从同一个人的另一个对话里看：404", status == 404, str(status), "产品")
    admin = units.Client(client.stack, "admin", "d01")
    for label, method, path in (("列表", "GET", f"{base}/{one}/builds"), ("一条", "GET", f"{base}/{one}/builds/{quick}"), ("输出", "GET", logs + "?step=1"), ("取消", "POST", f"{base}/{two}/builds/{slow}/cancel")):
        status, _ = admin.api(method, path, {} if method == "POST" else None)
        item.check(f"别的账号看{label}：404", status == 404, str(status), "产品")


def cancelling(item: Item, client: units.Client, base: str, two: str, slow: str, container: str) -> None:
    """取消"""
    path = f"{base}/{two}/builds/{slow}"
    status, value = client.api("POST", path + "/cancel", {}, timeout=60)
    item.check("取消在跑的构建：回答里是取消以后的样子", status == 200 and value["build_id"] == slow, f"{status} {units.pick(value, 'state', default='')}", "产品")
    over = dock.wait_for(lambda: (lambda row: row if row["state"] == "cancelled" else None)(client.api("GET", path)[1]), 40, 0.4)
    item.check("取消了", bool(over), client.api("GET", path)[1]["state"], "产品")
    status, value = client.api("POST", path + "/cancel", {})
    item.check("再取消一次：原样返回", status == 200 and value["state"] == "cancelled", f"{status} {units.pick(value, 'state', default='')}", "产品")
    after = qa.service_containers(client.stack, two)
    item.check("网站本身不受影响，没有重启", bool(after) and after[0]["Id"] == container, "", "产品")


def pushed(item: Item, stream: units.Stream, one: str, quick: str, two: str, slow: str) -> None:
    """推送"""
    for label, service, build, end in (("构建完的", one, quick, "succeeded"), ("取消的", two, slow, "cancelled")):
        dock.wait_for(lambda: any(e["web_service"]["build"]["build_id"] == build and e["web_service"]["build"]["state"] == end for e in stream.of("web_service_build_changed")), 15)
        events = [e["web_service"] for e in stream.of("web_service_build_changed") if e["web_service"]["build"]["build_id"] == build]
        item.check(f"{label}：推送里带着网站号和整条构建，最后一条说结束了", bool(events) and all(e["service_id"] == service for e in events) and events[-1]["build"]["state"] == end, f"{len(events)} 条，最后 {events[-1]['build']['state'] if events else '没有'}", "产品")
        shown = [json.dumps({k: v for k, v in e["build"].items() if k not in ("updated_at", "steps")} | {"steps": [{k: v for k, v in s.items() if k != "log_bytes"} for s in e["build"]["steps"]]}, sort_keys=True) for e in events]
        item.check(f"{label}：只在看的人会看到不一样时推，输出变长不推", len(events) <= 20 and all(a != b for a, b in zip(shown, shown[1:])), f"{len(events)} 条", "产品")


def standing(item: Item) -> None:
    """常驻服务的构建：推给挂着这个 Agent 的、开着的对话"""
    client = units.client(item, product(), "d01s")
    another, admin = units.Client(client.stack, client.account, "d01a"), units.Client(client.stack, "admin", "d01b")
    streams = {}
    for label, who in (("挂着它的 Agent 的对话", client), ("同一个人、另一个 Agent 的对话", another), ("别的账号的对话", admin)):
        item.cleanup(who.cleanup) if who is not client else None
        streams[label] = units.Stream(who, who.conversation().id).start()
        item.cleanup(streams[label].stop)
    heard = dock.wait_for(lambda: all(s.status == 200 and s.events for s in streams.values()), 10)
    item.check("对照：三个对话的推送都接上了", bool(heard), "、".join(f"{label} {s.status} {len(s.events)} 条" for label, s in streams.items()), "探测", control=True)
    unit = client.import_project(offline.project("go"), name="d01-unit", start=True)
    running = client.wait_running(unit, 300)
    item.need("有一个常驻服务构建好、起来了", running.ok, running.why, "产品")
    service = client.get(unit)["service_id"]
    told = lambda label: [e["web_service"] for e in streams[label].of("web_service_build_changed")]
    dock.wait_for(lambda: any(e["build"]["state"] == "succeeded" for e in told("挂着它的 Agent 的对话")), 15)
    events = told("挂着它的 Agent 的对话")
    item.check("挂着它的 Agent 的对话：收到整条构建，带着单元号，最后一条说结束了", bool(events) and all(e.get("unit") == unit and e["service_id"] == service for e in events) and events[-1]["build"]["state"] == "succeeded",
               f"{len(events)} 条，最后 {events[-1]['build']['state']}" if events else "一条也没有", "产品")
    item.check("只在看的人会看到不一样时推", 0 < len(events) <= 20, f"{len(events)} 条", "产品")
    others = {label: len(told(label)) for label in streams if label != "挂着它的 Agent 的对话"}
    item.check("别的 Agent、别的账号的对话收不到", not any(others.values()), str(others), "产品")
    of = planted.record(client.stack, service)
    found = [word for word in (of["owner"], of.get("workspace") or "/web-units/", "\"workspace\"", "\"owner\"", "\"session\"") if word and word in json.dumps(events, ensure_ascii=False)]
    item.check("推送里没有账号的内部键、目录的路径", not found, "、".join(found), "产品")


def body(item: Item) -> None:
    if report.STUB:
        raise Skip("替身没有这一段")
    item.part(in_a_conversation)
    item.part(standing)


main("D1", "接口：在对话里看构建（列表、一条、输出、取消、推送）", "看得到、读得到、取消得了；别人的看不到", body)
