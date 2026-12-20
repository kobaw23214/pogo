#!/usr/bin/env python3
"""B8 两个对话基于同一版改，先后提交。"""
from common import *
from acceptlib import offline, units
from b06 import proposed, ready


def in_conversations(item: Item) -> None:
    """两个对话里的 Agent 先后提交"""
    client = units.client(item, product(), "b08")
    unit = ready(item, client, "b08-go")
    folder = units.folder_of(client, unit)
    project = offline.project("go")
    first, second = client.conversation(), client.conversation()
    second.send([units.tool_step("checkout", unit)])
    second.wait(60)
    item.need("第二个对话先取出了同一版", bool(second.results()), str(second.results())[:160], "产品")
    gate, _ = proposed(item, client, unit, first, samples.second_version("go", project), "main.go", "第一个对话改的")
    first.decide(gate["gate_id"], True)
    first.wait(300)
    client.wait_settled(unit, 300)
    number = client.current_version(unit)
    other = project.copy().replace("README.md", "# 便签（Go）", "# 便签（Go，第二个对话改的）")
    second.send([{"tool": "write", "args": {"path": f"{folder}/README.md", "content": other.text("README.md")}}, units.tool_step("build", unit, project_root=folder),
                 units.tool_step("propose", unit, project_root=folder, message="第二个对话改的")])
    second.wait(300)
    results = second.results()
    said = results[-1] if results else ""
    item.check("后提交的被拒，没有停在确认上", second.gate() is None and len(results) == 3 and "VERSION_STALE" in said, f"工具结果 {len(results)} 个，{' '.join(said.split())[:80]}", "产品")
    item.check("提示这期间改了哪些文件", "main.go" in said, " ".join(said.split())[:200], "产品")
    item.check("没有换版", client.current_version(unit) == number, f"第 {client.current_version(unit)} 版", "产品")


def in_the_panel(item: Item) -> None:
    """面板里、服务包里基于同一版先后改"""
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "b08p")
    project = samples.tree("go")
    unit = client.import_project(project, name="b08-panel", start=False)
    package = units.unzip(client.export(unit, "source"))
    first = client.edit(unit, 1, "先存的", {"main.go": samples.second_version("go", project).text("main.go")})
    item.need("先存的一版存下了", first["number"] == 2 and first["base"] == 1, f"第 {first['number']} 版，基于第 {first['base']} 版", "产品")
    changed = project.replace("README.md", "# 便签（Go）", "# 便签（Go，后改的）").text("README.md")
    try:
        client.edit(unit, 1, "后存的", {"README.md": changed})
        item.check("基于老的一版后存的：拒绝", False, "存下了", "产品")
    except Failed as error:
        item.check("基于老的一版后存的：拒绝，说明最新是第几版、期间改了哪些文件", error.status == 409 and error.code == "VERSION_STALE" and error.details.get("latest") == 2 and "main.go" in str(error.details.get("changed")), f"{error.code} {error.details}"[:200], "产品")
    item.check("没有多出一版", [v["number"] for v in client.versions(unit)] == [2, 1], str([v["number"] for v in client.versions(unit)]), "产品")
    checked = client.check_project(package.copy().write("README.md", changed))
    item.check("拿老的一版导出的包改了再导入：认作更新，说明基于第几版、落下了哪些文件、有没有撞上", (checked["mode"], checked["base"], checked["latest"]) == ("update", 1, 2) and checked["behind"] == ["main.go"] and checked["conflicts"] == [],
               f"{checked['mode']} 基于 {checked['base']} 最新 {checked['latest']} 落下 {checked['behind']} 撞上 {checked['conflicts']}", "产品")
    client.discard(checked)
    clash = client.check_project(package.copy().write("main.go", package.text("main.go") + "\n// 别处改的\n"))
    item.check("两边改了同一个文件：列为撞上", clash["conflicts"] == ["main.go"], str(clash["conflicts"]), "产品")
    client.discard(clash)


def body(item: Item) -> None:
    item.part(in_the_panel)
    item.part(in_conversations)


main("B8", "两个对话基于同一版改，先后提交", "后一个被拒，提示期间改了什么", body)
