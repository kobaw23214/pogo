"""Pogo Dive's loopback-only MLX renderer. HTTP threads never call Metal."""
from __future__ import annotations

import argparse
import hmac
import json
import os
import queue
import re
import select
import socket
import sys
import threading
import time
from collections import OrderedDict
from contextlib import closing
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import numpy as np
from audiotsm import wsola
from audiotsm.io.array import ArrayReader, ArrayWriter

RATE = 24000
SPEAKERS = ("serena", "vivian", "uncle_fu", "dylan", "eric")
STYLES = {
    "natural": "轻松随和，像在跟朋友聊天。",
    "warm": "用温柔亲切的语气说话，平和、放松，像朋友在一旁耐心回应。",
    "bright": "语气轻快开朗，带一点笑意，自然有活力。",
    "calm": "声音沉稳平静，语气简洁，清楚地说，停顿自然。",
}
PREVIEW = "好，先停在这里。你慢慢看，想继续了就告诉我。"
# Only static interface copy can be memoized. No user/assistant text on disk.
PHRASES = (PREVIEW, "收到，我开始操作了。", "你随时可以打断我。", "好，先停在这里。",
           "明白，已更新任务。", "好，我接着做。", "已停止操作。")


@dataclass(frozen=True)
class Request:
    text: str
    voice: str
    style: str
    rate: float

    @classmethod
    def parse(cls, raw):
        if not isinstance(raw, dict) or set(raw) != {"text", "voice", "style", "rate"}:
            raise ValueError
        q = cls(**raw)
        if (not isinstance(q.text, str) or not q.text.strip() or len(q.text) > 128
                or not q.text.isprintable() or "<|" in q.text or q.voice not in SPEAKERS
                or q.style not in STYLES or type(q.rate) not in (int, float)
                or not 0.75 <= q.rate <= 1.35):
            raise ValueError
        return q


@dataclass
class Job:
    request: Request
    cancelled: threading.Event = field(default_factory=threading.Event)
    chunks: queue.Queue = field(default_factory=queue.Queue)


class Renderer:
    def __init__(self, model_path):
        os.environ["HF_HUB_OFFLINE"] = "1"
        os.environ["TRANSFORMERS_OFFLINE"] = "1"
        import mlx.core as mx
        from mlx_audio.tts.utils import load_model
        self.mx = mx
        self.model = load_model(str(model_path.resolve()))
        if self.model.sample_rate != RATE or self.model.speech_tokenizer is None:
            raise RuntimeError("Unexpected speech tokenizer or sample rate")
        self.cache = OrderedDict()

    def audio(self, job):
        q = job.request
        key = (q.voice, q.style, q.text)
        if key in self.cache:
            self.cache.move_to_end(key)
            yield from self.cache[key]
            return
        # Stable presets and short chunks for the first sound and cancellation.
        # Avoid long hesitations on tiny acknowledgements.
        seed = {"serena": 303, "vivian": 17, "uncle_fu": 42, "dylan": 306, "eric": 307}[q.voice]
        self.mx.random.seed(42 if q.text == "好，先停在这里。" else seed)
        language = "chinese" if re.search(r"[一-鿿]", q.text) and not re.search(r"[぀-ヿ]", q.text) else "auto"
        stream = self.model.generate(q.text, voice=q.voice, lang_code=language,
                                     instruct=STYLES[q.style], temperature=0.85,
                                     stream=True, streaming_interval=0.24,
                                     max_tokens=min(500, 20 + len(q.text) * 6))
        saved = []
        try:
            with closing(stream):
                for part in stream:
                    if job.cancelled.is_set():
                        return
                    samples = np.array(part.audio, dtype=np.float32).reshape(-1)
                    if not len(samples):
                        continue
                    if not np.isfinite(samples).all():
                        raise RuntimeError("Invalid samples")
                    if q.text in PHRASES:
                        saved.append(samples)
                    yield samples
                    if job.cancelled.is_set():
                        return
            if saved:
                self.cache[key] = saved
                if len(self.cache) > 32:
                    self.cache.popitem(last=False)
        finally:
            self.model.speech_tokenizer.decoder.reset_streaming_state()


def skip_leading_silence(x):
    # Preserve the first consonant, a 15 ms lead-in and all internal pauses.
    # Only examine the first 80 ms of the first decoder block.
    block = x[:int(RATE * .080)]
    audible = np.flatnonzero(np.abs(block) >= 0.001)
    start = int(audible[0]) if audible.size else len(block)
    return x[max(0, start - int(RATE * .015)):]


def pcm(job, chunks):
    # Time stretch the continuous stream, keeping pitch independent of speed.
    stretch = None if job.request.rate == 1 else wsola(1, speed=job.request.rate)
    def encode(x):
        return (np.clip(x, -1, 1) * 32767).astype("<i2").tobytes()
    for index, chunk in enumerate(chunks):
        if job.cancelled.is_set():
            return
        if index == 0:
            chunk = skip_leading_silence(chunk)
        if stretch:
            writer = ArrayWriter(1)
            stretch.run(ArrayReader(chunk.reshape(1, -1)), writer, flush=False)
            chunk = writer.data[0]
        if len(chunk):
            yield encode(chunk)
    if stretch and not job.cancelled.is_set():
        writer = ArrayWriter(1)
        stretch.run(ArrayReader(np.zeros((1, 1536), dtype=np.float32)), writer)
        if writer.data.shape[1]:
            yield encode(writer.data[0])


def render(engine, job):
    try:
        if job.cancelled.is_set():
            return
        with closing(engine.audio(job)) as chunks:
            for buf in pcm(job, chunks):
                job.chunks.put(buf)
        job.chunks.put(None)
    except Exception as exc:
        # A partial stream terminates without a success marker. Never log text.
        print("Speech generation failed", type(exc).__name__, file=sys.stderr, flush=True)
        job.chunks.put(False)


class SpeechHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *args):
        pass

    def setup(self):
        super().setup()
        self.connection.settimeout(5)

    def do_POST(self):
        self.close_connection = True
        if (self.path != "/v1/pcm" or self.headers.get("Origin") or self.headers.get("Transfer-Encoding")
                or not hmac.compare_digest(self.headers.get("Authorization", "").encode(), self.server.auth)):
            return self.send_error(403)
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 2048:
                raise ValueError
            job = Job(Request.parse(json.loads(self.rfile.read(size))))
        except (ValueError, TypeError):
            return self.send_error(400)
        try:
            self.server.jobs.put_nowait(job)
        except queue.Full:
            return self.send_error(503)
        deadline = time.monotonic() + 40
        sent = False
        try:
            while time.monotonic() < deadline:
                if select.select([self.connection], [], [], 0)[0]:
                    # One request per connection. EOF cancels a waiting or active job.
                    return
                try:
                    chunk = job.chunks.get(timeout=0.04)
                except queue.Empty:
                    continue
                if chunk is False or (chunk is None and not sent):
                    if not sent:
                        self.send_error(502)
                    return
                if chunk is None:
                    self.wfile.write(b"0\r\n\r\n")
                    return
                if not sent:
                    self.send_response(200)
                    self.send_header("Content-Type", "application/octet-stream")
                    self.send_header("X-Pogo-Sample-Rate", str(RATE))
                    self.send_header("Cache-Control", "no-store")
                    self.send_header("Connection", "close")
                    self.send_header("Transfer-Encoding", "chunked")
                    self.end_headers()
                    sent = True
                self.wfile.write(b"%x\r\n" % len(chunk) + chunk + b"\r\n")
        except (ConnectionError, socket.timeout):
            pass
        finally:
            job.cancelled.set()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", required=True, type=Path)
    ap.add_argument("--key-file", required=True, type=Path)
    ap.add_argument("--port", type=int, default=19886)
    ap.add_argument("--no-warmup", action="store_true")
    args = ap.parse_args()
    key = args.key_file.read_bytes().strip()
    if len(key) != 64:
        raise SystemExit("Invalid Dive speech key")
    with ThreadingHTTPServer(("127.0.0.1", args.port), SpeechHandler) as server:
        server.auth = b"Bearer " + key
        server.jobs = queue.Queue(maxsize=4)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        engine = Renderer(args.model)
        warm = [] if args.no_warmup else list(PHRASES)
        while True:
            try:
                job = server.jobs.get(block=not warm)
            except queue.Empty:
                job = Job(Request(warm.pop(0), "serena", "natural", 1))
            render(engine, job)


if __name__ == "__main__":
    main()
