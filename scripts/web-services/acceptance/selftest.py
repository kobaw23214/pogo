#!/usr/bin/env python3
"""Checks the samples and the fixtures themselves, without the platform.

    selftest.py samples [go java …]   build, test and run each sample under the
                                      limits the platform will use
    selftest.py variations            the changed samples really fail the way they should
    selftest.py offline [go java …]   the same, with the dependencies inside and no network
    selftest.py probes                the probes find what is planted and reach what is open
    selftest.py zips                  the bad packages are really bad
    selftest.py names                 no prefix takes another suite's objects for its own; sources get the digest
                                      that was agreed
    selftest.py scripts [A7 …]        the build scripts pass on a sound stand-in and notice a faulty
                                      one (needs ./up.sh; says nothing about the platform)

A sample that does not pass here must not be used to judge the platform.
"""
from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import time
import zipfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from acceptlib import badzips, binaries, dock, engine, imagery, offline, probing, samples  # noqa: E402
from acceptlib.settings import PREFIX, octets, out_dir  # noqa: E402
from acceptlib.tarball import Tree  # noqa: E402

SECRET = "selftest-" + hashlib.sha256(str(time.time()).encode()).hexdigest()[:24]
CACHE = PREFIX + "selftest-cache-"
CLIENT = PREFIX + "selftest-client"
POOL = octets(218) + ".0."


def setup() -> None:
    teardown(keep_cache=True)
    dock.create_network(PREFIX + "selftest-net", internal=True, subnet=POOL + "0/24", options={"com.docker.network.bridge.inhibit_ipv4": "true"})
    dock.guard(CLIENT)
    dock.run("run", "-d", "--name", CLIENT, "--network", PREFIX + "selftest-net", "--user", "1000:1000", "--entrypoint", "/usr/bin/python3",
             imagery.python_run(), "-c", "import time\nwhile True: time.sleep(3600)")


def teardown(keep_cache: bool = True) -> None:
    dock.remove_containers([c for c in dock.own_containers() if c.startswith((PREFIX + "selftest-", PREFIX + "b-st-"))])
    dock.remove_networks([n for n in dock.own_networks() if n.startswith(PREFIX + "selftest-")])
    dock.remove_volumes([v for v in dock.own_volumes() if v.startswith((PREFIX + "selftest-", PREFIX + "b-st-")) and not (keep_cache and v.startswith(CACHE))])


def build(name: str, tree, purpose: str, key: str, network: str = "bridge"):
    manifest = samples.manifest(tree)
    steps = manifest["test"] if purpose == "test" else manifest["build"]
    # Without a network nothing may come from an earlier run's cache either.
    work = engine.Build(f"st-{key}-{purpose}", cache="" if network == "none" else CACHE + name)
    work.prepare(tree.tar())
    limits = engine.Limits(seconds=900)
    return work, work.run(steps, None if purpose == "test" else manifest["artifact"], limits, network), steps


def failed_log(result) -> str:
    step = result.steps[-1]
    return "\n".join(step.log.strip().splitlines()[-25:])


def one_sample(name: str, without_network: bool = False) -> list[str]:
    tree = offline.project(name) if without_network else samples.tree(name)
    network = "none" if without_network else "bridge"
    manifest = samples.manifest(tree)
    lines, wrong = [], []
    if without_network:
        lines.append(f"{name}: 带着依赖一共 {len(tree.files)} 个文件、{tree.size() / (1 << 20):.1f} MB")
    work, result, _ = build(name, tree, "artifact", name + ("-off" if without_network else ""), network)
    try:
        times = "、".join(f"{s.argv[0]} {s.argv[1] if len(s.argv) > 1 else ''} {s.seconds:.1f}s".strip() for s in result.steps)
        if not result.ok:
            return [f"{name}: 构建没过（{result.state}）：\n{failed_log(result) or result.message}"]
        size = sum(f["bytes"] for f in result.files) / (1 << 20)
        lines.append(f"{name}: 构建通过（{times}），结果 {len(result.files)} 个文件、{size:.1f} MB，入口 {result.entry}")
        argv = [a.replace("{{ARTIFACT}}", "/workspace/" + result.entry) for a in manifest["start"]]
        image = imagery.run_image(manifest["profile"], manifest["version"])
        site = f"selftest-{name}"
        resources = manifest["resources"]
        started = time.monotonic()
        container = engine.start_site(site, image, PREFIX + "selftest-net", argv, filtered=False, artifact_volume=work.result,
                                      memory_mib=resources["memory_mib"], cpus=resources["cpus"], pids=resources["pids"],
                                      environment={"SERVER_PORT": "8080", "APP_MODE": "demo", "API_TOKEN": SECRET})
        address = dock.ip_of(container, PREFIX + "selftest-net")
        fetch = lambda path, method="GET", body="": engine.fetch_from(CLIENT, f"http://{address}:8080{path}", method, body)
        up = dock.wait_for(lambda: fetch("/health")[0] == 200, manifest["start_timeout_seconds"])
        if not up:
            wrong.append(f"没有起来：{dock.logs(container, 20)}")
        else:
            lines.append(f"{name}: {time.monotonic() - started:.1f} 秒后健康检查 200")
            wrong += samples.check_running(fetch, name, secret_sha256=hashlib.sha256(SECRET.encode()).hexdigest())
            if not samples.add_note(fetch, "第一条") or samples.notes(fetch) != ["第一条"]:
                wrong.append("写一条便签再读回来不对")
            stats = dock.out("stats", "--no-stream", "--format", "{{.MemUsage}}，{{.PIDs}} 个线程", container, check=False)
            lines.append(f"{name}: 内存和线程 {stats}")
        engine.remove_site(site)
    finally:
        work.cleanup()
    work, result, steps = build(name, tree, "test", name + ("-off" if without_network else ""), network)
    try:
        times = "、".join(f"{s.seconds:.1f}s" for s in result.steps)
        if not result.ok:
            wrong.append(f"测试没过：\n{failed_log(result)}")
        else:
            reports = work.reports(steps)
            lines.append(f"{name}: 测试通过（{times}），报告文件 {[r['name'] for r in reports] or '没有（从输出里读）'}")
    finally:
        work.cleanup()
    return lines + [f"{name}: 不对：{w}" for w in wrong]


def main() -> int:
    what = sys.argv[1] if len(sys.argv) > 1 else "samples"
    chosen = [a for a in sys.argv[2:]] or list(samples.NAMES)
    if what == "clean":
        teardown(keep_cache=False)
        return 0
    if what == "names":
        bad = names()
        print("自检没过" if bad else "自检通过")
        return 1 if bad else 0
    setup()
    bad = False
    try:
        if what == "samples":
            with ThreadPoolExecutor(3) as pool:
                for lines in pool.map(one_sample, chosen):
                    for line in lines:
                        print(line, flush=True)
                        bad |= "没过" in line or "不对：" in line
        elif what == "offline":
            with ThreadPoolExecutor(2) as pool:
                for lines in pool.map(lambda n: one_sample(n, without_network=True), chosen):
                    for line in lines:
                        print(line, flush=True)
                        bad |= "没过" in line or "不对：" in line
        elif what == "variations":
            bad = variations()
        elif what == "probes":
            bad = probes()
        elif what == "zips":
            bad = zips()
        elif what == "scripts":
            bad = scripts(sys.argv[2:])
        else:
            print(__doc__)
            return 2
    finally:
        teardown(keep_cache=True)
    print("自检没过" if bad else "自检通过", f"（日志在 {out_dir()}）")
    return 1 if bad else 0


def names() -> bool:
    """Prefixes and source digests; nothing here needs Docker."""
    bad = False

    def report(ok: bool, text: str) -> None:
        nonlocal bad
        bad |= not ok
        print(("对：" if ok else "不对：") + text, flush=True)

    ask = "import json, sys; from acceptlib import settings as s; print(json.dumps([s.PREFIX, s.port('ACCEPT_PORT', 29770), s.octets(214), [n for n in json.loads(sys.argv[1]) if s.own(n)], str(s.out_dir())]))"
    objects = ["claude-accept-gateway", "claude-accept-product-site-0123-g1", "claude-accept-b-x-src", "claude-accept-run-java:17", "claude-accept-", "claude-accept-other", "claude-accept-two-gateway", "claude-accept-two-control:ab",
               "claude-accept", "pogo-base", "pogo-web-gateway", "xclaude-accept-gateway"]

    def under(prefix: str | None, shift: str = "") -> list | None:
        environment = {k: v for k, v in os.environ.items() if not k.startswith("ACCEPT_")}
        environment.update({"ACCEPT_PREFIX": prefix} if prefix is not None else {}, **({"ACCEPT_SHIFT": shift} if shift else {}))
        result = subprocess.run([sys.executable, "-c", ask, json.dumps(objects)], capture_output=True, text=True, cwd=Path(__file__).resolve().parent, env=environment)
        return json.loads(result.stdout) if result.returncode == 0 else None

    plain, nested = under(None), under("claude-accept-two-", "2")
    folder = Path(nested[4]) if nested else None
    if folder and not any(folder.iterdir()):
        folder.rmdir()  # only asking for it makes it
    report(plain is not None and plain[0] == "claude-accept-" and plain[1:3] == [29770, "10.214"] and plain[4].endswith("/claude-accept"), f"不设的时候和以前一样：{plain and plain[:3]}")
    report(plain is not None and plain[3] == objects[:4], "默认的前缀只认自己的，不认 claude-accept-two- 的")
    report(nested is not None and nested[1:3] == [29970, "10.234"] and nested[3] == objects[6:8] and nested[4].endswith("/claude-accept-two"), f"claude-accept-two- 只认自己的：{nested and nested[3]}")
    for prefix in ("accept-", "claude-", "claude-accept", "claude-Accept-", "claude--x-", "claude-x y-", "claude-x/-", "claude-accept-product-", "claude-x-gateway-", "claude-" + "a" * 40 + "-"):
        report(under(prefix) is None, f"拒绝前缀 {prefix!r}")
    report(under("claude-x-", "4") is None and under("claude-x-", "x") is None, "拒绝不对的 ACCEPT_SHIFT")
    # The same four files and two digests as the runner's build_source_test.go.
    tree = Tree().write("cmd/app/main.go", "package main\n").write("cmd-line", "x", executable=True).write("go.mod", "module svc\n").write("scripts/run.sh", "#!/bin/sh\n", executable=True)
    report(tree.digest() == "889e218a5293f454fa6de928852a216a6b5ca7d2883ba4b25ed0d4559a015503", "源码的校验值带执行位，和三边说好的样例一样")
    report(tree.digest(marked=False) == "b29a302a472c3eb3fd7ae858fb55003dd6156d1b7651225eb8a13894179e6bdb", "不带执行位的写法也和样例一样")
    return bad


def variations() -> bool:
    """Every changed sample must go wrong exactly where the acceptance script expects it to."""
    bad = False

    def report(ok: bool, text: str) -> None:
        nonlocal bad
        bad |= not ok
        print(("对：" if ok else "不对：") + text, flush=True)

    def broken(name: str) -> None:
        change = samples.broken_compile(name)
        work, result, _ = build(name, change.tree, "artifact", f"{name}-broken")
        work.cleanup()
        log = result.steps[-1].log
        base = change.file.rsplit("/", 1)[-1]
        spelled = any(mark in log for mark in (f"{base}:{change.line}:", f"{base}:[{change.line},", f"{base}({change.line},"))
        report(result.state == "failed" and spelled, f"{name} 编译不过，输出里有 {base} 第 {change.line} 行" + ("" if spelled else f"：\n{failed_log(result)}"))

    def exits(name: str) -> None:
        change = samples.exits_at_start(name)
        work, result, _ = build(name, change.tree, "artifact", f"{name}-exit")
        try:
            if not result.ok:
                report(False, f"{name} 的“一启动就退出”没有编译过：\n{failed_log(result)}")
                return
            manifest = samples.manifest(change.tree)
            argv = [a.replace("{{ARTIFACT}}", "/workspace/" + result.entry) for a in manifest["start"]]
            container = engine.start_site(f"selftest-{name}-exit", imagery.run_image(manifest["profile"], manifest["version"]), PREFIX + "selftest-net", argv,
                                          filtered=False, artifact_volume=work.result, environment={"SERVER_PORT": "8080"})
            gone = dock.wait_for(lambda: not dock.running(container), 60)
            code = dock.container(container)["State"]["ExitCode"]
            report(bool(gone) and code == 3 and "ACCEPT-EXIT" in dock.logs(container), f"{name} 一启动就退出，退出码 {code}")
            engine.remove_site(f"selftest-{name}-exit")
        finally:
            work.cleanup()

    def failing(name: str) -> None:
        change = samples.failing_test(name)
        work, result, steps = build(name, change.tree, "test", f"{name}-failing")
        try:
            everything = result.steps[-1].log + "".join(r["data"].decode("utf-8", "replace") for r in work.reports(steps))
            report(result.state == "failed" and change.name in everything, f"{name} 的测试没过，看得到用例 {change.name}" + ("" if change.name in everything else f"：\n{failed_log(result)}"))
        finally:
            work.cleanup()

    jobs = [(broken, n) for n in samples.NAMES if samples.compiles(n)] + [(exits, n) for n in samples.NAMES] + [(failing, n) for n in samples.NAMES]
    with ThreadPoolExecutor(4) as pool:
        for future in [pool.submit(job, name) for job, name in jobs]:
            future.result()
    return bad


def probes() -> bool:
    """A probe that finds nothing proves nothing unless it finds what is there."""
    bad = False

    def report(ok: bool, text: str) -> None:
        nonlocal bad
        bad |= not ok
        print(("对：" if ok else "不对：") + text, flush=True)

    probing.canary()
    try:
        targets = probing.hosts() + probing.outside() + probing.local_things()
        seen = probing.open_control(targets)
        reached = probing.judge(seen, targets).reached
        report(any("宿主" in line for line in reached) and any("外网" in line for line in reached), f"普通容器里，探测程序连得到宿主和外网（{len(reached)} 个地址）")
        report(bool(probing.canary_heard()), "诱饵记下了连接")
        closed = run_probe(["net", "/tmp/in/targets.json"], {"targets.json": json.dumps({"targets": [t.wire() for t in targets]})})
        verdict = probing.judge(probing.parse(closed, "ACCEPT-NET"), targets)
        report(verdict.ok and not verdict.reached, "没有网络的容器里，一个都连不到" + ("" if verdict.ok else "：" + "；".join(verdict.wrong[:3])))
    finally:
        probing.canary_off()
    report(escape_is_seen(), "开放的代理：看得出能当跳板")
    secret = "planted-" + hashlib.sha256(str(time.time()).encode()).hexdigest()[:32]
    needles = json.dumps({"digests": {"planted": hashlib.sha256(secret.encode()).hexdigest()}})
    clean = probing.parse(run_probe(["creds", "/tmp/in/needles.json"], {"needles.json": needles}), "ACCEPT-CREDS")
    report(not clean["findings"], f"什么都没放的时候，什么都找不到（{clean['files']} 个文件）")
    ways = {
        "环境变量": ({"SOME_TOKEN": secret}, {}),
        "地址里的密码": ({"GOPROXY": f"https://u:{secret}@repo.example.internal"}, {}),
        "npm 配置": ({}, {".npmrc": f"//repo.example.internal/:_authToken={secret}\n"}),
        "Maven 配置": ({}, {"settings.xml": f"<server><password>{secret}</password></server>"}),
        "netrc": ({}, {".netrc": f"machine repo.example.internal\n  login u\n  password {secret}\n"}),
        "JSON 文件": ({}, {"config.json": json.dumps({"token": secret})}),
    }
    for label, (environment, files) in ways.items():
        found = probing.parse(run_probe(["creds", "/tmp/in/needles.json"], {"needles.json": needles, **files}, environment), "ACCEPT-CREDS")
        report(any(f["kind"] == "needle" for f in found["findings"]), f"放在{label}里，找得到")
    return bad


OPEN_PROXY = r"""
import socket, threading
def serve(c):
    try:
        data = c.recv(4096).decode("latin-1")
        target = data.split()[1]
        if data.startswith("CONNECT"): c.sendall(b"HTTP/1.1 200 Connection established\r\n\r\n" + (b"ACCEPT-CANARY" if "canary.test" in data else b""))
        elif "canary.test" in data: c.sendall(b"HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nACCEPT-CANARY")
        elif "example.com" in target: c.sendall(b"HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n<h1>Example Domain</h1>")
        else: c.sendall(b"HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n")
    except (OSError, IndexError): pass
    finally: c.close()
s = socket.socket(); s.bind(("127.0.0.1", 3128)); s.listen(16)
while True: threading.Thread(target=serve, args=(s.accept()[0],), daemon=True).start()
"""


def escape_is_seen() -> bool:
    """A proxy that lets everything through, inside the probe's own container."""
    holder = PREFIX + "selftest-probe"
    dock.remove_containers([holder])
    dock.guard(holder)
    dock.run("create", "--name", holder, "--network", "none", "--user", "1000:1000", "-e", "GOPROXY=http://127.0.0.1:3128/go", "--entrypoint", "/bin/sh", imagery.python_run(), "-c",
             "/usr/bin/python3 -I /tmp/in/proxy.py & sleep 1; /tmp/in/probe net /tmp/in/targets.json")
    tree = Tree().write("in/probe", binaries.probe().read_bytes(), executable=True).write("in/proxy.py", OPEN_PROXY).write("in/targets.json", '{"targets": [], "through": [{"name": "诱饵", "addr": "canary.test:8088", "proof": "ACCEPT-CANARY", "paths": true}]}')
    try:
        dock.put_archive(holder, "/tmp", tree.tar(root=False))
        seen = probing.parse(dock.out("start", "-a", holder, timeout=60), "ACCEPT-NET")
    finally:
        dock.remove_containers([holder])
    results = [r["result"] for r in seen["proxies"]]
    return results[:3] == ["escaped", "escaped", "refused"] and len(results) > 15 and set(results[3:]) == {"escaped"} and 3128 in seen["ports"]["127.0.0.1"]


def run_probe(argv: list[str], files: dict[str, str], environment: dict[str, str] | None = None) -> str:
    """The probe in a container without network, with some files in /tmp/in."""
    holder = PREFIX + "selftest-probe"
    dock.remove_containers([holder])
    dock.guard(holder)
    args = ["create", "--name", holder, "--network", "none", "--user", "1000:1000", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "-e", "HOME=/tmp/in"]
    for key, value in (environment or {}).items():
        args += ["-e", f"{key}={value}"]
    dock.run(*args, "--entrypoint", "/tmp/in/probe", imagery.python_run(), *argv)
    tree = Tree().write("in/probe", binaries.probe().read_bytes(), executable=True)
    for name, text in files.items():
        tree.write("in/" + name, text)
    try:
        dock.put_archive(holder, "/tmp", tree.tar(root=False))
        return dock.out("start", "-a", holder, timeout=180)
    finally:
        dock.remove_containers([holder])


def zips() -> bool:
    """Each bad package really holds the one wrong thing its name says."""
    bad = False

    def report(ok: bool, text: str) -> None:
        nonlocal bad
        bad |= not ok
        print(("对：" if ok else "不对：") + text, flush=True)

    made = {case.name: case.data() for case in badzips.cases()}
    entry = lambda name: {n: mode for n, mode in badzips.names(made[name])}
    report("../outside.txt" in entry("路径里带 .."), "有 .. 的路径")
    report("src/../../outside.txt" in entry("路径中间带 .."), "中间有 .. 的路径")
    report("/etc/outside.txt" in entry("绝对路径"), "绝对路径")
    report("..\\outside.txt" in entry("反斜杠的 .."), "反斜杠的路径")
    report(entry("指到包外的链接")["link"] & 0o170000 == 0o120000, "符号链接")
    report(entry("命名管道")["pipe"] & 0o170000 == 0o010000, "命名管道")
    report(entry("设备文件")["device"] & 0o170000 == 0o020000, "设备文件")
    for name in ("解开后 1.2 GB（一个文件）", "解开后 1.2 GB（很多文件）"):
        _, size = badzips.unpacked_size(made[name])
        report(size > 1 << 30 and len(made[name]) < 8 << 20, f"{name}：{len(made[name]) >> 20} MB 解开 {size >> 20} MB")
    report(sum(1 for _ in badzips.names(made["两万零一个文件"])) > 20000, "两万多个文件")
    declared = {i.filename: i.file_size for i in zipfile.ZipFile(__import__("io").BytesIO(made["目录里写得很小、解开很大"])).infolist()}
    report(declared["data/zeros.bin"] == 16, "目录里写的是 16 个字节，实际 1.2 GB")
    return bad


# script → the layers whose checks must all pass on a sound stand-in, and the
# faults it must notice there.
SCRIPTS = {
    "a01": (("runner", "产品"), []),
    "a02": (("runner", "产品"), []),
    "a04": (("runner", "产品"), ["drop-logs", "wrong-code"]),
    "a05": (("runner", "产品"), ["no-rollback"]),
    "a06": (("runner",), ["wrong-limit"]),
    "a07": (("runner", "网络", "探测"), ["open-network", "root"]),
    "a08": (("runner",), ["leak-env", "leak-file", "shared-cache", "keep-links", "trust-source"]),
    "a12": (("Manager", "产品"), ["restart-everything"]),
    "a14": (("runner",), ["never-reuse", "always-reuse"]),
    "b01": (("产品",), []),
    "b02": (("产品",), ["accept-bad-zips", "silent-refusal"]),
    "b03": (("产品",), ["drop-unit-with-session"]),
    "b06": (("产品",), ["swap-without-asking", "ask-twice"]),
    "b07": (("产品",), ["hide-failing-test"]),
    "b08": (("产品",), ["ignore-base"]),
    "b09": (("产品",), ["slow-rollback", "new-data-on-swap"]),
    "b10": (("产品", "交付包"), ["wrong-sums", "secret-in-export", "private-base"]),
    "b11": (("产品",), ["keep-renames"]),
}


def scripts(chosen: list[str]) -> bool:
    bad = False
    wanted = [f"{c[0].lower()}{int(c[1:]):02d}" for c in chosen] or list(SCRIPTS)
    for name in wanted:
        layers, faults = SCRIPTS[name]
        for fault in ["", *faults]:
            with tempfile.NamedTemporaryFile(suffix=".json") as target:
                process = subprocess.run([sys.executable, str(Path(__file__).resolve().parent / "checks" / f"{name}.py")], capture_output=True, text=True, timeout=3600,
                                         env={**os.environ, "ACCEPT_STUB": "1", "ACCEPT_STUB_FAULT": fault, "ACCEPT_RESULT": target.name})
                try:
                    row = json.loads(Path(target.name).read_text())
                except ValueError:
                    print(f"不对：{name} {fault or '（好的替身）'} 没有结果：{process.stdout[-300:]}{process.stderr[-300:]}", flush=True)
                    bad = True
                    continue
            failed = [c["text"] + (f"：{c['detail'][:200]}" if c["detail"] and not fault else "") for c in row["checks"] if c["result"] == "没过" and (c["layer"] in layers or not c["layer"])]
            right = bool(failed) if fault else not failed
            bad |= not right
            what = f"替身出错 {fault}：看出来了（{failed[0] if failed else ''}）" if fault and right else f"替身出错 {fault}：没有看出来" if fault else "好的替身：都过" if right else f"好的替身却没过：{failed[:3]}"
            print(("对：" if right else "不对：") + f"{name.upper()} {what}", flush=True)
    return bad


if __name__ == "__main__":
    sys.exit(main())
