#!/usr/bin/env python3
"""B1 zip 导入真实 Java 服务。真实的服务用 ACCEPT_REAL_JAVA 给（见 a03.py）。"""
from common import *
from acceptlib import offline, preset, units
from a03 import settings, works

EXPECTED = {"go": ("go-web", "1.26"), "java": ("java-web", "17"), "python": ("python-web", "3.11"), "node": ("node-web", "24"), "mixed": ("java-web", "17")}


def without_manifest(project: Tree) -> Tree:
    project = project.copy()
    project.files.pop("pogo-web.json", None)
    return project


def recognise(item: Item) -> None:
    """没有清单时按文件认出类型"""
    client = units.client(item, product(), "b01")
    for name, (profile, version) in EXPECTED.items():
        title = samples.TITLE[name]
        try:
            checked = client.check_project(without_manifest(samples.tree(name)))
        except Failed as error:
            item.check(f"{title} 样例去掉清单，认得出是 {profile} {version}", False, str(error), "产品")
            continue
        manifest = checked["manifest"]
        item.check(f"{title} 样例去掉清单，认得出是 {profile} {version}", (checked["profile"], checked["profile_version"]) == (profile, version) and checked["guessed"] is True, f"{checked['profile']} {checked['profile_version']} guessed={checked['guessed']}", "产品")
        item.check(f"{title}：拟的清单有构建、收什么、怎么启动，能在这里跑", bool(manifest.get("build") and manifest.get("artifact") and manifest.get("start")) and checked["runnable"] is True,
                   f"构建 {manifest.get('build')} 启动 {manifest.get('start')} {checked.get('run_problem') or ''}"[:200], "产品")
        tests = [" ".join(step["argv"]) for step in manifest.get("test") or []]
        if name == "go" and tests and not any("-json" in t for t in tests):
            item.note("Go 拟的测试步骤没有 -json：主进程只读 go test -json 的输出，这样的测试跑了也看不出哪个用例没过", "；".join(tests), "产品")
        if name in ("go", "java", "node", "mixed"):
            item.check(f"{title}：拟的清单有测试", bool(tests), "；".join(tests), "产品")
        client.discard(checked)
    nested = Tree().add(without_manifest(samples.tree("java")), "backend").write("README.md", "# 外面一层\n")
    try:
        checked = client.check_project(nested)
        steps = checked["manifest"].get("build") or [{}]
        item.check("项目在下一层目录里也认得出，构建在那一层里跑", checked["profile"] == "java-web" and all(s.get("workdir") == "backend" for s in steps), f"{checked['profile']} {steps}"[:160], "产品")
        client.discard(checked)
    except Failed as error:
        item.check("项目在下一层目录里也认得出，构建在那一层里跑", False, str(error), "产品")
    wrapped = Tree().add(samples.tree("go"), "sample-go-main")
    checked = client.check_project(wrapped)
    item.check("整个文件夹打成的 zip（外面多一层）：那一层去掉，里面的清单照认", checked["root"] == "sample-go-main" and checked["guessed"] is False and checked["profile"] == "go-web", f"root={checked['root']} {checked['profile']}", "产品")
    client.discard(checked)
    checked = client.check_project(samples.tree("go"), form=True)
    item.check("用网页表单传上来也行", checked["profile"] == "go-web" and checked["guessed"] is False, checked["profile"], "产品")
    client.discard(checked)
    try:
        client.check_project(Tree().write("notes.txt", "just notes\n"))
        item.check("认不出是什么的包：拒绝，说明找过哪些文件", False, "收下了", "产品")
    except Failed as error:
        item.check("认不出是什么的包：拒绝，说明找过哪些文件", error.status == 422 and "pom.xml" in error.message, error.message[:160], "产品")


def stand_in(item: Item) -> None:
    """用 Java 样例代替：导入、构建、启动"""
    client = units.client(item, product(), "b01")
    project = offline.project("java")
    unit = client.import_project(project, name="b01-java", start=True)
    running = client.wait_running(unit, 900)
    item.need("Java 样例（带清单，依赖在里面）导入后构建、启动成功", running.ok, running.why, "产品")
    wrong = samples.check_running(fetcher(client.address(unit)), "java")
    item.check("功能正常", not wrong, "；".join(wrong), "产品")


def drafted(item: Item) -> None:
    """没有清单的 Java 样例：照拟的清单构建、启动"""
    if report.STUB:
        raise Skip("替身没有这一段")
    why = preset.why_not("java")
    if why:
        raise Skip(why)
    preset.use(item, product)
    client = units.client(item, product(), "b01d")
    checked = client.check_project(without_manifest(samples.tree("java")))
    item.need("识别出 Java", checked["profile"] == "java-web" and checked["guessed"] is True, checked["profile"], "产品")
    made = client.confirm(checked, "new", "b01-drafted", True, "/health")
    client.units.append(made["id"])
    running = client.wait_running(made["id"], 900)
    item.need("照拟的清单构建、启动成功（只填了健康检查的路径）", running.ok, running.why, "产品")
    wrong = samples.check_running(fetcher(client.address(made["id"])), "java", mode="")
    item.check("功能正常", not wrong, "；".join(wrong), "产品")


def the_real_one(item: Item) -> None:
    """真实的 Java 服务：导入、构建、启动"""
    folder = env("ACCEPT_REAL_JAVA")
    if not folder:
        raise Skip("没给需求方的真实 Java 服务（环境变量 ACCEPT_REAL_JAVA）")
    client = units.client(item, product(), "b01")
    project = Tree.read(Path(folder), skip={".git", "target", "node_modules", ".idea"})
    project.files.pop("pogo-web.json", None)
    if not any(p.startswith("maven-repo/") for p in project.files):
        why = preset.why_not("java")
        item.need("构建要的依赖有地方来（项目里的 maven-repo/，或者管理员给的依赖卷）", not why, why, "产品")
        preset.use(item, product)
    checked = client.check_project(project)
    item.check("识别出 Java", checked["profile"] == "java-web", checked["profile"], "产品")
    made = client.confirm(checked, "new", "b01-real", True, env("ACCEPT_REAL_JAVA_HEALTH", "/health"))
    client.units.append(made["id"])
    if env("ACCEPT_REAL_JAVA_ENV"):
        client.configure(made["id"], {"env": dict(pair.split("=", 1) for pair in env("ACCEPT_REAL_JAVA_ENV").split(",") if "=" in pair)})
    running = client.wait_running(made["id"], 900)
    item.need("构建、启动成功", running.ok, running.why, "产品")
    works(item, client.address(made["id"]), settings(), "产品")


def body(item: Item) -> None:
    for part in (recognise, stand_in, drafted, the_real_one):
        item.part(part)


main("B1", "zip 导入真实 Java 服务", "识别出 Java，构建启动成功", body)
