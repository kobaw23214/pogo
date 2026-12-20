#!/usr/bin/env python3
"""B9 回退到上一版。"""
import time

from common import *
from acceptlib import hosted, offline, units


def one_back(item: Item, name: str) -> None:
    """主进程退回上一版的结果"""
    service, title, project = standing_service(item, f"b09-{name}"), samples.TITLE[name], offline.project(name)
    first = service.deploy(project)
    item.need(f"{title}：第一版在跑", first["state"] == "succeeded", "" if first["state"] == "succeeded" else hosted.why(first), "主进程")
    url, fetch = service.address(), fetcher(service.address())
    samples.add_note(fetch, "第一版写的")
    second = service.deploy(samples.second_version(name, project))
    item.need(f"{title}：换上了第二版", second["state"] == "succeeded" and '"version":"2"' in fetch("/api/info")[1].replace(" ", ""), "" if second["state"] == "succeeded" else hosted.why(second), "主进程")
    samples.add_note(fetch, "第二版写的")
    kept = service.qa.host("results", service_id=service.id)
    item.check(f"{title}：主进程留着这两版的结果", [r["artifact"]["digest"] for r in kept["releases"]] == [second["result"]["digest"], first["result"]["digest"]], f"{len(kept['releases'])} 个", "主进程")
    began = time.monotonic()
    run = service.activate(first["result"])
    back = dock.wait_for(lambda: '"version":"1"' in fetch("/api/info")[1].replace(" ", ""), 60)
    took = time.monotonic() - began
    item.check(f"{title}：30 秒内退回第一版，没有构建", run["state"] == "succeeded" and bool(back) and took <= 30 and not any(s["kind"] == "build" for s in run["steps"]), f"{took:.1f} 秒" if back else hosted.why(run), "主进程")
    item.check(f"{title}：地址没变，数据还在（数据不退回）", service.address() == url and samples.notes(fetch) == ["第一版写的", "第二版写的"], str(samples.notes(fetch)), "主进程")


def by_the_host(item: Item) -> None:
    """主进程：退回上一版"""
    host_builds(item, "b09")
    for name in ("go", "java"):
        item.part(one_back, name)


def back_in_the_product(item: Item, client: units.Client, name: str) -> None:
    """在面板里退回上一版"""
    title, project = samples.TITLE[name], offline.project(name)
    unit = client.import_project(project, name=f"b09-{name}", start=True)
    running = client.wait_running(unit, 900)
    item.need(f"{title}：第一版在跑", running.ok, running.why, "产品")
    address, first = client.address(unit), client.current_version(unit)
    fetch = fetcher(address)
    samples.add_note(fetch, "第一版写的")
    number = client.new_version(unit, samples.second_version(name, project), "第二版")
    client.activate(unit, number)
    settled = client.wait_settled(unit, 900)
    item.need(f"{title}：换上了第二版", settled["current_version"] == number and '"version":"2"' in fetch("/api/info")[1].replace(" ", ""), f"{settled['state']} 第 {settled['current_version']} 版 {settled.get('failure') or ''}", "产品")
    samples.add_note(fetch, "第二版写的")
    began, builds_seen = time.monotonic(), []
    client.activate(unit, first)

    def back() -> bool:
        build = (client.get(unit).get("activation") or {}).get("build")
        if build:
            builds_seen.append(build)
        return '"version":"1"' in fetch("/api/info")[1].replace(" ", "")

    up = dock.wait_for(back, 60)
    took = time.monotonic() - began
    settled = client.wait_settled(unit, 60)
    item.check(f"{title}：30 秒内退回第一版", bool(up) and took <= 30 and settled["current_version"] == first, f"{took:.1f} 秒，第 {settled['current_version']} 版", "产品")
    compiled = [b for b in builds_seen if not b.get("reused") and any(s["kind"] == "build" and s["state"] in ("running", "succeeded") for s in b.get("steps") or [])]
    item.check(f"{title}：没有重新构建", bool(up) and not compiled, "", "产品")
    item.check(f"{title}：数据还在（数据不退回）", samples.notes(fetch) == ["第一版写的", "第二版写的"], str(samples.notes(fetch)), "产品")
    item.check(f"{title}：地址没变", client.address(unit) == address, "", "产品")


def in_the_product(item: Item) -> None:
    """在面板里退回上一版"""
    client = units.client(item, product(), "b09")
    for name in ("go", "java"):
        item.part(back_in_the_product, client, name)


def body(item: Item) -> None:
    item.part(by_the_host)
    item.part(in_the_product)


main("B9", "回退到上一版", "30 秒内完成，数据还在", body)
