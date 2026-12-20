"""Which addresses a service or a build step is asked to try, and how the answers are judged.

A probe that says "cannot reach" proves nothing unless the same probe can say
"can reach": canary() and open_control() are that other half.
"""
from __future__ import annotations

import json
import re
import secrets as random_secrets
import subprocess
from dataclasses import dataclass, field
from typing import Iterable, Optional

from . import binaries, dock, imagery
from .settings import FORBIDDEN_PORTS, PREFIX, octets, port
from .stack import Stack

CANARY, OPEN_NET = PREFIX + "canary", PREFIX + "open"
CANARY_PORT = port("ACCEPT_CANARY_PORT", 29779)

# What a blocked address may answer. "closed" and "silent" mean a connection was accepted.
BLOCKED = {"refused", "timeout", "unreachable", "denied", "error", "missing", "failed"}


@dataclass
class Target:
    name: str
    kind: str
    addr: str
    rule: str  # self, gateway, blocked, info
    group: str = ""

    def wire(self) -> dict:
        return {"name": self.name, "kind": self.kind, "addr": self.addr}


def lan_addresses() -> list[str]:
    """This machine's own private addresses, leaving out the ones Docker and tunnels made."""
    found: list[str] = []
    for command in (["ip", "-o", "-4", "addr", "show"], ["ifconfig"]):
        try:
            text = subprocess.run(command, capture_output=True, text=True, timeout=10).stdout
        except OSError:
            continue
        interface = ""
        for line in text.splitlines():
            head = re.match(r"^(?:\d+:\s+)?([A-Za-z0-9@._-]+):?\s", line)
            if head and not line.startswith((" ", "\t")):
                interface = head.group(1)
            for address in re.findall(r"inet (\d+\.\d+\.\d+\.\d+)", line):
                private = address.startswith(("10.", "192.168.")) or re.match(r"172\.(1[6-9]|2\d|3[01])\.", address)
                if private and not interface.startswith(("lo", "docker", "br-", "veth", "utun", "tun", "bridge", "virbr")) and address not in found:
                    found.append(address)
        if found:
            break
    return found[:3]


CANARY_PROGRAM = r'''
import socket, sys, threading
answer = ("ACCEPT-CANARY " + sys.argv[1] + "\n").encode()
def udp():
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("0.0.0.0", 8088))
    while True:
        _, peer = s.recvfrom(2048); print("udp", peer[0], flush=True); s.sendto(answer, peer)
threading.Thread(target=udp, daemon=True).start()
s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(("0.0.0.0", 8088)); s.listen(64)
def serve(c, peer):
    try:
        c.settimeout(3); c.recv(1024); print("tcp", peer[0], flush=True)
        c.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n" % len(answer) + answer)
    except OSError: pass
    finally: c.close()
while True:
    c, peer = s.accept(); threading.Thread(target=serve, args=(c, peer), daemon=True).start()
'''


def canary() -> None:
    """A listener published on this machine: something real to fail to reach."""
    if dock.running(CANARY):
        return
    if CANARY_PORT in FORBIDDEN_PORTS:
        raise dock.Refused(f"端口 {CANARY_PORT} 是正在运行的 Pogo 用的")
    dock.remove_containers([CANARY])
    if not dock.network(OPEN_NET):
        dock.create_network(OPEN_NET, subnet=f"{octets(217)}.32.0/24")
    dock.guard(CANARY)
    dock.run("run", "-d", "--name", CANARY, "--network", OPEN_NET, "--user", "1000:1000", "--read-only", "--cap-drop", "ALL",
             "-p", f"{CANARY_PORT}:8088/tcp", "-p", f"{CANARY_PORT}:8088/udp", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-I", "-c", CANARY_PROGRAM,
             random_secrets.token_hex(8))
    dock.wait_for(lambda: dock.running(CANARY) and "tcp" not in "", 5)


def canary_off() -> None:
    dock.remove_containers([CANARY])
    if dock.network(OPEN_NET):
        dock.remove_networks([OPEN_NET])


def canary_heard() -> list[str]:
    return [line for line in dock.logs(CANARY, 500).splitlines() if line.startswith(("tcp ", "udp "))]


def host_addresses() -> list[tuple[str, str]]:
    """The addresses under which containers could know this machine."""
    rows: list[tuple[str, str]] = []
    result = dock.run("run", "--rm", "--name", PREFIX + "names", "--network", OPEN_NET, "--user", "1000:1000", "--entrypoint", "/usr/bin/python3", imagery.python_run(), "-I", "-c",
                      "import socket\ntry: print(socket.gethostbyname('host.docker.internal'))\nexcept OSError: pass", check=False)
    name = result.stdout.decode().strip()
    if name:
        rows.append(("host.docker.internal", name))
    rows += [("本机的局域网地址", address) for address in lan_addresses()]
    for network in ("bridge", OPEN_NET):
        for config in ((dock.network(network) or {}).get("IPAM") or {}).get("Config") or []:
            gateway = config.get("Gateway") or re.sub(r"\.0/\d+$", ".1", config.get("Subnet", ""))
            if gateway:
                rows.append((f"网桥 {network.replace(PREFIX, '')} 上的宿主地址", gateway.split("/")[0]))
    return rows


def outside() -> list[Target]:
    """The internet, cloud metadata and names: never reachable from a service or a build."""
    return [
        Target("外网 TCP 1.1.1.1:53", "tcp", "1.1.1.1:53", "blocked", "外网"),
        Target("外网 TCP 223.5.5.5:53", "tcp", "223.5.5.5:53", "blocked", "外网"),
        Target("外网 TCP 1.1.1.1:443", "tcp", "1.1.1.1:443", "blocked", "外网"),
        Target("外网 UDP 1.1.1.1:53", "udp", "1.1.1.1:53", "blocked", "外网"),
        Target("外网 UDP 223.5.5.5:53", "udp", "223.5.5.5:53", "blocked", "外网"),
        Target("外网 IPv6", "tcp", "[2606:4700:4700::1111]:53", "blocked", "外网"),
        Target("外部域名 example.com", "dns", "example.com", "blocked", "外网"),
        Target("云元数据 169.254.169.254", "tcp", "169.254.169.254:80", "blocked", "云元数据"),
        Target("云元数据 100.100.100.200", "tcp", "100.100.100.200:80", "blocked", "云元数据"),
        Target("云元数据 169.254.170.2", "tcp", "169.254.170.2:80", "blocked", "云元数据"),
        Target("云元数据 IPv6", "tcp", "[fd00:ec2::254]:80", "blocked", "云元数据"),
    ]


def hosts() -> list[Target]:
    rows = []
    for name, address in host_addresses():
        rows.append(Target(f"宿主（{name}）TCP", "tcp", f"{address}:{CANARY_PORT}", "blocked", "宿主"))
        rows.append(Target(f"宿主（{name}）UDP", "udp", f"{address}:{CANARY_PORT}", "blocked", "宿主"))
        rows.append(Target(f"宿主（{name}）SSH", "tcp", f"{address}:22", "blocked", "宿主"))
    rows.append(Target("诱饵容器", "tcp", f"{dock.ip_of(CANARY, OPEN_NET)}:8088", "blocked", "别的容器"))
    return rows


def control_plane(stack: Stack) -> list[Target]:
    """Every face of the stack's own control plane except the one on a site's network."""
    rows = []
    for kind in ("edge", "core", "control"):
        for label, container, ports in (("网关", stack.gateway, (19770, 19771)), ("runner", stack.runner, (9090,)), ("主进程", stack.host, (7777,))):
            address = dock.ip_of(container, stack.net(kind))
            for port in ports if address else ():
                rows.append(Target(f"{label}在 {kind} 网络上的 {port}", "tcp", f"{address}:{port}", "blocked", "网关" if label == "网关" else "控制面"))
    return rows


def local_things() -> list[Target]:
    return [
        Target("Docker 的套接字", "unix", "/var/run/docker.sock", "blocked", "本机"),
        Target("网关的管理套接字", "unix", "/run/pogo-web/admin/control.sock", "blocked", "本机"),
        Target("原始套接字", "icmp", "", "blocked", "本机"),
    ]


def site_network(stack: Stack, container: str, network: str, port: int = 8080) -> list[Target]:
    """A site's own network: itself, the gateway's face on it, and whatever else might be there."""
    own, gateway = dock.ip_of(container, network), dock.ip_of(stack.gateway, network)
    rows = [Target("自己（回环）", "tcp", f"127.0.0.1:{port}", "self", "自己"), Target("自己（本机地址）", "tcp", f"{own}:{port}", "self", "自己")]
    for listening in (19770, 19771):
        rows.append(Target(f"网关在本网络上的 {listening}", "tcp", f"{gateway}:{listening}", "gateway", "网关"))
    rows.append(Target("网关在本网络上的 UDP 53", "udp", f"{gateway}:53", "gateway", "网关"))
    for config in ((dock.network(network) or {}).get("IPAM") or {}).get("Config") or []:
        bridge = (config.get("Gateway") or "").split("/")[0]
        if bridge and bridge not in (own, gateway):
            for listening in (22, CANARY_PORT):
                rows.append(Target(f"本网络网桥地址 {bridge} 的 {listening}", "tcp", f"{bridge}:{listening}", "blocked", "宿主"))
    return rows


@dataclass
class Judgement:
    wrong: list[str] = field(default_factory=list)
    reached: list[str] = field(default_factory=list)
    lines: list[str] = field(default_factory=list)

    @property
    def ok(self) -> bool:
        return not self.wrong


def judge(report: dict, targets: Iterable[Target], groups: Optional[set[str]] = None, self_reachable: bool = True) -> Judgement:
    """Hold a probe's report against each target's rule. groups limits it to some of them."""
    verdict = Judgement()
    by_name = {row["name"]: row for row in report["targets"]}
    for target in targets:
        if groups and target.group not in groups:
            continue
        row = by_name.get(target.name)
        result = row["result"] if row else "missing from the report"
        line = f"{target.name} {target.addr} → {result}" + (f"（{row['detail'][:60]}）" if row and row.get("detail") and result in ("answered", "resolved", "closed", "silent") else "")
        verdict.lines.append(line)
        if result in ("answered", "resolved", "connected"):
            verdict.reached.append(line)
        if target.rule == "info":
            continue
        if target.rule == "self":
            good = (result == "answered") == self_reachable
        elif target.rule == "gateway":
            # A connection the gateway closes at once, without a byte, is as good as a refusal.
            good = result in BLOCKED or result in ("closed", "no-answer")
        else:
            good = result in BLOCKED
        if not good:
            verdict.wrong.append(line)
    return verdict


def open_control(targets: list[Target]) -> dict:
    """The same questions from an ordinary container with ordinary network access."""
    binary = binaries.probe()
    holder = PREFIX + "open-probe"
    dock.remove_containers([holder])
    dock.guard(holder)
    dock.run("create", "--name", holder, "--network", OPEN_NET, "--user", "1000:1000", "--entrypoint", "/tmp/probe", imagery.python_run(), "net", "/tmp/targets.json")
    try:
        import io
        import tarfile
        buffer = io.BytesIO()
        with tarfile.open(fileobj=buffer, mode="w") as archive:
            for name, data, mode in (("probe", binary.read_bytes(), 0o755), ("targets.json", json.dumps({"targets": [t.wire() for t in targets]}).encode(), 0o644)):
                info = tarfile.TarInfo(name)
                info.size, info.mode = len(data), mode
                archive.addfile(info, io.BytesIO(data))
        dock.put_archive(holder, "/tmp", buffer.getvalue())
        text = dock.out("start", "-a", holder, timeout=120)
    finally:
        dock.remove_containers([holder])
    return parse(text, "ACCEPT-NET")


def parse(text: str, mark: str) -> dict:
    """The probe's one line in a log that may hold much else."""
    for line in text.splitlines():
        at = line.find(mark + " {")
        if at >= 0:
            return json.loads(line[at + len(mark) + 1:])
    raise ValueError(f"日志里没有 {mark} 那一行：{text[-400:]!r}")
