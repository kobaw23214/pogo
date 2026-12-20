#!/usr/bin/env python3
"""B10 导出包拿到没有 pogo 的机器。

“没有 pogo 的机器”在这里是一个只有 Docker 的空目录：按包里的 Dockerfile 构建、运行，
断网，不连这套环境的任何网络。公共基础镜像要本机已经有（脚本不拉镜像）；缺的可以用
ACCEPT_DELIVERY_BASES=公共镜像名=本机镜像名（逗号分隔）顶替，否则那一种记作跳过。
真的换一台机器再做一遍的办法在 README。
"""
import hashlib
import json
import re
import secrets as random_secrets
import tempfile
import urllib.parse

from common import *
from acceptlib import offline, proxy, units
from acceptlib.settings import port

PORT = port("ACCEPT_DELIVERY_PORT", 29777)
ADDRESSES = re.compile(rb"/_pogo/web/[0-9a-f]{48}|" + re.escape(PREFIX.rstrip("-")).encode() + rb"|ws_[0-9a-f]{32}")


def body(item: Item) -> None:
    """按包里的 Dockerfile 能构建、能跑"""
    client = units.client(item, product(), "b10")
    secret = "accept-" + random_secrets.token_urlsafe(24)
    repository = env("ACCEPT_REPOSITORY_URL")
    probe = client.import_project(samples.tree("go"), name="b10-probe", start=False)
    status, said = client.raw("GET", f"/api/web-units/{probe}/export?kind=delivery")
    if status == 501:
        item.need("导出得了交付包", False, f"交付包还没有做：{said.decode(errors='replace')[:200]}", "交付包")
    for name in ("go", "java", "node", "python"):
        title = samples.TITLE[name]
        project = offline.project(name)
        unit = client.import_project(project, name=f"b10-{name}", start=False)
        client.set_secret(unit, "API_TOKEN", secret)
        client.action(unit, "start")
        running = client.wait_running(unit, 900)
        if not item.check(f"{title}：服务在跑", running.ok, running.why, "产品"):
            continue
        samples.add_note(fetcher(client.address(unit)), "不该进包的运行数据")
        data = client.export(unit, "delivery")
        package = units.unzip(data)
        wanted = ["MANIFEST.json", "Dockerfile", "README.md", "SHA256SUMS"]
        item.check(f"{title}：包里有 source/、artifacts/、MANIFEST.json、Dockerfile、README.md、SHA256SUMS",
                   all(f in package.files for f in wanted) and any(p.startswith("source/") for p in package.files) and any(p.startswith("artifacts/") for p in package.files),
                   "、".join(sorted({p.split("/")[0] for p in package.files})), "交付包")
        sums = dict(reversed(line.split(None, 1)) for line in package.text("SHA256SUMS").splitlines() if line.strip()) if "SHA256SUMS" in package.files else {}
        wrong = [p for p, digest in sums.items() if hashlib.sha256(package.files.get(p.lstrip("*"), (b"", False))[0]).hexdigest() != digest]
        missed = [p for p in package.files if p not in {k.lstrip("*") for k in sums} and p != "SHA256SUMS"]
        item.check(f"{title}：校验值一致，一个不漏", bool(sums) and not wrong and not missed, f"不一致 {wrong[:3]}，没列 {missed[:3]}", "交付包")
        everything = units.unzipped(data)
        item.check(f"{title}：搜不到密钥", secret.encode() not in everything, "", "交付包")
        item.check(f"{title}：搜不到运行数据", "不该进包的运行数据".encode() not in everything, "", "交付包")
        item.check(f"{title}：搜不到预览地址和内部的名字", not ADDRESSES.search(everything), str(ADDRESSES.search(everything)), "交付包")
        if repository:
            item.check(f"{title}：搜不到仓库地址", repository.encode() not in everything, "", "交付包")
        manifest = json.loads(package.text("MANIFEST.json")) if "MANIFEST.json" in package.files else {}
        item.check(f"{title}：MANIFEST 写了版本、工具链、构建命令、依赖清单", all(word in json.dumps(manifest).lower() for word in ("version", "toolchain", "build", "depend")), "、".join(manifest)[:160], "交付包")
        bases = base_images(package.text("Dockerfile") if "Dockerfile" in package.files else "")
        private = [b for b in bases if "pogo" in b or "claude-" in b or b.startswith("sha256:")]
        item.check(f"{title}：Dockerfile 用的是没有 pogo 的机器也拉得到的镜像", bool(bases) and not private, "、".join(private or bases), "交付包")
        run_it(item, title, name, package, bases)


def built_through_the_proxy(item: Item) -> None:
    """经依赖代理构建出来的包里，搜不到配的仓库地址"""
    if report.STUB:
        raise Skip("替身没有这一段")
    why = proxy.why_not(product())
    if why or env("ACCEPT_REPOSITORIES") == "none":
        raise Skip(why or "说了不联网（ACCEPT_REPOSITORIES=none）")
    proxy.use(item, "online", stack.product)
    client = units.client(item, product(), "b10p")
    hosts = sorted({urllib.parse.urlsplit(r["url"]).netloc for r in proxy.repositories().values()} | {h for r in proxy.repositories().values() for h in r.get("file_hosts", [])} | {"pogo-deps"})
    for name in ("java", "node", "python", "go"):
        title = samples.TITLE[name]
        project = samples.tree(name)
        unit = client.import_project(project, name=f"b10p-{name}", start=True)
        running = client.wait_running(unit, samples.manifest(project)["start_timeout_seconds"] + 600)
        if not item.check(f"{title}：经代理构建、启动", running.ok, running.why, "产品"):
            continue
        data = client.export(unit, "delivery")
        everything = units.unzipped(data)
        if name == "node":
            item.check("对照：包里找得到项目自带的锁文件写的地址（搜得到地址）", b"registry.npmjs.org" in everything, "", "探测", control=True)
        item.check(f"{title}：对照：包里搜得到这个样例自己的名字", f"sample-{name}".encode() in everything, "", "探测", control=True)
        found = [h for h in hosts if h.encode() in everything]
        item.check(f"{title}：包里搜不到仓库地址和代理的别名", not found, "、".join(found) or f"查了 {len(hosts)} 个", "交付包")


def base_images(dockerfile: str) -> list[str]:
    """The images a Dockerfile starts from, leaving out the names of its own stages."""
    froms = re.findall(r"^FROM\s+(?:--\S+\s+)*(\S+)(?:[ \t]+AS[ \t]+(\S+))?", dockerfile, re.M | re.I)
    stages = {stage for _, stage in froms if stage}
    return list(dict.fromkeys(image for image, _ in froms if image not in stages))


def stand_ins() -> dict[str, str]:
    return dict(pair.split("=", 1) for pair in env("ACCEPT_DELIVERY_BASES").split(",") if "=" in pair)


def run_it(item: Item, title: str, name: str, package: Tree, bases: list[str]) -> None:
    """Build and run the package with nothing but Docker, and no network."""
    given = stand_ins()
    absent = [b for b in bases if b not in given and not dock.image(b)]
    if absent:
        item.skip(f"{title}：按包里的 Dockerfile 构建、运行", "本机没有公共基础镜像 " + "、".join(absent) + "（脚本不拉镜像；用 ACCEPT_DELIVERY_BASES 指定顶替的）", "交付包")
        return
    contexts = []
    for base in bases:
        if base in given:
            item.note(f"{title}：{base} 用本机镜像顶替", given[base], "交付包")
            contexts += ["--build-context", f"{base}=docker-image://{given[base]}"]
    image, container = f"{PREFIX}delivery:{name}", f"{PREFIX}delivery-{name}"
    dock.guard(image, container)
    item.cleanup(lambda: (dock.remove_containers([container]), dock.run("rmi", "-f", image, check=False)))
    with tempfile.TemporaryDirectory() as folder:
        for path, (data, executable) in package.files.items():
            target = Path(folder) / path
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(data)
            target.chmod(0o755 if executable else 0o644)
        built = dock.run("build", "-q", "--network", "none", *contexts, "-t", image, folder, check=False, timeout=1200)
        if not item.check(f"{title}：按包里的 Dockerfile 能构建", built.returncode == 0, built.stderr.decode(errors="replace")[-300:] if built.returncode else "", "交付包"):
            return
    dock.remove_containers([container])
    dock.run("run", "-d", "--name", container, "-p", f"127.0.0.1:{PORT}:8080", "-e", "PORT=8080", "-e", "SERVER_PORT=8080", "-e", "HOST=0.0.0.0", "-e", "APP_MODE=demo", image)
    fetch = fetcher(f"http://127.0.0.1:{PORT}")
    up = dock.wait_for(lambda: fetch("/health")[0] == 200, 90)
    item.check(f"{title}：没有 pogo 也能跑，健康检查 200", bool(up), dock.logs(container, 10)[-200:] if not up else "", "交付包")
    if up:
        wrong = samples.check_running(fetch, name)
        item.check(f"{title}：功能正常", not wrong, "；".join(wrong), "交付包")
    dock.remove_containers([container])


def both(item: Item) -> None:
    item.part(body)
    item.part(built_through_the_proxy)


main("B10", "导出包拿到没有 pogo 的机器", "按 README 能跑；校验值一致；搜不到密钥和仓库地址", both)
