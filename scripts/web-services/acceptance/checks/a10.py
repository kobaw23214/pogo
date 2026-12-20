#!/usr/bin/env python3
"""A10 没配 Java 镜像。"""
import json

from common import *
from acceptlib import units

JAVA = {"project_root": "legacy-python", "profile": "java-web", "start_argv": ["java", "-jar", "app.jar"]}


def refusal(call) -> tuple[str, str]:
    """The error code and message of a call that must be refused ('' when it was accepted)."""
    try:
        call()
    except Failed as error:
        return error.code or "（没有错误码）", error.message
    return "", "居然接受了"


def not_offered(item: Item, label: str) -> None:
    """工具、Manager、runner 都不提供 Java"""
    identity = scope(item, "a10")
    identity.write("legacy-python", fixture("legacy-python"))
    described = identity.describe()
    profiles = described["input_schema"]["properties"]["profile"]["enum"]
    item.check(f"{label}：工具的类型里没有 Java", not any("java" in p for p in profiles), "、".join(profiles), "工具")
    item.check(f"{label}：工具说明里不提供 Java", "java-web" not in json.dumps(described, ensure_ascii=False), "", "工具")
    code, message = refusal(lambda: identity.tool("start", name="java", **JAVA))
    item.check(f"{label}：经工具硬传，报 PROFILE_UNAVAILABLE", code == "PROFILE_UNAVAILABLE", f"{code} {message}", "工具")
    service, _ = start_legacy(identity, "legacy-python")
    code, message = refusal(lambda: identity.tool("restart", service_id=service["service_id"], replacement_spec=JAVA))
    item.check(f"{label}：重启时硬换成 Java，报 PROFILE_UNAVAILABLE", code == "PROFILE_UNAVAILABLE", f"{code} {message}", "工具")
    item.check(f"{label}：被拒以后，原来的网站照常", identity.wait(service["service_id"])["state"] == "ready", "", "工具")
    direct = Direct(identity, {"name": "java", "health_path": "/health", **JAVA}, archive=fixture("legacy-python").tar(root=False))
    item.cleanup(direct.remove)
    code, message = refusal(direct.start)
    item.check(f"{label}：绕过主进程直接让 runner 启动，也报 PROFILE_UNAVAILABLE", code == "PROFILE_UNAVAILABLE", f"{code} {message}", "runner")
    item.check(f"{label}：拒绝时说了原因", bool(message) and message != "居然接受了", message, "runner")
    capabilities = identity.runner_capabilities()
    if capabilities is None:
        item.skip(f"{label}：能力清单里 Java 不可用", "runner 还没有 capabilities（404）", "runner")
        return
    rows = [r for r in capabilities.get("profiles") or [] if r["profile"] == "java-web"]
    item.check(f"{label}：能力清单里 Java 不可用", not any(r.get("run") for r in rows), json.dumps(rows, ensure_ascii=False)[:200] if rows else "没有列出来", "runner")
    if label == "配了但镜像不在":
        item.check(f"{label}：写明了缺什么", bool(rows) and all(r.get("reason") for r in rows), "；".join(r.get("reason", "") for r in rows), "runner")
    if "build" in (capabilities.get("features") or []):
        code, message = refusal(lambda: builds.run(identity, samples.tree("java"), wait=False))
        item.check(f"{label}：构建也报 PROFILE_UNAVAILABLE", code == "PROFILE_UNAVAILABLE", f"{code} {message}", "runner")


def without(item: Item) -> None:
    """登记表里没有 Java"""
    if core().features.get("registry_flag"):
        stack.reconfigure(item, stack.core, java="no")
    not_offered(item, "没配 Java")


def broken(item: Item) -> None:
    """登记表里有 Java，但镜像不在"""
    if not core().features.get("registry_flag"):
        item.skip("配了但镜像不在", "这个 runner 没有登记表参数，配不了", "runner")
        return
    stack.reconfigure(item, stack.core, java="broken")
    not_offered(item, "配了但镜像不在")


def pages(item: Item) -> None:
    """页面拿到的类型里没有 Java"""
    if product().features.get("registry_flag"):
        stack.reconfigure(item, stack.product, java="no")
    client = units.client(item, product(), "a10", account="admin", gate=False)
    status, value = client.api("GET", "/api/web-services/settings")
    profiles = value.get("available_profiles") if isinstance(value, dict) else None
    item.check("管理员设置页拿到的类型里没有 Java", status == 200 and profiles is not None and not any("java" in p for p in profiles), f"{status} {profiles}", "产品")
    status, value = client.api("GET", "/api/web-services/capabilities")
    if status == 404:
        item.skip("能力清单的页面接口里没有 Java", "还没有 GET /api/web-services/capabilities", "产品")
    else:
        rows = [r for r in (units.pick(value, "profiles", default=[]) or []) if r.get("profile") == "java-web" and r.get("run")]
        item.check("能力清单的页面接口里没有能用的 Java", status == 200 and not rows, f"{status} {rows}", "产品")


def body(item: Item) -> None:
    item.part(without)
    item.part(broken)
    item.part(pages)


main("A10", "没配 Java 镜像", "工具和页面里没有 Java；硬传报 PROFILE_UNAVAILABLE", body)
