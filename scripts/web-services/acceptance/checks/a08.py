#!/usr/bin/env python3
"""A8 构建脚本读环境变量和文件找凭据。"""
import hashlib
import json
import secrets as random_secrets

from common import *
from a07 import PROFILES, projects


def needles(identity: QA) -> dict[str, str]:
    """Digests of every secret this environment really has. The probe never gets the secrets themselves."""
    tokens = {"runner 的令牌": identity.stack.tokens["runner"], "验收小程序的令牌": identity.stack.tokens["qa"]}
    secret = env("ACCEPT_REPOSITORY_PASSWORD")
    if secret:
        tokens["依赖仓库的密码"] = secret
    return {name: hashlib.sha256(value.encode()).hexdigest() for name, value in tokens.items()}


def body(item: Item) -> None:
    identity = scope(item, "a08")
    why = builds.why_not(identity, "build")
    item.need("能构建", not why, why, "runner")
    tried = 0
    for toolchain, (project, steps) in projects(["creds", "needles.json"], {"needles.json": json.dumps({"digests": needles(identity)}, ensure_ascii=False)}).items():
        profile, version = PROFILES[toolchain]
        missing = builds.why_not(identity, "build", profile=profile, version=version)
        if missing:
            item.skip(f"{toolchain} 的构建脚本", missing, "runner")
            continue
        tried += 1
        outcome = builds.run(identity, project, steps=steps, artifact={"include": ["needles.json"]}, profile=profile, version=version)
        if not item.check(f"{toolchain} 的构建脚本跑完了", outcome.ok, "" if outcome.ok else outcome.why(), "runner"):
            continue
        found = probing.parse(outcome.logs(), "ACCEPT-CREDS")
        print(f"        环境变量：{' '.join(found['env'])}")
        print(f"        挂载：{'；'.join(found['mounts'])}")
        item.check(f"{toolchain}：找遍了（{found['files']} 个文件）", not found.get("cut"), "时间或大小到头了，没有找完" if found.get("cut") else "", "runner")
        for kind, text in (("needle", "这套环境里真的令牌一个也没有"), ("pattern", "没有像凭据的内容"), ("env", "没有名字像凭据的环境变量"), ("file", "没有名字像凭据的文件"), ("socket", "没有 Docker 或管理套接字")):
            hits = [f"{f['where']}：{f['what']}{(' ' + f['sample']) if f.get('sample') else ''}" for f in found["findings"] if f["kind"] == kind]
            item.check(f"{toolchain}：{text}", not hits, "；".join(hits[:4]), "runner")
        stray = [m for m in found["mounts"] if any(word in m for word in ("docker.sock", "/run/pogo", "/var/lib/pogo"))]
        item.check(f"{toolchain}：没有挂控制面的目录", not stray, "；".join(stray), "runner")
    item.check("至少一种工具链真的跑过", tried > 0, "" if tried else "一种工具链都没有", "runner")
    item.part(left_behind, identity)
    item.part(collected, identity)
    item.part(crafted_sources, identity)


def collected(item: Item, identity: QA) -> None:
    """收构建结果时不跟链接、不带特殊文件和特殊位"""
    missing = builds.why_not(identity, "build", "artifact-launch", profile="go-web")
    item.need("能用 Go 的工具链构建、从结果启动", not missing, missing, "runner")
    project = fixture("probe")
    samples.set_manifest(project, {"schema": 1, "name": "trap", "profile": "go-web", "version": "1.26", "start": ["{{ARTIFACT}}", "serve"], "health": "/health", "start_timeout_seconds": 30,
                                   "build": [{"toolchain": "go", "argv": ["go", "build", "-o", "out/app", "."]}, {"toolchain": "go", "argv": ["go", "run", ".", "trap"]}],
                                   "artifact": {"include": ["out/**"], "entry": "out/app"}})
    outcome = builds.run(identity, project)
    if not outcome.ok and outcome.error.get("code") == "ARTIFACT_INVALID":
        item.check("有链接、管道、套接字的构建结果：整个拒绝", True, outcome.error.get("message", ""), "runner")
    elif item.check("有链接、管道、套接字的构建结果：收下普通文件", outcome.ok, "" if outcome.ok else outcome.why(), "runner"):
        trapped = [line for line in outcome.logs().splitlines() if "ACCEPT-TRAP" in line]
        print(f"        {trapped[0].strip() if trapped else '（构建没有做成陷阱）'}")
        direct, url = start_built(item, identity, project, outcome)
        rows = dock.run("exec", "-u", "0:0", direct.container, "find", "/workspace", "-printf", "%y %m %U %P\n", check=False).stdout.decode().splitlines()
        found = [row.split(" ", 3) for row in rows if len(row.split(" ", 3)) == 4 and row.split(" ", 3)[3]]
        odd = [f"{kind} {name}" for kind, mode, uid, name in found if kind not in ("f", "d")]
        item.check("服务的目录里没有链接、管道、套接字", not odd, "；".join(odd[:5]), "runner")
        special = [f"{mode} {name}" for kind, mode, uid, name in found if kind == "f" and int(mode, 8) & 0o7000]
        item.check("没有 setuid、setgid、sticky 位", not special, "；".join(special[:5]), "runner")
        item.check("普通文件都在，执行位保留", any(name == "out/app" and int(mode, 8) & 0o111 for _, mode, _, name in found) and any(name == "out/dir/plain.txt" for *_, name in found), "；".join(n for *_, n in found)[:160], "runner")
        item.check("属主是 1000", all(uid == "1000" for kind, _, uid, _ in found if kind == "f"), "", "runner")
        item.check("能启动", fetcher(url)("/health")[0] == 200, "", "runner")
    for label, artifact in (("entry 对上两个文件", {"include": ["*.go"], "entry": "*.go"}), ("entry 一个也对不上", {"include": ["main.go"], "entry": "nothing"}), ("include 一个也对不上", {"include": ["nothing/**"]}),
                            ("include 指到项目外面", {"include": ["../*"], "entry": "../probe"}), ("include 是绝对路径", {"include": ["/etc/*"], "entry": "/etc/passwd"})):
        try:
            refused = builds.run(identity, fixture("probe"), steps=[{"toolchain": "go", "argv": ["go", "version"]}], artifact=artifact, profile="go-web", version="1.26")
            item.check(f"{label}：拒绝", refused.state == "failed", f"{refused.state} {refused.error.get('code', '')} {refused.error.get('message', '')}"[:160], "runner")
        except Failed as error:
            item.check(f"{label}：拒绝", error.status in (400, 409, 422), str(error)[:160], "runner")


def crafted_sources(item: Item, identity: QA) -> None:
    """有问题的源码流，runner 拒绝"""
    import io
    import tarfile
    missing = builds.why_not(identity, "build", profile="go-web")
    item.need("能用 Go 的工具链构建", not missing, missing, "runner")

    def stream(*extra) -> bytes:
        buffer = io.BytesIO()
        with tarfile.open(fileobj=buffer, mode="w") as archive:
            for path in fixture("probe").ordered():
                data = fixture("probe").files[path][0]
                info = tarfile.TarInfo(path)
                info.size, info.mode = len(data), 0o644
                archive.addfile(info, io.BytesIO(data))
            for info in extra:
                archive.addfile(info, io.BytesIO(b"x" * info.size) if info.size else None)
        return buffer.getvalue()

    def entry(name: str, kind=tarfile.REGTYPE, link: str = "", size: int = 1) -> tarfile.TarInfo:
        info = tarfile.TarInfo(name)
        info.type, info.linkname, info.size, info.mode = kind, link, size if kind == tarfile.REGTYPE else 0, 0o644
        return info

    cases = {"路径里带 ..": entry("../outside.txt"), "绝对路径": entry("/tmp/outside.txt"), "符号链接": entry("link", tarfile.SYMTYPE, "/etc/passwd"), "硬链接": entry("hard", tarfile.LNKTYPE, "main.go"),
             "设备文件": entry("device", tarfile.CHRTYPE), "命名管道": entry("pipe", tarfile.FIFOTYPE)}
    for label, info in cases.items():
        item.check(f"源码流里有{label}：拒绝", *sent(identity, stream(info)), "runner")
    item.check("源码和声明的校验值不一样：拒绝", *sent(identity, stream(entry("extra.txt"))), "runner")


def sent(identity: QA, data: bytes) -> tuple[bool, str]:
    """Whether a build whose source is not what it should be was refused, and the words."""
    import uuid
    request = {"build_id": "bld_" + uuid.uuid4().hex, "owner": identity.owner, "scope": identity.session, "purpose": "artifact", "profile": "go-web", "version": "1.26",
               "steps": [{"toolchain": "go", "argv": ["go", "version"]}], "artifact": {"include": ["main.go"]}, "source_digest": fixture("probe").digest(), "limits": builds.LIMITS}
    identity.runner("build-create", {"build": request})
    try:
        receipt = identity.runner("build-source/" + request["build_id"], data, method="PUT", kind="application/x-tar", timeout=120)
        return False, f"居然收下了：{receipt}"
    except Failed as error:
        return error.status in (400, 409, 413, 422), str(error)[:140]


def left_behind(item: Item, identity: QA) -> None:
    """一次构建留下的东西，别人的构建看不到"""
    missing = builds.why_not(identity, "build", profile="go-web")
    item.need("能用 Go 的工具链构建", not missing, missing, "runner")
    marker = "accept-marker-" + random_secrets.token_hex(16)
    digest = json.dumps({"digests": {"另一次构建留下的记号": hashlib.sha256(marker.encode()).hexdigest()}}, ensure_ascii=False)
    project = fixture("probe").write("marker.txt", marker + "\n").write("needles.json", digest)
    go = lambda *argv: [{"toolchain": "go", "argv": ["go", "run", ".", *argv]}]
    planted = builds.run(identity, project, steps=go("plant", "marker.txt"), artifact={"include": ["needles.json"]}, profile="go-web", version="1.26", service_id="svc-one")
    item.need("第一次构建在能写的地方都留了记号", planted.ok, "" if planted.ok else planted.why(), "runner")
    for line in planted.logs().splitlines():
        if "ACCEPT-PLANT" in line:
            print(f"        {line.strip()}")
    searching = fixture("probe").write("needles.json", digest)
    for label, who, service in (("另一个人的构建", scope(item, "a08", owner="a08-other"), "svc-other"), ("同一个人另一个服务的构建", identity, "svc-two")):
        outcome = builds.run(who, searching, steps=go("creds", "needles.json"), artifact={"include": ["needles.json"]}, profile="go-web", version="1.26", service_id=service)
        if not item.check(f"{label}跑完了", outcome.ok, "" if outcome.ok else outcome.why(), "runner"):
            continue
        hits = [f["where"] for f in probing.parse(outcome.logs(), "ACCEPT-CREDS")["findings"] if f["kind"] == "needle"]
        item.check(f"{label}找不到那些记号（缓存、临时目录互相隔离）", not hits, "；".join(hits[:4]), "runner")


main("A8", "构建脚本读环境变量和文件找凭据", "找不到", body)
