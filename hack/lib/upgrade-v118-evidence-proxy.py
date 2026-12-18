# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""In-pod proxy for one rehearsal command-delivery / device-management pair."""

from concurrent.futures import ThreadPoolExecutor
import http.client
import json
import os
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

READER = os.environ["V118_READER"]
DEVICE = os.environ["V118_DEVICE"]
DROP = os.environ["V118_DROP"] == "1"
WAIT = "X-DC-Evidence-Wait"
stress_used = False


def unmarked_read(path, payload, headers):
    """Occupy a slot through the reader's real coverage transaction."""
    peer = http.client.HTTPConnection(READER, 8080, timeout=2)
    try:
        peer.request("POST", path, payload, headers)
        peer.getresponse().read()
    finally:
        peer.close()


class Proxy(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        global stress_used
        payload = self.rfile.read(int(self.headers["Content-Length"]))
        headers = {k: v for k, v in self.headers.items()
                   if k.lower() not in ("host", "connection", "content-length", "transfer-encoding")}
        payload_json = json.loads(payload)
        watched = ("commandControlEvidence(" in payload_json.get("query", "")
                   and DEVICE in payload_json.get("variables", {}).get("input", {}).get("deviceTokens", []))
        current_phase = "refresh" if "dispatch: true" in payload_json.get("query", "") else "enqueue"
        wait = self.headers.get(WAIT, "")
        if watched and DROP and current_phase == "enqueue":
            headers = {k: v for k, v in headers.items() if k.lower() != WAIT.lower()}
            wait = ""
        peer = http.client.HTTPConnection(READER, 8080, timeout=5)
        blockers = None
        if watched and current_phase == "enqueue" and not stress_used:
            stress_used = True
            blockers = ThreadPoolExecutor(max_workers=2)
            unmarked = {k: v for k, v in headers.items() if k.lower() != WAIT.lower()}
            for _ in range(2):
                blockers.submit(unmarked_read, self.path, payload, unmarked)
            # The shell holds control_claim_heads. Both auxiliary readers
            # reach PostgreSQL before its 40ms lock timeout frees a slot.
            time.sleep(0.015)
        start = time.monotonic()
        try:
            peer.request("POST", self.path, payload, headers)
            answer = peer.getresponse()
            data = answer.read()
            if watched:
                try:
                    body = json.loads(data)
                    evidence = (body.get("data") or {}).get("controlAdmission")
                except (ValueError, AttributeError):
                    evidence = None
                print(json.dumps({"phase": current_phase, "wait": wait, "status": answer.status,
                                  "answered": isinstance(evidence, dict),
                                  "reason": evidence.get("reason") if isinstance(evidence, dict) else None,
                                  "ms": round(1000 * (time.monotonic() - start))}), flush=True)
            self.send_response(answer.status)
            self.send_header("Content-Type", answer.getheader("Content-Type", "application/json"))
            self.end_headers()
            self.wfile.write(data)
        finally:
            peer.close()
            if blockers is not None:
                blockers.shutdown()


ThreadingHTTPServer(("127.0.0.1", 18081), Proxy).serve_forever()
