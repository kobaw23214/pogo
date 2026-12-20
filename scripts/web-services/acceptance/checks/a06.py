#!/usr/bin/env python3
"""A6 构建超时、超内存、超磁盘。"""
import time

from common import *
from acceptlib import offline, units

CASES = {
    "时间": ("time", {"seconds": 15}, ("time",)),
    "内存": ("memory", {"memory_mib": 768, "seconds": 180}, ("memory",)),
    "磁盘": ("disk", {"disk_mib": 512, "seconds": 300}, ("disk",)),
}
SETTINGS = "/api/web-services/settings"


def at_work(outcome: builds.Outcome) -> list[str]:
    """The containers of a build that are running."""
    return [c for c in dock.own_containers() if outcome.build_id in str((dock.container(c) or {}).get("Config", {}).get("Labels", {})) and dock.running(c)]


def on_the_runner(item: Item) -> None:
    """runner：一次构建自己的上限"""
    identity = scope(item, "a06")
    why = builds.why_not(identity, "build", "artifact-launch", profile="go-web")
    item.need("能构建、能从构建结果启动", not why, why, "runner")
    project = offline.project("go")
    outcome = builds.run(identity, project)
    item.need("先有一个能用的版本在跑", outcome.ok, "" if outcome.ok else outcome.why(), "runner")
    direct, url = start_built(item, identity, project, outcome)
    started = dock.container(direct.container)["State"]["StartedAt"]
    hog = fixture("probe")
    for text, (what, limits, expected) in CASES.items():
        begun = time.monotonic()
        failed = builds.run(identity, hog, steps=[{"toolchain": "go", "argv": ["go", "run", ".", "hog", what]}], artifact={"include": ["go.mod"]},
                            profile="go-web", version="1.26", limits=limits, seconds=limits.get("seconds", 300) + 240)
        took = time.monotonic() - begun
        code, said = failed.error.get("code", ""), (failed.error.get("details") or {}).get("limit", "")
        right = said in expected if code == "BUILD_LIMIT_EXCEEDED" else (code == "BUILD_TIMEOUT" and what == "time")
        item.check(f"超{text}：被停掉", failed.state in ("failed", "timed-out"), f"{failed.state}，{took:.0f} 秒", "runner")
        item.check(f"超{text}：说清超了哪项", right, f"{code} limit={said or '没写'} {failed.error.get('message', '')}", "runner")
        left = at_work(failed)
        item.check(f"超{text}：没有留下还在跑的构建容器", not left, "、".join(left[:3]), "runner")
    item.check("旧版不受影响，没有重启过", fetcher(url)("/health")[0] == 200 and dock.container(direct.container)["State"]["StartedAt"] == started, "", "runner")
    cancelled = builds.run(identity, hog, steps=[{"toolchain": "go", "argv": ["go", "run", ".", "hog", "time"]}], artifact={"include": ["go.mod"]}, profile="go-web", version="1.26", wait=False)
    builds.wait_state(cancelled, ("running",), 120)
    time.sleep(3)
    seen = dock.wait_for(lambda: at_work(cancelled), 30)
    item.check("对照：构建在跑的时候看得到它的容器", bool(seen), "、".join((seen or [])[:3]), "探测", control=True)
    identity.runner("build-cancel", {"build_id": cancelled.build_id})
    builds.wait_over(cancelled, 60)
    item.check("能取消正在跑的构建，没有留下还在跑的容器", cancelled.state == "cancelled" and not at_work(cancelled), f"{cancelled.state} {'、'.join(at_work(cancelled)[:3])}", "runner")


def service(hog: str = "") -> Tree:
    """The probe as a small service; with hog, one whose build uses too much of something."""
    steps = [{"toolchain": "go", "argv": ["go", "run", ".", "hog", hog]}] if hog else []
    return samples.set_manifest(fixture("probe"), {
        "schema": 1, "name": "probe", "profile": "go-web", "version": "1.26", "start": ["{{ARTIFACT}}", "serve"], "health": "/health", "start_timeout_seconds": 30,
        "build": [*steps, {"toolchain": "go", "argv": ["go", "build", "-o", "app", "."]}], "artifact": {"include": ["app"], "entry": "app"}})


def in_the_product(item: Item) -> None:
    """管理员设的上限：换版时超了就停掉，旧版不受影响"""
    if report.STUB:
        raise Skip("替身没有这一段")
    admin = units.Client(product(), "admin", "a06")
    item.cleanup(admin.cleanup)
    client = units.client(item, product(), "a06")
    state = admin.ask("GET", SETTINGS)["state"]
    item.need("管理员能设一次构建最多用多少", bool(state.get("build_limits")), "设置里没有 build_limits" if not state.get("build_limits") else "", "产品")
    before = state["settings"]
    item.cleanup(lambda: admin.ask("PUT", SETTINGS, before))
    unit = client.import_project(service(), name="a06", start=True)
    running = client.wait_running(unit, 300)
    item.need("先有一个能用的版本在跑", running.ok, running.why, "产品")
    container, fetch = client.container(unit), fetcher(client.address(unit))
    for text, (what, limits, expected) in CASES.items():
        wanted = {f"build_{name}": value for name, value in limits.items()}
        saved = admin.ask("PUT", SETTINGS, {**before, **wanted})
        shown = admin.ask("GET", SETTINGS)["state"]["build_limits"]
        item.check(f"超{text}：设了就对下一个构建生效，不重启任何东西", set(wanted) <= set(saved["effects"]["immediate"]) and not saved["effects"]["restart_required"] and not saved.get("restarted") and all(shown[name] == value for name, value in limits.items()), f"{saved['effects']} {shown}", "产品")
        number = client.new_version(unit, service(what), f"构建超{text}")
        begun = time.monotonic()
        client.activate(unit, number)
        settled = client.wait_settled(unit, 600)
        outcome = client.outcome(unit, number)
        error = outcome.get("error") or {}
        code, said = error.get("code", ""), (error.get("details") or {}).get("limit", "")
        right = said in expected if code == "BUILD_LIMIT_EXCEEDED" else (code == "BUILD_TIMEOUT" and what == "time")
        item.check(f"超{text}：这一版上写着超了哪项", outcome.get("state") == "failed" and right, f"{outcome.get('state')} {code} limit={said or '没写'}，{time.monotonic() - begun:.0f} 秒", "产品")
        now = client.container(unit)
        item.check(f"超{text}：旧版照常，没有重启", settled["state"] == "ready" and settled["current_version"] == 1 and fetch("/health")[0] == 200 and (now["Id"], now["State"]["StartedAt"]) == (container["Id"], container["State"]["StartedAt"]), settled["state"], "产品")


def body(item: Item) -> None:
    item.part(on_the_runner)
    item.part(in_the_product)


main("A6", "构建超时、超内存、超磁盘", "被停掉，说清超了哪项，旧版不受影响", body)
