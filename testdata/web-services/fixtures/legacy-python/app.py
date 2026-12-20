"""A python-web site as the platform has always run them: standard library, no build step.

It follows the sample protocol, and additionally reports its process start time
so a restart can be told from a site that kept running (A11).
"""
import json
import os
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

VERSION = "1"
STARTED = time.time()
DATA = os.path.join(os.environ.get("POGO_DATA_DIR", "data"), "notes.json")


def load():
    try:
        with open(DATA, encoding="utf-8") as file:
            return json.load(file)
    except FileNotFoundError:
        return []


class Handler(BaseHTTPRequestHandler):
    def reply(self, value, status=200, kind="application/json"):
        data = value.encode() if isinstance(value, str) else json.dumps(value, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        path = self.path.split("?")[0]
        if path == "/health":
            self.reply({"status": "ok"})
        elif path == "/api/info":
            self.reply({"app": "legacy-python", "language": "python", "version": VERSION, "started": STARTED})
        elif path == "/api/notes":
            self.reply({"notes": load()})
        elif path == "/":
            self.reply("<!doctype html><meta charset=utf-8><title>便签</title><h1>便签（老式 Python）</h1>", kind="text/html; charset=utf-8")
        else:
            self.reply({"error": "not found"}, 404)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        if self.path != "/api/notes" or not str(body.get("text", "")).strip():
            return self.reply({"error": "text is required"}, 400)
        note = {"id": str(uuid.uuid4()), "text": body["text"].strip(), "at": time.time()}
        with open(DATA + ".next", "w", encoding="utf-8") as file:
            json.dump([*load(), note], file, ensure_ascii=False)
        os.replace(DATA + ".next", DATA)
        self.reply(note, 201)

    def log_message(self, form, *values):
        print("legacy-python", form % values, flush=True)


ThreadingHTTPServer((os.environ.get("HOST", "0.0.0.0"), int(os.environ.get("PORT", "8080"))), Handler).serve_forever()
