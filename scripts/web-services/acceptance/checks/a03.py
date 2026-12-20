#!/usr/bin/env python3
"""A3 真实 Java 服务，默认 1 核 512 MB。

需求方的服务不在仓库里，用环境变量给：
  ACCEPT_REAL_JAVA         项目目录（带 pom.xml）。依赖在里面的 maven-repo/，或者由预置依赖卷给
                           （acceptlib/preset.py；不够的用 ACCEPT_PRESET_MAVEN 补）
  ACCEPT_REAL_JAVA_JAR     或者一个现成的 jar（只验启动，不验构建）
  ACCEPT_REAL_JAVA_HEALTH  健康检查的路径，默认 /health
  ACCEPT_REAL_JAVA_CHECK   功能检查，逗号分隔的 GET 路径，都应当是 200
  ACCEPT_REAL_JAVA_CALLS   功能检查，JSON 数组：{"method", "path", "body", "expect": 应当有的字, "refuse": 不该有的字}
  ACCEPT_REAL_JAVA_ENV     要给的环境变量，逗号分隔的 名字=值
"""
import json
import time

from common import *
from acceptlib import preset


def settings() -> dict:
    return {"health": env("ACCEPT_REAL_JAVA_HEALTH", "/health"), "check": [p for p in env("ACCEPT_REAL_JAVA_CHECK").split(",") if p], "calls": json.loads(env("ACCEPT_REAL_JAVA_CALLS", "[]")),
            "env": [dict(zip(("name", "value"), pair.split("=", 1))) for pair in env("ACCEPT_REAL_JAVA_ENV").split(",") if "=" in pair]}


def works(item: Item, url: str, given: dict, layer: str) -> None:
    """What the person who wants it says it should do."""
    fetch = fetcher(url, timeout=90)
    for path in given["check"]:
        status, text = fetch(path)
        item.check(f"功能：GET {path}", status == 200, f"{status} {text[:120]}" if status != 200 else "", layer)
    for call in given["calls"]:
        status, text = fetch(call["path"], call.get("method", "POST"), call.get("body", ""))
        ok = status == 200 and call.get("expect", "") in text and not (call.get("refuse") and call["refuse"] in text)
        item.check(f"功能：{call.get('method', 'POST')} {call['path']}" + (f"（{call['name']}）" if call.get("name") else ""), ok, f"{status} {text[:160]}" if not ok else "", layer)
    if not given["check"] and not given["calls"]:
        item.skip("功能正常", "没给要检查的（ACCEPT_REAL_JAVA_CHECK、ACCEPT_REAL_JAVA_CALLS）", layer)


def body(item: Item) -> None:
    folder, jar = env("ACCEPT_REAL_JAVA"), env("ACCEPT_REAL_JAVA_JAR")
    if not folder and not jar:
        raise Skip("没给需求方的真实 Java 服务（环境变量 ACCEPT_REAL_JAVA 或 ACCEPT_REAL_JAVA_JAR）")
    identity = scope(item, "a03")
    why = builds.why_not(identity, "build", "artifact-launch", profile="java-web", version="17")
    item.need("能构建、能从构建结果启动 Java 17", not why, why, "runner")
    runtime, no_loopback = loopback_runtime(identity)
    item.need("新的网络布局可用（它要连自己）", not no_loopback, no_loopback, "runner")
    given = settings()
    if folder:
        project = Tree.read(Path(folder), skip={".git", "target", "node_modules", ".idea"})
        carried = any(p.startswith("maven-repo/") for p in project.files)
        if not carried:
            preset.use(item, stack.core)
        steps = [{"toolchain": "java", "argv": ["mvn", "-B", *(["-o", "-Dmaven.repo.local=maven-repo"] if carried else []), "-DskipTests", "package"]}]
        artifact = {"include": ["target/*.jar"], "entry": "target/*.jar"}
    else:
        project = Tree().write("app.jar", Path(jar).read_bytes())
        steps, artifact = [{"toolchain": "java", "argv": ["mvn", "-v"]}], {"include": ["app.jar"], "entry": "app.jar"}
    outcome = builds.run(identity, project, steps=steps, artifact=artifact, profile="java-web", version="17")
    item.need("构建成功，代码没有改" if folder else "收下现成的 jar", outcome.ok, f"{len(project.files)} 个文件，{outcome.seconds:.0f} 秒" if outcome.ok else outcome.why(), "runner")
    spec = {"name": "real-java", "project_root": "source", "profile": "java-web", "version": "17", "start_argv": ["java", "-jar", "{{ARTIFACT}}"], "health_path": given["health"],
            "artifact": artifact, "build": steps, "env": given["env"]}
    # Only what the defaults give: one CPU, 512 MB, the registry's own number of processes.
    direct = Direct(identity, {k: v for k, v in spec.items() if v}, runtime={**runtime, "cpus": 1, "memory_mib": 512}, artifact=outcome.reference())
    item.cleanup(direct.remove)
    started = time.monotonic()
    direct.start()
    url = direct.publish(60)
    took = time.monotonic() - started
    item.check("60 秒内起来", took <= 60, f"{took:.1f} 秒", "runner")
    works(item, url, given, "runner")
    row = dock.container(direct.container)
    item.check("给的就是 1 核 512 MB，没有被内存上限杀过", (row["HostConfig"]["NanoCpus"], row["HostConfig"]["Memory"] >> 20) == (10 ** 9, 512) and not direct.inspect().get("exit_reason"), f"{row['HostConfig']['NanoCpus'] / 1e9:g} 核 {row['HostConfig']['Memory'] >> 20} MB", "runner")


if __name__ == "__main__":
    main("A3", "真实 Java 服务，默认 1 核 512MB", "60 秒内起来，功能正常，代码不改", body)
