"""Phase 0 harness: start throwaway containers the way DockerRunner.Start starts a website.

Everything it creates is named claude-p0-* and removed by cleanup(). It never touches the
running Pogo stack. The supervisor scripts are extracted from the source, not rewritten.
"""
import io
import json
import os
import pathlib
import subprocess
import tarfile
import time

HERE = pathlib.Path(__file__).resolve().parent
PY_IMAGE = os.environ.get("P0_PY_IMAGE", "pogo-web-python:rebuilt-20261112-arm64")  # any image built from the web-service-python target
PREFIX = "claude-p0-"
SITE_POOL = "10.213.0.0/16"


def sh(*args, check=True, input_=None, timeout=600):
    r = subprocess.run(list(args), input=input_, capture_output=True, timeout=timeout)
    if check and r.returncode != 0:
        raise RuntimeError(f"{' '.join(args[:6])}… -> {r.returncode}: {r.stderr.decode(errors='replace')[-600:]}")
    return r.stdout.decode(errors="replace").strip()


def docker(*args, **kw):
    return sh("docker", *args, **kw)


def cleanup():
    ids = docker("ps", "-aq", "--filter", f"name={PREFIX}", check=False).split()
    if ids:
        docker("rm", "-f", *ids, check=False)
    for v in docker("volume", "ls", "-q", "--filter", f"name={PREFIX}", check=False).split():
        if not v.endswith("-keep"):
            docker("volume", "rm", "-f", v, check=False)
    for n in docker("network", "ls", "--format", "{{.Name}}", "--filter", f"name={PREFIX}", check=False).split():
        docker("network", "rm", n, check=False)


def tar_of(files, uid=1000, dir_uid=None):
    """files: {name: (bytes, mode)}; a '.' entry sets the root's owner like the runner's archives do."""
    buf = io.BytesIO()
    now = 0 if os.environ.get("P0_ZERO_MTIME") else int(time.time())   # the runner's snapshot leaves mtime at zero today
    with tarfile.open(fileobj=buf, mode="w") as t:
        root = tarfile.TarInfo(".")
        root.type, root.mode, root.mtime = tarfile.DIRTYPE, 0o755, now
        root.uid = root.gid = uid if dir_uid is None else dir_uid
        t.addfile(root)
        made = set()
        for name, (data, mode) in sorted(files.items()):
            parts = name.split("/")[:-1]
            for i in range(1, len(parts) + 1):
                d = "/".join(parts[:i])
                if d not in made:
                    made.add(d)
                    di = tarfile.TarInfo(d)
                    di.type, di.mode, di.uid, di.gid = tarfile.DIRTYPE, 0o755, uid, uid
                    di.mtime = now
                    t.addfile(di)
            info = tarfile.TarInfo(name)
            info.size, info.mode, info.uid, info.gid = len(data), mode, uid, uid
            info.mtime = now
            t.addfile(info, io.BytesIO(data))
    return buf.getvalue()


def _socket_path():
    host = docker("context", "inspect", "-f", "{{.Endpoints.docker.Host}}", check=False)
    return host[len("unix://"):] if host.startswith("unix://") else "/var/run/docker.sock"


def put_archive(container, target, data):
    """The same call the runner makes: PUT /containers/{id}/archive?copyUIDGID=false (docker cp rewrites the root entry)."""
    import http.client, socket, urllib.parse

    class Conn(http.client.HTTPConnection):
        def connect(self):
            self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            self.sock.connect(_socket_path())

    conn = Conn("localhost", timeout=120)
    conn.request("PUT", f"/v1.48/containers/{container}/archive?copyUIDGID=false&path={urllib.parse.quote(target, safe='')}", body=data,
                 headers={"Content-Type": "application/x-tar", "Content-Length": str(len(data))})
    res = conn.getresponse()
    body = res.read()
    conn.close()
    if res.status != 200:
        raise RuntimeError(f"archive PUT {target}: {res.status} {body[:300]!r}")


def site_network(name, subnet, inhibit=True):
    args = ["network", "create", "--internal", "--subnet", subnet]
    if inhibit:
        args += ["-o", "com.docker.network.bridge.inhibit_ipv4=true"]
    docker(*args, PREFIX + name)
    return PREFIX + name


def ip_of(container, network):
    return docker("inspect", "-f", "{{(index .NetworkSettings.Networks \"" + network + "\").IPAddress}}", container)


def start_site(name, image, network, argv, files, supervisor="supervisor_current.py", python="/usr/bin/python3",
               memory_mib=512, cpus=1.0, pids=128, port=8080, env=None, lease_seconds=3600, tmp_exec=False):
    """Mirror of DockerRunner.Start: volumes, root-owned control files, the trusted supervisor as entrypoint."""
    c = PREFIX + name
    work, ctl, data = c + "-work", c + "-ctl", c + "-data"
    for v in (work, ctl, data):
        docker("volume", "create", v)
    docker("run", "--rm", "--network", "none", "--read-only", "--cap-drop", "ALL", "--cap-add", "CHOWN", "--user", "0:0",
           "--mount", f"type=volume,src={work},dst=/workspace,volume-nocopy", "--mount", f"type=volume,src={data},dst=/data,volume-nocopy",
           "--entrypoint", python, image, "-I", "-c", "import os; os.chown('/workspace', 1000, 1000); os.chown('/data', 1000, 1000)")
    script = (HERE / supervisor).read_text()
    environment = {"HOST": "0.0.0.0", "PORT": str(port), "HOME": "/tmp", "PYTHONUNBUFFERED": "1", "POGO_DATA_DIR": "/data",
                   "PATH": "/opt/venv/bin:/usr/local/bin:/usr/bin:/bin"}
    environment.update(env or {})
    tmp = "rw,nosuid,nodev,size=1g,mode=1777" + (",exec" if tmp_exec else "")
    args = ["create", "--name", c, "--network", network, "--read-only", "--cap-drop", "ALL", "--cap-add", "SETUID", "--cap-add", "SETGID",
            "--security-opt", "no-new-privileges:true", "--memory", f"{memory_mib}m", "--cpus", str(cpus), "--pids-limit", str(pids),
            "--user", "0:0", "--workdir", "/workspace", "--tmpfs", f"/tmp:{tmp}",
            "--mount", f"type=volume,src={work},dst=/workspace,volume-nocopy", "--mount", f"type=volume,src={ctl},dst=/run/pogo-control,volume-nocopy",
            "--mount", f"type=volume,src={data},dst=/data,volume-nocopy",
            "--log-driver", "json-file", "--log-opt", "max-size=10m", "--log-opt", "max-file=1"]
    for k, v in environment.items():
        args += ["-e", f"{k}={v}"]
    args += ["--entrypoint", python, image, "-I", "-c", script]
    docker(*args)
    put_archive(c, "/workspace", tar_of(files))
    control = {"config.json": (json.dumps({"argv": argv}).encode(), 0o444),
               "lease.json": (json.dumps({"expires_at": int((time.time() + lease_seconds) * 1000)}).encode(), 0o444)}
    put_archive(c, "/run/pogo-control", tar_of(control, uid=0))
    started = time.time()
    docker("start", c)
    return c, started


def fetch_from(container, url, timeout=5, python="/usr/bin/python3"):
    """HTTP GET issued from inside `container` (the stand-in gateway): (status, body) or (0, error)."""
    code = ("import sys, urllib.request\n"
            "try:\n"
            f"    r = urllib.request.urlopen(sys.argv[1], timeout={timeout})\n"
            "    sys.stdout.write(str(r.status) + '\\n' + r.read().decode('utf-8', 'replace'))\n"
            "except Exception as e:\n"
            "    sys.stdout.write('0\\n' + type(e).__name__ + ': ' + str(e))\n")
    out = docker("exec", container, python, "-I", "-c", code, url, check=False)
    status, _, body = out.partition("\n")
    return int(status or 0), body


def wait_http(container, url, deadline_s=120, every=0.25):
    start = time.time()
    while time.time() - start < deadline_s:
        status, body = fetch_from(container, url, timeout=2)
        if 200 <= status < 300:
            return time.time() - start, status, body
        time.sleep(every)
    return None, status, body


def stats(container):
    line = docker("stats", "--no-stream", "--format", "{{.MemUsage}}|{{.PIDs}}|{{.CPUPerc}}", container, check=False)
    return line


def logs(container, tail=40):
    r = subprocess.run(["docker", "logs", "--tail", str(tail), container], capture_output=True)
    return (r.stdout + r.stderr).decode(errors="replace")


GATEWAY_STANDIN = r'''
import ipaddress, socket, threading, sys
POOL = ipaddress.ip_network(sys.argv[1])
srv = socket.socket(); srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); srv.bind(("0.0.0.0", 19770)); srv.listen(64)
def serve(conn, peer):
    try:
        if ipaddress.ip_address(peer[0]) in POOL:
            return                      # a website reached the public listener: drop it unanswered
        conn.settimeout(3); conn.recv(4096)
        conn.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: 13\r\nConnection: close\r\n\r\nmain-site-ok\n")
    except OSError:
        pass
    finally:
        conn.close()
while True:
    conn, peer = srv.accept()
    threading.Thread(target=serve, args=(conn, peer), daemon=True).start()
'''


def start_gateway(name, networks, pool=SITE_POOL, python="/usr/bin/python3"):
    """A stand-in for pogo-web-gateway: listens on every interface like the real one, and applies the
    proposed rule (peers inside the website pool are dropped)."""
    c = PREFIX + name
    docker("run", "-d", "--name", c, "--network", networks[0], "--read-only", "--cap-drop", "ALL", "--user", "1000:1000",
           "--entrypoint", python, PY_IMAGE, "-I", "-c", GATEWAY_STANDIN, pool)
    for n in networks[1:]:
        docker("network", "connect", n, c)
    return c
