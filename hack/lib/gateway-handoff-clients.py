#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Clients that run THROUGH the ingress-nginx to Gateway move (hack/gateway-handoff-rig.sh).

    gateway-handoff-clients.py http   --host H --ca CA --out FILE [--ttl 20] [--threads 4] [--interval 0.2]
    gateway-handoff-clients.py device --host H --ca CA --out FILE --token-file F --tenant T --integration I [--ttl 20]
    gateway-handoff-clients.py judge  --kind http|device FILE... --events EVENTS.json --window-file W.json

Both client kinds resolve the host with the system resolver (/etc/hosts on the rig host, which is the
"DNS" the rig moves) and cache the answer for --ttl seconds, jittered per thread, exactly as a client
with a DNS cache would: after DNS moves, clients keep using the old address until their TTL runs out,
so the old and the new address serve at the same time for a while.

Each request is one new TCP connection, one TLS handshake verified against --ca for the real host name
(SNI and certificate name), then one HTTP/1.1 request. One JSON line per request is appended to --out.
"""
import argparse
import http.client
import json
import os
import random
import socket
import ssl
import sys
import threading
import time


def now_ms():
    return int(time.time() * 1000)


class Resolver:
    def __init__(self, host, ttl):
        self.host, self.ttl = host, ttl
        self.addr, self.until = None, 0.0
        # Jitter, so the clients of one run do not all re-resolve in the same second.
        self.ttl_eff = ttl * random.uniform(0.6, 1.4)

    def get(self):
        t = time.time()
        if self.addr is None or t >= self.until:
            try:
                self.addr = socket.gethostbyname(self.host)
            except OSError:
                self.addr = None
            self.until = t + self.ttl_eff
        return self.addr


class Conn(http.client.HTTPSConnection):
    """HTTPS to a chosen address, certificate checked for the host name."""

    def __init__(self, addr, host, ctx, timeout):
        super().__init__(host, 443, timeout=timeout, context=ctx)
        self._addr, self._host = addr, host

    def connect(self):
        sock = socket.create_connection((self._addr, 443), self.timeout)
        self.sock = self._context.wrap_socket(sock, server_hostname=self._host)


def request(res, host, ctx, method, path, body=None, headers=None, timeout=5.0):
    """One request. Returns dict(addr, status, ms, err, body)."""
    addr = res.get()
    start = time.time()
    out = {"addr": addr, "status": 0, "err": "", "body": b""}
    if addr is None:
        out["err"] = "resolve"
        out["ms"] = 0
        return out
    c = Conn(addr, host, ctx, timeout)
    try:
        c.request(method, path, body=body, headers=dict(headers or {}, Host=host, Connection="close"))
        r = c.getresponse()
        out["status"] = r.status
        out["body"] = r.read(1 << 16)
    except ssl.SSLCertVerificationError as e:
        out["err"] = "cert:" + str(e.verify_message)[:60]
    except ssl.SSLError as e:
        out["err"] = "tls:" + str(e)[:60]
    except (OSError, http.client.HTTPException) as e:
        out["err"] = type(e).__name__ + ":" + str(e)[:60]
    finally:
        try:
            c.close()
        except OSError:
            pass
    out["ms"] = int((time.time() - start) * 1000)
    return out


class Log:
    def __init__(self, path):
        self.f, self.lock = open(path, "a", buffering=1), threading.Lock()

    def write(self, rec):
        line = json.dumps(rec, separators=(",", ":"))
        with self.lock:
            self.f.write(line + "\n")


def tls_ctx(ca):
    ctx = ssl.create_default_context(cafile=ca)
    return ctx


STOP = threading.Event()

GQL = json.dumps({"query": "{__typename}"}).encode()


def http_thread(name, kind, args, ctx, log):
    res = Resolver(args.host, args.ttl)
    time.sleep(random.uniform(0, args.interval))
    while not STOP.is_set():
        t0 = now_ms()
        if kind == "console":
            o = request(res, args.host, ctx, "GET", "/")
            ok = o["status"] == 200 and b"<" in o["body"]
        else:
            o = request(res, args.host, ctx, "POST", "/api/user-management/graphql", GQL,
                        {"Content-Type": "application/json"})
            ok = o["status"] == 200 and b'"data"' in o["body"]
        log.write({"t": t0, "who": name, "kind": kind, "addr": o["addr"], "status": o["status"],
                   "ok": bool(ok and o["status"] == 200), "ms": o["ms"], "err": o["err"]})
        STOP.wait(args.interval)


def cmd_http(args):
    ctx, log = tls_ctx(args.ca), Log(args.out)
    ths = []
    for i in range(args.threads):
        kind = "console" if i % 2 == 0 else "api"
        th = threading.Thread(target=http_thread, args=(f"{kind}{i}", kind, args, ctx, log), daemon=True)
        th.start()
        ths.append(th)
    wait_for_stop(args)
    for th in ths:
        th.join(timeout=8)


def wait_for_stop(args):
    """Run until the stop file appears (the rig creates it) or SIGTERM."""
    import signal
    signal.signal(signal.SIGTERM, lambda *_: STOP.set())
    signal.signal(signal.SIGINT, lambda *_: STOP.set())
    while not STOP.is_set():
        if args.stop_file and os.path.exists(args.stop_file):
            STOP.set()
        time.sleep(0.5)


def cmd_device(args):
    ctx, log = tls_ctx(args.ca), Log(args.out)
    token = open(args.token_file).read().strip()
    res = Resolver(args.host, args.ttl)
    path = f"/api/integrations/{args.tenant}/{args.integration}"
    hdr = {"Authorization": f"Bearer {token}", "Content-Type": "application/json"}
    seq = args.start_seq
    base = int(time.time())

    def run():
        nonlocal seq
        while not STOP.is_set():
            seq += 1
            # `ts` is the sender's own time and is unique per seq, so a retry of one reading is stored once
            # (timePointer): a resend can never inflate the stored count.
            stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(base + seq))
            body = json.dumps({"serial": args.serial, "ts": stamp, "temperature": float(seq)}).encode()
            t0, tries, final, addrs = now_ms(), 0, 0, []
            while not STOP.is_set():
                tries += 1
                o = request(res, args.host, ctx, "POST", path, body, hdr)
                addrs.append(o["addr"])
                final = o["status"]
                if o["status"] in (200, 202, 204):
                    break
                if 400 <= o["status"] < 500 and o["status"] not in (404, 408, 429):
                    break  # the sender is refused for a reason a retry cannot change
                if tries >= args.retries:
                    break
                STOP.wait(1.0)
            log.write({"t": t0, "seq": seq, "tries": tries, "status": final,
                       "acked": final in (200, 202, 204), "addrs": sorted({a or "" for a in addrs}),
                       "ms": now_ms() - t0})
            STOP.wait(args.interval)

    th = threading.Thread(target=run, daemon=True)
    th.start()
    wait_for_stop(args)
    th.join(timeout=30)


def read_jsonl(paths):
    rows = []
    for p in paths:
        with open(p) as f:
            for line in f:
                line = line.strip()
                if line:
                    try:
                        rows.append(json.loads(line))
                    except ValueError:
                        pass  # a line cut by the stop
    return rows


def cmd_judge(args):
    """Print a JSON verdict. Exit 0 only when every judged property holds.

    http:   windows.json gives {"gaps_allowed":[[t0,t1,"why"],...]}; every failed request must fall inside
            an allowed window, otherwise the judge is red. Also reports the failures, per address.
    device: events.json is the stored sequence numbers; every acked seq must be stored exactly once, and
            nothing outside the sent set may be stored.
    """
    rows = read_jsonl(args.files)
    win = json.load(open(args.window_file)) if args.window_file else {"gaps_allowed": []}
    allowed = win.get("gaps_allowed", [])
    v = {"kind": args.kind, "records": len(rows)}
    red = []
    if args.kind == "http":
        fails = [r for r in rows if not r["ok"]]
        outside = [r for r in fails if not any(a <= r["t"] <= b for a, b, _ in allowed)]
        by_addr = {}
        for r in rows:
            a = by_addr.setdefault(r["addr"] or "none", {"n": 0, "fail": 0})
            a["n"] += 1
            a["fail"] += 0 if r["ok"] else 1
        v.update(failed=len(fails), failed_outside_allowed=len(outside), by_addr=by_addr,
                 first_t=min((r["t"] for r in rows), default=0), last_t=max((r["t"] for r in rows), default=0),
                 max_ms=max((r["ms"] for r in rows), default=0))
        if fails:
            ts = sorted(r["t"] for r in fails)
            v["failed_span_ms"] = [ts[0], ts[-1]]
            v["failed_errs"] = {}
            for r in fails:
                k = f'{r["status"]}:{r["err"]}'
                v["failed_errs"][k] = v["failed_errs"].get(k, 0) + 1
        if not rows:
            red.append("no requests were recorded")
        if outside:
            red.append(f"{len(outside)} request(s) failed outside the allowed windows")
    else:
        stored = json.load(open(args.events))
        sent = {r["seq"] for r in rows}
        acked = {r["seq"] for r in rows if r["acked"]}
        # Readings of an earlier run of the same device (lower sequence numbers) are not this run's.
        lo = min(sent) if sent else 0
        cnt = {}
        for s in stored:
            if s >= lo:
                cnt[s] = cnt.get(s, 0) + 1
        missing = sorted(acked - set(cnt))
        dup = sorted(s for s, c in cnt.items() if c > 1)
        phantom = sorted(set(cnt) - sent)
        unacked_stored = sorted(set(cnt) & (sent - acked))
        unacked = sorted(sent - acked)
        v.update(sent=len(sent), acked=len(acked), stored=len(cnt), unacked=len(unacked),
                 unacked_stored=len(unacked_stored), acked_not_stored=len(missing), duplicated=len(dup),
                 phantom=len(phantom), retried=sum(1 for r in rows if r["tries"] > 1))
        v["unacked_seqs"] = unacked[:50]
        gaps = [r for r in rows if not r["acked"]]
        if gaps:
            ts = sorted(r["t"] for r in gaps)
            v["unacked_span_ms"] = [ts[0], ts[-1]]
        if not rows:
            red.append("no readings were sent")
        if missing:
            red.append(f"{len(missing)} acknowledged reading(s) are not stored: {missing[:10]}")
        if dup:
            red.append(f"{len(dup)} reading(s) stored more than once: {dup[:10]}")
        if phantom:
            red.append(f"{len(phantom)} stored reading(s) were never sent: {phantom[:10]}")
        out_gaps = [r for r in gaps if not any(a <= r["t"] <= b for a, b, _ in allowed)]
        v["unacked_outside_allowed"] = len(out_gaps)
        if out_gaps:
            red.append(f"{len(out_gaps)} reading(s) were never acknowledged outside the allowed windows")
    v["red"] = red
    v["verdict"] = "RED" if red else "GREEN"
    print(json.dumps(v, indent=2, sort_keys=True))
    return 1 if red else 0


def main(argv):
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    for name in ("http", "device"):
        p = sub.add_parser(name)
        p.add_argument("--host", required=True)
        p.add_argument("--ca", required=True)
        p.add_argument("--out", required=True)
        p.add_argument("--ttl", type=float, default=20.0)
        p.add_argument("--stop-file", default="")
        p.add_argument("--interval", type=float, default=0.25 if name == "http" else 1.0)
        if name == "http":
            p.add_argument("--threads", type=int, default=4)
        else:
            p.add_argument("--token-file", required=True)
            p.add_argument("--tenant", required=True)
            p.add_argument("--integration", required=True)
            p.add_argument("--serial", default="gw-dev-001")
            p.add_argument("--retries", type=int, default=5)
            p.add_argument("--start-seq", type=int, default=0)
    j = sub.add_parser("judge")
    j.add_argument("--kind", choices=("http", "device"), required=True)
    j.add_argument("--events", default="")
    j.add_argument("--window-file", default="")
    j.add_argument("files", nargs="+")
    args = ap.parse_args(argv)
    if args.cmd == "http":
        return cmd_http(args) or 0
    if args.cmd == "device":
        return cmd_device(args) or 0
    return cmd_judge(args)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
