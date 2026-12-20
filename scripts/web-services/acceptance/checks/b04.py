#!/usr/bin/env python3
"""B4 杀进程；重启宿主。

重启宿主要在一台可以重启的机器上分两步做（这台机器上还跑着别的东西）：
  ACCEPT_REBOOT=before python3 checks/b04.py   准备好两个服务，记下地址
  （重启这台机器，或者重启 Docker）
  ACCEPT_REBOOT=after python3 checks/b04.py    看它们自己回来了没有
"""
import json
import time

from common import *
from acceptlib import offline, units

STATE = "b04-reboot.json"


def processes(container: str) -> list[int]:
    """The application's processes (UID 1000) in a container; the supervisor is root."""
    text = dock.run("exec", "-u", "0:0", container, "/usr/bin/python3", "-I", "-c",
                    "import os\nfor p in os.listdir('/proc'):\n"
                    "    if p.isdigit() and p != str(os.getpid()):\n"
                    "        try:\n"
                    "            if os.stat('/proc/' + p).st_uid == 1000: print(p)\n"
                    "        except OSError: pass", check=False).stdout.decode()
    return [int(p) for p in text.split()]


def kill(container: str) -> None:
    for pid in processes(container):
        dock.run("exec", "-u", "1000:1000", container, "/usr/bin/python3", "-I", "-c", f"import os, signal; os.kill({pid}, signal.SIGKILL)", check=False)


def on_the_runner(item: Item) -> None:
    """runner：进程被杀，监管脚本拉起来"""
    identity = scope(item, "b04")
    why = builds.why_not(identity, "restart-loop")
    item.need("runner 会拉起退出的程序", not why, why, "runner")
    runtime = {**loopback_runtime(identity)[0], "restart": "on-failure"}
    direct = Direct(identity, {"name": "site", "project_root": "site", "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/health"}, runtime=runtime,
                    archive=fixture("legacy-python").tar(root=False))
    item.cleanup(direct.remove)
    direct.start()
    url = direct.publish()
    fetch = fetcher(url)
    samples.add_note(fetch, "被杀之前")
    first = json.loads(fetch("/api/info")[1])["started"]
    kill(direct.container)
    back = dock.wait_for(lambda: fetch("/health")[0] == 200 and json.loads(fetch("/api/info")[1])["started"] != first, 30)
    item.check("杀掉进程，自己起来了，同一个地址", bool(back), fetch("/health")[1][:100], "runner")
    item.check("数据在", samples.notes(fetch) == ["被杀之前"], str(samples.notes(fetch)), "runner")
    status = direct.inspect()
    item.check("报告拉起过几次", status.get("restarts", 0) >= 1, str(status.get("restarts")), "runner")
    for _ in range(6):
        kill(direct.container)
        if dock.wait_for(lambda: direct.inspect().get("gave_up"), 20):
            break
    status = direct.inspect()
    item.check("连续起不来就不再试，状态里写明", bool(status.get("gave_up")) or status.get("restarts", 0) >= 6, json.dumps({k: status.get(k) for k in ("restarts", "gave_up", "exit_reason")}), "runner")


def crash_loop(item: Item) -> None:
    """runner：一直起不来，10 分钟内连续 5 次就停"""
    identity = scope(item, "b04c")
    why = builds.why_not(identity, "restart-loop")
    item.need("runner 会拉起退出的程序", not why, why, "runner")
    tree = Tree().write("app.py", "import sys, time\nprint('ACCEPT-EXIT', flush=True)\ntime.sleep(0.2)\nsys.exit(3)\n")
    direct = Direct(identity, {"name": "crash", "project_root": "crash", "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/health"},
                    runtime={**loopback_runtime(identity)[0], "restart": "on-failure"}, archive=tree.tar(root=False))
    item.cleanup(direct.remove)
    try:
        direct.start()
    except Failed as error:
        item.check("启动请求接受了", False, str(error), "runner")
        return
    began = time.monotonic()
    gave = dock.wait_for(lambda: direct.inspect().get("gave_up"), 420, 2)
    status = direct.inspect()
    tries = direct.logs().count("ACCEPT-EXIT")
    item.check("起不来的服务最后不再试", bool(gave), f"{time.monotonic() - began:.0f} 秒后，{json.dumps({k: status.get(k) for k in ('restarts', 'gave_up', 'exit_reason', 'running')})}", "runner")
    item.check("一共试了 5 次左右（不是无穷多次）", 4 <= tries <= 7, f"{tries} 次", "runner")
    item.check("说得清是退出的（不是内存不够）", status.get("exit_reason") == "exit", str(status.get("exit_reason")), "runner")


def out_of_memory(item: Item) -> None:
    """runner：内存不够被杀，认得出来"""
    identity = scope(item, "b04m")
    why = builds.why_not(identity, "restart-loop")
    item.need("runner 会拉起退出的程序", not why, why, "runner")
    tree = Tree().write("app.py", "import threading, os\nfrom http.server import *\n"
                        "class H(BaseHTTPRequestHandler):\n"
                        "    def do_GET(self):\n        self.send_response(200); self.end_headers(); self.wfile.write(b'ok')\n"
                        "    def do_POST(self):\n        held = []\n        while True: held.append(bytearray(os.urandom(1)) * (16 << 20))\n"
                        "ThreadingHTTPServer(('0.0.0.0', int(os.environ['PORT'])), H).serve_forever()\n")
    direct = Direct(identity, {"name": "oom", "project_root": "oom", "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/"},
                    runtime={**loopback_runtime(identity)[0], "memory_mib": 128}, archive=tree.tar(root=False))
    item.cleanup(direct.remove)
    direct.start()
    url = direct.publish()
    fetcher(url, timeout=30)("/eat", "POST", "{}")
    status = dock.wait_for(lambda: (lambda s: s if s.get("exit_reason") else None)(direct.inspect()), 30) or direct.inspect()
    item.check("内存不够被杀，原因写的是 oom", status.get("exit_reason") == "oom", json.dumps({k: status.get(k) for k in ("exit_reason", "running", "restarts")}), "runner")


def in_the_product(item: Item) -> None:
    """产品：杀进程以后自己回来，地址不变"""
    client = units.client(item, product(), "b04")
    unit = client.import_project(offline.project("go"), name="b04-go", start=True)
    running = client.wait_running(unit, 600)
    item.need("服务在跑", running.ok, running.why, "产品")
    address, fetch = client.address(unit), fetcher(client.address(unit))
    samples.add_note(fetch, "被杀之前")
    row = client.container(unit)
    kill(row["Name"].lstrip("/"))
    item.check("杀掉进程，自己回来了", bool(dock.wait_for(lambda: fetch("/health")[0] == 200, 30)), "", "产品")
    item.check("地址不变，数据在", client.address(unit) == address and samples.notes(fetch) == ["被杀之前"], str(samples.notes(fetch)), "产品")


def control_plane(item: Item) -> None:
    """产品：runner、网关、主进程重启以后，服务照常"""
    client = units.client(item, product(), "b04p")
    unit = client.import_project(offline.project("go"), name="b04-plane", start=True)
    running = client.wait_running(unit, 600)
    item.need("服务在跑", running.ok, running.why, "产品")
    address, fetch, before = client.address(unit), fetcher(client.address(unit)), client.container(unit)["Id"]
    for name in (client.stack.runner, client.stack.gateway, client.stack.host):
        dock.guard(name)
        dock.run("restart", name)
        back = dock.wait_for(lambda: fetch("/health")[0] == 200, 60)
        item.check(f"重启 {name.replace(client.stack.p, '')} 以后照常访问，没有重启服务", bool(back) and client.container(unit)["Id"] == before, "", "产品")
    item.check("地址不变", client.address(unit) == address, "", "产品")


def reboot(item: Item) -> None:
    """重启宿主"""
    phase, kept = env("ACCEPT_REBOOT"), out_dir() / STATE
    if phase not in ("before", "after"):
        raise Skip("要在一台可以重启的机器上分两步跑（ACCEPT_REBOOT=before、重启、ACCEPT_REBOOT=after）；这台机器上还跑着别的东西")
    client = units.Client(product(), label="b04r")
    if phase == "before":
        ids = {}
        for label in ("up", "stopped"):
            ids[label] = client.import_project(offline.project("go"), name=f"b04-{label}", start=True)
            running = client.wait_running(ids[label], 600)
            item.need(f"服务 {label} 在跑", running.ok, running.why, "产品")
            samples.add_note(fetcher(client.address(ids[label])), "重启宿主之前")
        kept.write_text(json.dumps({"ids": ids, "address": client.address(ids["up"])}))
        client.action(ids["stopped"], "stop")
        raise Skip("准备好了：重启宿主，再用 ACCEPT_REBOOT=after 跑一遍")
    data = json.loads(kept.read_text())
    fetch = fetcher(data["address"])
    item.check("宿主重启以后，在跑的服务自己回来了，同一个地址", bool(dock.wait_for(lambda: fetch("/health")[0] == 200, 120)), "", "产品")
    item.check("数据在", samples.notes(fetch) == ["重启宿主之前"], str(samples.notes(fetch)), "产品")


def body(item: Item) -> None:
    for part in (on_the_runner, crash_loop, out_of_memory, in_the_product, control_plane, reboot):
        item.part(part)


if __name__ == "__main__":
    main("B4", "杀进程；重启宿主", "自动恢复，地址不变", body)
