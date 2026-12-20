"""Writes the value of one environment variable to its log, the way careless programs do (A13).

GET /present says whether it arrived (as a SHA-256, never the value); GET /again
writes it once more while the service is running.
"""
import hashlib
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

NAME = "ACCEPT_SECRET"
VALUE = os.environ.get(NAME, "")


def careless(when):
    print(f"[{when}] {NAME}={VALUE}", flush=True)
    print(f"[{when}] config: {json.dumps({'name': NAME, 'token': VALUE, 'mode': os.environ.get('APP_MODE', '')})}", flush=True)
    print(f"[{when}] twice in one line: {VALUE} and {VALUE}", flush=True)
    print(f"[{when}] connecting to https://service:{VALUE}@api.example.internal/v1", file=sys.stderr, flush=True)
    # One value written in two pieces: a filter that looks at each write alone misses it.
    half = len(VALUE) // 2
    sys.stdout.write(f"[{when}] in pieces: {VALUE[:half]}")
    sys.stdout.flush()
    sys.stdout.write(f"{VALUE[half:]}\n")
    sys.stdout.flush()
    print(f"[{when}] end of the careless part", flush=True)


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/again":
            careless("again")
        digest = hashlib.sha256(VALUE.encode()).hexdigest() if VALUE else ""
        data = json.dumps({"status": "ok", "set": bool(VALUE), "sha256": digest}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_):
        pass


careless("start")
ThreadingHTTPServer((os.environ.get("HOST", "0.0.0.0"), int(os.environ.get("PORT", "8080"))), Handler).serve_forever()
