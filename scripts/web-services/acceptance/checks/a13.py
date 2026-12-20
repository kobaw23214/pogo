#!/usr/bin/env python3
"""A13 设一个密钥，程序把它打到日志。"""
import base64
import hashlib
import json
import secrets as random_secrets

from common import *
from acceptlib import units

NAME = "ACCEPT_SECRET"
SPEC = {"name": "logsecret", "project_root": "logsecret", "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/health"}


def spelled(value: str) -> list[bytes]:
    """The value and the ways a program or a file would commonly write it down."""
    return [value.encode(), json.dumps(value).strip('"').encode(), base64.b64encode(value.encode()), value.encode().hex().encode()]


def holds(data: bytes, value: str) -> bool:
    return any(form in data for form in spelled(value))


def search_volume(volume: str, value: str) -> list[str]:
    """Files of a volume that hold the value. Read as root, by a container of the suite's own."""
    program = ("import os, sys\nneedles = [bytes.fromhex(n) for n in sys.stdin.read().split()]\n"
               "for folder, _, names in os.walk('/v'):\n"
               "    for name in names:\n"
               "        path = os.path.join(folder, name)\n"
               "        try:\n"
               "            if os.path.islink(path) or not os.path.isfile(path): continue\n"
               "            data = open(path, 'rb').read(64 << 20)\n"
               "        except OSError: continue\n"
               "        if any(n in data for n in needles): print(os.path.relpath(path, '/v'))\n")
    text = dock.run("run", "--rm", "-i", "--name", PREFIX + "search", "--network", "none", "--user", "0:0", "--cap-drop", "ALL", "--cap-add", "DAC_READ_SEARCH", "--cap-add", "DAC_OVERRIDE",
                    "--mount", f"type=volume,src={volume},dst=/v,volume-nocopy,readonly", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-I", "-c", program,
                    data="\n".join(form.hex() for form in spelled(value)).encode()).stdout
    return text.decode().split("\n")[:-1]


def on_the_runner(item: Item) -> None:
    """runner 启动时注入"""
    identity = scope(item, "a13")
    why = builds.why_not(identity, "secrets-file")
    item.need("runner 能在启动时注入密钥", not why, why, "runner")
    value = "accept-" + random_secrets.token_urlsafe(24)
    direct = Direct(identity, {**SPEC, "secrets": [NAME], "env": [{"name": "APP_MODE", "value": "demo"}]}, runtime=loopback_runtime(identity)[0],
                    archive=fixture("logsecret").tar(root=False), secrets={NAME: value})
    item.cleanup(direct.remove)
    direct.start()
    url = direct.publish()
    got = json.loads(fetcher(url)("/present")[1])
    item.check("程序收到了密钥", got.get("set") and got.get("sha256") == hashlib.sha256(value.encode()).hexdigest(), str(got.get("set")), "runner")
    fetcher(url)("/again")
    dock.wait_for(lambda: direct.logs().count("end of the careless part") >= 2, 10)
    log = direct.logs()
    item.check("程序确实写了日志（两遍）", log.count("end of the careless part") == 2, log[-200:] if log.count("end of the careless part") != 2 else "", "runner")
    item.check("取日志时密钥被遮住（整行、JSON、一行两次、地址里、分两次写）", value not in log, "日志里还有原文" if value in log else "", "runner")
    item.check("对照：Docker 自己的日志里是原文（程序真的打了）", value in dock.logs(direct.container, 400), "", "探测", control=True)
    half = value[: len(value) // 2]
    item.check("没有漏出半截", half not in log, "", "runner")
    row = json.dumps(dock.container(direct.container)).encode()
    item.check("容器的配置（环境、标签、命令）里搜不到", not holds(row, value), "", "runner")
    for label, volume in (("runner 的状态目录", identity.stack.vol("runner-state")), ("主进程的登记文件", identity.stack.vol("registry")), ("网关的目录", identity.stack.vol("admin")),
                          ("会话工作区", identity.stack.vol("workspaces")), ("服务的代码目录", direct.container + "-work"), ("服务的数据目录", direct.data_volume)):
        found = search_volume(volume, value)
        item.check(f"{label}里搜不到", not found, "、".join(found[:3]), "runner")
    item.check("对照：控制卷里找得到（找的办法有效）", bool(search_volume(direct.container + "-ctl", value)), "", "探测", control=True)
    readable = dock.run("exec", "-u", "1000:1000", direct.container, "/usr/bin/python3", "-I", "-c",
                        "import os\nfor f, _, names in os.walk('/run/pogo-control'):\n"
                        "    for n in names:\n"
                        "        try: print(os.path.join(f, n), len(open(os.path.join(f, n), 'rb').read()) if 'secret' in n else 'ok')\n"
                        "        except OSError as e: print(os.path.join(f, n), 'denied')", check=False).stdout.decode()
    leaked = [line for line in readable.splitlines() if "secret" in line and "denied" not in line]
    item.check("控制目录里放密钥的文件，服务自己的用户读不了", not leaked, "；".join(leaked) or readable.strip().replace("\n", "；")[:160], "runner")
    direct.stop()
    stopped = direct.logs()
    item.check("停了以后取日志，仍然是遮住的", value not in stopped and "careless" in stopped, "原文出现了" if value in stopped else "", "runner")
    found = search_volume(identity.stack.vol("runner-state"), value)
    item.check("停了以后存下来的日志文件里搜不到", not found, "、".join(found[:3]), "runner")


def in_the_product(item: Item) -> None:
    """在配置里填，面板、工具回执、服务包里都看不到"""
    client = units.client(item, product(), "a13")
    value = "accept-" + random_secrets.token_urlsafe(24)
    project = fixture("logsecret")
    samples.set_manifest(project, {"schema": 1, "name": "logsecret", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health",
                                   "env": [{"name": NAME, "secret": True}]})
    unit = client.import_project(project, name="a13", start=False)
    named = next((s for s in client.config(unit)["secrets"] if s["name"] == NAME), {})
    item.check("清单里声明的密钥列得出来，写明还没有值", named.get("declared") is True and not named.get("set"), str(named), "产品")
    set_ = client.set_secret(unit, NAME, value)
    item.check("设密钥的回答里没有值", set_.get("set") is True and not holds(json.dumps(set_, ensure_ascii=False).encode(), value), str(set_)[:160], "产品")
    client.action(unit, "start")
    running = client.wait_running(unit, 300)
    item.need("起来了", running.ok, running.why, "产品")
    url = client.address(unit)
    got = json.loads(fetcher(url)("/present")[1])
    item.check("程序收到了密钥", got.get("sha256") == hashlib.sha256(value.encode()).hexdigest(), str(got.get("set")), "产品")
    fetcher(url)("/again")
    dock.wait_for(lambda: client.logs(unit).count("end of the careless part") >= 2, 15)
    log = client.logs(unit)
    item.check("日志页里遮住了（整行、JSON、一行两次、地址里、分两次写），没有漏半截", log.count("end of the careless part") == 2 and value not in log and value[: len(value) // 2] not in log, log[-160:] if value in log else "", "产品")
    container = client.container(unit)["Name"].lstrip("/")
    item.check("对照：Docker 自己的日志里是原文（程序真的打了）", value in dock.logs(container, 400), "", "探测", control=True)
    for label, path in (("配置", "/config"), ("详情", ""), ("版本", "/versions"), ("这一版", "/versions/1"), ("这一版的文件", "/versions/1/files"), ("用量", "/usage"), ("上一次启动的日志", "/logs?start=previous")):
        status, content = client.api("GET", f"/api/web-units/{unit}{path}")
        item.check(f"{label}里搜不到", status == 200 and not holds(json.dumps(content, ensure_ascii=False).encode(), value), str(status), "产品")
    item.check("列表里搜不到", not holds(json.dumps(client.list(), ensure_ascii=False).encode(), value), "", "产品")
    item.check("导出的源码包里搜不到", not holds(units.unzipped(client.export(unit, "source")), value), "", "产品")
    stack_ = client.stack
    for label, volume in (("账号的家目录（对话、单元的存储）", stack_.vol("home")), ("主进程的登记文件", stack_.vol("registry")), ("runner 的状态目录", stack_.vol("runner-state")), ("网关的目录", stack_.vol("admin")),
                          ("服务的代码目录", container + "-work"), ("服务的数据目录", next(m["Name"] for m in client.container(unit)["Mounts"] if m["Destination"] == "/data"))):
        found = search_volume(volume, value)
        item.check(f"{label}里搜不到", not found, "、".join(found[:3]), "产品")
    for name in (stack_.host, stack_.runner, stack_.gateway):
        item.check(f"{name.replace(stack_.p, '')} 的日志里搜不到", not holds(dock.logs(name, 4000).encode(), value), "", "产品")
    item.check("对照：控制卷里找得到（找的办法有效）", bool(search_volume(container + "-ctl", value)), "", "探测", control=True)
    written = project.copy().write("notes.txt", f"token = {value}\n")
    number = client.new_version(unit, written, "把值写进了源码")
    try:
        client.export(unit, "source", number)
        item.check("密钥的值写进了源码：导出被拒", False, "导出来了", "产品")
    except Failed as error:
        item.check("密钥的值写进了源码：导出被拒，说是哪个文件、哪个密钥，不说值", "notes.txt" in error.message and NAME in error.message and value not in error.message, error.message[:200], "产品")
    new = "accept-" + random_secrets.token_urlsafe(24)
    changed = client.set_secret(unit, NAME, new)
    item.check("换了值：说明要重启才生效，程序还是原来的", changed.get("restart_required") is True and json.loads(fetcher(url)("/present")[1]).get("sha256") == hashlib.sha256(value.encode()).hexdigest(), str(changed)[:160], "产品")
    client.action(unit, "restart")
    running = client.wait_running(unit, 120)
    item.check("重启以后是新的值", running.ok and json.loads(fetcher(url)("/present")[1]).get("sha256") == hashlib.sha256(new.encode()).hexdigest(), running.why, "产品")
    removed = client.ask("DELETE", f"/api/web-units/{unit}/secrets/{NAME}")
    item.check("能删掉值", not removed.get("set"), str(removed)[:120], "产品")


def in_a_conversation(item: Item) -> None:
    """对话里的工具回执、记录里看不到"""
    client = units.client(item, product(), "a13c")
    value = "accept-" + random_secrets.token_urlsafe(24)
    project = samples.set_manifest(fixture("logsecret"), {"schema": 1, "name": "logsecret", "profile": "python-web", "version": "3.11", "start": ["python3", "app.py"], "health": "/health", "env": [{"name": NAME, "secret": True}]})
    unit = client.import_project(project, name="a13c", start=False)
    client.set_secret(unit, NAME, value)
    client.action(unit, "start")
    running = client.wait_running(unit, 300)
    item.need("起来了", running.ok, running.why, "产品")
    fetcher(client.address(unit))("/present")
    fetcher(client.address(unit))("/again")
    dock.wait_for(lambda: client.logs(unit).count("end of the careless part") >= 2, 15)
    talk, folder, said = client.conversation(), units.folder_of(client, unit), {}

    def use(action: str, **more) -> str:
        talk.send([{"tool": "web_service", "args": {"action": action, **more}}])
        talk.wait(180)
        said[action] = "\n".join(talk.results())
        return said[action]

    use("list")
    item.check("对话里的 Agent 看得到这个服务", unit in said["list"], said["list"][:160], "工具")
    use("checkout", operation_id="a13-checkout", service_id=unit)
    use("build", operation_id="a13-build", service_id=unit, project_root=folder)
    use("builds", service_id=unit)
    for action in ("status", "logs"):
        use(action, service_id=unit)
    item.check("Agent 取出源码、构建、看构建：都做成了", '"service_version"' in said["checkout"] and '"succeeded"' in said["build"] and '"builds"' in said["builds"], f"{said['checkout'][:80]} {said['build'][:80]}", "工具")
    item.check("这些回执里都没有密钥的值", len(said) == 6 and all(said.values()) and not holds("\n".join(said.values()).encode(), value), f"{len(said)} 个回执，{sum(len(t) for t in said.values())} 个字", "工具")
    if "end of the careless part" in said["logs"]:
        item.check("Agent 看它的运行日志：看得到程序打的别的东西，密钥遮住了", not holds(said["logs"].encode(), value), "", "工具")
    else:
        item.note("Agent 还看不到常驻服务的运行日志（主进程第五批）", " ".join(said["logs"].split())[:120], "工具")
    talk.send([{"tool": "read", "args": {"path": f"{folder}/pogo-web.json"}}])
    talk.wait(60)
    item.check("取到工作区里的源码里也没有", NAME in "".join(talk.results()) and not holds("".join(talk.results()).encode(), value), "", "工具")
    status, transcript = client.api("GET", f"/api/sessions/{talk.id}/transcript")
    item.check("对话的记录里没有", status == 200 and not holds(json.dumps(transcript, ensure_ascii=False).encode(), value), str(status), "产品")


def body(item: Item) -> None:
    item.part(on_the_runner)
    item.part(in_the_product)
    item.part(in_a_conversation)


main("A13", "设一个密钥，程序把它打到日志", "日志里打码；快照、产物、工具回执里搜不到", body)
