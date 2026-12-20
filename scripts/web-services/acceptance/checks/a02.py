#!/usr/bin/env python3
"""A2 断网，用预置依赖再构建一遍。"""
import json

from common import *
from acceptlib import offline, preset, proxy, units

PAGE = "/api/web-services/dependencies"


def on_the_runner(item: Item) -> None:
    """runner 上断网构建"""
    identity = scope(item, "a02")
    why = builds.why_not(identity, "build", "artifact-launch")
    item.need("能构建、能从构建结果启动", not why, why, "runner")
    runtime, no_loopback = loopback_runtime(identity)
    for name in samples.NAMES:
        project = offline.project(name)
        manifest = samples.manifest(project)
        missing = builds.why_not(identity, "build", "artifact-launch", profile=manifest["profile"], version=manifest["version"])
        if missing:
            item.check(f"{samples.TITLE[name]}：断网构建、启动", False, missing, "runner")
            continue
        try:
            outcome = builds.run(identity, project)
            if not item.check(f"{samples.TITLE[name]}：依赖在项目里，断网构建成功", outcome.ok, "" if outcome.ok else outcome.why(), "runner"):
                continue
            direct, url = start_built(item, identity, project, outcome, runtime=runtime)
            wrong = samples.check_running(fetcher(url), name, loopback=not no_loopback)
            item.check(f"{samples.TITLE[name]}：启动，健康检查 200", not wrong, "；".join(wrong), "runner")
            if manifest["profile"] == "java-web" and not report.STUB:
                item.check(f"{samples.TITLE[name]}：默认的临时目录 /data/.tmp 建好了、能执行、JVM 用上了", *java_temporary(direct), "runner")
            direct.remove()
        except Failed as error:
            item.check(f"{samples.TITLE[name]}：断网构建、启动", False, str(error), "runner")


def in_the_product(item: Item) -> None:
    """导入带依赖的服务包"""
    client = units.client(item, product(), "a02")
    for name in samples.NAMES:
        project = offline.project(name)
        unit = client.import_project(project, name=f"a02-{name}", start=True)
        running = client.wait_running(unit, samples.manifest(project)["start_timeout_seconds"] + 600)
        item.check(f"{samples.TITLE[name]}：导入、构建、启动", running.ok, running.why, "产品")


def java_temporary(direct: Direct) -> tuple[bool, str]:
    """Where Java's registry default sends temporary files: there, of the service's own, executable, and used."""
    text = dock.run("exec", "-u", "1000:1000", direct.container, "/usr/bin/python3", "-I", "-c",
                    "import json, os, shutil, subprocess\n"
                    "env = [open(f'/proc/{p}/environ').read() for p in os.listdir('/proc') if p.isdigit() and os.stat(f'/proc/{p}').st_uid == 1000 and 'java' in open(f'/proc/{p}/cmdline').read()]\n"
                    "made = os.listdir('/data/.tmp'); shutil.copy('/bin/true', '/data/.tmp/accept-try')\n"
                    "ran = subprocess.call(['/data/.tmp/accept-try']); os.remove('/data/.tmp/accept-try')\n"
                    "print(json.dumps({'asked': any('-Djava.io.tmpdir=/data/.tmp' in e for e in env), 'made': made, 'ran': ran}))", check=False)
    try:
        seen = json.loads(text.stdout)
    except ValueError:
        return False, text.stderr.decode(errors="replace")[-200:]
    return seen["asked"] and bool(seen["made"]) and seen["ran"] == 0, f"JVM 的参数里{'有' if seen['asked'] else '没有'}，里面有 {len(seen['made'])} 样东西，{'能' if seen['ran'] == 0 else '不能'}执行"


def given_by_the_administrator(item: Item) -> None:
    """管理员给的只读 Maven 仓库卷：项目原样，断网构建"""
    if report.STUB:
        raise Skip("替身没有这一段")
    for name in samples.NAMES:
        if preset.why_not(samples.LANGUAGE[name], core().features["runner_flags"]) or name == "mixed":
            continue  # the volume is for Maven; the other languages' dependencies come with the proxy's cache
        preset.use(item, stack.core)
        identity, project = scope(item, "a02p"), samples.tree(name)
        outcome = builds.run(identity, project)
        if not item.check(f"{samples.TITLE[name]}：依赖在只读的 Maven 仓库卷里，项目原样，断网构建成功", outcome.ok, "" if outcome.ok else outcome.why(), "runner"):
            continue
        direct, url = start_built(item, identity, project, outcome)
        wrong = samples.check_running(fetcher(url), name)
        item.check(f"{samples.TITLE[name]}：启动，健康检查 200", not wrong, "；".join(wrong), "runner")
        direct.remove()
        probe = fixture("probe").write("marker.txt", "accept-preset\n").write("needles.json", '{"digests": {}}')
        looked = builds.run(identity, probe, steps=[{"toolchain": "go", "argv": ["go", "run", ".", *words]} for words in (("creds", "needles.json"), ("plant", "marker.txt"))], artifact={"include": ["marker.txt"]}, profile="go-web", version="1.26")
        mounts = [m.split()[0] for m in probing.parse(looked.logs(0), "ACCEPT-CREDS")["mounts"]] if looked.ok else []
        planted = [line for line in looked.logs(1).splitlines() if "ACCEPT-PLANT" in line] if looked.ok else []
        item.check("构建读得到、改不了管理员给的依赖", "/deps" in mounts and bool(planted) and not any('"/deps' in line for line in planted), "；".join(planted)[:200] if looked.ok else looked.why(), "runner")


def carried_over(item: Item) -> None:
    """依赖代理的缓存：在能上网的机器导出，到断网的机器导入，项目原样"""
    if report.STUB:
        raise Skip("替身没有这一段")
    why = proxy.why_not(core())
    item.need("有依赖代理", not why, why, "代理")
    admin = units.Client(product(), "admin", "a02c")
    item.cleanup(admin.cleanup)
    headers = {"Authorization": "Bearer " + admin.stack.tokens["accounts"]["admin"]}
    proxy.use(item, "online", stack.core, stack.product)
    if not proxy.state()["cache"]["entries"]:
        raise Skip("还没有缓存可以带走：先跑 A1")
    status, archive, answered = wire.call("GET", admin.stack.origin + PAGE + "/cache/export", None, headers, 900)
    item.need("管理员导出缓存，得到一个 tar", status == 200 and answered.get("content-type", "").startswith("application/x-tar") and len(archive) > 1 << 20, f"{status} {answered.get('content-type')} {len(archive) / 1e6:.0f} MB", "产品")
    item.check("对照：能上网的那台，代理连得出去", leaves(), "", "探测", control=True)
    kept = proxy.state()["cache"]
    proxy.start(core(), "sealed", empty=True)
    sealed = proxy.state()
    item.check("断网的那台：代理连不出去，没有填仓库，缓存是空的", not leaves() and all(not r["url"] for r in sealed["repositories"]) and not sealed["cache"]["entries"], proxy.usage(sealed["cache"]), "代理")
    status, data, _ = wire.call("POST", admin.stack.origin + PAGE + "/cache/import", archive[: len(archive) // 2], {**headers, "Content-Type": "application/x-tar"}, 900)
    item.check("断了半截的包：拒绝，什么都不进来", status == 400 and not proxy.state()["cache"]["entries"], f"{status} {data[:120].decode(errors='replace')}", "产品")
    status, data, _ = wire.call("POST", admin.stack.origin + PAGE + "/cache/import", archive, {**headers, "Content-Type": "application/x-tar"}, 900)
    told, now = wire.decode(data), proxy.state()["cache"]
    item.need("管理员导入，条目一个不少", status == 200 and now["entries"] == kept["entries"] and told.get("added") == kept["entries"] and not told.get("kept"), f"{status} {told} {proxy.usage(now)}", "产品")
    identity, client = scope(item, "a02c"), units.client(item, product(), "a02c")
    runtime, no_loopback = loopback_runtime(identity)
    for name in samples.NAMES:
        project = samples.tree(name)
        outcome = builds.run(identity, project)
        if item.check(f"{samples.TITLE[name]}：项目原样，断网构建成功", outcome.ok, f"{outcome.seconds:.0f} 秒" if outcome.ok else outcome.why(), "runner"):
            direct, url = start_built(item, identity, project, outcome, runtime=runtime)
            wrong = samples.check_running(fetcher(url), name, loopback=not no_loopback)
            item.check(f"{samples.TITLE[name]}：启动，健康检查 200", not wrong, "；".join(wrong), "runner")
            direct.remove()
        unit = client.import_project(project, name=f"a02c-{name}", start=True)
        running = client.wait_running(unit, samples.manifest(project)["start_timeout_seconds"] + 600)
        wrong = samples.check_running(fetcher(client.address(unit)), name) if running.ok else [running.why]
        item.check(f"{samples.TITLE[name]}：导入、构建、启动，健康检查 200", not wrong, "；".join(wrong), "产品")
    missing = builds.run(identity, needs_more(samples.tree("go")))
    said = " ".join(missing.logs().split())
    item.check("要一个没带来的依赖：很快失败，说得出缺什么", missing.state == "failed" and missing.seconds < 60 and "pkg/errors" in said and "go.sum" not in said, f"{missing.seconds:.0f} 秒 {said[-200:]}", "runner")


def needs_more(project: Tree) -> Tree:
    """The Go sample with one more dependency, its sums in go.sum: only its files are not there."""
    project.write("go.mod", project.text("go.mod") + "\nrequire github.com/pkg/errors v0.9.1\n")
    project.write("go.sum", project.text("go.sum") + "github.com/pkg/errors v0.9.1 h1:FEBLx1zS214owpjy7qsBeixbURkuhQAwrK5UwLGTwt4=\ngithub.com/pkg/errors v0.9.1/go.mod h1:bwawxfHBFNV+L2hUp1rHADufV3IMtnDRdf1r5NINEl0=\n")
    return project.write("extra.go", 'package main\n\nimport _ "github.com/pkg/errors"\n')


def leaves() -> bool:
    """Whether anything outside can be reached from where the proxy is."""
    return proxy.beside("import socket; socket.create_connection(('223.5.5.5', 443), 4).close()").returncode == 0


def body(item: Item) -> None:
    item.part(on_the_runner)
    item.part(in_the_product)
    item.part(given_by_the_administrator)
    item.part(carried_over)


main("A2", "断网，用预置依赖再构建一遍", "都成功", body)
