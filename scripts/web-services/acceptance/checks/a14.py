#!/usr/bin/env python3
"""A14 同样的源码再构建。"""
from common import *
from acceptlib import hosted, offline


def on_the_runner(item: Item) -> None:
    """runner 上再构建一遍"""
    identity = scope(item, "a14")
    why = builds.why_not(identity, "build", profile="go-web")
    item.need("能构建", not why, why, "runner")
    project = offline.project("go")
    first = builds.run(identity, project)
    item.need("第一次构建成功", first.ok, "" if first.ok else first.why(), "runner")
    second = builds.run(identity, project)
    item.check("同样的源码再构建：复用结果", second.ok and second.build.get("reused") is True, f"{second.state} reused={second.build.get('reused')}", "runner")
    item.check("结果是同一份", second.artifact.get("digest") == first.artifact.get("digest"), f"{first.artifact.get('digest', '')[:12]} 和 {second.artifact.get('digest', '')[:12]}", "runner")
    item.check("没有重新编译", second.seconds < max(3.0, first.seconds / 2), f"第一次 {first.seconds:.1f} 秒，第二次 {second.seconds:.1f} 秒", "runner")
    third = builds.run(identity, samples.second_version("go", project))
    item.check("改了一个字就重新构建", third.ok and not third.build.get("reused") and third.artifact.get("digest") != first.artifact.get("digest"), f"reused={third.build.get('reused')}", "runner")
    steps = [{"toolchain": "go", "argv": ["go", "build", "-trimpath", "-ldflags", "-s", "-o", "app", "."]}]
    fourth = builds.run(identity, project, steps=steps)
    item.check("改了构建步骤就重新构建", fourth.ok and not fourth.build.get("reused"), f"reused={fourth.build.get('reused')}", "runner")
    executable = project.copy().write("README.md", project.text("README.md"), executable=True)
    sixth = builds.run(identity, executable)
    item.check("只有一个文件变成可执行的，也重新构建", sixth.ok and not sixth.build.get("reused"), f"reused={sixth.build.get('reused')}" if sixth.ok else sixth.why(), "runner")
    other = scope(item, "a14", owner="a14-other")
    fifth = builds.run(other, project)
    item.check("另一个人的同样的源码不复用我的结果", fifth.ok and not fifth.build.get("reused"), f"reused={fifth.build.get('reused')}", "runner")
    direct, url = start_built(item, identity, project, second)
    item.check("复用的结果能启动", fetcher(url)("/health")[0] == 200, "", "runner")


def by_the_host(item: Item) -> None:
    """主进程：同样的源码再换一次"""
    host_builds(item, "a14")
    service, project = standing_service(item, "a14-go"), offline.project("go")
    first = service.deploy(project)
    item.need("第一次换上", first["state"] == "succeeded", "" if first["state"] == "succeeded" else hosted.why(first), "主进程")
    again = service.deploy(project)
    item.check("同样的源码再换：复用结果，没有重新构建", again["state"] == "succeeded" and again.get("reused") is True and again["result"]["digest"] == first["result"]["digest"], f"{again['state']} reused={again.get('reused')}", "主进程")
    marked = service.deploy(project.copy().write("README.md", project.text("README.md"), executable=True))
    item.check("只有一个文件变成可执行的：算另一份源码，重新构建", marked["state"] == "succeeded" and not marked.get("reused") and marked["source"]["digest"] != first["source"]["digest"],
               f"{marked['state']} reused={marked.get('reused')} 校验值 {'变了' if marked['source']['digest'] != first['source']['digest'] else '没变'}", "主进程")
    back = service.deploy(project)
    item.check("再改回去：还是原来那一份", back["state"] == "succeeded" and back.get("reused") is True and back["source"]["digest"] == first["source"]["digest"], f"{back['state']} reused={back.get('reused')}", "主进程")


def body(item: Item) -> None:
    item.part(on_the_runner)
    item.part(by_the_host)


main("A14", "同样的源码再构建", "复用产物，不重复构建", body)
