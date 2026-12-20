#!/usr/bin/env python3
"""D3 接口：一个账号同时能有几个构建，一次构建最多用多少。"""
from common import *
from acceptlib import hosted, units

SETTINGS = "/api/web-services/settings"


def slow_project(seconds: int) -> Tree:
    """Builds for a while, then is the probe's own small service."""
    tree = fixture("probe").write("wait/main.go", "package main\n\nimport \"time\"\n\nfunc main() { time.Sleep(%d * time.Second) }\n" % seconds)
    return samples.set_manifest(tree, {"schema": 1, "name": "slow", "profile": "go-web", "version": "1.26", "start": ["{{ARTIFACT}}", "serve"], "health": "/health", "start_timeout_seconds": 30,
                                       "build": [{"toolchain": "go", "argv": ["go", "run", "./wait"]}, {"toolchain": "go", "argv": ["go", "build", "-o", "app", "."]}], "artifact": {"include": ["app"], "entry": "app"}})


def by_the_host(item: Item) -> None:
    """主进程：超过每个账号的构建数"""
    host_builds(item, "d03")
    mine = [standing_service(item, f"d03-{n}") for n in range(3)]
    for service in mine:
        service.qa.owner = mine[0].qa.owner
    identity = mine[0].qa
    before = identity.settings()["settings"]
    item.cleanup(lambda: identity.settings(before))
    limits = identity.settings()["limits"]
    item.need("平台设置里有这一项，默认 4", limits.get("max_builds_per_user") == 4, str(limits.get("max_builds_per_user")), "主进程")
    identity.settings({**before, "max_builds_per_user": 2})
    runs = [service.deploy(slow_project(60), wait=0) for service in mine[:2]]
    item.need("两个构建在跑", all(r["state"] not in hosted.OVER for r in runs), str([r["state"] for r in runs]), "主进程")
    try:
        mine[2].deploy(slow_project(60), wait=0)
        item.check("第三个被拒", False, "居然接受了", "主进程")
    except Failed as error:
        item.check("第三个被拒：QUOTA_EXCEEDED，写明是构建数、现在几个、上限几个，可以重试", error.code == "QUOTA_EXCEEDED" and {k: error.details.get(k) for k in ("scope", "current", "limit")} == {"scope": "builds", "current": 2, "limit": 2}, f"{error.code} {error.details}", "主进程")
    item.check("被拒的什么都没留下", mine[2].qa.services() == [], str(len(mine[2].qa.services())), "主进程")
    other = standing_service(item, "d03-other")
    theirs = other.deploy(slow_project(1), wait=0)
    item.check("别的账号不受影响", theirs["state"] not in ("failed",), theirs["state"], "主进程")
    again = mine[1].deploy(slow_project(50), wait=0)
    item.check("顶掉自己前一个构建的不算多一个", again["state"] not in hosted.OVER, again["state"], "主进程")
    identity.settings({**before, "max_builds_per_user": 1})
    item.check("把上限调低不会停掉已经在跑的", all(s.run(r["build_id"])["state"] not in hosted.OVER for s, r in ((mine[0], runs[0]), (mine[1], again))), "", "主进程")
    for service, run in ((mine[0], runs[0]), (mine[1], again)):
        service.qa.host("cancel", build_id=run["build_id"])
        service.over(run, 60)
    identity.settings({**before, "max_builds_per_user": 1})
    later = mine[2].deploy(slow_project(1))
    item.check("有空位以后就能构建了", later["state"] == "succeeded", hosted.why(later) if later["state"] != "succeeded" else "", "主进程")


def in_the_product(item: Item) -> None:
    """面板里启动，超过每个账号的构建数"""
    if report.STUB:
        raise Skip("替身没有这一段")
    admin = units.Client(product(), "admin", "d03")
    item.cleanup(admin.cleanup)
    client = units.client(item, product(), "d03")
    state = admin.ask("GET", SETTINGS)["state"]
    item.need("设置里有这一项，默认 4，没设过就不出现在 settings 里", state["limits"].get("max_builds_per_user") == 4 and "max_builds_per_user" not in state["settings"], f"{state['limits'].get('max_builds_per_user')}", "产品")
    item.check("设置里看得到一次构建实际会用多少", set(state.get("build_limits") or {}) == {"cpus", "memory_mib", "seconds", "disk_mib"}, str(state.get("build_limits")), "产品")
    shown = [state.get("build_concurrency"), admin.ask("GET", "/api/web-services/capabilities").get("build_concurrency")]
    item.check("设置和能力清单里都看得到 runner 同时构建几个", shown[0] == shown[1] and isinstance(shown[0], int) and shown[0] >= 1, str(shown), "产品")
    before = state["settings"]
    item.cleanup(lambda: admin.ask("PUT", SETTINGS, before))
    saved = admin.ask("PUT", SETTINGS, {**before, "max_builds_per_user": 1})
    item.check("改了马上生效，不重启任何东西", saved["effects"] == {"immediate": ["max_builds_per_user"], "restart_required": []} and not saved.get("restarted"), str(saved.get("effects")), "产品")
    first = client.import_project(slow_project(40), name="d03-first", start=True)
    building = dock.wait_for(lambda: client.get(first).get("activation"), 20)
    item.need("第一个在构建", bool(building), str(client.get(first))[:160], "产品")
    try:
        client.import_project(slow_project(40), name="d03-second", start=True)
        item.check("第二个：导入了，没有启动，说明是构建数到了上限", False, "居然启动了", "产品")
    except Failed as error:
        item.check("第二个：导入了，没有启动，说明是构建数到了上限", error.code == "QUOTA_EXCEEDED", f"{error.code} {error.message}"[:200], "产品")
    second = client.units[-1]
    item.check("第二个的服务在列表里，是停着的，写着为什么", client.get(second)["state"] == "stopped" and (client.get(second).get("failure") or client.get(second).get("last_error") or {}).get("code") == "QUOTA_EXCEEDED", f"{client.get(second)['state']} {client.get(second).get('failure')}"[:160], "产品")
    running = client.wait_running(first, 300)
    item.need("第一个构建完，起来了", running.ok, running.why, "产品")
    client.action(second, "start")
    running = client.wait_running(second, 300)
    item.check("有空位以后启动第二个，起来了", running.ok, running.why, "产品")


def body(item: Item) -> None:
    item.part(by_the_host)
    item.part(in_the_product)


main("D3", "接口：一个账号同时能有几个构建", "超了就拒绝并说明；调低不影响已经在跑的", body)
