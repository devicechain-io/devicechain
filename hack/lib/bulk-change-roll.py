# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Live snapshot roll capture. The Go bulkroll command owns the main verdict."""

import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[2]
SQL = Path(__file__).with_suffix(".sql")
TARGETS = 100_000
SELECTOR = "devicechain.io/functional-area"
DM = re.compile(r"(^|/)device-management([:@]|$)")
PASSES = re.compile(r'^devicechain_devicemanagement_bulk_change_driver_passes_total\{outcome="complete"\}\s+(\S+)', re.M)
CONTROL = runpy.run_path(str(Path(__file__).with_name("bulk-change-roll-controls.py")))
writer_image_matches = CONTROL["writer_image_matches"]
CAPS = """{bulkChangeSnapshotCapabilities{
    startActivated contractVersion driverProtocol supportedKinds maxTargets maxKeys maxIntentBytes
}}"""
CHANGE = """id token dispatch evidence contractDigest targetCount
    progress{planned posted confirmed failed skipped refused cancelled superseded ambiguous awaitingEvidence}"""
STATUS = "query($t:String!){change:bulkChange(token:$t){" + CHANGE + "}}"
CREATE = "mutation($r:BulkChangeCreateRequest!){change:createBulkChange(request:$r){" + CHANGE + "}}"
START = ("mutation($t:String!,$d:String!){change:startBulkChange(token:$t,"
         "contractDigest:$d){" + CHANGE + "}}")


class Inconclusive(RuntimeError):
    """A run without the required observations has no behavioral verdict."""


def require(condition, message):
    if not condition:
        raise Inconclusive(message)


def cmd(*args, timeout=60, **kwargs):
    return subprocess.run(args, check=True, text=True, timeout=timeout, **kwargs)


def output(*args, timeout=60):
    return cmd(*args, stdout=subprocess.PIPE, timeout=timeout).stdout.strip()


def dump(path, data):
    with path.with_suffix(".tmp").open("w", encoding="utf-8") as f:
        json.dump(data, f, separators=(",", ":"))
        f.write("\n")
    path.with_suffix(".tmp").replace(path)


def load(path):
    return json.loads(path.read_text(encoding="utf-8"))


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def verify(directory):
    if CONTROL["require_all"]():
        for major in (16, 17):
            CONTROL["race_inputs"](major)
    supplied = load(Path(os.environ["DC_BULK_ROLL_RELEASES"]))
    require(set(supplied) == {"Baseline", "Candidate", "PGMajor"} and supplied["PGMajor"] in (16, 17),
            "release manifest needs Baseline, Candidate and supported PGMajor")
    expected = {"PGMajor": supplied["PGMajor"]}
    for side, prefix in (("Baseline", "DC_BASELINE"), ("Candidate", "DC_TARGET")):
        release = supplied[side]
        require(set(release) - {"ImageIndex"} == {"Tag", "Commit", "CLIArchive", "CLIBinary", "Chart", "Image", "ImageDigest"},
                f"{side} release manifest has missing or unexpected fields")
        tag = release["Tag"]
        pattern = r"v1\.18\.(0|[1-9][0-9]*)" if side == "Baseline" else r"v2\.0\.0-rc\.(0|[1-9][0-9]*)"
        require(re.fullmatch(pattern, tag), f"unexpected {side} tag")
        if side == "Baseline":
            require(tag == os.environ["DC_BASELINE_TAG"], "baseline tag differs from the selected bridge")
        if side == "Candidate":
            require(tag == os.environ["DC_UPGRADE_TAG"], "candidate tag differs from the selected upgrade")
        require(release["Image"] == "ghcr.io/devicechain-io/device-management:" + tag and
                re.fullmatch(r"sha256:[a-f0-9]{64}", release["ImageDigest"]), "invalid expected writer image")
        if "ImageIndex" in release:
            require(re.fullmatch(r"sha256:[a-f0-9]{64}", release["ImageIndex"]), "invalid signed writer index")
        require(output("git", "-C", str(ROOT), "rev-parse", f"refs/tags/{tag}^{{commit}}") ==
                release["Commit"], f"{side} tag commit differs")
        for field, suffix in (("CLIArchive", "ARCHIVE"), ("CLIBinary", "CLI"), ("Chart", "CHART")):
            require(sha(Path(os.environ[f"{prefix}_{suffix}"])) == release[field],
                    f"{side} {field} checksum differs")
        require(output(os.environ[f"{prefix}_CLI"], "version", "--short").removeprefix("v") ==
                tag.removeprefix("v"), f"{side} CLI version differs")
        expected[side] = release
    require(all(expected["Baseline"][k] != expected["Candidate"][k] for k in
                ("Commit", "ImageDigest", "CLIBinary")), "baseline and candidate artifacts must differ")
    dump(directory / "releases.json", expected)


def pg_command(env):
    return ("kubectl", "--context", env["SR_KUBE_CONTEXT"], "-n", "dc-system", "exec", "-i",
            env["SR_PG_POD"], "--", "psql", "-X", "-U", "postgres", "-d", env["SR_DATABASE"],
            "-Atq", "-v", "ON_ERROR_STOP=1")


def clock_query():
    return "SELECT (extract(epoch FROM clock_timestamp())*1000000)::bigint"


def stamp(env):
    return {"Session": env["SR_SESSION"],
            "ElapsedMS": (time.monotonic_ns() - int(env["SR_MONO"])) // 1_000_000,
            "DBUS": int(output(*pg_command(env), "-c", clock_query(), timeout=5))}


def receipt(verb):
    require(verb in ("install", "upgrade"), "unknown upgrade command")
    env = os.environ
    directory = Path(env["SR_DIR"])
    run = load(directory / "expected.json")
    require(run["Session"] == env["SR_SESSION"], "upgrade session differs")
    require(sha(Path(env["DC_TARGET_CLI"])) == run["Candidate"]["CLIBinary"],
            "candidate executable changed during the upgrade")
    dump(directory / (verb + ".json"), stamp(env) | {
        "Command": verb, "CandidateCommit": run["Candidate"]["Commit"], "Exit": 0,
    })


def writers(inventory):
    for pod in inventory["items"]:
        meta, spec, status = pod["metadata"], pod["spec"], pod["status"]
        if status.get("phase") in ("Succeeded", "Failed"):
            continue
        containers = spec["containers"] + [c for c in spec.get("initContainers", [])
                                           if c.get("restartPolicy") == "Always"]
        matches = [c for c in containers if c["name"] == "device-management" or DM.search(c["image"])]
        if not matches and meta.get("labels", {}).get(SELECTOR) == "device-management":
            matches = containers[:1]
        statuses = {s["name"]: s for s in status.get("containerStatuses", []) +
                    status.get("initContainerStatuses", [])}
        for c in matches:
            s = statuses.get(c["name"], {})
            image_id = s.get("imageID", "")
            digest = re.search(r"sha256:[a-f0-9]{64}$", image_id)
            terminating = meta.get("deletionTimestamp") is not None
            yield pod, c, {
                "UID": meta["uid"], "Container": c["name"], "Image": c["image"],
                "ImageDigest": digest.group() if digest else "", "Ready": bool(s.get("ready")),
                "Terminating": terminating, "Restarts": s.get("restartCount", -1),
                "OptIn": any(e["name"] == "DC_FLEET_SNAPSHOT_SCALE_PREVIEW" and e.get("value") == "true"
                             for e in c.get("env", [])),
            }


def stable(left, right):
    keys = ("UID", "Container", "Image", "ImageDigest", "Restarts")
    return [tuple(w[k] for k in keys) for w in left["Writers"]] == [
        tuple(w[k] for k in keys) for w in right["Writers"]]


def request(url, query=None, variables=None, token=None, timeout=5):
    body = None if query is None else json.dumps({"query": query, "variables": variables or {}}).encode()
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    # The dedicated kind ingress may use its own development CA.
    context = ssl._create_unverified_context() if url.startswith("https://") else None
    with urllib.request.urlopen(urllib.request.Request(url, body, headers), context=context, timeout=timeout) as resp:
        return resp.status, resp.read()


def gql(url, query, variables=None, token=None, timeout=50, refusal=None):
    code, body = request(url, query, variables, token, timeout)
    result = json.loads(body)
    errors = result.get("errors", [])
    if refusal is not None:
        codes = [e.get("extensions", {}).get("code") for e in errors]
        require(codes == [refusal] and not any((result.get("data") or {}).values()),
                f"expected GraphQL refusal {refusal}, got {codes}")
        return {"code": refusal}
    require(code == 200 and not errors and isinstance(result.get("data"), dict),
            "GraphQL request failed: " + str(errors))
    return result["data"]


class Run:
    def __init__(self, report_tls):
        self.report_password = os.environ.pop("DC_BC_NATS_PASSWORD")
        self.env = os.environ.copy()
        self.env["SR_MONO"] = str(time.monotonic_ns())
        self.env["SR_SESSION"] = os.urandom(16).hex()
        self.dir = Path(self.env["SR_DIR"])
        self.work = Path(self.env["SR_WORK"])
        self.tenant = self.env["SR_FIXTURE"]
        self.group = self.tenant + "-group"
        self.key = self.tenant + "-mode"
        self.snapshot = self.tenant + "-frozen"
        self.operation = self.tenant + "-roll"
        self.companion = self.tenant + "-race"
        self.ingress = self.env["SR_INGRESS"] + "/api/device-management/graphql"
        self.retained = self.env["SR_RETAINED"]
        self.spare = self.env["SR_SPARE"]
        self.want = load(self.dir / "releases.json") | {
            "Version": 1, "Session": self.env["SR_SESSION"], "ClusterUID": self.env["SR_CLUSTER_UID"],
            "Namespace": self.env["SR_NAMESPACE"], "Instance": self.env["SR_INSTANCE"], "FixtureID": self.tenant,
        }
        self.bundle = {"Run": self.want, "RetainedUID": self.retained, "Requests": [],
                       "Mixed": [], "Candidate": [], "Transition": []}
        self.fence = "0"
        self.forward = {}
        self.report_tls = report_tls
        self.token = ""
        self.logged_in = 0
        self.upgrade = None
        self.pool = concurrent.futures.ThreadPoolExecutor(max_workers=12)
        self.controls = {}
        dump(self.dir / "expected.json", self.want)
        require(int(self.query("SHOW server_version_num")) // 10000 == self.want["PGMajor"], "wrong PostgreSQL major")
        require(re.fullmatch(r"sr[a-f0-9]{12}", self.tenant), "fixture token is not a rig-generated token")

    def close(self):
        self.pool.shutdown(wait=True, cancel_futures=True)
        for p, _ in self.forward.values():
            p.terminate()
            p.wait(timeout=10)
        if self.upgrade is not None and self.upgrade.poll() is None:
            # The upgrade command may own a child dcctl. Stop the whole group.
            import signal
            os.killpg(self.upgrade.pid, signal.SIGTERM)
            self.upgrade.wait(timeout=30)

    def k(self, *args, timeout=60):
        return output("kubectl", "--context", self.env["SR_KUBE_CONTEXT"], "-n", self.want["Namespace"],
                      *args, timeout=timeout)

    def query(self, sql):
        return output(*pg_command(self.env), "-c", sql)

    def auth(self, receipt_path=None):
        if receipt_path is None and time.monotonic() - self.logged_in < 90:
            return self.token
        rec = load(receipt_path or self.work / "receipt.json")
        url = self.env["SR_INGRESS"] + "/api/user-management/graphql"
        ident = gql(url, "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
                    {"e": rec["identity"]["email"], "p": rec["identity"]["password"]})["login"]["identityToken"]
        token = gql(url, "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}",
                    {"i": ident, "t": rec["tenant"]})["selectTenant"]["accessToken"]
        require(bool(token), "empty tenant token")
        if receipt_path is None:
            self.token, self.logged_in = token, time.monotonic()
        return token

    def endpoints(self, pod, container):
        uid, name = pod["metadata"]["uid"], pod["metadata"]["name"]
        ops = next(p["containerPort"] for p in container["ports"] if p["name"] == "ops")
        if uid in self.forward:
            p, urls = self.forward[uid]
            if p.poll() is None:
                return urls
        kubectl = ("kubectl", "--context", self.env["SR_KUBE_CONTEXT"], "-n", self.want["Namespace"])
        log = self.dir / f"forward-{uid}.log"
        with log.open("w", encoding="utf-8") as out:
            p = subprocess.Popen((*kubectl, "port-forward", "--address", "127.0.0.1", "pod/" + name,
                                  ":8080", f":{ops}"), stdout=out, stderr=subprocess.STDOUT)
        ports = {}
        stop = time.monotonic() + 4
        try:
            while len(ports) != 2 and p.poll() is None and time.monotonic() < stop:
                ports = {int(remote): "http://127.0.0.1:" + local for local, remote in
                         re.findall(r"^Forwarding from 127.0.0.1:(\d+) -> (\d+)", log.read_text(), re.M)}
                time.sleep(0.05)
            urls = (ports[8080] + "/graphql", ports[ops] + "/metrics")
        except KeyError:
            if p.poll() is None:
                p.terminate()
            p.wait(timeout=5)
            raise Inconclusive(f"direct endpoint unavailable for {name}") from None
        self.forward[uid] = (p, urls)
        return urls

    def observe_writer(self, pod, container, row, token):
        if row["Ready"] and not row["Terminating"]:
            try:
                url, metrics = self.endpoints(pod, container)
                status, body = request(url, CAPS, token=token, timeout=1)
                reply = json.loads(body)
                caps = (reply.get("data") or {}).get("bulkChangeSnapshotCapabilities") or {}
                _, exposition = request(metrics, timeout=1)
                passes = PASSES.search(exposition.decode())
                row.update({"ResponderUID": row["UID"], "HTTPStatus": status,
                            "GraphQLErrors": len(reply.get("errors", [])),
                            "DriverPasses": int(float(passes[1])) if passes else None,
                            "Activated": caps.get("startActivated"), "Kinds": caps.get("supportedKinds"),
                            **{k[0].upper() + k[1:]: caps.get(k) for k in (
                                "contractVersion", "driverProtocol", "maxTargets", "maxKeys", "maxIntentBytes")}})
            except (Inconclusive, OSError, urllib.error.URLError, ValueError):
                pass
        return row

    def poll(self):
        token = self.auth()
        inventory = json.loads(self.k("get", "pods", "--chunk-size=0", "-o", "json", timeout=4))
        entries = sorted(writers(inventory), key=lambda e: (e[2]["UID"], e[2]["Container"]))
        futures = [self.pool.submit(self.observe_writer, p, c, w, token) for p, c, w in entries]
        point = stamp(self.env) | {"InventoryVersion": inventory["metadata"]["resourceVersion"],
                                  "Complete": not inventory["metadata"].get("continue"),
                                  "Writers": [f.result() for f in futures]}
        # Keep failed/starting/terminating observations as well as the qualified intervals.
        with (self.dir / "inventory.jsonl").open("a", encoding="utf-8") as f:
            f.write(json.dumps(point | {"Pods": [{"Name": p["metadata"]["name"],
                                                "UID": w["UID"], "Owner": p["metadata"].get("ownerReferences", []),
                                                "Phase": p["status"].get("phase"),
                                                "DeletedAt": p["metadata"].get("deletionTimestamp")}
                                               for p, _, w in entries]}) + "\n")
        return point

    def qualified(self, point, sides, active=None):
        seen = set()
        rows = point["Writers"]
        if not point["Complete"] or not rows or len({w["UID"] for w in rows}) != len(rows):
            return False
        for w in rows:
            for side in sides:
                release = self.want[side]
                if writer_image_matches(w, release):
                    seen.add(side)
                    break
            else:
                return False
            if (not w["Ready"] or not w["OptIn"] or w["Terminating"] or w.get("HTTPStatus") != 200 or
                    w.get("GraphQLErrors") != 0 or w.get("DriverPasses") is None or
                    type(w.get("Activated")) is not bool or (active is not None and w["Activated"] != active)):
                return False
        return seen == set(sides)

    def retry(self, label, seconds, read, accept=bool, interval=1):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            got = read()
            if accept(got):
                return got
            time.sleep(interval)
        raise Inconclusive(f"timed out waiting for {label}")

    def api(self, query, variables=None, *, url=None, **kwargs):
        return gql(url or self.ingress, query, variables, self.auth(), **kwargs)

    def status(self, url=None):
        return self.api(STATUS, {"t": self.operation}, url=url)["change"]

    def seed_devices(self, url):
        def batch(first):
            n = min(20, TARGETS - first + 1)
            token = self.auth()
            docs = [f"d{i}:setEntityAttribute(request:$r{i}){{value}}" for i in range(n)]
            args = {f"r{i}": {"entityType": "device", "entity": f"{self.tenant}-{first+i:06d}",
                              "scope": "SHARED", "attrKey": self.key, "valueType": "STRING", "value": "seed"}
                    for i in range(n)}
            params = ",".join("$" + arg + ":EntityAttributeSetRequest!" for arg in args)
            data = gql(url, f"mutation({params}){{{''.join(docs)}}}", args, token)
            require(len(data) == n and all(row["value"] == "seed" for row in data.values()),
                    f"device seed batch at {first} did not write every value")

        # A bounded producer batch keeps memory and API concurrency independent of fleet size.
        for start in range(1, TARGETS + 1, 1200):
            self.auth()
            list(self.pool.map(batch, range(start, min(start + 1200, TARGETS + 1), 20)))
            if start % 12000 == 1:
                print(f"seed configuration through device {min(start + 1199, TARGETS)}", flush=True)

    def capture(self, phase, after_us=0):
        file = self.dir / (phase + ".jsonl")
        options = {"tenant": self.tenant, "operation": self.operation, "key": self.key, "snapshot": self.snapshot,
                   "seed": str(int(phase == "seed")), "fence": self.fence,
                   "first": str(int(phase == "first")), "after_us": str(after_us)}
        elapsed = (time.monotonic_ns() - int(self.env["SR_MONO"])) // 1_000_000
        with SQL.open() as src, file.open("w", encoding="utf-8") as out:
            cmd(*pg_command(self.env), *(arg for k, v in options.items() for arg in ("-v", f"{k}={v}")),
                stdin=src, stdout=out, timeout=100)
        with file.open(encoding="utf-8") as f:
            head, row = json.loads(next(f, "null")), json.loads(next(f, "null"))
            require(isinstance(head, dict) and isinstance(row, dict), f"missing {phase} database header")
            require(head.pop("ServerMajor") == self.want["PGMajor"], "database major changed")
            head.update({"Session": self.want["Session"], "ElapsedMS": elapsed})
            if phase == "seed":
                return row, [json.loads(line) for line in f]
            body = row.pop("ContractBody")
            digest = row.pop("ContractRowDigest")
            require(isinstance(body, str) and digest == row["Operation"]["ContractDigest"] ==
                    "sha256:" + hashlib.sha256(body.encode()).hexdigest(), f"{phase} contract body digest differs")
            require(row.pop("Safety") == [100, 100, 14400], f"{phase} changed the approved pacing")
            opened = phase != "ready"
            drained = phase in ("dispatched", "final")
            require(row.pop("Waves") == [[0, TARGETS, opened, drained]], f"{phase} changed the frozen wave")
            at = row | head | {"Lines": []}
            reports = []
            for line in f:
                saved = json.loads(line)
                require(saved.pop("PriorMatches") is True,
                        f"line {saved['Ordinal']} image disagrees with independent revision")
                digest = saved.pop("ReportDigest")
                if digest and saved["Posting"] == "POSTED" and saved["Report"] is None:
                    reports.append((saved["Token"], saved["Post"]["Posted"]["Revision"], digest))
                at["Lines"].append(saved)
        if phase != "first":
            require(len(at["Lines"]) == TARGETS, f"{phase} omitted a target")
        return at, reports

    def publish(self, stage, rows):
        require(bool(rows), f"{stage} has no exact posted revision to report")
        path = self.dir / (stage + "-reports.tsv")
        with path.open("w", encoding="utf-8") as f:
            for token, rev, digest in rows:
                f.write(f"{token}\t{rev}\t{digest}\n")
        cmd(self.env["SR_PROBE"], "bulkchange", "report", "--nats", "nats://127.0.0.1:" + self.env["SR_NATS_PORT"],
            "--instance-id", self.env["SR_NATS_INSTANCE"], "--user", self.env["SR_NATS_USER"],
            "--tenant", self.tenant, "--rows", str(path), *self.report_tls, timeout=900,
            env=self.env | {"DC_BC_NATS_PASSWORD": self.report_password})

    def snapshot_members(self, url):
        members, cursor = [], None
        while True:
            page = self.api("""query($t:String!,$c:String){page:fleetTargetSnapshotMembers(
                token:$t,after:$c,first:5000){nextCursor members{ordinal deviceId deviceIncarnation deviceToken}}}""",
                            {"t": self.snapshot, "c": cursor}, url=url)["page"]
            require(page["members"] and len(members) + len(page["members"]) <= TARGETS,
                    "snapshot API walk is incomplete or oversized")
            members.extend((r["ordinal"], int(r["deviceId"]), int(r["deviceIncarnation"]), r["deviceToken"])
                           for r in page["members"])
            cursor = page["nextCursor"]
            if cursor is None:
                return members

    def create_request(self, token, companion=False):
        snapshot = self.companion + "-frozen" if companion else self.snapshot
        key = self.companion + "-mode" if companion else self.key
        return {"r": {"token": token, "name": token, "kind": "config.set", "snapshotToken": snapshot,
                      "deviceTokens": [], "configSet": {"key": key, "value": token, "valueType": "STRING"},
                      "safety": {"maxPostsPerSecond": 1 if companion else 100, "settleDeadlineSeconds": 14400}}}

    def prepare_companion(self, url):
        token = self.auth(self.work / "race-receipt.json")
        got = gql(url, """mutation($r:FleetTargetSnapshotRequest!){
            snap:createFleetTargetSnapshot(request:$r){complete deviceCount}}""",
                  {"r": {"token": self.companion + "-frozen", "groupToken": self.companion + "-group"}}, token)["snap"]
        require(got == {"complete": True, "deviceCount": 80}, "wrong companion snapshot")
        ready, paused, abort = [self.companion + "-" + suffix for suffix in ("ready", "pause", "abort")]
        self.companion_ops = {}
        for name in (ready, paused, abort):
            got = gql(url, CREATE, self.create_request(name, companion=True), token)["change"]
            require(got["dispatch"] == "READY" and got["targetCount"] == 80, "companion did not seal")
            self.companion_ops[name] = got
        got = gql(url, START, {"t": paused, "d": self.companion_ops[paused]["contractDigest"]}, token)["change"]
        require(got["dispatch"] == "RUNNING", "companion did not start on the baseline")
        self.retry("first companion post", 30, lambda: gql(url, STATUS, {"t": paused}, token)["change"],
                   lambda r: 0 < r["progress"]["posted"] < 80)
        got = gql(url, "mutation($t:String!){change:pauseBulkChange(token:$t){" + CHANGE + "}}",
                  {"t": paused}, token)["change"]
        require(got["dispatch"] == "PAUSED", "baseline did not pause the companion")
        self.companion_ops[paused] = got

    def prepare(self):
        base = self.retry("baseline writers", 180, self.poll, lambda p: self.qualified(p, ["Baseline"], True))
        require(self.retained in {w["UID"] for w in base["Writers"]}, "retained baseline UID missing")
        url = self.forward[self.retained][1][0]
        self.seed_devices(url)
        capture = """mutation($r:FleetTargetSnapshotRequest!){
            change:createFleetTargetSnapshot(request:$r){token complete deviceCount}}"""
        got = self.api(capture, {"r": {"token": self.snapshot, "groupToken": self.group}}, url=url, timeout=240)["change"]
        require(got == {"token": self.snapshot, "complete": True, "deviceCount": TARGETS}, "snapshot was not complete")
        meta, seed = self.capture("seed")
        members = self.snapshot_members(url)
        require(meta["Count"] == TARGETS == len(seed) and
                members == [(r["Ordinal"], r["DeviceID"], r["Incarnation"], r["Token"]) for r in seed] and
                {r["Token"] for r in seed} == {f"{self.tenant}-{i:06d}" for i in range(1, TARGETS + 1)},
                "snapshot API, database and fixture identities differ")
        self.bundle.update({"Seed": seed, "SeedSnapshotID": meta["SnapshotID"]})
        self.drift(url)
        self.prepare_companion(url)
        base = self.poll()
        require(self.qualified(base, ["Baseline"], True), "baseline activation changed during seed")
        self.bundle["Baseline"] = base
        created = self.api(CREATE, self.create_request(self.operation), url=url, timeout=240)["change"]
        require(created["token"] == self.operation and created["targetCount"] == TARGETS and
                created["dispatch"] in ("READY", "PLANNING"), "wrong create receipt")
        self.bundle["Requests"].append(stamp(self.env) | {"Verb": "CREATE", "WriterUID": self.retained,
                                                         "Token": created["token"]})
        ready = self.retry("READY", 300, lambda: self.status(url), lambda r: r["dispatch"] == "READY")
        self.fence = output(str(self.work / "bin/bulkroll"), "key", self.tenant, ready["id"])
        checkpoint, _ = self.capture("ready")
        op = checkpoint["Operation"]
        require(checkpoint["Dispatch"] == "READY" and op["SnapshotID"] == meta["SnapshotID"] and
                op["Copied"] == TARGETS == op["Verified"] and op["ContractCount"] == 1 and
                op["ContractDigest"] == ready["contractDigest"] and
                op["PlanningDigest"] == op["VerifiedDigest"] == op["PlanDigest"] and
                op["ApprovedBy"] is None and checkpoint["Controls"] == [{"Kind": "CREATE", "Epoch": 0}] and
                all(l["Posting"] == "PLANNED" and l["Head"] == s["Before"] and
                    (l["Ordinal"], l["DeviceID"], l["Incarnation"], l["Token"]) ==
                    (s["Ordinal"], s["DeviceID"], s["Incarnation"], s["Token"])
                    for l, s in zip(checkpoint["Lines"], seed)), "READY did not bind the frozen seed")
        started = self.api(START, {"t": self.operation, "d": ready["contractDigest"]}, url=url)["change"]
        require(started["dispatch"] == "RUNNING" and started["id"] == ready["id"], "start changed the reviewed operation")
        self.bundle["Requests"].append(stamp(self.env) | {"Verb": "START", "WriterUID": self.retained,
                                                         "Token": started["token"], "ContractDigest": started["contractDigest"]})
        self.retry("partial posts", 1800, lambda: self.status(url), lambda r: r["progress"]["posted"] >= 10_000, 2)
        partial, _ = self.capture("partial")
        require(10_000 <= sum(l["Posting"] == "POSTED" for l in partial["Lines"]) <= 30_000,
                "partial handoff left the commit band")
        self.bundle["Partial"] = partial

    def drift(self, url):
        original = f"{self.tenant}-000001"
        decoy = self.tenant + "-decoy"
        doc = "mutation($r:DeviceCreateRequest!){d:createDevice(request:$r){token}}"
        request_data = {"r": {"token": decoy, "name": decoy, "deviceTypeToken": self.tenant + "-type"}}
        require(self.api(doc, request_data, url=url)["d"]["token"] == decoy, "decoy device was not created")
        facet = """mutation($rows:[FacetValueImportRow!]!){
            rows:importFacetValues(rows:$rows,dryRun:false){token outcome}}"""
        rows = [{"memberType": "device", "token": token, "key": self.tenant + "-cohort", "value": value}
                for token, value in ((original, "off"), (decoy, "on"))]
        require(self.api(facet, {"rows": rows}, url=url)["rows"] ==
                [{"token": original, "outcome": "SET"}, {"token": decoy, "outcome": "SET"}],
                "failed to change live group after the freeze")
        doc = """mutation($r:FleetTargetSnapshotRequest!){
            change:createFleetTargetSnapshot(request:$r){token complete deviceCount}}"""
        witness = self.snapshot + "-live"
        result = self.api(doc, {"r": {"token": witness, "groupToken": self.group}}, url=url, timeout=240)["change"]
        require(result["complete"] and result["deviceCount"] == TARGETS, "live group count changed")
        result = self.query(f"""SELECT m.device_token FROM "device-management".fleet_target_snapshot_members m
          JOIN "device-management".fleet_target_snapshots s ON (s.tenant_id,s.id)=(m.tenant_id,m.snapshot_id)
          WHERE s.tenant_id='{self.tenant}' AND s.token='{witness}' AND m.device_token IN ('{original}','{decoy}')""")
        require(result == decoy, "live group did not exchange the original and decoy")
        dump(self.dir / "drift.json", {"Original": original, "Decoy": decoy, "LiveCount": TARGETS})

    def kill(self, uid, deployment=None):
        inv = json.loads(self.k("get", "pods", "-o", "json"))
        pod = next(p for p in inv["items"] if p["metadata"]["uid"] == uid)
        self.k("delete", "pod", pod["metadata"]["name"], "--wait=false")
        if deployment:
            self.k("rollout", "status", "deployment/" + deployment, "--timeout=180s", timeout=190)
        return pod["metadata"]["name"]

    def mixed_probes(self, point):
        good = []
        canary = self.tenant + "-decoy"
        auth = self.auth(self.work / "race-receipt.json")
        ready, paused, abort = [self.companion + "-" + suffix for suffix in ("ready", "pause", "abort")]
        resume = START.replace("startBulkChange", "resumeBulkChange")
        for side in ("Baseline", "Candidate"):
            row = next(w for w in point["Writers"] if writer_image_matches(w, self.want[side]))
            url = self.forward[row["UID"]][1][0]
            token = self.companion + "-mixed-" + side.lower()
            # Check that the exact denied request inserted no reservation/header.
            refused = gql(url, CREATE, self.create_request(token, companion=True), auth,
                          refusal="BULK_CHANGES_NOT_ACTIVATED")
            reserved = int(self.query(f"""SELECT count(*) FROM "device-management".fleet_operations
                WHERE tenant_id='{self.companion}' AND token='{token}'"""))
            refused_controls = {}
            for verb, doc, name in (("Start", START, ready), ("Resume", resume, paused)):
                refused_controls[verb] = gql(url, doc, {"t": name, "d": self.companion_ops[name]["contractDigest"]},
                                             auth, refusal="OPERATION_NEWER_THAN_SERVER")["code"]
                read = gql(url, STATUS, {"t": name}, auth)["change"]
                require(read == self.companion_ops[name], f"refused {verb} changed {name}")
            write = self.api("mutation($r:EntityAttributeSetRequest!){a:setEntityAttribute(request:$r){value}}",
                             {"r": {"entityType": "device", "entity": canary, "scope": "SHARED", "attrKey": self.key,
                                    "valueType": "STRING", "value": token}}, url=url)
            good.append({"Side": side, "UID": row["UID"], "Refusal": refused["code"], "Reservations": reserved,
                         "Canary": write["a"]["value"] == token} | refused_controls)
        aborted = gql(url, "mutation($t:String!){change:abortBulkChange(token:$t){" + CHANGE + "}}",
                      {"t": abort}, auth)["change"]
        require(aborted["dispatch"] == "ABORTED" and aborted["progress"]["cancelled"] == 80,
                "candidate did not abort the READY companion during withdrawal")
        return good

    def handoff(self):
        # Take an observation before starting either candidate command. All subsequent
        # polls, including failed responses and transitional pod states, are retained.
        self.poll()
        with (self.dir / "upgrade.log").open("w", encoding="utf-8") as log:
            self.upgrade = subprocess.Popen(("bash", str(ROOT / "hack/upgrade-rig.sh"), "upgrade"),
                                            env=self.env, stdout=log, stderr=subprocess.STDOUT,
                                            start_new_session=True)
        sides = ["Baseline", "Candidate"]
        def mixed(p):
            return self.qualified(p, sides, False) and self.retained in {w["UID"] for w in p["Writers"]}

        def ready():
            p = self.poll()
            rc = self.upgrade.poll()
            require(rc in (0, None), "real candidate install/upgrade failed; see upgrade.log")
            if rc == 0 and mixed(p):
                return p
            return None

        self.retry("real upgrade and inactive overlap", 3600, ready, interval=0.5)
        self.bundle["Upgrade"] = [load(self.dir / (verb + ".json")) for verb in ("install", "upgrade")]
        config_control = self.pool.submit(cmd, "bash", str(ROOT / "hack/upgrade-rig.sh"),
                                          "snapshot-roll-config-control", env=self.env, timeout=380)
        self.retry("N02 configuration rejection", 390, lambda: (self.poll(), config_control.done()),
                   lambda result: result[1])
        config_control.result()
        hit = self.retry("healthy overlap after the configuration control", 180, self.poll, mixed)
        # Restart the spare old writer in overlap while the original old UID stays present.
        old_name = self.kill(self.spare)
        def watch_restart():
            point = self.poll()
            require(self.retained in {w["UID"] for w in point["Writers"]},
                    "the retained baseline writer disappeared during the spare restart")
            return point
        after = self.retry("replacement baseline and continued withdrawal", 180, watch_restart, lambda p:
                           mixed(p) and self.spare not in {w["UID"] for w in p["Writers"]} and
                           len([w for w in p["Writers"] if writer_image_matches(w, self.want["Baseline"])]) == 2)
        new_old = next(w["UID"] for w in after["Writers"] if writer_image_matches(w, self.want["Baseline"])
                       and w["UID"] != self.retained)
        self.controls["OLD_RESTART"] = {"Removed": self.spare, "Replacement": new_old, "Survivor": self.retained,
                                        "Before": hit, "After": after, "Pod": old_name}
        track = self.bundle["Mixed"]
        track.append(after)
        capture = probes = reports = withdrawn = None
        sent = []
        drain = None
        deadline = time.monotonic() + 180
        while time.monotonic() < deadline:
            time.sleep(0.5)
            point = self.poll()
            require(mixed(point) and stable(track[-1], point), "withdrawal writer inventory changed")
            track.append(point)
            if capture is None and point["ElapsedMS"] - track[0]["ElapsedMS"] >= 12_000:
                capture = self.pool.submit(self.capture, "drained")
            if capture and drain is None and capture.done():
                drain, pending = capture.result()
                require(len(pending) >= 100, "insufficient previously posted lines")
                self.bundle["Drained"] = drain
                sent = pending[:100]
                reports = self.pool.submit(self.publish, "overlap", sent)
                probes = self.pool.submit(self.mixed_probes, point)
            if (drain and withdrawn is None and reports.done() and probes.done() and
                    point["ElapsedMS"] - drain["ElapsedMS"] >= 30_100):
                reports.result()
                self.controls["MIXED_PROBES"] = probes.result()
                withdrawn = self.pool.submit(self.capture, "withdrawn")
            if withdrawn and withdrawn.done():
                at, _ = withdrawn.result()
                confirmed = {(r["Token"], r["Report"]["Revision"]) for r in at["Lines"]
                             if r["Report"] and r["Report"]["Decision"] == "CONFIRMED"
                             and r["Report"]["Basis"] == "REPORT_LOG"}
                if all((token, revision) in confirmed for token, revision, _ in sent):
                    self.bundle["Withdrawn"] = at
                    return
                withdrawn = None
        raise Inconclusive("withdrawal did not complete its observation interval")

    def finish(self):
        deleting = self.pool.submit(self.k, "delete", "deployments", "snapshot-roll-old", "snapshot-roll-spare",
                                    "--wait=false")
        def sample():
            p = self.poll()
            if self.qualified(p, ["Candidate"]):
                self.bundle["Candidate"].append(p)
                return all(w["Activated"] for w in p["Writers"])
            require(not self.bundle["Candidate"], "candidate census changed while reactivating")
            self.bundle["Transition"].append({k: p[k] for k in ("Session", "ElapsedMS", "DBUS")})
            return False
        self.retry("candidate-only activation", 120, sample, interval=0.4)
        deleting.result()
        def first_commit():
            point, _ = self.capture("first", self.bundle["Withdrawn"]["DBUS"])
            return point if point["Lines"] else None
        first = self.retry("first candidate-only post", 60, first_commit)
        line = first["Lines"][0]
        self.bundle["First"] = {k: first[k] for k in ("Session", "ElapsedMS", "DBUS")} | {
            "OperationID": first["Operation"]["ID"], "Ordinal": line["Ordinal"], "Post": line["Post"],
        }
        auth = self.auth(self.work / "race-receipt.json")
        paused = self.companion + "-pause"
        old = self.companion_ops[paused]
        resumed = gql(self.ingress, START.replace("startBulkChange", "resumeBulkChange"),
                      {"t": paused, "d": old["contractDigest"]}, auth)["change"]
        require(resumed["dispatch"] == "RUNNING" and resumed["id"] == old["id"] and
                resumed["contractDigest"] == old["contractDigest"], "candidate did not resume the baseline companion")
        self.retry("resumed companion posts", 60, lambda: gql(self.ingress, STATUS, {"t": paused}, auth)["change"],
                   lambda r: r["progress"]["posted"] > old["progress"]["posted"])
        gql(self.ingress, "mutation($t:String!){change:abortBulkChange(token:$t){" + CHANGE + "}}",
            {"t": paused}, auth)
        aborted = self.retry("abort cleanup", 90, lambda: gql(self.ingress, STATUS, {"t": paused}, auth)["change"],
                             lambda r: r["dispatch"] == "ABORTED")
        op_id = int(aborted["id"])
        transitions = json.loads(self.query(f"""
          SELECT json_agg(json_build_array(kind,coalesce(epoch,0)) ORDER BY id)
          FROM "device-management".fleet_operation_events
          WHERE tenant_id='{self.companion}' AND operation_id={op_id} AND line_id IS NULL"""))
        self.controls["PAUSE_RESUME_ABORT"] = {"Paused": old, "Resumed": resumed, "Aborted": aborted,
                                               "Transitions": transitions}
        self.erasure(auth, op_id)
        withdrawn_posts = sum(row["Posting"] == "POSTED" for row in self.bundle["Withdrawn"]["Lines"])
        before = self.retry("101 new candidate posts", 120, self.status,
                            lambda r: r["dispatch"] == "RUNNING" and r["progress"]["posted"] >= withdrawn_posts + 101)
        self.restart_candidate("CANDIDATE_POSTING_RESTART", before)
        self.retry("all posts dispatched", 2700, self.status, lambda r: r["dispatch"] == "DISPATCHED", 2)
        dispatched, pending = self.capture("dispatched")
        require(dispatched["Evidence"] == "OPEN", "evidence closed before controlled reports")
        self.publish("final", pending)
        final_api = self.retry("evidence closure", 900, self.status, lambda r: r["evidence"] == "CLOSED", 2)
        final, _ = self.capture("final")
        self.bundle["Final"] = final
        self.restart_candidate("CANDIDATE_CLOSED_RESTART", final_api)
        after = self.status()
        self.controls["FINAL_READ"] = {"Before": final_api, "After": after, "Operation": final["Operation"]}
        dump(self.dir / "bundle.json", self.bundle)

    def erasure(self, auth, op_id):
        where = f"tenant_id='{self.companion}' AND operation_id={op_id}"
        before = json.loads(self.query(f"""
          SELECT json_build_object('LineID', id, 'Device', target_key)
          FROM "device-management".fleet_operation_lines
          WHERE {where} AND posting='POSTED' AND redacted_at IS NULL
          ORDER BY ordinal LIMIT 1"""))
        deleted = gql(self.ingress, "mutation($t:String!){deleted:deleteDevice(token:$t)}",
                      {"t": before["Device"]}, auth)["deleted"]
        after = json.loads(self.query(f"""
          SELECT json_build_object('LineID', id, 'Redacted', redacted_at IS NOT NULL,
            'Device', target_key, 'Prior', prior, 'Posted', posted_value, 'Claim', claim_verdict)
          FROM "device-management".fleet_operation_lines WHERE {where} AND id={int(before['LineID'])}"""))
        self.controls["ERASURE"] = {"DeleteAccepted": deleted, "Before": before, "After": after}

    def restart_candidate(self, phase, status):
        before = self.poll()
        require(self.qualified(before, ["Candidate"], True) and len(before["Writers"]) >= 2,
                f"{phase} needs two activated candidates")
        first, survivor = before["Writers"][:2]
        name = self.kill(first["UID"])
        def replaced(point):
            uids = {w["UID"] for w in point["Writers"]}
            return (self.qualified(point, ["Candidate"], True) and first["UID"] not in uids and
                    survivor["UID"] in uids and len(uids - {w["UID"] for w in before["Writers"]}) == 1)
        after = self.retry(phase, 240, self.poll, replaced)
        new_uid, = {w["UID"] for w in after["Writers"]} - {w["UID"] for w in before["Writers"]}
        self.controls[phase] = {"Removed": first["UID"], "Replacement": new_uid, "Survivor": survivor["UID"],
                                "Before": before, "After": after, "Pod": name, "Status": status}


def main():
    action, *args = sys.argv[1:]
    if action == "verify":
        verify(Path(args[0]))
    elif action == "receipt":
        receipt(args[0])
    elif action == "run":
        run = Run(args)
        try:
            run.prepare()
            run.handoff()
            run.finish()
            run.controls["Race"] = CONTROL["race_controls"](run.dir, run.want["Session"], run.want["Candidate"]["Commit"])
            dump(run.dir / "controls.json", run.controls)
            verdict(run.dir)
        finally:
            run.close()
    elif action == "verdict":
        verdict(Path(args[0]))
    elif action == "selftest":
        run = Run.__new__(Run)
        release = {"Image": "reg/device-management:v1.18.0", "ImageDigest": "sha256:" + "a" * 64}
        run.want = {"Baseline": release}
        pin = "@sha256:" + "b" * 64
        writer = {**release, "Image": release["Image"] + pin, "UID": "old", "Ready": True,
                  "OptIn": True, "Terminating": False, "HTTPStatus": 200, "GraphQLErrors": 0,
                  "DriverPasses": 1, "Activated": True}
        point = {"Complete": True, "Writers": [writer]}
        require(run.qualified(point, ["Baseline"], True), "valid pinned writer refused")
        writer["Image"] = "reg/device-management:v2.0.0-rc.1" + pin
        require(not run.qualified(point, ["Baseline"], True), "wrong pinned writer accepted")
        CONTROL["selftest"]()
    else:
        raise Inconclusive("unknown snapshot roll command")


def verdict(directory):
    expected, bundle, controls = (directory / name for name in ("expected.json", "bundle.json", "controls.json"))
    decision = directory / "verdict.json"
    decision.unlink(missing_ok=True)
    run = load(expected)
    evidence = load(controls)
    drift = load(directory / "drift.json")
    fixture = run["FixtureID"]
    require(drift == {"Original": fixture + "-000001", "Decoy": fixture + "-decoy", "LiveCount": TARGETS},
            "live cohort drift witness is missing or belongs to another fixture")
    require('unknown field "zzSnapshotRollRestartControl"' in
            (directory / "restart-config-control.log").read_text(encoding="utf-8"),
            "N02 configuration rejection is missing")
    print("KILLED N02 baseline restart with unknown configuration", flush=True)
    cmd(str(directory.parent / "bin/bulkroll"), "check-snapshot-roll", str(bundle), str(expected), timeout=180)
    CONTROL["replay"](evidence, run)
    require(CONTROL["race_ok"](evidence["Race"], directory, run), "missing or failing race control")
    complete = "Skipped" not in evidence["Race"]
    files = [expected, bundle, controls, directory / "drift.json", directory / "inventory.jsonl",
             directory / "restart-config-control.log"]
    files += [directory / report["Name"] / "report.json" for report in evidence["Race"].get("Reports", [])]
    dump(decision, {"Run": run, "Passed": complete, "EngineeringOnly": not complete,
                    "SHA256": {path.relative_to(directory).as_posix(): sha(path) for path in files}})
    print("snapshot roll PASS" if complete else "snapshot roll engineering evidence: races skipped", flush=True)


if __name__ == "__main__":
    try:
        main()
    except (Inconclusive, OSError, ValueError, KeyError, subprocess.SubprocessError) as exc:
        sys.exit(f"snapshot roll: {exc}")
