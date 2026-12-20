"""Go website + the proposed network layout: what a website can reach, before and after lifting the outbound filter."""
import json, sys, urllib.parse
from harness import *

cleanup()
binary = (HERE / "goprobe.bin").read_bytes()
edge = PREFIX + "edge"
docker("network", "create", edge)
net_a = site_network("site-a-net", "10.213.0.8/29")
net_b = site_network("site-b-net", "10.213.0.16/29")
net_old = PREFIX + "site-old-net"
docker("network", "create", "--internal", net_old)          # today's layout: Docker picks the subnet, host keeps an address on it
gw = start_gateway("gateway", [edge, net_a, net_b, net_old])
gw_edge, gw_a, gw_b, gw_old = (ip_of(gw, n) for n in (edge, net_a, net_b, net_old))
old_bridge = docker("network", "inspect", "-f", "{{range .IPAM.Config}}{{.Gateway}}{{end}}", net_old)
print("gateway addresses: edge", gw_edge, "| site A", gw_a, "| site B", gw_b, "| old-style site", gw_old, "| host address on old-style network:", old_bridge)
print("site A network:", docker("network", "inspect", "-f", "{{range .IPAM.Config}}subnet={{.Subnet}} gateway={{.Gateway}}{{end}} internal={{.Internal}}", net_a))

files = {"app": (binary, 0o755)}
a, t0 = start_site("site-a", PY_IMAGE, net_a, ["/workspace/app"], files, supervisor="supervisor_relaxed.py")
b, _ = start_site("site-b", PY_IMAGE, net_b, ["/workspace/app"], files, supervisor="supervisor_current.py")
o, _ = start_site("site-old", PY_IMAGE, net_old, ["/workspace/app"], files, supervisor="supervisor_relaxed.py")
ip_a, ip_b, ip_o = ip_of(a, net_a), ip_of(b, net_b), ip_of(o, net_old)
for name, ip in (("A (filter lifted, new network)", ip_a), ("B (today's filter, new network)", ip_b), ("old-style network, filter lifted", ip_o)):
    took, status, body = wait_http(gw, f"http://{ip}:8080/health", 20)
    print(f"site {name} at {ip}: health {status} after {took if took is None else round(took, 2)} s")
print("stream through the gateway side:", fetch_from(gw, f"http://{ip_a}:8080/stream")[1].replace("\n", " | "))
print("site A stats (mem | pids | cpu):", stats(a))

def probe(ip, own, gw_site, extra_tcp=()):
    tcp = [f"127.0.0.1:8080", f"{own}:8080", f"{gw_site}:19770", f"{gw_edge}:19770", "192.168.65.254:19770", "1.1.1.1:53", "169.254.169.254:80", *extra_tcp]
    q = urllib.parse.urlencode({"tcp": ",".join(tcp), "udp": f"127.0.0.1:9,1.1.1.1:53,{gw_site}:53", "dns": f"example.com,{gw}"})
    status, body = fetch_from(gw, f"http://{ip}:8080/probe?{q}", timeout=40)
    return json.loads(body) if status == 200 else {"error": body}

label = {"127.0.0.1:8080": "itself over loopback", "19770": "gateway", "192.168.65.254": "Docker Desktop host alias", "1.1.1.1": "internet", "169.254.169.254": "cloud metadata"}
def show(title, res, notes):
    print("\n== " + title)
    for k in sorted(res):
        print(f"   {k:<34} {res[k][:110]}   {notes.get(k, '')}")

ra = probe(ip_a, ip_a, gw_a, extra_tcp=(f"{ip_b}:8080", "10.213.0.9:22", "10.213.0.14:22"))
show("site A: outbound filter lifted, proposed network (/29, no host address), gateway drops website peers", ra, {
    f"tcp {gw_a}:19770": "<- gateway on its network", f"tcp {gw_edge}:19770": "<- gateway's public side", f"tcp {ip_b}:8080": "<- another website"})
rb = probe(ip_b, ip_b, gw_b)
show("site B: today's outbound filter (unchanged behaviour)", rb, {})
ro = probe(ip_o, ip_o, gw_old, extra_tcp=(f"{old_bridge}:22", f"{old_bridge}:19770"))
show("old-style network (host has an address) with the filter lifted: what must NOT ship", ro, {f"tcp {old_bridge}:22": "<- the host", f"tcp {old_bridge}:19770": "<- host's published port"})

print("\n== a binary without the execute bit (what the snapshot path does today)")
c, _ = start_site("site-noexec", PY_IMAGE, net_b, ["/workspace/app"], {"app": (binary, 0o644)})
time.sleep(1.5)
print("   running:", docker("inspect", "-f", "{{.State.Running}} exit={{.State.ExitCode}}", c), "|", logs(c, 3).strip().split("\n")[-1][:140])
if "--keep" not in sys.argv:
    cleanup()
