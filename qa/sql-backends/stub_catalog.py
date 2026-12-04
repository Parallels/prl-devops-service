#!/usr/bin/env python3
"""Minimal catalog-manager stand-in for the sql-backends QA run.

The service validates a catalog manager by calling it before it stores it, so the QA run needs
something to answer. This answers every request with 200 and records what it was sent (decoding
Authorization and X-Api-Key), which is the only way to prove the service still decrypts the stored
credentials now that no API response ever reveals them.

usage: stub_catalog.py <port> <logfile>
"""
import base64
import json
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

LOG = sys.argv[2] if len(sys.argv) > 2 else "/dev/null"


def decode(value):
    out = [value]
    for part in value.replace("Basic ", "").replace("Bearer ", "").split():
        try:
            out.append(base64.b64decode(part, validate=True).decode("utf-8", "replace"))
        except Exception:
            pass
    return " | ".join(out)


class Handler(BaseHTTPRequestHandler):
    def _handle(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length).decode("utf-8", "replace") if length else ""
        entry = {"method": self.command, "path": self.path, "body": body,
                 "headers": {k: decode(v) for k, v in self.headers.items()
                             if k.lower() in ("authorization", "x-api-key")}}
        with open(LOG, "a") as f:
            f.write(json.dumps(entry) + "\n")
        payload = json.dumps({"token": "stub", "manifests": [], "items": []}).encode()
        if self.path.rstrip("/").endswith("/catalog"):
            payload = b"[]"
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    do_GET = do_POST = do_PUT = do_DELETE = _handle

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
