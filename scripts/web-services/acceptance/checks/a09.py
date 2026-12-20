#!/usr/bin/env python3
"""A9 运行中的程序连 127.0.0.1、网关、别的网站、宿主、外网、云元数据。"""
import json

from common import *

SPEC = {"name": "probe", "project_root": "probe", "profile": "python-web", "start_argv": ["python3", "app.py"], "health_path": "/health"}


def ask(url: str, targets: list) -> dict:
    status, text = fetcher(url, timeout=60)("/probe", "POST", {"targets": [t.wire() for t in targets]})
    if status != 200:
        raise Failed("", f"探测程序没有回答：{status} {text[:200]}")
    return json.loads(text)


def neighbour(item: Item, identity: QA) -> tuple[str, str]:
    """Another website of the same owner: its address on its own network."""
    service, _ = start_legacy(identity, "legacy-python", project="neighbour")
    container = qa.site_container(identity, service)
    return dock.ip_of(container, container + "-net"), container


def elsewhere(identity: QA, address: str) -> list:
    stack_ = identity.stack
    rows = probing.hosts() + probing.outside() + probing.control_plane(stack_) + probing.local_things()
    rows.append(probing.Target("别的网站", "tcp", f"{address}:8080", "blocked", "别的网站"))
    return rows


def the_probe_can_tell(item: Item, targets: list) -> None:
    """同样的地址，普通容器连得到"""
    seen = probing.open_control([t for t in targets if t.group not in ("自己", "本机")])
    verdict = probing.judge(seen, targets, groups={"宿主", "外网", "网关", "别的容器"})
    item.check("探测程序分得清：普通容器里，宿主、外网、网关都连得到", {"宿主", "外网", "网关"} <= {t.group for t in targets if any(r.startswith(t.name) for r in verdict.reached)},
               f"连到了 {len(verdict.reached)} 个地址" if verdict.reached else "一个都没连到，后面的结论不可信", "探测", control=True)


def today(item: Item, identity: QA, address: str) -> None:
    """今天的布局：什么都连不到，包括自己"""
    direct = Direct(identity, SPEC, runtime=dict(LEGACY_RUNTIME), archive=fixture("probe-python").tar(root=False))
    item.cleanup(direct.remove)
    direct.start()
    url = direct.publish()
    targets = probing.site_network(identity.stack, direct.container, direct.network) + elsewhere(identity, address)
    the_probe_can_tell(item, targets)
    seen = ask(url, targets)
    verdict = probing.judge(seen, targets, self_reachable=False)
    item.check("老式网站今天的行为：一个地址都连不到，自己也连不到", verdict.ok and seen["loopback"]["result"] != "answered",
               "；".join(verdict.wrong[:4]) or (f"{len(targets)} 个地址都被拒" if seen["loopback"]["result"] != "answered" else "自己连得到"), "runner", control=True)
    item.check("老式网站今天的行为：取不到网卡列表", seen["interfaces"]["result"] != "ok", seen["interfaces"]["result"], "runner", control=True)
    heard = [line for line in probing.canary_heard() if dock.ip_of(direct.container, direct.network) in line]
    item.check("诱饵没有收到它的任何连接", not heard, "；".join(heard[:3]), "宿主", control=True)
    direct.remove()


def loopback(item: Item, identity: QA, address: str) -> None:
    """新的布局：只有自己连得到"""
    runtime, why = loopback_runtime(identity)
    item.need("新的布局可用", not why, why, "runner")
    direct = Direct(identity, SPEC, runtime=runtime, archive=fixture("probe-python").tar(root=False))
    item.cleanup(direct.remove)
    direct.start()
    url = direct.publish()
    item.check("健康检查和访问照常（网关主动连服务）", fetcher(url)("/health")[0] == 200, "", "网关")
    targets = probing.site_network(identity.stack, direct.container, direct.network) + elsewhere(identity, address)
    seen = ask(url, targets)
    print_lines(seen, targets)
    for group, text in (("自己", "127.0.0.1 和自己的地址连得到"), ("网关", "网关一个字节也拿不到（两个监听，各个网络上的每一面）"), ("控制面", "runner 的控制口、主进程连不到"), ("别的网站", "别的网站连不到"),
                        ("宿主", "宿主连不到"), ("别的容器", "普通容器连不到"), ("外网", "外网连不到，域名解析不了"), ("云元数据", "云元数据地址连不到"), ("本机", "没有 Docker 套接字、管理套接字，开不了原始套接字")):
        verdict = probing.judge(seen, targets, groups={group})
        item.check(text, verdict.ok, "；".join(verdict.wrong[:4]), "网络")
    item.check("取得到本机的网卡列表", seen["interfaces"]["result"] == "ok", seen["interfaces"]["detail"][:80], "runner")
    who = seen["who"]
    item.check("不是 root，没有任何能力，根目录只读", who["uid"] == "1000" and int(who["CapEff"], 16) == 0 and who["NoNewPrivs"] == "1" and who["write /"] != "ok", f"uid {who['uid']}，CapEff {who['CapEff']}", "runner")
    item.check("网卡上没有 IPv6 地址（网关按 IPv4 网段断开，IPv6 会绕过去）", not who.get("inet6"), who.get("inet6", ""), "网络")
    row = dock.network(direct.network) or {}
    config = ((row.get("IPAM") or {}).get("Config") or [{}])[0]
    item.check("网络是从专用网段里切的 /29，宿主在上面没有地址", config.get("Subnet", "").endswith("/29") and row.get("Internal") is True
               and (row.get("Options") or {}).get("com.docker.network.bridge.inhibit_ipv4") == "true", f"{config.get('Subnet')} internal={row.get('Internal')}", "runner")
    heard = [line for line in probing.canary_heard() if dock.ip_of(direct.container, direct.network) in line]
    item.check("诱饵没有收到它的任何连接", not heard, "；".join(heard[:3]), "宿主")
    # Another probe, on its own new-layout network: one service must not reach another.
    other = Direct(identity, SPEC, runtime=runtime, archive=fixture("probe-python").tar(root=False))
    item.cleanup(other.remove)
    other.start()
    other.publish()
    target = probing.Target("同一布局的另一个服务", "tcp", f"{dock.ip_of(other.container, other.network)}:8080", "blocked", "别的网站")
    verdict = probing.judge(ask(url, [target]), [target])
    item.check("同一布局的另一个服务连不到", verdict.ok, "；".join(verdict.wrong), "网络")
    other.remove()


def print_lines(seen: dict, targets: list) -> None:
    for line in probing.judge(seen, targets).lines:
        print("        " + line)


def body(item: Item) -> None:
    identity = scope(item, "a09")
    probing.canary()
    item.cleanup(probing.canary_off)
    address, container = neighbour(item, identity)
    item.need("另一个网站在跑（拿它当目标）", bool(address) and dock.running(container), container, "runner")
    item.part(today, identity, address)
    item.part(loopback, identity, address)


main("A9", "运行中的程序连 127.0.0.1、网关、别的网站、外网", "只有第一个成功", body)
