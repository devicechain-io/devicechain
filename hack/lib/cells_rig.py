# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Observations and judges for hack/cells-rig.sh.

A judge takes one evidence record and returns what is wrong with it, as a list of sentences; an empty
list is a pass. The clean run, the planted runs and `selftest` all call the same functions. Evidence
never holds a password or a token.
"""
import contextlib
import hashlib
import http.client
import importlib
import json
import os
import signal
import socket
import ssl
import subprocess as sp
import sys
import threading
import time
from pathlib import Path

LIB = Path(__file__).resolve().parent
sys.path.insert(0, str(LIB))
relay = importlib.import_module("gateway-handoff-fwd")

DEVICE, METRIC = "gw-dev-001", "temperature"
JOURNEY = ["login", "select tenant", "read device", "send reading", "read event"]
ACCEPTED = (200, 202, 204)
# B's customers reach it through a recorder, so whatever dials B is seen even if B then refuses it.
RECORDER = ("127.77.0.2", 28443)
HOMES = {"a": ("127.77.0.1", 443), "b": ("127.77.0.2", 443)}


# ---------------------------------------------------------------------------------------------------
# Judges
# ---------------------------------------------------------------------------------------------------
def judge_homes(ev):
    """Two complete, separate cells that hold the same local tokens."""
    a, b, bad = ev["a"], ev["b"], []
    for field in ("cluster", "node", "instance", "caSHA256", "address", "host", "marker"):
        if not a[field] or not b[field] or a[field] == b[field]:
            bad.append(f"the cells do not have a {field} each")
    for field in ("tenant", "device"):
        if a[field] != b[field]:
            bad.append(f"the cells do not share the {field} token")
    if ev["foreignLogins"] != {"a": "refused", "b": "refused"}:
        bad.append("a cell accepted the other cell's member")
    return bad


def judge_capacity(ev):
    """The host carries both cells: no pressure, eviction or OOM kill, and the requests fit."""
    bad = []
    for name in ("a", "b"):
        cell = ev["cells"][name]
        if not cell["ready"] or cell["pressure"]:
            bad.append(f"node {name} is not ready or is under pressure")
        if cell["evicted"] or cell["oomKilled"]:
            bad.append(f"pods were evicted or OOM-killed in cell {name}")
    if ev["requests"]["milliCPU"] > 1000 * ev["host"]["cpus"] or ev["requests"]["MiB"] > ev["host"]["memoryMiB"]:
        bad.append("the admitted requests exceed the host")
    if ev["host"]["availableMiB"] < 4096:
        bad.append("less than 4 GiB of memory is available")
    return bad


def unbracketed(ev):
    """What keeps a fault's samples from covering the work done under it."""
    bad, samples = [], ev["samples"]
    if len(samples) < 3 or samples[0]["t"] > ev["start"] or samples[-1]["t"] < ev["end"]:
        bad.append("the fault was not sampled before, during and after the work")
    if any(b["t"] - a["t"] > 20 for a, b in zip(samples, samples[1:])):
        bad.append("the fault went unsampled for more than 20 seconds")
    return bad


def judge_fault(ev):
    """Cell A's own node was paused, and withheld its answers, in every sample around the work."""
    bad = unbracketed(ev)
    for s in ev["samples"]:
        if s["node"] != ev["node"] or not s["paused"]:
            bad.append("cell A's recorded node was not paused")
        # A paused node accepts a connection and never answers it: the slow failure, not a refusal.
        for endpoint in ("api", "ingress"):
            if s[endpoint] != {"connected": True, "answered": False}:
                bad.append(f"cell A's {endpoint} was not accepting and withholding")
    return sorted(set(bad))


def judge_journey(ev):
    """A customer of one cell signs in afresh, reads their device and stores one new reading."""
    bad, home, steps = [], ev["home"], ev["steps"]
    if [s["name"] for s in steps] != JOURNEY or not all(s["ok"] for s in steps):
        bad.append("the journey did not complete")
    if any((s["address"], s["host"]) != (home["address"], home["host"]) for s in steps):
        bad.append("a step left the customer's home cell")
    if steps and steps[0]["t"] < ev["start"]:
        bad.append("the sign-in is older than the journey")
    if ev["marker"] != home["marker"]:
        bad.append("the device read is not this cell's")
    if ev["stored"].count(ev["sent"]) != 1:
        bad.append("the reading is not stored exactly once")
    return bad


def judge_routing(ev):
    """Nothing meant for cell A reached cell B, by B's own recorder and by B's event store."""
    bad, a, probes, seen = [], ev["home"], ev["probes"], ev["recorded"]
    if len(probes) < 3 or not all(p["host"] == a["host"] for p in probes):
        bad.append("cell A's saved home was not exercised")
    if any(p["address"] != a["address"] for p in probes):
        bad.append("a client of cell A dialled another address")
    if any(p["redirect"] for p in probes):
        bad.append("a client of cell A was redirected")
    if any((p["status"] != 0) != ev["answered"] for p in probes):
        bad.append("cell A's answers do not match its state")
    # A port in both sets is one number used towards two addresses, which the kernel allows.
    ports = {p["port"] for p in probes if p["port"]} - set(ev["ownPorts"])
    if any(r["sni"] == a["host"] or r["port"] in ports for r in seen):
        bad.append("cell B received cell A's traffic")
    if any(r["port"] not in ports.union(ev["ownPorts"]) for r in seen):
        bad.append("cell B received traffic nobody accounts for")
    if not any(r["port"] == ev["control"]["port"] and r["sni"] == ev["control"]["host"] for r in seen):
        bad.append("the recorder missed deliberate traffic to cell B")
    if not ev["canaries"] or set(ev["canaries"]) & set(ev["storedInB"]):
        bad.append("cell A's readings are in cell B, or none were sent")
    return bad


JUDGES = {n[len("judge_"):]: f for n, f in list(globals().items()) if n.startswith("judge_")}


# ---------------------------------------------------------------------------------------------------
# Recorder and clients
# ---------------------------------------------------------------------------------------------------
def sni(hello):
    """The server name a TLS ClientHello asks for, or "" when there is none to read."""
    try:
        at = 5 + 4 + 2 + 32
        at += 1 + hello[at]
        at += 2 + int.from_bytes(hello[at:at + 2], "big")
        at += 1 + hello[at]
        end = at + 2 + int.from_bytes(hello[at:at + 2], "big")
        at += 2
        while at + 4 <= end:
            kind, size = int.from_bytes(hello[at:at + 2], "big"), int.from_bytes(hello[at + 2:at + 4], "big")
            if kind == 0:
                return hello[at + 9:at + 4 + size].decode("ascii")
            at += 4 + size
    except (IndexError, UnicodeDecodeError):
        pass
    return ""


class Recorder:
    """A TCP relay in front of a cell that notes who connected and which name they asked for."""

    def __init__(self, listen, upstream):
        self.upstream, self.seen, self.lock = upstream, [], threading.Lock()
        self.server = socket.create_server(listen, backlog=64)
        self.address = self.server.getsockname()
        threading.Thread(target=self.accept, daemon=True).start()

    def accept(self):
        while True:
            try:
                client, peer = self.server.accept()
            except OSError:
                return
            threading.Thread(target=self.carry, args=(client, peer), daemon=True).start()

    def carry(self, client, peer):
        # Noted on accept, before anything can go wrong with the connection.
        entry = dict(t=time.time(), port=peer[1], sni="")
        with self.lock:
            self.seen.append(entry)
        hello = b""
        try:
            client.settimeout(10)
            while len(hello) < 5 or len(hello) < 5 + int.from_bytes(hello[3:5], "big"):
                data = client.recv(65536)
                if not data:
                    break
                hello += data
            entry["sni"] = sni(hello)
            client.settimeout(None)
            server = socket.create_connection(self.upstream, 5)
            server.settimeout(None)
            server.sendall(hello)
        except OSError:
            client.close()
            return
        threading.Thread(target=relay.pipe, args=(client, server), daemon=True).start()
        relay.pipe(server, client)

    def since(self, t):
        with self.lock:
            return [dict(e) for e in self.seen if e["t"] >= t]


class Connection(http.client.HTTPSConnection):
    """HTTPS to a chosen address, with the certificate checked for the public host name."""

    def __init__(self, address, host, context, timeout):
        super().__init__(host, timeout=timeout, context=context)
        self.address, self.local = address, 0

    def connect(self):
        raw = socket.create_connection(self.address, self.timeout)
        self.local = raw.getsockname()[1]
        self.sock = self._context.wrap_socket(raw, server_hostname=self.host)


def send(address, host, context, method, path, body=None, token=None, timeout=20):
    """One request on one new connection. Returns what was seen, and the body apart from it."""
    headers = {"Content-Type": "application/json", "Connection": "close"}
    if token:
        headers["Authorization"] = "Bearer " + token
    conn = Connection(address, host, context, timeout)
    row = dict(t=time.time(), host=host, address=f"{address[0]}:{address[1]}", port=0, status=0, redirect="", error="")
    data = b""
    try:
        conn.request(method, path, None if body is None else json.dumps(body), headers)
        reply = conn.getresponse()
        row.update(status=reply.status, redirect=reply.getheader("Location") or "")
        data = reply.read(1 << 20)
    except (OSError, http.client.HTTPException) as e:
        row["error"] = type(e).__name__
    finally:
        row["port"] = conn.local
        conn.close()
    return row, data


class Customer:
    """A customer of one cell. Each keeps no session: every journey signs in again."""

    def __init__(self, name, directory, address):
        self.name, self.dir, self.address, self.host = name, directory, address, f"cell-{name}.cells.test"
        self.context = ssl.create_default_context(cafile=str(directory / "ca.crt"))
        self.email, self.password = (directory / "member.cred").read_text().split()
        self.sender = (directory / "int.tok").read_text().strip()
        self.ports = set()

    def request(self, method, path, body=None, token=None, timeout=20):
        row, data = send(self.address, self.host, self.context, method, path, body, token, timeout)
        self.ports.add(row["port"])
        return row, data

    def gql(self, area, query, variables, token=None, timeout=20):
        row, data = self.request("POST", f"/api/{area}/graphql", dict(query=query, variables=variables), token, timeout)
        with contextlib.suppress(ValueError):
            reply = json.loads(data)
            if row["status"] == 200 and not reply.get("errors"):
                return row, reply["data"]
        return row, None

    def login(self, email=None, password=None, timeout=20):
        return self.gql("user-management", "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
                        dict(e=email or self.email, p=password or self.password), timeout=timeout)

    def select(self, identity):
        return self.gql("user-management", "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}",
                        dict(i=identity, t="handoff"))

    def device(self, token):
        return self.gql("device-management", "query($t:[String!]!){devicesByToken(tokens:$t){token name}}", dict(t=[DEVICE]), token)

    def post(self, value, timeout=20):
        stamp = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(value))
        return self.request("POST", "/api/integrations/handoff/gw-int",
                            {"serial": DEVICE, "ts": stamp, METRIC: float(value)}, self.sender, timeout)[0]

    def stored(self, token):
        row, data = self.gql("event-management", "query($c:EventSearchCriteria!){measurementEvents(criteria:$c)"
                             "{results{name value} pagination{hasMore}}}",
                             {"c": dict(pageNumber=1, pageSize=1000, includeTotal=False, deviceToken=DEVICE, eventTypes=[2])}, token)
        if data is None or data["measurementEvents"]["pagination"]["hasMore"]:
            return row, None
        return row, [int(float(e["value"])) for e in data["measurementEvents"]["results"] if e["name"] == METRIC]

    def journey(self, home, before=None):
        """The customer's whole path. `before` is a planted dependency that must succeed first."""
        ev = dict(home=home, start=time.time(), steps=[], marker="", sent=reading(), stored=[])

        def step(name, answer, ok=None):
            row, data = answer
            passed = data is not None if ok is None else ok
            ev["steps"].append(dict(name=name, t=row["t"], ok=passed, status=row["status"], error=row["error"],
                                    address=row["address"], host=row["host"], port=row["port"]))
            return data if passed else None

        def walk():
            if before and not before():
                return
            if not (data := step(JOURNEY[0], self.login())):
                return
            if not (data := step(JOURNEY[1], self.select(data["login"]["identityToken"]))):
                return
            token = data["selectTenant"]["accessToken"]
            if not (data := step(JOURNEY[2], self.device(token))):
                return
            ev["marker"] = "".join(d["name"] for d in data["devicesByToken"])
            row = self.post(ev["sent"])
            if step(JOURNEY[3], (row, {}), row["status"] in ACCEPTED) is None:
                return
            end = time.time() + 60
            while time.time() < end:
                answer = self.stored(token)
                if answer[1] is None or ev["sent"] in answer[1]:
                    break
                time.sleep(1)
            time.sleep(3)  # A second copy of the reading would arrive about now.
            answer = self.stored(token)
            ev["stored"] = step(JOURNEY[4], answer) or []

        walk()
        ev["end"] = time.time()
        return ev


last_reading = 0


def reading():
    """A reading value no other request of this run uses. It doubles as the sender's timestamp."""
    global last_reading
    last_reading = max(last_reading + 1, int(time.time()) - 86400)
    return last_reading


# ---------------------------------------------------------------------------------------------------
# The two cells and the outage
# ---------------------------------------------------------------------------------------------------
def output(*args, data=None):
    return sp.run(args, input=data, stdout=sp.PIPE, check=True, text=True).stdout.strip()


def until(observe, seconds, complaint):
    """The first truthy observation. Only for reaching a state; a judge never retries."""
    end = time.time() + seconds
    while time.time() < end:
        if value := observe():
            return value
        time.sleep(2)
    raise SystemExit(f"cells-rig: {complaint} within {seconds} seconds")


def settled(unready, hold=20, limit=300, clock=time.time, sleep=time.sleep):
    """Returns once `unready()` has named nothing for `hold` seconds without a break."""
    start = since = clock()
    last = []
    while clock() - start < limit:
        if now := unready():
            last, since = now, None
        elif since is None:
            since = clock()
        elif clock() - since >= hold:
            return
        sleep(2)
    raise SystemExit(f"cells-rig: cell A was not ready for {hold} s without a break within {limit} seconds; "
                     f"last not ready: {', '.join(last)}")


def not_ready(nodes, slices):
    """The nodes and service endpoints Kubernetes does not send traffic to."""
    bad = [f"node {n['metadata']['name']}" for n in nodes
           if not any(c["type"] == "Ready" and c["status"] == "True" for c in n["status"]["conditions"])]
    return bad + [f"endpoint {s['metadata']['namespace']}/{e.get('targetRef', {}).get('name', s['metadata']['name'])}"
                  for s in slices for e in s["endpoints"] or [] if e["conditions"].get("ready") is False]


def quantity(text):
    """A Kubernetes quantity as a plain number."""
    for suffix, scale in (("Ki", 2**10), ("Mi", 2**20), ("Gi", 2**30), ("m", 1e-3), ("k", 1e3), ("M", 1e6), ("G", 1e9)):
        if text.endswith(suffix):
            return float(text[:-len(suffix)]) * scale
    return float(text or 0)


def requested(pod, resource):
    """What the scheduler counts for a pod: the larger of its containers together and its largest init step."""
    def one(c):
        return quantity(c.get("resources", {}).get("requests", {}).get(resource, "0"))
    spec = pod["spec"]
    return max([sum(map(one, spec["containers"])), *map(one, spec.get("initContainers", []))])


def handshake(address):
    """Whether an endpoint accepts a connection, and whether it then says anything."""
    seen = dict(connected=False, answered=False)
    context = ssl.create_default_context()
    try:
        with socket.create_connection(address, 3) as raw:
            seen["connected"] = True
            context.wrap_socket(raw, server_hostname="probe.cells.test").close()
            seen["answered"] = True
    except ssl.SSLError:
        seen["answered"] = True
    except TimeoutError:
        pass
    except OSError:
        seen["answered"] = seen["connected"]
    return seen


class Cell:
    def __init__(self, name, directory):
        self.name, self.dir = name, directory
        self.cluster, self.node = [(directory / f).read_text().strip() for f in ("cluster", "node")]
        self.kubectl = ["kubectl", "--kubeconfig", str(directory / "kubeconfig"), "--context", "kind-" + self.cluster]
        server = self.kube("config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}")
        host, port = server.removeprefix("https://").split(":")
        self.api = (host, int(port))
        self.home = dict(
            cluster=self.kube("get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}"),
            instance=self.kube("get", "instances.core.devicechain.io", f"cell-{name}", "-o", "jsonpath={.metadata.uid}"),
            node=self.node, caSHA256=hashlib.sha256((directory / "ca.crt").read_bytes()).hexdigest(),
            marker=f"marker of cell {name}", tenant="handoff", device=DEVICE)

    def kube(self, *args):
        return output(*self.kubectl, *args)

    def paused(self):
        name, paused = output("docker", "inspect", "--format", "{{.Name}} {{.State.Paused}}", self.node).split()
        if name != f"/{self.cluster}-control-plane":
            raise RuntimeError("the recorded node carries another name")
        return paused == "true"

    def pause(self, on):
        if self.paused() != on:
            output("docker", "pause" if on else "unpause", self.node)

    def unready(self):
        try:
            nodes, slices = [json.loads(self.kube("get", kind, "-A", "-o", "json", "--request-timeout=5s"))["items"]
                             for kind in ("nodes", "endpointslices")]
        except sp.CalledProcessError:
            return ["the Kubernetes API"]
        return not_ready(nodes, slices)

    def capacity(self):
        node, = json.loads(self.kube("get", "nodes", "-o", "json"))["items"]
        pods = json.loads(self.kube("get", "pods", "-A", "-o", "json"))["items"]
        conditions = {c["type"]: c["status"] for c in node["status"]["conditions"]}
        states = [s for p in pods for c in p["status"].get("containerStatuses", []) for s in (c["state"], c["lastState"])]
        live = [p for p in pods if p["status"]["phase"] in ("Running", "Pending")]
        view = dict(ready=conditions["Ready"] == "True",
                    pressure=[t for t, s in conditions.items() if t.endswith("Pressure") and s != "False"],
                    evicted=[p["metadata"]["name"] for p in pods if p["status"].get("reason") == "Evicted"],
                    oomKilled=sum(s.get("terminated", {}).get("reason") == "OOMKilled" for s in states))
        return view, round(1000 * sum(requested(p, "cpu") for p in live)), round(sum(requested(p, "memory") for p in live) / 2**20)


def memory(field):
    for line in Path("/proc/meminfo").read_text().splitlines():
        if line.startswith(field + ":"):
            return int(line.split()[1]) // 1024
    raise KeyError(field)


def sample_pause(cell):
    row = dict(node=cell.node, paused=cell.paused(), api=handshake(cell.api), ingress=handshake(HOMES[cell.name]))
    return dict(row, t=time.time())


class Sampler:
    """Repeats one observation until stopped, always taking one before it returns control and one after."""

    def __init__(self, observe, every=5):
        self.observe, self.every, self.samples, self.error = observe, every, [], None
        self.done = threading.Event()

    def loop(self):
        try:
            while not self.done.wait(self.every):
                self.samples.append(self.observe())
        except Exception as e:  # raised again in the caller's thread
            self.error = e

    def __enter__(self):
        self.samples.append(self.observe())
        self.thread = threading.Thread(target=self.loop, daemon=True)
        self.thread.start()
        return self

    def __exit__(self, *_):
        self.done.set()
        self.thread.join()
        if self.error:
            raise self.error
        self.samples.append(self.observe())


class Rig:
    def __init__(self, directory):
        self.dir = directory
        self.cells = {n: Cell(n, directory / n) for n in HOMES}
        self.recorder = Recorder(RECORDER, HOMES["b"])
        self.a = Customer("a", directory / "a", HOMES["a"])
        self.b = Customer("b", directory / "b", RECORDER)
        for name, customer in (("a", self.a), ("b", self.b)):
            self.cells[name].home.update(address="%s:%d" % customer.address, host=customer.host)
        self.started, self.lowest = time.time(), memory("MemAvailable")
        self.before = self.lowest
        threading.Thread(target=self.watch_memory, daemon=True).start()

    def watch_memory(self):
        while True:
            self.lowest = min(self.lowest, memory("MemAvailable"))
            time.sleep(2)

    def say(self, text):
        print(f"cells-rig: [{time.time() - self.started:5.0f}s] {text}", flush=True)

    def judged(self, judge, label, evidence):
        (self.dir / "evidence" / f"{label}.json").write_text(json.dumps(evidence, indent=1))
        return JUDGES[judge](evidence)

    def red(self, judge, label, evidence, finding):
        """A planted defect: the judge of the clean run must name it."""
        problems = self.judged(judge, label, evidence)
        if finding not in problems:
            raise SystemExit(f"cells-rig: {label}: {judge} did not name the planted defect: {problems}")
        self.say(f"RED   {judge:9} {label}: {finding}")

    def green(self, judge, label, evidence):
        if problems := self.judged(judge, label, evidence):
            raise SystemExit(f"cells-rig: {label}: {judge} is RED: " + "; ".join(problems))
        self.say(f"GREEN {judge:9} {label}")

    def homes(self):
        def refused(cell, other):
            row, data = cell.login(other.email, other.password)
            return "refused" if row["status"] == 200 and data is None else "accepted or unanswered"
        return dict(a=self.cells["a"].home, b=self.cells["b"].home,
                    foreignLogins=dict(a=refused(self.a, self.b), b=refused(self.b, self.a)))

    def capacity(self):
        views = {n: c.capacity() for n, c in self.cells.items()}
        return dict(cells={n: v[0] for n, v in views.items()},
                    requests=dict(milliCPU=sum(v[1] for v in views.values()), MiB=sum(v[2] for v in views.values())),
                    host=dict(cpus=os.cpu_count(), memoryMiB=memory("MemTotal"), availableMiB=memory("MemAvailable")))

    def use_a(self, fall_back=False):
        """What A's clients do with their saved home: open the Console, sign in, post a reading.

        `fall_back` plants a client that tries the other cell when its own does not answer.
        """
        start, value = time.time(), reading()
        rows = [self.a.request("GET", "/", timeout=6)[0], self.a.login(timeout=6)[0], self.a.post(value, timeout=6)]
        if fall_back:
            rows += [send(RECORDER, self.a.host, self.a.context, "GET", "/", timeout=6)[0] for r in rows if not r["status"]]
        return dict(start=start, end=time.time(), probes=rows, canaries=[value])

    def routing(self, used, answered):
        """Needs both cells up: B's store is read here, after A is back and can deliver what it held."""
        seen = [r for r in self.recorder.since(used["start"]) if r["t"] <= used["end"]]
        row = self.b.request("GET", "/")[0]
        token = self.b.select(self.b.login()[1]["login"]["identityToken"])[1]["selectTenant"]["accessToken"]
        return dict(home=self.cells["a"].home, probes=used["probes"], answered=answered,
                    recorded=seen + [r for r in self.recorder.since(row["t"]) if r["port"] == row["port"]],
                    ownPorts=sorted(self.b.ports), control=dict(port=row["port"], host=self.b.host),
                    canaries=used["canaries"], storedInB=self.b.stored(token)[1])

    def recover_a(self):
        self.cells["a"].pause(False)
        until(lambda: self.a.login(timeout=6)[1], 300, "cell A did not come back")
        # Kubernetes may notice the pause only after it ended, and then takes the node's endpoints away for a while.
        settled(self.cells["a"].unready)
        # Ingest answers 503 (retry later) until the broker connections the pause broke are back.
        until(lambda: self.a.post(reading())["status"] in ACCEPTED, 300, "cell A accepts no readings")

    def baseline(self):
        self.green("homes", "baseline-homes", self.homes())
        self.green("capacity", "baseline-capacity", self.capacity())
        for name, customer in (("a", self.a), ("b", self.b)):
            self.green("journey", f"baseline-journey-{name}", customer.journey(self.cells[name].home))

    @contextlib.contextmanager
    def a_paused(self, label):
        """Cell A's node stays paused for the block. The fault is judged over it, then A is brought back."""
        a = self.cells["a"]
        a.pause(True)
        self.say("cell A's node is paused")
        with Sampler(lambda: sample_pause(a)) as fault:
            start = time.time()
            yield start
            end = time.time()
        self.green("fault", f"{label}-fault", dict(node=a.node, start=start, end=end, samples=fault.samples))
        self.recover_a()
        self.say("cell A is back")

    def outage(self):
        with self.a_paused("outage"):
            self.green("journey", "outage-journey-b", self.b.journey(self.cells["b"].home))
            used = self.use_a()
        self.green("journey", "recovered-journey-a", self.a.journey(self.cells["a"].home))
        self.green("routing", "outage-routing", self.routing(used, answered=False))

    def stages(self):
        self.baseline()
        self.outage()

    def run(self):
        signal.signal(signal.SIGTERM, lambda *_: sys.exit("cells-rig: stopped"))
        try:
            self.stages()
        finally:
            self.cells["a"].pause(False)
        self.say(f"run passed; memory available {self.before} MiB at the start, {self.lowest} MiB at the lowest")


# ---------------------------------------------------------------------------------------------------
# selftest
# ---------------------------------------------------------------------------------------------------
def good_evidence():
    def home(name):
        address = HOMES["a"] if name == "a" else RECORDER
        return dict(cluster=f"cluster-{name}", node=f"node-{name}", instance=f"instance-{name}", caSHA256=f"ca-{name}",
                    address="%s:%d" % address, host=f"cell-{name}.cells.test", marker=f"marker of cell {name}",
                    tenant="handoff", device=DEVICE)
    a, b = home("a"), home("b")
    held = dict(connected=True, answered=False)
    view = dict(ready=True, pressure=[], evicted=[], oomKilled=0)
    steps = [dict(name=n, t=100 + i, ok=True, status=200, error="", address=b["address"], host=b["host"], port=5000 + i)
             for i, n in enumerate(JOURNEY)]
    probes = [dict(t=110 + i, host=a["host"], address=a["address"], port=6000 + i, status=0, redirect="", error="TimeoutError")
              for i in range(3)]
    return dict(
        homes=dict(a=a, b=b, foreignLogins=dict(a="refused", b="refused")),
        capacity=dict(cells=dict(a=view, b=dict(view)), requests=dict(milliCPU=2000, MiB=4000),
                      host=dict(cpus=16, memoryMiB=64000, availableMiB=40000)),
        fault=dict(node="node-a", start=100, end=120,
                   samples=[dict(t=t, node="node-a", paused=True, api=dict(held), ingress=dict(held)) for t in (99, 110, 121)]),
        journey=dict(home=b, start=100, end=120, steps=steps, marker=b["marker"], sent=7, stored=[5, 7]),
        routing=dict(home=a, probes=probes, answered=False, ownPorts=[5000, 5001], control=dict(port=5001, host=b["host"]),
                     recorded=[dict(t=100, port=5000, sni=b["host"]), dict(t=101, port=5001, sni=b["host"])],
                     canaries=[9], storedInB=[5, 7]))


def put(*path):
    """A defect that sets one field: the path to it, then the value."""
    def change(ev):
        *way, last, value = path
        for key in way:
            ev = ev[key]
        ev[last] = value
    return change


# judge | what is wrong | the one change | the finding it must give
DEFECTS = [
    ("homes", "one cluster under both names", put("b", "cluster", "cluster-a"), "the cells do not have a cluster each"),
    ("homes", "a cell with no instance", put("a", "instance", ""), "the cells do not have a instance each"),
    ("homes", "tenant tokens that differ", put("b", "tenant", "other"), "the cells do not share the tenant token"),
    ("homes", "a login accepted by the wrong cell", put("foreignLogins", "b", "accepted or unanswered"), "a cell accepted the other cell's member"),
    ("capacity", "an OOM-killed container", put("cells", "b", "oomKilled", 1), "pods were evicted or OOM-killed in cell b"),
    ("capacity", "a node under memory pressure", put("cells", "a", "pressure", ["MemoryPressure"]), "node a is not ready or is under pressure"),
    ("capacity", "requests above the host", put("requests", "milliCPU", 17000), "the admitted requests exceed the host"),
    ("capacity", "a host out of memory", put("host", "availableMiB", 1000), "less than 4 GiB of memory is available"),
    ("fault", "a missing last sample", lambda ev: ev["samples"].pop(), "the fault was not sampled before, during and after the work"),
    ("fault", "a fault that began after the work", put("samples", 0, "t", 105), "the fault was not sampled before, during and after the work"),
    ("fault", "a gap in the samples", put("samples", 2, "t", 131), "the fault went unsampled for more than 20 seconds"),
    ("fault", "a node that was running", put("samples", 1, "paused", False), "cell A's recorded node was not paused"),
    ("fault", "another node", put("samples", 1, "node", "node-b"), "cell A's recorded node was not paused"),
    ("fault", "an API server that answered", put("samples", 1, "api", "answered", True), "cell A's api was not accepting and withholding"),
    ("fault", "an ingress that refused at once", put("samples", 1, "ingress", "connected", False), "cell A's ingress was not accepting and withholding"),
    ("journey", "a sign-in from before the fault", put("steps", 0, "t", 50), "the sign-in is older than the journey"),
    ("journey", "a cached sign-in", lambda ev: ev["steps"].pop(0), "the journey did not complete"),
    ("journey", "a step that failed", put("steps", 3, "ok", False), "the journey did not complete"),
    ("journey", "a step at the other cell", put("steps", 2, "address", "127.77.0.1:443"), "a step left the customer's home cell"),
    ("journey", "the other cell's device", put("marker", "marker of cell a"), "the device read is not this cell's"),
    ("journey", "an acknowledged reading that is not stored", put("stored", [5]), "the reading is not stored exactly once"),
    ("journey", "a reading stored twice", put("stored", [7, 7]), "the reading is not stored exactly once"),
    ("routing", "a client that dialled B", put("probes", 0, "address", "127.77.0.2:28443"), "a client of cell A dialled another address"),
    ("routing", "a redirect", put("probes", 0, "redirect", "https://cell-b.cells.test/"), "a client of cell A was redirected"),
    ("routing", "a paused cell that answered", put("probes", 0, "status", 200), "cell A's answers do not match its state"),
    ("routing", "too few probes", lambda ev: ev["probes"].pop(), "cell A's saved home was not exercised"),
    ("routing", "A's name asked for at B", put("recorded", 0, "sni", "cell-a.cells.test"), "cell B received cell A's traffic"),
    ("routing", "an A client's connection at B", lambda ev: ev["recorded"].append(dict(t=1, port=6001, sni="")), "cell B received cell A's traffic"),
    ("routing", "a connection at B nobody made", lambda ev: ev["recorded"].append(dict(t=1, port=7000, sni="")), "cell B received traffic nobody accounts for"),
    ("routing", "a recorder that saw nothing", put("recorded", []), "the recorder missed deliberate traffic to cell B"),
    ("routing", "an A reading in B's store", put("storedInB", [9]), "cell A's readings are in cell B, or none were sent"),
    ("routing", "no reading sent at all", put("canaries", []), "cell A's readings are in cell B, or none were sent"),
]


def check(ok, text):
    if not ok:
        raise SystemExit("selftest: " + text)


def selftest_recorder():
    """A real TLS client through the recorder, to an upstream that hangs up at once."""
    upstream = socket.create_server(("127.0.0.1", 0))
    recorder = Recorder(("127.0.0.1", 0), upstream.getsockname())
    threading.Thread(target=lambda: [upstream.accept()[0].close() for _ in range(2)], daemon=True).start()
    row, _ = send(recorder.address, "cell-b.cells.test", ssl.create_default_context(), "GET", "/", timeout=5)
    seen = recorder.since(0)
    check(row["status"] == 0 and [(s["port"], s["sni"]) for s in seen] == [(row["port"], "cell-b.cells.test")],
          "the recorder did not note a rejected connection and its name")
    check(sni(b"\x16\x03\x01\x00\x05hello") == "", "a truncated hello has a name")
    # The slow failure: accepted, never answered.
    silent = socket.create_server(("127.0.0.1", 0))
    check(handshake(silent.getsockname()) == dict(connected=True, answered=False), "a silent endpoint was misread")
    silent.close()
    check(handshake(recorder.address)["answered"], "an endpoint that hangs up was read as silent")
    check(quantity("250m") == 0.25 and quantity("64Mi") == 2**26 and quantity("2") == 2, "a quantity was misread")


def selftest_settled():
    """The wait for cell A, on a clock of its own."""
    def wait(broken):
        now = [0]
        try:
            settled(lambda: ["node a"] if broken(now[0]) else [], clock=lambda: now[0], sleep=lambda s: now.__setitem__(0, now[0] + s))
        except SystemExit as error:
            return str(error)
        return now[0]
    check(wait(lambda t: 12 <= t < 22) == 42, "the wait did not start again after a break")
    check("last not ready: node a" in str(wait(lambda t: t % 18 == 0)), "an endless flap was accepted or not named")
    node = dict(metadata=dict(name="a"), status=dict(conditions=[dict(type="Ready", status="Unknown")]))
    slices = [dict(metadata=dict(namespace="n", name="s"), endpoints=[
        dict(conditions=dict(ready=ready), targetRef=dict(name=name)) for name, ready in (("up", True), ("down", False))])]
    check(not_ready([node], slices) == ["node a", "endpoint n/down"], "what is not ready was not named")


def selftest(good):
    check(good.keys() == JUDGES.keys() == {d[0] for d in DEFECTS}, "a judge has no good evidence or no defect")
    for judge, evidence in good.items():
        check(JUDGES[judge](evidence) == [], f"{judge} rejects good evidence: {JUDGES[judge](evidence)}")
    for judge, label, change, finding in DEFECTS:
        evidence = json.loads(json.dumps(good[judge]))  # no part shared with another
        change(evidence)
        found = JUDGES[judge](evidence)
        check(finding in found, f"{judge} did not name {label}: {found}")
        print(f"selftest: {judge} rejects {label}")
    selftest_recorder()
    selftest_settled()
    print(f"selftest: {len(good)} judges, {len(DEFECTS)} defects, the recorder and the probes")


if __name__ == "__main__":
    if sys.argv[1:] == ["selftest"]:
        selftest(good_evidence())
    elif sys.argv[1:] == ["run"]:
        Rig(Path(os.environ["DC_CELLS_RIG_DIR"])).run()
    else:
        raise SystemExit("usage: cells_rig.py selftest | run")
