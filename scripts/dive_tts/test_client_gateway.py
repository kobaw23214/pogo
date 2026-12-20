"""Local TLS and ephemeral synthetic PCM only. Never contact a live renderer."""
import http.client
import json
import os
import socket
import ssl
import subprocess
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import Mock, patch

import client_gateway as gateway

CLIENT = b"1" * 64
RENDERER = b"2" * 64
REQUEST = dict(model="qwen3-tts", input="测试", voice="serena", speed=1.2, response_format="pcm")
HEADERS = {"Authorization": "Bearer " + CLIENT.decode(), "Content-Type": "application/json"}


class FakeRenderer(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_POST(self):
        self.close_connection = True
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.calls.append((self.path, self.headers["Authorization"], body))
        mode = self.server.mode
        if mode == "wait":
            self.server.hit.set()
            self.connection.settimeout(3)
            if self.connection.recv(1) == b"":
                self.server.closed.set()
            return
        if mode in ("redirect", "busy"):
            self.send_response_only(302 if mode == "redirect" else 503)
            self.send_header("Location", "/must-not-follow")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        self.send_response_only(200)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("X-Pogo-Sample-Rate", "16000" if mode == "rate" else "24000")
        self.send_header("Connection", "close")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if mode == "empty":
            self.wfile.write(b"0\r\n\r\n")
            return
        self.wfile.write(b"2\r\nab\r\n")
        if mode == "broken":
            return
        if mode == "stream" and not self.server.finish.wait(3):
            return
        self.wfile.write(b"1\r\nc\r\n")
        if mode != "odd":
            self.wfile.write(b"1\r\nd\r\n")
        self.wfile.write(b"0\r\n\r\n")


def serve(server):
    thread = threading.Thread(target=server.serve_forever, args=(.02,), daemon=True)
    thread.start()
    return server


class GatewayTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        folder = tempfile.TemporaryDirectory()
        cls.addClassCleanup(folder.cleanup)
        cls.dir = Path(folder.name)
        key, cert = cls.dir / "test.key", cls.dir / "test.crt"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                        "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
                        "-keyout", key, "-out", cert], check=True, capture_output=True)
        key.chmod(0o600)
        cls.tls = gateway.tls_context(cert, key)
        cls.client = ssl.create_default_context(cafile=str(cert))
        cls.renderer = serve(ThreadingHTTPServer(("127.0.0.1", 0), FakeRenderer))
        cls.addClassCleanup(cls.renderer.server_close)
        cls.addClassCleanup(cls.renderer.shutdown)
        target = patch.object(gateway, "UPSTREAM", cls.renderer.server_address)
        target.start()
        cls.addClassCleanup(target.stop)
        cls.proxy = serve(gateway.Gateway(("127.0.0.1", 0), "127.0.0.1", cls.tls, CLIENT, RENDERER))
        cls.addClassCleanup(cls.proxy.server_close)
        cls.addClassCleanup(cls.proxy.shutdown)

    def setUp(self):
        self.renderer.calls = []
        self.renderer.mode = "ok"
        self.renderer.finish = threading.Event()
        self.renderer.closed = threading.Event()
        self.renderer.hit = threading.Event()

    def connect(self):
        client = http.client.HTTPSConnection(*self.proxy.server_address, context=self.client, timeout=3)
        self.addCleanup(client.close)
        return client

    def post(self, body=None, path="/v1/audio/speech", **headers):
        c = self.connect()
        c.request("POST", path, body or json.dumps(REQUEST), HEADERS | headers)
        r = c.getresponse()
        self.addCleanup(r.close)
        return r

    def test_first_sample_streams_before_completion(self):
        self.renderer.mode = "stream"
        response = self.post()
        self.assertEqual(response.status, 200)
        self.assertTrue(response.chunked)
        self.assertEqual(response.headers["X-Pogo-Sample-Rate"], "24000")
        self.assertEqual(response.read(2), b"ab")
        self.renderer.finish.set()
        self.assertEqual(response.read(), b"cd")
        self.assertEqual(self.renderer.calls, [("/v1/pcm", "Bearer " + RENDERER.decode(),
                          dict(text="测试", voice="serena", style="natural", rate=1.2))])

    def test_upstream_failure_handling(self):
        for mode, expected in [("busy", 503), ("redirect", 502), ("rate", 502), ("empty", 502)]:
            self.renderer.mode = mode
            r = self.post()
            self.assertEqual((r.status, r.read()), (expected, b""))
            self.assertNotIn("Location", r.headers)
        for mode in ("broken", "odd"):
            self.renderer.mode = mode
            with self.assertRaises(http.client.IncompleteRead):
                self.post().read()
        self.assertEqual(len(self.renderer.calls), 6)

    def test_disconnect_cancels_before_first_chunk(self):
        self.renderer.mode = "wait"
        client = self.connect()
        client.request("POST", "/v1/audio/speech", json.dumps(REQUEST), HEADERS)
        self.assertTrue(self.renderer.hit.wait(1))
        client.close()
        self.assertTrue(self.renderer.closed.wait(1.5))

    def test_rejects_untrusted_or_malformed_request(self):
        for headers in ({"Origin": "null"}, {"Origin": ""}, {"Host": "localhost"},
                        {"Transfer-Encoding": "chunked"}, {"Content-Type": "text/plain"},
                        {"Authorization": "Bearer " + RENDERER.decode()}, {"Authorization": ""},
                        {"Expect": "100-continue"}, {"Sec-Fetch-Site": "same-origin"}):
            self.assertGreaterEqual(self.post(**headers).status, 400)
        self.assertEqual(self.post(path="/v1/pcm").status, 404)
        self.assertEqual(self.post(path="/v1/audio/speech?voice=test").status, 404)
        self.assertEqual(self.post(body=b"x" * 2049).status, 413)
        for change in [dict(input="x" * 129), dict(input="<|x"), dict(speed=True), dict(speed=1.5),
                       dict(style="test"), dict(voice="test"), dict(speed=float("nan")),
                       dict(model="x"), dict(response_format="wav"), dict(api_key="x")]:
            self.assertEqual(self.post(json.dumps(REQUEST | change)).status, 400)
        self.assertEqual(self.post(b'{"input":"x","input":"y"}').status, 400)
        c = self.connect()
        c.putrequest("POST", "/v1/audio/speech")
        for k, v in HEADERS.items():
            c.putheader(k, v)
        c.putheader("Authorization", HEADERS["Authorization"])
        c.putheader("Content-Length", "2")
        c.endheaders(b"{}")
        with c.getresponse() as r:
            self.assertEqual(r.status, 401)
        self.assertEqual(self.renderer.calls, [])

    def test_ipv4_scope_and_access_before_handshake(self):
        self.assertEqual(gateway.private_ip("192.168.1.8"), "192.168.1.8")
        for ip in ("0.0.0.0", "::1", "127.0.0.1", "169.254.1.1", "8.8.8.8", "localhost", "192.168.1.0/24"):
            with self.assertRaises(ValueError):
                gateway.private_ip(ip)
        for allowed in ("10.0.0.2", "127.0.0.1"):
            tls = Mock()
            with gateway.Gateway(("127.0.0.1", 0), allowed, tls, CLIENT, RENDERER) as blocked:
                if allowed == "127.0.0.1":
                    for _ in range(gateway.MAX_CLIENTS):
                        self.assertTrue(blocked.slots.acquire(False))
                with socket.create_connection(blocked.server_address, timeout=1) as raw:
                    blocked.handle_request()
                    self.assertEqual(raw.recv(1), b"")
                tls.wrap_socket.assert_not_called()
        self.assertGreaterEqual(self.tls.minimum_version, ssl.TLSVersion.TLSv1_2)

    def test_input_contract_and_credentials(self):
        for style in gateway.STYLES:
            for voice in gateway.SPEAKERS:
                body = gateway.payload(json.dumps(REQUEST | dict(voice=voice, style=style)).encode())
                self.assertEqual(json.loads(body), dict(voice=voice, text="测试", style=style, rate=1.2))
        with self.assertRaises(ValueError):
            gateway.Gateway(("127.0.0.1", 0), "127.0.0.1", self.tls, CLIENT, CLIENT)
        f = self.dir / "credentials"
        f.write_bytes(CLIENT + b"\n")
        f.chmod(0o600)
        self.assertEqual(gateway.read_secret(f), CLIENT)
        f.chmod(0o644)
        with self.assertRaises(ValueError):
            gateway.read_secret(f)
        f.chmod(0o600)
        f.write_bytes(b"g" * 64)
        with self.assertRaises(ValueError):
            gateway.read_secret(f)


if __name__ == "__main__":
    unittest.main()
