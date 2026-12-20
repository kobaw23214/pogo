#!/usr/bin/env python3
"""A5 能编译但一启动就退出。"""
import time

from common import *
from acceptlib import hosted, offline, units

# Both kinds of service go back by the same rules: the standing ones in every language, a conversation's website once.
SCOPES = [("go", False), ("go", True), ("java", True), ("python", True), ("node", True)]


def on_the_runner(item: Item) -> None:
    """runner 说得清是怎么退出的"""
    identity = scope(item, "a05")
    why = builds.why_not(identity, "build", "artifact-launch", profile="go-web")
    item.need("能构建、能从构建结果启动", not why, why, "runner")
    change = samples.exits_at_start("go", offline.project("go"))
    outcome = builds.run(identity, change.tree)
    item.need("能编译", outcome.ok, "" if outcome.ok else outcome.why(), "runner")
    try:
        start_built(item, identity, change.tree, outcome, seconds=15)
        item.check("一启动就退出的程序不会通过健康检查", False, "居然通过了", "runner")
    except Failed as error:
        item.check("一启动就退出的程序不会通过健康检查", True, error.code, "runner")


def deployed(item: Item, name: str, standing: bool) -> tuple[hosted.Service, str, dict]:
    """The sample's first version, built and started by the Manager: the service, what to call it and its run."""
    service = standing_service(item, f"a05-{name}") if standing else hosted.Service(scope(item, "a05"), f"a05-{name}")
    title = f"{samples.TITLE[name]}（{'常驻服务' if standing else '对话里的网站'}）"
    run = service.deploy(offline.project(name))
    item.need(f"{title}：第一版构建、启动，健康检查 200", run["state"] == "succeeded" and fetcher(service.address())("/health")[0] == 200, "" if run["state"] == "succeeded" else hosted.why(run), "主进程")
    return service, title, run


def goes_back(item: Item, name: str, standing: bool) -> None:
    """换上一启动就退出的一版，自动退回"""
    service, title, first = deployed(item, name, standing)
    url, fetch = service.address(), fetcher(service.address())
    samples.add_note(fetch, "换版之前")
    before, volume = service.status(), service.data_volume()
    with hosted.Watch(url) as watch:
        began = time.monotonic()
        run = service.deploy(samples.exits_at_start(name, offline.project(name)).tree, wait=0)
        activating = 0.0
        while run["state"] not in hosted.OVER and time.monotonic() - began < 600:
            if run["state"] == "activating" and not activating:
                activating = time.monotonic()
            time.sleep(0.2)
            run = service.run(run["build_id"])
    after = service.settled()
    back = run.get("rollback") or {}
    reason = back.get("reason") or {}
    item.check(f"{title}：新版构建好了、没起来，自动退回到上一版", run["state"] == "failed" and back.get("state") == "restored" and after["state"] == "ready", f"{run['state']}，{back.get('state')}，服务 {after['state']} {hosted.why(run)[:160] if not back else ''}", "主进程")
    info = fetch("/api/info")[1].replace(" ", "")
    item.check(f"{title}：跑的是上一版，原来的地址照常访问", fetch("/health")[0] == 200 and '"version":"1"' in info and not samples.check_running(fetch, name), info[:80], "主进程")
    item.check(f"{title}：重新打开还是同一个地址", service.address() == url, "", "主进程")
    item.check(f"{title}：数据在，数据卷没换", samples.notes(fetch) == ["换版之前"] and service.data_volume() == volume, str(samples.notes(fetch)), "主进程")
    item.check(f"{title}：构建期间旧版一直能访问，停的时间说得清", activating > 0 and watch.down_between(began, activating) < 1 and 0 < back.get("down_seconds", 0) and watch.seconds < back["down_seconds"] + 10,
               f"构建 {activating - began:.0f} 秒里断了 {watch.down_between(began, activating):.1f} 秒；一共断了 {watch.seconds:.0f} 秒，记的是 {back.get('down_seconds')} 秒", "主进程")
    failed = service.history(back.get("failed_generation", 0))
    code = reason.get("code", "")
    item.check(f"{title}：原因在失败那一代的历史里", failed.get("state") == "failed" and bool(code) and (failed.get("last_error") or {}).get("code") == code, f"第 {back.get('failed_generation')} 代 {failed.get('state')} {(failed.get('last_error') or {}).get('code')}", "主进程")
    told = after.get("operation_error") or {}
    item.check(f"{title}：原因在操作的结果里，写明退回了", after.get("operation_status") == "failed" and told.get("code") == code and (told.get("details") or {}).get("rolled_back") is True and (told.get("details") or {}).get("generation") == after["generation"],
               f"{after.get('operation_status')} {told.get('code')} {told.get('details')}", "主进程")
    item.check(f"{title}：原因在构建记录里，写明哪一代没起来、等了多久", bool(code) and (run.get("error") or {}).get("code") == code and back.get("failed_generation") == before["generation"] + 1 and back.get("generation") == after["generation"] == before["generation"] + 2
               and back.get("waited_seconds", 0) > 0, f"{code} {reason.get('message', '')}；等了 {back.get('waited_seconds')} 秒", "主进程")
    try:
        printed = service.qa.logs(service.id, generation=back["failed_generation"])
    except Failed as error:
        printed = str(error)
    item.check(f"{title}：没起来的那一代打印了什么，还能看", "ACCEPT-EXIT" in printed, printed[-120:], "主进程")
    item.check(f"{title}：退回用的是原来的构建结果，没有再构建", (after.get("artifact") or {}).get("digest") == (first.get("result") or {}).get("digest") and len(service.runs()) == 2, f"{len(service.runs())} 条构建记录", "主进程")
    good = service.deploy(samples.second_version(name, offline.project(name)))
    info = fetch("/api/info")[1].replace(" ", "")
    item.check(f"{title}：改好了再换，换得上，地址、数据不变", good["state"] == "succeeded" and '"version":"2"' in info and service.address() == url and samples.notes(fetch) == ["换版之前"], f"{good['state']} {info[:60]}" if good["state"] == "succeeded" else hosted.why(good), "主进程")


def stays(item: Item) -> None:
    """不该退回的：第一版就起不来；同一版原样重启起不来"""
    service = standing_service(item, "a05-first")
    run = service.deploy(samples.exits_at_start("go", offline.project("go")).tree)
    state = service.settled()
    item.check("第一版就起不来：状态是出错，说清原因，没有东西可退", run["state"] == "failed" and not run.get("rollback") and state["state"] == "failed" and bool((state.get("last_error") or {}).get("code")), f"{run['state']} 服务 {state['state']} {(state.get('last_error') or {}).get('code')}", "主进程")
    service = standing_service(item, "a05-same")
    marked = offline.project("go").replace("main.go", "func main() {\n", "func main() {\n\tif _, err := os.Stat(os.Getenv(\"POGO_DATA_DIR\") + \"/accept-poison\"); err == nil {\n\t\tlog.Print(\"ACCEPT-EXIT\")\n\t\tos.Exit(3)\n\t}\n")
    service.deploy(offline.project("go"))
    run = service.deploy(marked.replace("main.go", 'const Version = "1"', 'const Version = "2"'))
    item.need("两版都起来过", run["state"] == "succeeded", hosted.why(run) if run["state"] != "succeeded" else "", "主进程")
    dock.run("exec", "-u", "1000:1000", service.container()["Name"].lstrip("/"), "/usr/bin/python3", "-I", "-c", "open('/data/accept-poison', 'w').close()")
    state = service.restart()
    item.check("正在跑的那一版原样重启却起不来：不悄悄退到更老的一版", state["state"] == "failed" and (state.get("artifact") or {}).get("digest") == run["result"]["digest"], f"{state['state']} {(state.get('last_error') or {}).get('code')}", "主进程")


def by_the_host(item: Item) -> None:
    """主进程换版，起不来就退回"""
    host_builds(item, "a05")
    for name, standing in SCOPES:
        item.part(goes_back, name, standing)
    item.part(stays)


def back_in_the_product(item: Item, client: units.Client, name: str) -> None:
    """换上一启动就退出的一版"""
    title, project = samples.TITLE[name], offline.project(name)
    unit = client.import_project(project, name=f"a05-{name}", start=True)
    running = client.wait_running(unit, 600)
    item.need(f"{title}：先有一个能用的版本在跑", running.ok, running.why, "产品")
    url = client.address(unit)
    samples.add_note(fetcher(url), "换版之前")
    number = client.new_version(unit, samples.exits_at_start(name, project).tree, "一启动就退出")
    client.activate(unit, number)
    settled = client.wait_settled(unit, 600)
    fetch, outcome = fetcher(url), client.outcome(unit, number)
    item.check(f"{title}：自动退回上一版，原来的地址照常访问", settled["state"] == "ready" and fetch("/health")[0] == 200 and settled["current_version"] == number - 1 and '"version":"1"' in fetch("/api/info")[1].replace(" ", ""),
               f"当前是第 {settled['current_version']} 版，{settled['state']}，健康检查 {fetch('/health')[0]}", "产品")
    item.check(f"{title}：地址不变，数据在", client.address(unit) == url and samples.notes(fetch) == ["换版之前"], str(samples.notes(fetch)), "产品")
    error = outcome.get("error") or {}
    item.check(f"{title}：这一版上写着没起来、为什么、退回到哪一版", outcome.get("state") == "rolled-back" and bool(error.get("code")) and outcome.get("restored") == number - 1, f"{outcome.get('state')} 退回到 {outcome.get('restored')} {error.get('code')} {error.get('message', '')}"[:200], "产品")
    item.check(f"{title}：等了多久、停了多久都有", outcome.get("waited_seconds", 0) > 0 and outcome.get("down_seconds", 0) > 0, f"等了 {outcome.get('waited_seconds')} 秒，停了 {outcome.get('down_seconds')} 秒", "产品")
    item.check(f"{title}：服务上说得出这次换版为什么没成", bool((settled.get("failure") or {}).get("code")), str(settled.get("failure"))[:160], "产品")
    page = client.ask("GET", f"/api/web-units/{unit}/logs?start=previous")
    item.check(f"{title}：没起来的那一次打印了什么，还能看", "ACCEPT-EXIT" in page["text"], page["text"][-120:], "产品")


def in_the_product(item: Item) -> None:
    """换上一启动就退出的一版"""
    client = units.client(item, product(), "a05")
    for name in ("go", "java"):
        item.part(back_in_the_product, client, name)


def body(item: Item) -> None:
    item.part(on_the_runner)
    item.part(by_the_host)
    item.part(in_the_product)


main("A5", "能编译但一启动就退出", "自动退回上一版", body)
