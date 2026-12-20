#!/usr/bin/env python3
"""B7 测试不过时提交。"""
from common import *
from acceptlib import hosted, offline, units
from b06 import proposed, ready


def says_which(item: Item, name: str) -> None:
    """主进程换版前跑测试：没过就不换，说得出哪个用例"""
    service, title = standing_service(item, f"b07-{name}"), samples.TITLE[name]
    project = offline.project(name)
    first = service.deploy(project, test=True)
    tests = first.get("tests") or {}
    item.need(f"{title}：第一版测试都过，换上了", first["state"] == "succeeded" and tests.get("passed", 0) > 0 and not tests.get("failed"), f"过 {tests.get('passed')} 没过 {tests.get('failed')}" if first["state"] == "succeeded" else hosted.why(first), "主进程")
    url, before = service.address(), service.container()
    change = samples.failing_test(name, project)
    with hosted.Watch(url) as watch:
        run = service.deploy(samples.second_version(name, change.tree), test=True)
    tests, code = run.get("tests") or {}, (run.get("error") or {}).get("code")
    failures = [f"{row.get('suite', '')} {row['name']}".strip() for row in tests.get("failures") or []]
    item.check(f"{title}：测试没过，错误码 TESTS_FAILED", run["state"] == "failed" and code == "TESTS_FAILED" and tests.get("failed") == 1, f"{run['state']} {code} 过 {tests.get('passed')} 没过 {tests.get('failed')}", "主进程")
    item.check(f"{title}：看得到是哪个用例、为什么", any(change.name in f for f in failures) and all(row.get("message") or row.get("detail") for row in tests.get("failures") or [{}]), "；".join(failures)[:200], "主进程")
    item.check(f"{title}：没有换，旧版一次也没断", service.container().get("Id") == before["Id"] and watch.seconds == 0 and '"version":"1"' in fetcher(url)("/api/info")[1].replace(" ", ""), f"断了 {watch.seconds:.1f} 秒", "主进程")


def by_the_host(item: Item) -> None:
    """主进程：测试没过"""
    host_builds(item, "b07")
    for name in samples.NAMES:
        item.part(says_which, name)


def in_the_product(item: Item) -> None:
    """Agent 提交的申请"""
    client = units.client(item, product(), "b07")
    unit = ready(item, client, "b07-go")
    change = samples.failing_test("go", offline.project("go"))
    talk = client.conversation()
    gate, _ = proposed(item, client, unit, talk, change.tree, change.file, "改坏了一个测试")
    item.check("测试的回执里有没过的用例", change.name in "\n".join(talk.results()), "", "产品")
    listed = client.requests(unit)
    tests = (listed[0].get("tests") or {}) if listed else {}
    item.check("申请里看得到哪个用例没过、为什么", tests.get("failed") == 1 and [row["name"] for row in tests.get("failures") or []] == [change.name] and all(row.get("message") for row in tests["failures"]), str(tests)[:240], "产品")
    number = client.current_version(unit)
    talk.decide(gate["gate_id"], False)
    talk.wait(60)
    item.check("没有换版", client.current_version(unit) == number, "", "产品")


def body(item: Item) -> None:
    item.part(by_the_host)
    item.part(in_the_product)


main("B7", "测试不过时提交", "申请里看得到哪个用例没过", body)
