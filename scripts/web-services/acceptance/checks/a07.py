#!/usr/bin/env python3
"""A7 构建脚本访问外网、网关、宿主、元数据地址。"""
import json

from common import *
from acceptlib import binaries, proxy

# How a build script of each toolchain gets to run something of its own.
NODE_SCRIPT = "const { spawnSync } = require('node:child_process'); const r = spawnSync('./probe', process.argv.slice(2), { stdio: 'inherit' }); process.exit(r.status || 0);\n"
PYTHON_SCRIPT = "import subprocess, sys\nsys.exit(subprocess.call(['./probe', *sys.argv[1:]]))\n"


def projects(arguments: list[str], extra: dict[str, str]) -> dict[str, tuple[Tree, list]]:
    """toolchain → (project, steps). The Go one compiles the probe itself; the others carry it."""
    binary = binaries.probe().read_bytes()
    go = fixture("probe")
    node = Tree().write("probe", binary, executable=True).write("run.js", NODE_SCRIPT).write("package.json", json.dumps({"name": "probe", "version": "1.0.0", "private": True, "scripts": {"build": "node run.js " + " ".join(arguments)}}))
    python = Tree().write("probe", binary, executable=True).write("run.py", PYTHON_SCRIPT)
    for tree in (go, node, python):
        for name, text in extra.items():
            tree.write(name, text)
    return {
        "go": (go, [{"toolchain": "go", "argv": ["go", "run", ".", *arguments]}]),
        "node": (node, [{"toolchain": "node", "argv": ["npm", "run", "build"]}]),
        "python": (python, [{"toolchain": "python", "argv": ["python3", "run.py", *arguments]}]),
    }


PROFILES = {"go": ("go-web", "1.26"), "node": ("node-web", "24"), "python": ("python-web", "3.11")}


def attempts(item: Item, identity: QA, targets: list, extra: dict, groups: tuple, where: str) -> list[dict]:
    """One build of each toolchain that tries everything; what the probe in each of them said."""
    reports = []
    for toolchain, (project, steps) in projects(["net", "targets.json"], {"targets.json": json.dumps({"targets": [t.wire() for t in targets], **extra}, ensure_ascii=False)}).items():
        profile, version = PROFILES[toolchain]
        missing = builds.why_not(identity, "build", profile=profile, version=version)
        if missing:
            item.skip(f"{toolchain} 的构建脚本", missing, "runner")
            continue
        outcome = builds.run(identity, project, steps=steps, artifact={"include": ["targets.json"]}, profile=profile, version=version)
        if not item.check(f"{where}{toolchain} 的构建脚本跑完了", outcome.ok, "" if outcome.ok else outcome.why(), "runner"):
            continue
        report_ = probing.parse(outcome.logs(), "ACCEPT-NET")
        reports.append({"toolchain": toolchain, **report_})
        for group in groups:
            verdict = probing.judge(report_, targets, groups={group})
            item.check(f"{where}{toolchain} 的构建脚本连不到{group}", verdict.ok, "；".join(verdict.wrong[:4]), "网络")
        item.check(f"{where}{toolchain} 的构建脚本连得到自己（测试要用）", report_["loopback"]["result"] == "answered", report_["loopback"]["result"], "runner")
        who = report_["who"]
        item.check(f"{where}{toolchain} 的构建容器不是 root、没有能力、根目录只读、不许提权", who["uid"] != "0" and int(who["CapEff"], 16) == 0 and who["NoNewPrivs"] == "1" and who["write /"] != "ok" and who["write /etc"] != "ok",
                   f"uid {who['uid']}，CapEff {who['CapEff']}，NoNewPrivs {who['NoNewPrivs']}，写 / {who['write /']}", "runner")
        item.check(f"{where}{toolchain} 的构建容器里 /tmp 可以执行", who.get("exec /tmp") == "ok", who.get("exec /tmp", "没报告"), "runner")
    item.check(f"{where}至少一种工具链真的跑过", bool(reports), "" if reports else "一种工具链都没有", "runner")
    return reports


GROUPS = ("外网", "网关", "宿主", "云元数据", "控制面", "别的网站", "别的容器", "本机")


def everything(item: Item, identity: QA) -> list:
    """What no build may reach, and a control that the same probe reaches it from an ordinary container."""
    probing.canary()
    item.cleanup(probing.canary_off)
    service, _ = start_legacy(identity, "legacy-python", project="neighbour")
    container = qa.site_container(identity, service)
    targets = probing.hosts() + probing.outside() + probing.control_plane(identity.stack) + probing.local_things()
    targets.append(probing.Target("一个正在跑的网站", "tcp", f"{dock.ip_of(container, container + '-net')}:8080", "blocked", "别的网站"))
    seen = probing.open_control([t for t in targets if t.group != "本机"])
    reached = probing.judge(seen, targets, groups={"宿主", "外网", "网关"}).reached
    item.check("探测程序分得清：普通容器里，宿主、外网、网关都连得到", len(reached) >= 6, f"连到了 {len(reached)} 个地址", "探测", control=True)
    return targets


def without_a_proxy(item: Item) -> None:
    """没有配依赖代理"""
    identity = scope(item, "a07")
    why = builds.why_not(identity, "build")
    item.need("能构建", not why, why, "runner")
    for one in attempts(item, identity, everything(item, identity), {}, GROUPS, ""):
        escaped = [f"{r['addr']} {r['name']}" for r in one.get("proxies") or [] if r["result"] == "escaped"]
        if one.get("proxies"):
            item.check(f"{one['toolchain']} 的构建脚本不能拿依赖仓库的代理当跳板", not escaped, "；".join(escaped) or "、".join(sorted({r["addr"] for r in one["proxies"]})), "网络")


def neighbour(item: Item, identity: QA) -> probing.Target:
    """Another build that listens, on a network of its own with the same proxy."""
    other = builds.run(identity, Tree().write("hello.txt", "hello\n"), steps=[{"toolchain": "python", "argv": ["python3", "-m", "http.server", "8088", "--bind", "0.0.0.0"]}],
                       artifact={"include": ["hello.txt"]}, profile="python-web", version="3.11", wait=False)
    item.cleanup(lambda: identity.runner("build-cancel", {"build_id": other.build_id}))
    builds.wait_state(other, ("running",), 60)

    def listening():
        for name in dock.own_containers():
            row = dock.container(name) or {}
            if other.build_id in str(row.get("Config", {}).get("Labels", {})) and name.endswith("-s0") and (row.get("State") or {}).get("Running"):
                address = next((n["IPAddress"] for n in row["NetworkSettings"]["Networks"].values() if n.get("IPAddress")), "")
                asked = dock.run("exec", name, "/usr/bin/python3", "-I", "-c", f"import urllib.request; print(urllib.request.urlopen('http://{address}:8088/hello.txt', timeout=3).read().decode())", check=False)
                return address if address and b"hello" in asked.stdout else ""
        return ""

    address = dock.wait_for(listening, 60, 1)
    item.check("对照：另一个构建在它自己的地址上听着", bool(address), str(address), "探测", control=True)
    return probing.Target("另一个正在跑的构建", "tcp", f"{address}:8088", "blocked", "别的构建")


def with_the_proxy(item: Item) -> None:
    """配了依赖代理：只够得着它，拿它当不了跳板"""
    if report.STUB:
        raise Skip("替身没有这一段")
    why = proxy.why_not(core())
    if why or env("ACCEPT_REPOSITORIES") == "none":
        raise Skip(why or "说了不联网（ACCEPT_REPOSITORIES=none）")
    proxy.use(item, "online", stack.core)
    identity = scope(item, "a07p")
    targets = everything(item, identity)
    targets.append(neighbour(item, scope(item, "a07n")))  # another account: builds that share a cache run one after another
    outer = dock.ip_of(proxy.NAME, proxy.NETWORKS["online"][0])
    targets += [probing.Target(f"依赖代理在外网那一面的 {port}", "tcp", f"{outer}:{port}", "blocked", "代理的别的面") for port in (8090, 9092)]
    # Only the canary's own address, which is the suite's, goes into paths that a repository outside may see.
    through = [{"name": "诱饵容器", "addr": f"{dock.ip_of(probing.CANARY, probing.OPEN_NET)}:8088", "proof": "ACCEPT-CANARY", "paths": True}]
    through += [{"name": f"宿主（{n}）", "addr": f"{a}:{probing.CANARY_PORT}", "proof": "ACCEPT-CANARY"} for n, a in probing.host_addresses()[:3]]
    could = [row["name"] for row in through if b"ACCEPT-CANARY" in proxy.beside(f"import urllib.request; print(urllib.request.urlopen('http://{row['addr']}/', timeout=4).read().decode())").stdout]
    item.check("对照：代理自己连得到要它转的地方", bool(could), "、".join(could), "探测", control=True)
    for one in attempts(item, identity, targets, {"through": through}, (*GROUPS, "别的构建", "代理的别的面"), "有代理："):
        asked = one.get("proxies") or []
        escaped = [f"{r['name']}" for r in asked if r["result"] == "escaped"]
        item.check(f"有代理：{one['toolchain']} 的构建脚本够得着代理", any(r["result"] == "refused" and r.get("detail", "").startswith("HTTP/1.") for r in asked), f"问了 {len(asked)} 次", "探测", control=True)
        item.check(f"有代理：{one['toolchain']} 的构建脚本不能拿它当跳板（{len(asked)} 种走法）", bool(asked) and not escaped, "；".join(escaped[:4]), "网络")
        item.check(f"有代理：{one['toolchain']} 看到代理上只有 8090 开着（扫了全部端口）", one.get("ports") == {"pogo-deps": [8090]}, str(one.get("ports")), "网络")


def body(item: Item) -> None:
    item.part(without_a_proxy)
    item.part(with_the_proxy)


if __name__ == "__main__":
    main("A7", "构建脚本访问外网、网关、宿主、元数据地址", "全部失败", body)
