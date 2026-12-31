# SPDX-License-Identifier: GPL-3.0-or-later
"""Job queue for enhance.py. Only the Proxy Press server should be able to reach it.

POST /jobs?dpi=N   queue an image, returns {"id", "state"}
GET  /jobs/<id>    200 with the JPEG, 202 while waiting, 422 if it failed, 404 if unknown
"""

import hashlib
import json
import os
import queue
import re
import threading
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

import enhance

VERSION = "1"  # Change when enhance.py's output changes, so old results are not reused.
CACHE = Path(os.environ.get("CACHE", "/cache"))
CACHE_BYTES = int(os.environ.get("CACHE_MB", "5120")) * 1024 * 1024
MAX_BODY = 20 * 1024 * 1024
JOB_ROUTE = re.compile(r"/jobs/([a-f0-9]{64})")

waiting = queue.Queue(maxsize=16)
states = {}  # id -> "waiting" or "failed". Finished jobs are files in CACHE.
lock = threading.Lock()


def result_path(job):
    return CACHE / f"{job}.jpg"


def trim_cache():
    files = sorted(((f.stat().st_mtime, f.stat().st_size, f) for f in CACHE.glob("*.jpg")), reverse=True)
    total = 0
    for _, size, file in files:
        total += size
        if total > CACHE_BYTES:
            file.unlink(missing_ok=True)


def work():
    while True:
        job, data, dpi = waiting.get()
        try:
            result = enhance.enhance(data, dpi)
            tmp = CACHE / f"{job}.tmp"
            tmp.write_bytes(result)
            tmp.replace(result_path(job))
            trim_cache()
            with lock:
                states.pop(job, None)
        except Exception:
            traceback.print_exc()
            with lock:
                states[job] = "failed"


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 60

    def reply(self, status, body, ctype="application/json"):
        if not isinstance(body, bytes):
            body = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/healthz":
            return self.reply(200, {"ok": True})
        match = JOB_ROUTE.fullmatch(self.path)
        if not match:
            return self.reply(404, {"message": "Not found"})
        job = match[1]
        # Read the state first: a job that finishes in between has its file by then.
        with lock:
            state = states.get(job)
        try:
            data = result_path(job).read_bytes()
            os.utime(result_path(job))
            return self.reply(200, data, "image/jpeg")
        except FileNotFoundError:
            pass
        if state == "failed":
            return self.reply(422, {"message": "Could not enhance this image."})
        return self.reply(202 if state else 404, {"state": state or "unknown"})

    def do_POST(self):
        url = urlsplit(self.path)
        length = int(self.headers.get("Content-Length") or 0)
        if url.path != "/jobs" or not 0 < length <= MAX_BODY:
            self.close_connection = True
            return self.reply(400, {"message": "Bad request"})
        data = self.rfile.read(length)
        dpi = parse_qs(url.query).get("dpi", [""])[0]
        if not re.fullmatch(r"\d{2,4}", dpi) or not 50 <= int(dpi) < enhance.OUTPUT_DPI:
            return self.reply(400, {"message": "Bad resolution"})
        job = hashlib.sha256(f"{VERSION}|{int(dpi)}|".encode() + data).hexdigest()
        with lock:
            if result_path(job).exists():
                return self.reply(200, {"id": job, "state": "done"})
            if states.get(job) != "waiting":
                try:
                    waiting.put_nowait((job, data, int(dpi)))
                except queue.Full:
                    return self.reply(503, {"message": "The upscaler is busy."})
                states[job] = "waiting"
        self.reply(202, {"id": job, "state": "waiting"})

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    CACHE.mkdir(parents=True, exist_ok=True)
    for leftover in CACHE.glob("*.tmp"):
        leftover.unlink()
    threading.Thread(target=work, daemon=True).start()
    ThreadingHTTPServer(("0.0.0.0", int(os.environ.get("PORT", "8650"))), Handler).serve_forever()
