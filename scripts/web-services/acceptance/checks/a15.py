#!/usr/bin/env python3
"""A15 arm64、amd64 各装一遍离线包。

离线包要在对应架构的机器上装。装好以后在那台机器上：
  ACCEPT_INSTALLED=1 python3 checks/a15.py   核对装进来的镜像和登记表、runner 认不认得出、Java 21 能不能构建启动
然后照 README 把 A1、A2、A9 再跑一遍。装好时写出的登记表用 ACCEPT_REGISTRY_FILE 给（README“装好的离线包”）。
"""
from common import *
from acceptlib import offline

KINDS = (("python-web", "3.11"), ("node-web", "24"), ("go-web", "1.26"), ("java-web", "17"), ("java-web", "21"))


def images(item: Item) -> None:
    """装进来的镜像和登记表"""
    arch = dock.server_arch()
    if not env("ACCEPT_REGISTRY_FILE"):
        for profile, version in (("python-web", ""), ("node-web", ""), ("java-web", "17")):
            rows = [r for r in dock.images(f"label=io.pogo.web.profile={profile}") if not r["Repository"].startswith("claude-")]
            right = [r for r in rows if (dock.image(f"{r['Repository']}:{r['Tag']}") or {}).get("Architecture") == arch]
            item.check(f"{profile} {version} 的运行镜像是 {arch} 的".replace("  ", " "), bool(right), "、".join(f"{r['Repository']}:{r['Tag']}" for r in right[:2]) or "没有", "离线包")
        return
    rows = {(r["profile"], r["version"]): r for r in stack.registry()["profiles"]}
    item.check("登记表里有五种：Python、Node、Go、Java 17、Java 21", set(KINDS) <= set(rows), "、".join(f"{p} {v}" for p, v in sorted(rows)), "离线包")
    for kind in KINDS:
        entry = rows.get(kind)
        if not entry:
            continue
        found = {role: dock.image(entry[role]) for role in ("run_image", "build_image") if entry.get(role)}
        item.check(f"{kind[0]} {kind[1]} 的运行镜像和工具链镜像都在，是 {arch} 的", {"run_image", "build_image"} <= set(found) and all(v and v.get("Architecture") == arch for v in found.values()),
                   "；".join(f"{role} {(v or {}).get('RepoTags') or entry[role]}" for role, v in found.items()), "离线包")


def known(item: Item) -> None:
    """runner 认得出，能构建能运行"""
    identity = scope(item, "a15")
    capabilities = identity.runner_capabilities()
    item.need("runner 有能力清单", capabilities is not None, "" if capabilities else builds.NO_CAPABILITIES, "runner")
    for profile, version in KINDS:
        rows = [r for r in capabilities["profiles"] if r["profile"] == profile and r["version"] == version]
        item.check(f"{profile} {version} 能构建、能运行", any(r.get("run") and r.get("build") for r in rows), "；".join(r.get("reason", "") for r in rows) if rows else "没有列出来", "runner")


def java21(item: Item) -> None:
    """Java 21：样例构建、启动"""
    if report.STUB:
        raise Skip("替身没有这一段")
    identity = scope(item, "a15j")
    why = builds.why_not(identity, "build", "artifact-launch", profile="java-web", version="21")
    item.need("能按 Java 21 构建、启动", not why, why, "runner")
    project = offline.project("java")
    manifest = samples.manifest(project)
    manifest["version"] = "21"
    samples.set_manifest(project, manifest)
    outcome = builds.run(identity, project)
    item.need("Java 21 构建成功（依赖在项目里，不联网）", outcome.ok, "" if outcome.ok else outcome.why(), "runner")
    direct, url = start_built(item, identity, project, outcome)
    wrong = samples.check_running(fetcher(url), "java", loopback=False)
    item.check("Java 21 启动，健康检查 200，功能对", not wrong, "；".join(wrong), "runner")
    entry = next((r for r in stack.registry()["profiles"] if (r["profile"], r["version"]) == ("java-web", "21")), {})
    item.check("跑在登记表里 Java 21 的运行镜像上", dock.container(direct.container)["Image"] == entry.get("run_image"), str(entry.get("run_image"))[:24], "runner")


def body(item: Item) -> None:
    if env("ACCEPT_INSTALLED") != "1":
        raise Skip(f"要在 arm64、amd64 两台机器上各装一遍离线包，这里（{dock.server_arch()}）没有装；办法在 README")
    item.part(images)
    item.part(known)
    item.part(java21)


main("A15", "arm64、amd64 各装一遍离线包", "都能用", body)
