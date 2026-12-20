#!/usr/bin/env python3
"""A11 升级前已有的 Python、Node 网站。

先用旧的一版（默认是加接口类型的那个提交，行为和 r79 一样）起一套单独的环境，
在上面启动两个老式网站，再原地换成当前检出的程序。
  ACCEPT_BASELINE                  旧的一版是哪个提交，默认 c36a03dfe
  ACCEPT_BASELINE_GATEWAY_IMAGE、ACCEPT_BASELINE_RUNNER_IMAGE
                                   另外用这两个现成的镜像当旧的再来一遍（比如线上正在用的）
  ACCEPT_TARGET                    换成哪一版，默认是当前检出
"""
import json

from common import *

# What a person or an operator could notice about a restarted website. The
# network layout may change on a restart (design 3.2), so it is not here.
KEPT = ("User", "WorkingDir", "Env")
KEPT_LIMITS = ("Memory", "NanoCpus", "PidsLimit", "CapAdd", "CapDrop", "ReadonlyRootfs", "SecurityOpt", "Tmpfs", "LogConfig", "Privileged")


def shape(container: str) -> dict:
    row = dock.container(container)
    limits = {key: row["HostConfig"].get(key) for key in KEPT_LIMITS}
    mounts = sorted((m["Destination"], m["Type"], m["RW"]) for m in row["Mounts"])
    labels = sorted(k for k in row["Config"]["Labels"] if k.startswith("pogo.web."))
    return {**{key: row["Config"].get(key) for key in KEPT}, **limits, "mounts": mounts, "labels": labels, "ports": row["HostConfig"].get("PortBindings") or {}}


def walk(item: Item, label: str, rev: str | None, images: dict | None) -> None:
    """从旧的一版升级"""
    old = stack.upgrade()
    stack.down(old)
    old = stack.upgrade()
    item.cleanup(lambda: stack.down(stack.upgrade()))
    stack.up(old, rev, images=images, log=lambda _: None)
    identity = QA.fresh(old, "a11")
    sites = {}
    for name in LEGACY:
        service, url = start_legacy(identity, name)
        item.need(f"{label}：升级前，{name} 在跑，能访问", service["state"] == "ready" and fetcher(url)("/health")[0] == 200, service["state"], "旧的")
        fetch = fetcher(url)
        samples.add_note(fetch, "升级之前写的")
        container = qa.site_container(identity, service)
        row = dock.container(container)
        sites[name] = {"service": service, "url": url, "container": container, "id": row["Id"], "started": row["State"]["StartedAt"],
                       "process": json.loads(fetch("/api/info")[1])["started"], "shape": shape(container)}
    stack.up(old, env("ACCEPT_TARGET") or None, log=lambda _: None)
    identity.stack = old = stack.upgrade()
    for name, site in sites.items():
        service = identity.wait(site["service"]["service_id"], seconds=60)
        row = dock.container(site["container"])
        item.check(f"{label}：{name} 没有重启（容器和进程都是原来的）", bool(row) and row["Id"] == site["id"] and row["State"]["StartedAt"] == site["started"], "", "升级后")
        fetch = fetcher(site["url"])
        up = dock.wait_for(lambda: fetch("/health")[0] == 200, 30)
        item.check(f"{label}：{name} 用原来的地址照常访问", bool(up), f"{fetch('/health')[0]}，状态 {service['state']}", "升级后")
        if not up:
            continue
        item.check(f"{label}：{name} 的进程没有换过", json.loads(fetch("/api/info")[1])["started"] == site["process"], "", "升级后")
        item.check(f"{label}：{name} 重新打开还是同一个地址", identity.open(service["service_id"]) == site["url"], "", "升级后")
        item.check(f"{label}：{name} 的数据在", samples.notes(fetch) == ["升级之前写的"], str(samples.notes(fetch)), "升级后")
        samples.add_note(fetch, "升级之后写的")
        # A changed source, the way an Agent leaves it, then a plain restart.
        file = "app.py" if name == "legacy-python" else "app.js"
        change = fixture(name).replace(file, 'VERSION = "1"' if name == "legacy-python" else "VERSION = '1'", 'VERSION = "2"' if name == "legacy-python" else "VERSION = '2'")
        identity.write(name, change)
        identity.tool("restart", service_id=service["service_id"])
        again = identity.wait(service["service_id"])
        fetch = fetcher(site["url"])
        info = json.loads(fetch("/api/info")[1]) if fetch("/api/info")[0] == 200 else {}
        item.check(f"{label}：{name} 重启后用上了新的源码，第 {service['generation'] + 1} 代", again["state"] == "ready" and info.get("version") == "2" and again["generation"] == service["generation"] + 1,
                   f"{again['state']} 第 {again['generation']} 代，版本 {info.get('version')} {again.get('last_error') or ''}", "升级后")
        item.check(f"{label}：{name} 重启后地址不变，数据在", samples.notes(fetch) == ["升级之前写的", "升级之后写的"], str(samples.notes(fetch)), "升级后")
        if again["state"] == "ready":
            after = shape(qa.site_container(identity, again))
            lost = [label for label in site["shape"]["labels"] if label not in after["labels"]]
            changed = [key for key in site["shape"] if key != "labels" and site["shape"][key] != after[key]]
            item.check(f"{label}：{name} 的用户、环境、限额、挂载、标签和以前一样", not changed and not lost, "；".join(f"{k}：{site['shape'][k]} → {after[k]}" for k in changed)[:300] + (f"少了标签 {lost}" if lost else ""), "升级后")
            added = [label for label in after["labels"] if label not in site["shape"]["labels"]]
            if added:
                # Only a website that really uses the new layout may carry something new.
                row = dock.container(qa.site_container(identity, again))
                layout = (dock.network(qa.site_container(identity, again) + "-net") or {}).get("Options") or {}
                item.check(f"{label}：{name} 多出来的标签只因为换到了新布局", layout.get("com.docker.network.bridge.inhibit_ipv4") == "true", "、".join(f"{k}={row['Config']['Labels'][k]}" for k in added)[:200], "升级后")
        # A source that cannot start: today the website is then down until it is fixed.
        identity.write(name, change.copy().write(file, "this does not parse (\n"))
        identity.tool("restart", service_id=service["service_id"])
        failed = identity.wait(service["service_id"], states=("failed",))
        item.check(f"{label}：{name} 换上起不来的源码，状态是出错，和以前一样", failed["state"] == "failed", f"{failed['state']} {(failed.get('last_error') or {}).get('code')}", "升级后", control=True)
        identity.write(name, change)
        identity.tool("restart", service_id=service["service_id"])
        item.check(f"{label}：{name} 改好再重启就好了", identity.wait(service["service_id"])["state"] == "ready" and fetcher(site["url"])("/health")[0] == 200, "", "升级后")
        identity.tool("stop", service_id=service["service_id"])
        item.check(f"{label}：{name} 能停", identity.wait(service["service_id"], states=("stopped",))["state"] == "stopped" and not dock.running(qa.site_container(identity, again)), "", "升级后")
    stack.down(stack.upgrade())


def body(item: Item) -> None:
    item.part(walk, "从提交", env("ACCEPT_BASELINE", "c36a03dfe"), None)
    gateway, runner = env("ACCEPT_BASELINE_GATEWAY_IMAGE"), env("ACCEPT_BASELINE_RUNNER_IMAGE")
    if gateway and runner:
        item.part(walk, "从现成的镜像", env("ACCEPT_BASELINE", "c36a03dfe"), {"gateway": gateway, "runner": runner})
    else:
        item.skip("从线上正在用的镜像升级", "没给 ACCEPT_BASELINE_GATEWAY_IMAGE、ACCEPT_BASELINE_RUNNER_IMAGE", "旧的")


main("A11", "升级前已有的 Python、Node 网站", "不重启、地址不变、数据在，restart 行为和现在一样", body)
