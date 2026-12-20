#!/usr/bin/env python3
"""A4 故意写错，编译不过。"""
from common import *
from acceptlib import hosted, offline, units


def named(log: str, change: samples.Variation) -> bool:
    """Whether the compiler's output names the file and the line, in any compiler's spelling."""
    base = change.file.rsplit("/", 1)[-1]
    return any(mark in log for mark in (f"{base}:{change.line}:", f"{base}:[{change.line},", f"{base}({change.line},"))


def on_the_runner(item: Item) -> None:
    """runner 上构建不过"""
    identity = scope(item, "a04")
    why = builds.why_not(identity, "build", "artifact-launch", profile="go-web")
    item.need("能构建、能从构建结果启动", not why, why, "runner")
    project = offline.project("go")
    outcome = builds.run(identity, project)
    item.need("先有一个能用的版本在跑", outcome.ok, "" if outcome.ok else outcome.why(), "runner")
    direct, url = start_built(item, identity, project, outcome)
    fetch = fetcher(url)
    before = dock.container(direct.container)["State"]["StartedAt"]
    for name in [n for n in samples.NAMES if samples.compiles(n)]:
        good = offline.project(name)
        manifest = samples.manifest(good)
        missing = builds.why_not(identity, "build", profile=manifest["profile"], version=manifest["version"])
        if missing:
            item.check(f"{samples.TITLE[name]}：编译不过", False, missing, "runner")
            continue
        change = samples.broken_compile(name, good)
        failed = builds.run(identity, change.tree)
        item.check(f"{samples.TITLE[name]}：构建没过，错误码 BUILD_FAILED", failed.state == "failed" and failed.error.get("code") == "BUILD_FAILED", f"{failed.state} {failed.error.get('code', '')}", "runner")
        log = failed.logs()
        item.check(f"{samples.TITLE[name]}：日志里有出错的文件和行号", named(log, change), f"{change.file} 第 {change.line} 行" if named(log, change) else log[-300:], "runner")
    item.check("旧版照常访问，没有重启过", fetch("/health")[0] == 200 and dock.container(direct.container)["State"]["StartedAt"] == before, "", "runner")


def keeps_running(item: Item, name: str) -> None:
    """主进程换上编译不过的一版，旧版不动"""
    service, title = standing_service(item, f"a04-{name}"), samples.TITLE[name]
    first = service.deploy(offline.project(name))
    item.need(f"{title}：先有一个能用的版本在跑", first["state"] == "succeeded", "" if first["state"] == "succeeded" else hosted.why(first), "主进程")
    url, before, was = service.address(), service.container(), service.status()
    change = samples.broken_compile(name, offline.project(name))
    with hosted.Watch(url) as watch:
        run = service.deploy(change.tree)
    error = run.get("error") or {}
    item.check(f"{title}：换版没成，错误码 BUILD_FAILED，指得出是哪一步", run["state"] == "failed" and error.get("code") == "BUILD_FAILED" and run["steps"][(error.get("details") or {}).get("step", 0)]["kind"] == "build",
               f"{run['state']} {error.get('code')} {error.get('details')}", "主进程")
    item.check(f"{title}：摘出来的几行里有出错的文件和行号", named(run.get("excerpt", ""), change), f"{change.file} 第 {change.line} 行" if named(run.get("excerpt", ""), change) else run.get("excerpt", "")[-200:], "主进程")
    item.check(f"{title}：整份构建输出按游标取得到，里面也有", named(service.output(run), change), "", "主进程")
    now, after = service.status(), service.container()
    item.check(f"{title}：旧版照常访问，一次也没断，没有重启过", watch.seconds == 0 and watch.asked > 5 and after.get("Id") == before["Id"] and after["State"]["StartedAt"] == before["State"]["StartedAt"], f"问了 {watch.asked} 次，断了 {watch.seconds:.1f} 秒", "主进程")
    item.check(f"{title}：服务的状态还是原来那一代", (now["state"], now["generation"], (now.get("artifact") or {}).get("digest")) == ("ready", was["generation"], (was.get("artifact") or {}).get("digest")), f"{now['state']} 第 {now['generation']} 代", "主进程")


def by_the_host(item: Item) -> None:
    """主进程：换上编译不过的一版"""
    host_builds(item, "a04")
    for name in [n for n in samples.NAMES if samples.compiles(n)]:
        item.part(keeps_running, name)


def in_the_product(item: Item) -> None:
    """换上编译不过的一版"""
    client = units.client(item, product(), "a04")
    project = offline.project("go")
    unit = client.import_project(project, name="a04-go", start=True)
    running = client.wait_running(unit, 600)
    item.need("先有一个能用的版本在跑", running.ok, running.why, "产品")
    fetch, before = fetcher(client.address(unit)), client.container(unit)
    change = samples.broken_compile("go", project)
    number = client.new_version(unit, change.tree, "写错一行")
    client.activate(unit, number)
    settled = client.wait_settled(unit, 600)
    outcome = client.outcome(unit, number)
    error = outcome.get("error") or {}
    item.check("新版构建没过，这一版上写着 BUILD_FAILED", outcome.get("state") == "failed" and error.get("code") == "BUILD_FAILED", f"{outcome.get('state')} {error.get('code')} {error.get('message', '')}"[:200], "产品")
    item.check("这一版上摘出来的几行里有出错的文件和行号", named(outcome.get("excerpt", ""), change), f"{change.file} 第 {change.line} 行" if named(outcome.get("excerpt", ""), change) else outcome.get("excerpt", "")[-200:], "产品")
    item.check("服务上说得出这次换版为什么没成", (settled.get("failure") or {}).get("code") == "BUILD_FAILED", str(settled.get("failure"))[:160], "产品")
    after = client.container(unit)
    item.check("旧版照常访问，没有重启过", fetch("/health")[0] == 200 and '"version":"1"' in fetch("/api/info")[1].replace(" ", "") and after["Id"] == before["Id"] and after["State"]["StartedAt"] == before["State"]["StartedAt"], "", "产品")
    item.check("当前还是旧的那一版", settled["current_version"] == number - 1, f"当前是第 {settled['current_version']} 版", "产品")
    try:
        log = client.build_log(unit, outcome.get("build_id", ""))
        item.check("整份构建输出看得到，里面有文件和行号", named(log, change), log[-200:] if not named(log, change) else "", "产品")
    except Failed as error:
        item.check("整份构建输出看得到，里面有文件和行号", False, error.message, "产品")


def first_in_the_product(item: Item) -> None:
    """第一版就编译不过"""
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "a04f")
    change = samples.broken_compile("go", offline.project("go"))
    unit = client.import_project(change.tree, name="a04-first", start=True)
    settled = client.wait_settled(unit, 300)
    outcome = client.outcome(unit, 1)
    item.check("第一版就编译不过：状态是没起来，说清原因，有文件和行号", settled["state"] == "failed" and (settled.get("last_error") or {}).get("code") == "BUILD_FAILED" and named(outcome.get("excerpt", ""), change),
               f"{settled['state']} {(settled.get('last_error') or {}).get('code')}", "产品")


def body(item: Item) -> None:
    item.part(on_the_runner)
    item.part(by_the_host)
    item.part(in_the_product)
    item.part(first_in_the_product)


main("A4", "故意写错，编译不过", "旧版照常访问；日志能看到编译错误的文件和行号", body)
