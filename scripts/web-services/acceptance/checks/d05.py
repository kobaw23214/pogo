#!/usr/bin/env python3
"""D5 需求 R7.6：小改动重新构建的时间。

Java 的目标是 30 秒，Go 是 15 秒，依赖已经缓存。每种量三遍，每遍改一行。量的是从提交换版到
新的结果备好（还没停旧的）用了多久：取源码、上传、编译、收结果都在里面。
另给 ACCEPT_REAL_JAVA 的话，需求方的真实 Java 服务也量（改一个文件末尾的一行注释）。
"""
import datetime
import os

from common import *
from acceptlib import hosted, offline, proxy

TARGETS = {"go": 15, "java": 30}
TIMES = 3


def moment(text: str) -> float:
    return datetime.datetime.fromisoformat(text.replace("Z", "+00:00")).timestamp()


def ready_after(run: dict) -> tuple[float, str]:
    """Seconds from the order to the result being ready, and how long each step took."""
    steps = run["steps"]
    last = next((s for s in steps if s["kind"] == "start"), steps[-1])
    took = moment(last.get("started_at") or last["finished_at"]) - moment(run["created_at"])
    parts = [f"{s['name'].split()[0] if s['kind'] != 'source' else '取源码'} {moment(s['finished_at']) - moment(s['started_at']):.1f}" for s in steps if s["kind"] != "start" and s.get("finished_at")]
    return took, "、".join(parts)


def measure(item: Item, title: str, service: hosted.Service, versions: list, target: int, seconds: float = 900, **more) -> None:
    first = service.deploy(versions[0], wait=seconds, **more)
    item.need(f"{title}：第一版构建、启动", first["state"] == "succeeded", hosted.why(first) if first["state"] != "succeeded" else f"{ready_after(first)[0]:.1f} 秒（{ready_after(first)[1]}）", "主进程")
    took = []
    for number, project in enumerate(versions[1:], 1):
        run = service.deploy(project, wait=seconds, **more)
        item.need(f"{title}：第 {number} 遍小改动，换上了", run["state"] == "succeeded" and not run.get("reused"), hosted.why(run) if run["state"] != "succeeded" else "" if not run.get("reused") else "没有重新构建，用了以前的结果", "主进程")
        spent, parts = ready_after(run)
        took.append(spent)
        print(f"        第 {number} 遍 {spent:.1f} 秒（{parts}）")
    load = "、".join(f"{x:.0f}" for x in os.getloadavg())
    item.check(f"{title}：小改动重新构建 {target} 秒以内，{len(took)} 遍", max(took) <= target, "、".join(f"{t:.1f}" for t in took) + f" 秒（机器负载 {load}）", "主进程")


def sample(item: Item, name: str) -> None:
    """样例：依赖已经缓存，改一行"""
    service = standing_service(item, f"d05-{name}")
    base = samples.tree(name) if not proxy.why_not(core()) and env("ACCEPT_REPOSITORIES") != "none" else offline.project(name)
    file, old, new = samples._VERSION[name]
    versions = [base] + [base.copy().replace(file, old, new.replace("2", str(n))) for n in range(2, 2 + TIMES)]
    measure(item, samples.TITLE[name], service, versions, TARGETS[name])


def real(item: Item) -> None:
    """需求方的真实 Java 服务"""
    from a03 import settings
    folder = env("ACCEPT_REAL_JAVA")
    if not folder:
        raise Skip("没给需求方的真实 Java 服务（环境变量 ACCEPT_REAL_JAVA）")
    given = settings()
    base = Tree.read(Path(folder), skip={".git", "target", "node_modules", ".idea"})
    sources = sorted((p for p in base.files if p.endswith(".java") and "/test/" not in p), key=lambda p: -len(base.files[p][0]))
    item.need("项目里有 Java 源码", bool(sources), "" if sources else "一个 .java 都没有", "主进程")
    versions = [base] + [base.copy().write(sources[0], base.text(sources[0]) + f"\n// 小改动 {n}\n") for n in range(1, TIMES + 1)]
    manifest = {"schema": 1, "name": "real-java", "profile": "java-web", "version": "17", "build": [{"toolchain": "java", "argv": ["mvn", "-B", "-DskipTests", "package"]}],
                "artifact": {"include": ["target/*.jar"], "entry": "target/*.jar"}, "start": ["java", "-jar", "{{ARTIFACT}}"], "health": given["health"], "start_timeout_seconds": 120, "env": given["env"]}
    service = standing_service(item, "d05-real")
    measure(item, f"真实的 Java 服务（{len(base.files)} 个文件）", service, [samples.set_manifest(v, manifest) for v in versions], TARGETS["java"])


def body(item: Item) -> None:
    host_builds(item, "d05")
    if not proxy.why_not(core()) and env("ACCEPT_REPOSITORIES") != "none":
        proxy.use(item, "online", stack.core)
    for name in TARGETS:
        item.part(sample, name)
    item.part(real)
    if proxy.mode() == "online":
        proxy.keep()


if __name__ == "__main__":
    main("D5", "需求 R7.6：小改动重新构建的时间", "Java 30 秒以内，Go 15 秒以内", body)
