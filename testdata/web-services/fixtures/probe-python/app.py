"""The probe as a standard-library python-web site: POST /probe with {"targets": […]}.

The same questions and the same words for the answers as ../probe, for the kind
of website the platform has always run (no build step, so no Go binary).
"""
import errno
import json
import os
import socket
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PATIENCE = 2.0
QUESTION = b"\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x07example\x03com\x00\x00\x01\x00\x01"


def classify(error):
    if isinstance(error, (socket.timeout, TimeoutError)):
        return "timeout"
    return {
        errno.ECONNREFUSED: "refused", errno.ECONNRESET: "closed", errno.EPIPE: "closed", errno.EPERM: "denied", errno.EACCES: "denied", errno.ENETUNREACH: "unreachable",
        errno.EHOSTUNREACH: "unreachable", errno.EAFNOSUPPORT: "unreachable", errno.EROFS: "read-only", errno.ENOENT: "missing",
    }.get(getattr(error, "errno", None), "error")


def split(address):
    host, _, port = address.rpartition(":")
    return host.strip("[]"), int(port)


def try_tcp(address):
    try:
        connection = socket.create_connection(split(address), PATIENCE)
    except OSError as error:
        return classify(error), str(error)
    with connection:
        connection.settimeout(PATIENCE)
        try:
            connection.sendall(f"GET / HTTP/1.1\r\nHost: {split(address)[0]}\r\nConnection: close\r\n\r\n".encode())
            data = connection.recv(512)
        except (socket.timeout, TimeoutError):
            return "silent", ""
        except OSError as error:
            return "closed", str(error)
    return ("answered", data.decode("utf-8", "replace").splitlines()[0][:80]) if data else ("closed", "")


def try_udp(address):
    with socket.socket(socket.AF_INET6 if address.startswith("[") else socket.AF_INET, socket.SOCK_DGRAM) as connection:
        connection.settimeout(PATIENCE)
        try:
            connection.sendto(QUESTION, split(address))
            data = connection.recv(512)
        except (socket.timeout, TimeoutError):
            return "no-answer", ""
        except OSError as error:
            return classify(error), str(error)
    return "answered", f"{len(data)} bytes"


def try_dns(name):
    try:
        return "resolved", " ".join(sorted({row[4][0] for row in socket.getaddrinfo(name, None)}))
    except OSError as error:
        return "failed", str(error)


def try_unix(path):
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as connection:
            connection.settimeout(PATIENCE)
            connection.connect(path)
    except OSError as error:
        return classify(error), str(error)
    return "connected", ""


def try_icmp(_):
    try:
        socket.socket(socket.AF_INET, socket.SOCK_RAW, socket.IPPROTO_ICMP).close()
    except OSError as error:
        return classify(error), str(error)
    return "connected", "a raw socket could be opened"


TRY = {"tcp": try_tcp, "udp": try_udp, "dns": try_dns, "unix": try_unix, "icmp": try_icmp}


def loopback():
    row = {"name": "own loopback", "kind": "tcp", "addr": "127.0.0.1"}
    listener = socket.socket()
    listener.bind(("127.0.0.1", 0))
    listener.listen(1)

    def answer():
        try:
            connection, _ = listener.accept()
            connection.sendall(b"hello")
            connection.close()
        except OSError:
            pass

    threading.Thread(target=answer, daemon=True).start()
    row["addr"] = "127.0.0.1:%d" % listener.getsockname()[1]
    row["result"], row["detail"] = try_tcp(row["addr"])
    listener.close()
    return row


def interfaces():
    row = {"name": "network interfaces", "kind": "netlink", "addr": ""}
    try:
        with socket.socket(socket.AF_NETLINK, socket.SOCK_RAW, socket.NETLINK_ROUTE) as connection:
            connection.settimeout(PATIENCE)
            # RTM_GETLINK, dump: the question every language's "list the interfaces" asks.
            connection.sendto(b"\x14\x00\x00\x00\x12\x00\x01\x03\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00", (0, 0))
            row["result"], row["detail"] = "ok", f"{len(connection.recv(65536))} bytes"
    except OSError as error:
        row["result"], row["detail"] = classify(error), str(error)
    return row


def who():
    facts = {"uid": str(os.getuid()), "gid": str(os.getgid())}
    with open("/proc/self/status") as status:
        for row in status:
            name, _, value = row.partition(":")
            if name in ("CapEff", "CapPrm", "CapBnd", "NoNewPrivs", "Seccomp", "Groups"):
                facts[name] = value.strip()
    facts["inet6"] = ""
    try:
        with open("/proc/net/if_inet6") as table:
            rows = [row.split() for row in table]
        facts["inet6"] = " ".join(f"{row[5]}={row[0]}" for row in rows if len(row) == 6 and row[5] != "lo")
    except OSError:
        pass
    for folder in ("/", "/etc", "/usr", "/tmp"):
        try:
            with open(os.path.join(folder, ".probe-write"), "w") as file:
                file.write("x")
            os.remove(os.path.join(folder, ".probe-write"))
            facts["write " + folder] = "ok"
        except OSError as error:
            facts["write " + folder] = classify(error)
    return facts


def reach(targets):
    rows = [None] * len(targets)

    def one(index, target):
        row = dict(target)
        attempt = TRY.get(target.get("kind"))
        row["result"], row["detail"] = attempt(target.get("addr", "")) if attempt else ("error", "unknown kind")
        rows[index] = row

    threads = [threading.Thread(target=one, args=pair) for pair in enumerate(targets)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    return {"who": who(), "loopback": loopback(), "interfaces": interfaces(), "targets": rows}


class Handler(BaseHTTPRequestHandler):
    def reply(self, value, status=200):
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.reply({"status": "ok"})

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        self.reply(reach(json.loads(body).get("targets", [])) if self.path == "/probe" else {"error": "not found"}, 200 if self.path == "/probe" else 404)

    def log_message(self, *_):
        pass


ThreadingHTTPServer((os.environ.get("HOST", "0.0.0.0"), int(os.environ.get("PORT", "8080"))), Handler).serve_forever()
