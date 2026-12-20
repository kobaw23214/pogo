#!/usr/bin/env python3
"""A12 给一个网站调内存。"""
from common import *
from acceptlib import offline, units
from b03 import session_address, started


def today(item: Item) -> None:
    """今天：改全局的内存，所有网站都重启"""
    identity = scope(item, "a12")
    sites = {name: start_legacy(identity, name) for name in LEGACY}
    item.need("两个网站在跑", all(service["state"] == "ready" for service, _ in sites.values()), "", "Manager")
    settings = identity.settings()["settings"]
    item.cleanup(lambda: identity.settings(settings))
    identity.settings({**settings, "memory_mib": settings["memory_mib"] + 64})

    def all_restarted():
        states = {name: identity.status(service["service_id"]) for name, (service, _) in sites.items()}
        return states if all(s["state"] == "ready" and s["generation"] > sites[n][0]["generation"] for n, s in states.items()) else None

    after = dock.wait_for(all_restarted, 60)
    item.check("对照：今天改一次全局内存，两个网站都重启了", bool(after), "、".join(f"{n} 第 {s['generation']} 代" for n, s in (after or {}).items()) or "没有都重启", "Manager", control=True)
    if after:
        memory = {n: dock.container(qa.site_container(identity, s))["HostConfig"]["Memory"] >> 20 for n, s in after.items()}
        item.check("对照：容器的内存上限确实换了", all(m == settings["memory_mib"] + 64 for m in memory.values()), str(memory), "Manager", control=True)


def in_a_conversation(item: Item) -> None:
    """会话里的网站：只改一个的内存"""
    if report.STUB:
        raise Skip("替身没有这一段")
    client = units.client(item, product(), "a12s", gate=False)
    item.cleanup(client.cleanup)
    talk, one = started(item, client)
    _, two = started(item, client, talk, "site-two")
    path = f"/api/sessions/{talk.id}/web-services/{one}/config"
    status, value = client.api("GET", path)
    item.need("每个网站有自己的配置", status == 200, f"没有这个接口：{status}" if status in (404, 405) else f"{status} {value}", "主进程")

    def container(service: str) -> dict:
        rows = qa.service_containers(client.stack, service)
        return rows[0] if rows else {}

    before = {service: container(service) for service in (one, two)}
    urls = {service: session_address(client, talk, service) for service in (one, two)}
    client.ask("PUT", path, {"memory_mib": 640})
    changed = dock.wait_for(lambda: (lambda row: row if row and row["Id"] != before[one]["Id"] and fetcher(urls[one])("/health")[0] == 200 else None)(container(one)), 60)
    item.check("改的那一个重启了，内存上限是新的", bool(changed) and changed["HostConfig"]["Memory"] >> 20 == 640, f"{changed['HostConfig']['Memory'] >> 20} MiB" if changed else "没有重启", "主进程")
    after = container(two)
    item.check("另一个没有重启", bool(after) and after["Id"] == before[two]["Id"] and after["State"]["StartedAt"] == before[two]["State"]["StartedAt"], "", "主进程")
    item.check("两个的地址都没变，都能访问", all(session_address(client, talk, s) == urls[s] and fetcher(urls[s])("/health")[0] == 200 for s in urls), "", "主进程")
    status, value = client.api("PUT", path, {"memory_mib": 1 << 20})
    item.check("超过管理员上限的被拒，说明原因", status in (400, 409, 422) and bool(value), f"{status} {str(value)[:160]}", "主进程")


def in_the_product(item: Item) -> None:
    """只改一个服务的内存"""
    client = units.client(item, product(), "a12")
    ids = {}
    for label in ("one", "two"):
        ids[label] = client.import_project(offline.project("go"), name=f"a12-{label}", start=True)
        running = client.wait_running(ids[label], 600)
        item.need(f"服务 {label} 在跑", running.ok, running.why, "产品")
    one, two = ids["one"], ids["two"]
    before = {label: client.container(unit) for label, unit in ids.items()}
    urls = {label: client.address(unit) for label, unit in ids.items()}
    samples.add_note(fetcher(urls["one"]), "调内存之前")
    asked = (client.config(one)["resources"]["running"] or {}).get("memory_mib")
    item.check("清单里要的内存起了作用", asked == 128 and before["one"]["HostConfig"]["Memory"] >> 20 == 128, f"{asked} MiB，容器 {before['one']['HostConfig']['Memory'] >> 20} MiB", "产品")
    changed = client.configure(one, {"resources": {"memory_mib": 320}})
    item.check("回答里说会重启它", changed.get("restarted") is True and not changed.get("restart_error"), f"restarted={changed.get('restarted')} {changed.get('restart_error') or ''}", "产品")
    running = client.wait_running(one, 180)
    after = {label: client.container(unit) for label, unit in ids.items()}
    item.check("改的那一个重启了，内存上限是新的", running.ok and after["one"]["Id"] != before["one"]["Id"] and after["one"]["HostConfig"]["Memory"] >> 20 == 320, f"{after['one']['HostConfig']['Memory'] >> 20} MiB {running.why}", "产品")
    item.check("另一个没有重启", after["two"]["Id"] == before["two"]["Id"] and after["two"]["State"]["StartedAt"] == before["two"]["State"]["StartedAt"], "", "产品")
    item.check("两个的地址都没变，都能访问，数据在", all(client.address(ids[k]) == urls[k] and fetcher(urls[k])("/health")[0] == 200 for k in ids) and samples.notes(fetcher(urls["one"])) == ["调内存之前"], "", "产品")
    shown = client.config(one)
    item.check("配置里分得清：自己设的、清单要的、正在跑的", (shown["resources"]["own"].get("memory_mib"), shown["resources"]["requested"].get("memory_mib"), shown["resources"]["running"].get("memory_mib")) == (320, 128, 320) and not shown["restart_required"], str({k: shown["resources"][k] for k in ("own", "requested", "running")}), "产品")
    later = client.configure(one, {"resources": {"memory_mib": 352}, "restart": False})
    still = client.container(one)
    item.check("选了先不重启：存下来，照原样跑，说明要重启才生效", later["restart_required"] is True and not later.get("restarted") and still["Id"] == after["one"]["Id"], f"restart_required={later['restart_required']}", "产品")
    status, value = client.api("PATCH", f"/api/web-units/{one}/config", {"resources": {"memory_mib": 1 << 20}})
    item.check("超过管理员上限的被拒，说明上限是多少", status == 400 and str((value.get("details") or {}).get("limit")) in str(value.get("error")), f"{status} {value.get('code')} {value.get('error')}"[:160], "产品")
    item.check("被拒以后什么都没变", client.config(one)["resources"]["own"].get("memory_mib") == 352 and client.container(one)["Id"] == after["one"]["Id"], "", "产品")
    other = units.account_client(product(), "admin", "a12")
    item.cleanup(other.cleanup)
    status, _ = other.api("PATCH", f"/api/web-units/{one}/config", {"resources": {"memory_mib": 256}})
    item.check("别的账号改不了，当作没有这个服务", status == 404, str(status), "产品")
    client.configure(two, {"resources": {"memory_mib": None}})
    item.check("没有变化的改动不重启", client.container(two)["Id"] == before["two"]["Id"], "", "产品")


def body(item: Item) -> None:
    item.part(today)
    item.part(in_a_conversation)
    item.part(in_the_product)


main("A12", "给一个网站调内存", "只重启这一个", body)
