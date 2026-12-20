#!/usr/bin/env python3
"""A1 五个样例分别联网构建、启动。

“联网”是经管理员配的依赖代理（设计文档 3.3）：脚本起一个，填四类公共仓库，不带账号
（acceptlib/proxy.py）。ACCEPT_REPOSITORIES=official 换成官方的，=none 就不联网、跳过这一条。
"""
from common import *
from acceptlib import proxy, units

PAGE = "/api/web-services/dependencies"
# What each toolchain says when it was told that there is no network.
OFFLINE = {"go": "GOPROXY=off", "java": "offline mode", "python": "No matching distribution found", "node": "ENOTCACHED", "mixed": "ENOTCACHED"}


def without_network(name: str, log: str) -> str:
    """Why a build that needs the network could not have worked on this platform; empty when it was something else."""
    return "构建容器没有网，平台也没有配依赖代理，联网构建没法成功；依赖在项目里的构建见 A2" if OFFLINE[name] in log else ""


def on_the_runner(item: Item) -> None:
    """runner 上构建、从结果启动"""
    identity = scope(item, "a01")
    why = builds.why_not(identity, "build", "artifact-launch")
    item.need("能构建、能从构建结果启动", not why, why, "runner")
    runtime, no_loopback = loopback_runtime(identity)
    item.check("新的网络布局可用（样例要连自己）", not no_loopback, no_loopback, "runner")
    for name in samples.NAMES:
        project = samples.tree(name)
        manifest = samples.manifest(project)
        missing = builds.why_not(identity, "build", "artifact-launch", profile=manifest["profile"], version=manifest["version"])
        if missing:
            item.check(f"{samples.TITLE[name]}：构建、启动", False, missing, "runner")
            continue
        try:
            outcome = builds.run(identity, project)
            if not item.check(f"{samples.TITLE[name]}：构建成功", outcome.ok, "" if outcome.ok else without_network(name, outcome.logs()) or outcome.why(), "runner"):
                continue
            direct, url = start_built(item, identity, project, outcome, runtime=runtime)
            wrong = samples.check_running(fetcher(url), name, loopback=not no_loopback)
            item.check(f"{samples.TITLE[name]}：启动，健康检查 200", not wrong, "；".join(wrong), "runner")
            direct.remove()
        except Failed as error:
            item.check(f"{samples.TITLE[name]}：构建、启动", False, str(error), "runner")


def in_the_product(item: Item) -> None:
    """导入服务包、构建、启动"""
    client = units.client(item, product(), "a01")
    for name in samples.NAMES:
        unit = client.import_project(samples.tree(name), name=f"a01-{name}", start=True)
        running = client.wait_running(unit, samples.manifest(samples.tree(name))["start_timeout_seconds"] + 600)
        said = "" if running.ok else without_network(name, client.outcome(unit, 1).get("excerpt", ""))
        if not item.check(f"{samples.TITLE[name]}：导入、构建、启动", running.ok, said or running.why, "产品"):
            continue
        wrong = samples.check_running(fetcher(client.address(unit)), name)
        item.check(f"{samples.TITLE[name]}：健康检查 200", not wrong, "；".join(wrong), "产品")


def managed(item: Item) -> None:
    """管理员看得到：四类仓库、测试连接、缓存"""
    admin = units.Client(product(), "admin", "a01m")
    item.cleanup(admin.cleanup)
    shown = admin.ask("GET", PAGE)
    item.check("设置里看得到四类仓库的地址和缓存", [r["kind"] for r in shown["repositories"]] == list(proxy.KINDS) and all(r["url"] == proxy.repositories()[r["kind"]]["url"] for r in shown["repositories"]) and shown["cache"]["entries"] > 0,
               proxy.usage(shown["cache"]), "产品")
    for kind in proxy.KINDS:
        tested = admin.ask("POST", f"{PAGE}/repositories/{kind}/test", {}, timeout=100)
        item.check(f"测试连接：{kind}", tested["ok"] is True, f"{tested['code']} {tested.get('milliseconds')} 毫秒 {tested.get('message', '')}", "产品")
    status, value = units.Client(product(), "bob", "a01b").api("GET", PAGE)
    item.check("不是管理员的看不到", status == 403, f"{status} {units.pick(value, 'code', default='')}", "产品")


def body(item: Item) -> None:
    if report.STUB:
        item.part(on_the_runner)
        item.part(in_the_product)
        return
    if env("ACCEPT_REPOSITORIES") == "none":
        raise Skip("说了不联网（ACCEPT_REPOSITORIES=none）")
    why = proxy.why_not(core())
    item.need("构建能经依赖代理联网", not why, why, "runner")
    proxy.use(item, "online", stack.core, stack.product)
    before = proxy.state()["cache"]
    item.part(on_the_runner)
    item.part(in_the_product)
    after = proxy.state()["cache"]
    item.check("依赖是经代理从仓库拿的，四类都有", all(k["entries"] > 0 for k in after["kinds"]), f"开始 {proxy.usage(before)}，完了 {proxy.usage(after)}", "代理")
    for row in proxy.problems()[:6]:
        item.note("代理记着没拿到的", f"{row.get('kind', '')} {row['path']} {row['code']} {row['message']}"[:160], "代理")
    item.part(managed)
    proxy.keep()


main("A1", "五个样例分别联网构建、启动", "都成功，健康检查 200", body)
