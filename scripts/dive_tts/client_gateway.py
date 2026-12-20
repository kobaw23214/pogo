"""One authenticated AwesomeDive peer -> the existing loopback MLX renderer.

No model downloads, process launches, forwarding configuration or user-provided
URLs. Browser access, request pipelining and TLS-less connections are disabled.
"""
from __future__ import annotations

import argparse
import hmac
import http.client
import ipaddress
import json
import os
import re
import select
import socket
import socketserver
import ssl
import stat
import threading
import time
from http.server import BaseHTTPRequestHandler
from pathlib import Path

UPSTREAM = ("127.0.0.1", 19886)
PRIVATE = tuple(map(ipaddress.IPv4Network, ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")))
SPEAKERS = ("serena", "vivian", "uncle_fu", "dylan", "eric")
STYLES = ("natural", "warm", "bright", "calm")
MAX_BODY = 2048
MAX_PCM = 24000 * 2 * 60
MAX_STREAM_SECONDS = 45
MAX_CLIENTS = 4


def private_ip(value: str) -> str:
    ip = ipaddress.IPv4Address(value)
    if not any(ip in net and ip not in (net.network_address, net.broadcast_address) for net in PRIVATE):
        raise ValueError("Private IPv4 address required")
    return str(ip)


def private_file(path: Path):
    info = path.lstat()
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
        raise ValueError("Use an owner-only regular file")


def read_secret(path: Path) -> bytes:
    private_file(path)
    with path.open("rb") as handle:
        data = handle.read(67)
    if not re.fullmatch(rb"[a-fA-F0-9]{64}(?:\r?\n)?", data):
        raise ValueError("Invalid credential")
    return data.strip()


def tls_context(cert: Path, key: Path) -> ssl.SSLContext:
    private_file(key)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.minimum_version = ssl.TLSVersion.TLSv1_2
    ctx.set_alpn_protocols(["http/1.1"])
    ctx.load_cert_chain(cert, key, password=b"")
    return ctx


def unique_fields(pairs):
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError
    return fields


def payload(raw: bytes) -> bytes:
    fields = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_fields)
    if not isinstance(fields, dict):
        raise ValueError
    style = fields.pop("style", "natural")
    if set(fields) != {"model", "input", "voice", "speed", "response_format"}:
        raise ValueError
    text, voice, rate = fields["input"], fields["voice"], fields["speed"]
    if (fields["model"] != "qwen3-tts" or fields["response_format"] != "pcm"
            or not isinstance(text, str) or not text.strip() or len(text) > 128
            or not text.isprintable() or "<|" in text or voice not in SPEAKERS
            or style not in STYLES or type(rate) not in (int, float) or not .75 <= rate <= 1.35):
        raise ValueError
    return json.dumps(dict(text=text, voice=voice, style=style, rate=rate),
                      ensure_ascii=False, allow_nan=False).encode("utf-8")


def abort(stream: socket.socket):
    try:
        stream.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass


def watch_client(client: socket.socket, upstream: socket.socket, done: threading.Event):
    # One request per connection. EOF or more client bytes cancel even when
    # the renderer is still warming up and has yet to write its first sample.
    deadline = time.monotonic() + MAX_STREAM_SECONDS
    while not done.is_set():
        try:
            if time.monotonic() >= deadline or select.select([client], [], [], .1)[0]:
                break
        except (OSError, ValueError):
            break
    if not done.is_set():
        abort(upstream)


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    disable_nagle_algorithm = True

    def log_message(self, *_):
        pass

    def send_error(self, code, message=None, explain=None):
        # Do not echo arbitrary HTTP tokens or exception messages.
        self.close_connection = True
        self.send_response_only(code)
        self.send_header("Content-Length", "0")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Connection", "close")
        self.end_headers()

    def handle_expect_100(self):
        self.send_error(417)
        return False

    def handle(self):
        # A socket timeout alone would let a slow trickle occupy a slot.
        self.expiry = threading.Timer(8, abort, (self.connection,))
        self.expiry.start()
        try:
            self.handle_one_request()
        finally:
            self.expiry.cancel()

    def do_POST(self):
        self.close_connection = True
        h = self.headers
        if self.raw_requestline != b"POST /v1/audio/speech HTTP/1.1\r\n":
            return self.send_error(404)
        if (h.defects or h.get_all("Host") != [self.server.authority]
                or any(k in h for k in ("Origin", "Referer", "Cookie", "Proxy-Authorization"))
                or any(k.lower().startswith("sec-fetch-") for k in h)):
            return self.send_error(403)
        auth = h.get_all("Authorization", [])
        if len(auth) != 1 or not hmac.compare_digest(auth[0].encode("latin1"), self.server.auth):
            return self.send_error(401)
        if (any(k in h for k in ("Transfer-Encoding", "Content-Encoding", "Expect", "Upgrade"))
                or len(h.get_all("Content-Type", [])) != 1
                or not re.fullmatch(r"application/json(?:;\s*charset=utf-8)?", h["Content-Type"], re.I)
                or len(h.get_all("Content-Length", [])) != 1
                or not re.fullmatch(r"[1-9][0-9]{0,3}", h["Content-Length"])):
            return self.send_error(400)
        n = int(h["Content-Length"])
        if n > MAX_BODY:
            return self.send_error(413)
        try:
            raw = self.rfile.read(n)
            if len(raw) != n:
                raise ValueError
            body = payload(raw)
        except (ValueError, TypeError, RecursionError):
            return self.send_error(400)
        self.expiry.cancel()
        self.stream(body)

    def stream(self, body):
        sent = False
        conn = http.client.HTTPConnection(*UPSTREAM, timeout=3)
        done = threading.Event()
        try:
            conn.request("POST", "/v1/pcm", body, {
                "Authorization": self.server.upstream_auth,
                "Content-Type": "application/json",
                "Connection": "close",
            })
            conn.sock.settimeout(MAX_STREAM_SECONDS)
            # HTTPConnection detaches the socket when it sees Connection:
            # close. Keep a separate shutdown handle until the final chunk.
            with conn.sock.dup() as cancel:
                watcher = threading.Thread(target=watch_client, args=(self.connection, cancel, done),
                                           daemon=True)
                watcher.start()
                try:
                    with conn.getresponse() as source:
                        if source.status == 503:
                            return self.send_error(503)
                        if (source.status != 200 or not source.chunked
                                or source.headers.get_all("Content-Type") != ["application/octet-stream"]
                                or source.headers.get_all("X-Pogo-Sample-Rate") != ["24000"]
                                or source.headers.get_all("Transfer-Encoding") != ["chunked"]
                                or "Content-Encoding" in source.headers or "Content-Length" in source.headers):
                            return self.send_error(502)
                        total, carry = 0, b""
                        while block := source.read1(16384):
                            total += len(block)
                            if total > MAX_PCM:
                                raise ValueError
                            block = carry + block
                            even = len(block) & ~1
                            carry = block[even:]
                            if even == 0:
                                continue
                            if not sent:
                                sent = True
                                self.send_response_only(200)
                                self.send_header("Content-Type", "application/octet-stream")
                                self.send_header("X-Pogo-Sample-Rate", "24000")
                                self.send_header("Cache-Control", "no-store")
                                self.send_header("Connection", "close")
                                self.send_header("Transfer-Encoding", "chunked")
                                self.end_headers()
                            self.wfile.write(b"%x\r\n" % even + block[:even] + b"\r\n")
                        if not sent or carry:
                            raise ValueError
                        # A truncated stream must never gain a success marker.
                        self.wfile.write(b"0\r\n\r\n")
                finally:
                    done.set()
                    watcher.join(.3)
        except (OSError, ValueError, http.client.HTTPException):
            if not sent:
                self.send_error(502)
        finally:
            conn.close()


class Gateway(socketserver.ThreadingMixIn, socketserver.TCPServer):
    daemon_threads = True
    request_queue_size = MAX_CLIENTS
    allow_reuse_address = True

    def __init__(self, address, allow, tls, token, key):
        if hmac.compare_digest(token.lower(), key.lower()):
            raise ValueError("Credentials must be distinct")
        self.auth = b"Bearer " + token
        self.upstream_auth = b"Bearer " + key
        self.allow = allow
        self.tls = tls
        self.slots = threading.BoundedSemaphore(MAX_CLIENTS)
        super().__init__(address, Handler)
        self.authority = "%s:%d" % self.server_address

    def verify_request(self, request, client_address):
        # TCPServer calls this on the raw accepted socket, before a TLS
        # thread, certificate or HTTP parser is involved.
        return client_address[0] == self.allow

    def process_request(self, request, client_address):
        if not self.slots.acquire(blocking=False):
            self.shutdown_request(request)
            return
        try:
            super().process_request(request, client_address)
        except Exception:
            self.slots.release()
            raise

    def process_request_thread(self, request, client_address):
        try:
            with request:
                request.settimeout(5)
                with self.tls.wrap_socket(request, server_side=True) as client:
                    self.finish_request(client, client_address)
        except (OSError, ValueError, http.client.HTTPException):
            pass
        finally:
            self.slots.release()

    def handle_error(self, request, client_address):
        pass


def main():
    ap = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    ap.add_argument("--bind", type=private_ip, required=True)
    ap.add_argument("--allow", type=private_ip, required=True)
    ap.add_argument("--port", type=int, default=19887)
    for name in ("cert-file", "private-key-file", "token-file", "key-file"):
        ap.add_argument("--" + name, type=Path, required=True)
    args = ap.parse_args()
    if not 1 <= args.port <= 65535 or args.bind == args.allow:
        ap.error("Invalid port or peer")
    try:
        tls = tls_context(args.cert_file, args.private_key_file)
        token, key = read_secret(args.token_file), read_secret(args.key_file)
        with Gateway((args.bind, args.port), args.allow, tls, token, key) as server:
            server.serve_forever()
    except (OSError, ValueError):
        raise SystemExit("Unable to start Dive speech gateway. Check network and file permissions.") from None


if __name__ == "__main__":
    main()
