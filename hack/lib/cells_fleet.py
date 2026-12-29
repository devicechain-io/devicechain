# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Fleet over the two cells of hack/cells-rig.sh: a real fleet-provider with its own database and its
own signing key, watching both clusters through read-only credentials.

Same rules as cells_rig.py: a judge takes one evidence record and returns what is wrong with it.
"""
import base64
import contextlib
import ctypes
import hashlib
import json
import os
import signal
import ssl
import subprocess as sp
import sys
import time
from pathlib import Path

import cells_rig as rig

ADDRESS, HOST, ISSUER = ("127.77.0.3", 9443), "fleet.cells.test", "https://identity.cells.test"
PROJECT, SUBJECT = "cells", "operator@cells.test"
PERMISSIONS = ["inventory:read", "adoption:plan", "adoption:accept", "placements:write"]


# ---------------------------------------------------------------------------------------------------
# Judges
# ---------------------------------------------------------------------------------------------------
def judge_directory(ev):
    """Fleet watches both cells live and holds each tenant's complete, distinct home."""
    bad = []
    for name in ("a", "b"):
        cell, want = ev[name], ev[name]["expected"]
        seen = sorted({view["observedAt"] for view in cell["observed"]})
        last = cell["observed"][-1]
        if len(seen) < 3:
            bad.append(f"Fleet did not keep observing cell {name}")
        if last["stale"] or not last["connected"] or last["ready"] != "True" or last["mode"] != "observeOnly":
            bad.append(f"cell {name} is not adopted, fresh and ready")
        if last["binding"] != want["binding"]:
            bad.append(f"cell {name}'s inventory names another cell")
        if {k: cell["placement"].get(k) for k in want} != want:
            bad.append(f"the tenant's placement on cell {name} is not its home")
    if ev["a"]["expected"]["binding"]["clusterId"] == ev["b"]["expected"]["binding"]["clusterId"]:
        bad.append("the two placements are one cell")
    return bad


def judge_fleetdown(ev):
    """Fleet answered before the window and was gone in every sample of it."""
    bad = rig.unbracketed(ev)
    if ev["before"] != 200:
        bad.append("Fleet did not answer before it was stopped")
    if any(s["running"] or s["status"] != 0 or s["error"] != "ConnectionRefusedError" for s in ev["samples"]):
        bad.append("Fleet was not down throughout")
    return bad


def judge_bindings(ev):
    """No saved placement moved."""
    if not ev["before"]:
        return ["no saved placement was compared"]
    after = {p["id"]: p for p in ev["after"]}
    return ["a saved placement changed"] if any(after.get(p["id"]) != p for p in ev["before"]) else []


# ---------------------------------------------------------------------------------------------------
# The provider process
# ---------------------------------------------------------------------------------------------------
def die_with_parent():
    ctypes.CDLL(None).prctl(1, signal.SIGTERM)


class Fleet:
    def __init__(self, directory, say):
        self.dir, self.say, self.process = directory, say, None
        self.context = ssl.create_default_context(cafile=str(directory / "tls.crt"))
        self.epoch, self.sid = "cells-rig-epoch", "cells-rig-sign-in"
        self.release = (directory.parent / "tag").read_text().strip()

    def sql(self, text):
        db = (self.dir / "db").read_text().strip()
        return rig.output("docker", "exec", "-i", db, "psql", "-X", "-q", "-At", "-v", "ON_ERROR_STOP=1",
                          "-U", "postgres", "-d", "postgres", data="SET search_path=fleet;\n" + text)

    def register(self):
        """What an operator records before a provider can watch a cluster: project, grants, clusters, key."""
        keys = json.loads((self.dir / "adoption-keys.json").read_text())
        incarnation = "inc1." + base64.urlsafe_b64encode(hashlib.sha256(
            b"devicechain identity incarnation v1|" + self.epoch.encode()).digest()).decode().rstrip("=")
        lines = [f"INSERT INTO provider_projects(id) VALUES ('{PROJECT}') ON CONFLICT DO NOTHING;",
                 "INSERT INTO provider_adoption_keys(key_hash,project_id) VALUES "
                 f"('\\x{hashlib.sha256(keys[PROJECT].encode()).hexdigest()}','{PROJECT}') ON CONFLICT DO NOTHING;"]
        lines += [f"INSERT INTO provider_project_grants(project_id,issuer,subject,incarnation,permission) VALUES "
                  f"('{PROJECT}','{ISSUER}','{SUBJECT}','{incarnation}','{p}') ON CONFLICT DO NOTHING;" for p in PERMISSIONS]
        lines += [f"INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid) VALUES "
                  f"('cell-{c}','{PROJECT}','{self.enrollment(c)}') ON CONFLICT DO NOTHING;" for c in rig.HOMES]
        self.sql("\n".join(lines))

    def enrollment(self, cell):
        return (self.dir / f"enrollment-{cell}").read_text().strip()

    def token(self):
        """An operator's console sign-in, from an issuer that is neither cell."""
        def part(value):
            return base64.urlsafe_b64encode(value).rstrip(b"=")
        now = int(time.time())
        claims = dict(typ="identity", iss=ISSUER, sub=SUBJECT, username=SUBJECT, sep=self.epoch, sid=self.sid,
                      iat=now, exp=now + 600)
        signed = part(b'{"alg":"RS256","typ":"JWT"}') + b"." + part(json.dumps(claims).encode())
        signature = sp.run(["openssl", "dgst", "-sha256", "-sign", str(self.dir / "token.key")], input=signed,
                           stdout=sp.PIPE, check=True).stdout
        return (signed + b"." + part(signature)).decode()

    def start(self, binary="provider"):
        env = dict(PATH=os.environ["PATH"], HOME=str(self.dir), DC_PROVIDER_ISSUER=ISSUER, DC_PROVIDER_RELEASE=self.release,
                   DC_PROVIDER_DB_DSN=(self.dir / "dsn").read_text().strip(), DC_PROVIDER_LISTEN="%s:%d" % ADDRESS,
                   DC_PROVIDER_TLS_CERT=str(self.dir / "tls.crt"), DC_PROVIDER_TLS_KEY=str(self.dir / "tls.key"),
                   DC_PROVIDER_AUTH_PUBLIC_KEY=str(self.dir / "token.pub"),
                   DC_PROVIDER_ADOPTION_KEYS=(self.dir / "adoption-keys.json").read_text(),
                   DC_PROVIDER_CLUSTER_READERS=str(self.dir / "readers.json"))
        with open(self.dir / "provider.log", "a") as log:
            self.process = sp.Popen([str(self.dir / binary)], env=env, stdout=log, stderr=log, preexec_fn=die_with_parent)
        rig.until(lambda: self.call("GET", "instances")[0]["status"] == 200, 30, "fleet-provider did not start")
        self.say(f"Fleet is up ({binary})")

    def stop(self):
        if self.process:
            self.process.terminate()
            self.process.wait(timeout=30)
            self.process = None

    def call(self, method, path, body=None):
        row, data = rig.send(ADDRESS, HOST, self.context, method, f"/provider/v1/projects/{PROJECT}/{path}", body, self.token())
        with contextlib.suppress(ValueError):
            return row, json.loads(data)
        return row, {}

    def views(self):
        """Each cell's instance as an operator sees it, without its whole specification."""
        row, page = self.call("GET", "instances")
        keep = ("id", "binding", "mode", "ready", "stale", "connected", "observedAt")
        return {i["binding"]["clusterId"].removeprefix("cell-"): dict({k: i.get(k) for k in keep}, t=row["t"])
                for i in page.get("items", [])}

    def placements(self):
        return [p for p in self.call("GET", "placements?limit=100")[1]["items"] if not p["pending"]]

    def sample_down(self):
        row = self.call("GET", "instances")[0]
        running = self.process is not None and self.process.poll() is None
        return dict(running=running, status=row["status"], error=row["error"], t=time.time())


class FleetRig(rig.Rig):
    def __init__(self, directory):
        super().__init__(directory)
        self.fleet = Fleet(directory / "fleet", self.say)

    def expected(self, name):
        cell = self.cells[name]
        return dict(token="handoff", pending=False, https=f"https://cell-{name}.cells.test",
                    mqtt=f"mqtts://mqtt.cell-{name}.cells.test:8883",
                    binding=dict(clusterId=f"cell-{name}", enrollmentUid=self.fleet.enrollment(name),
                                 instanceName=f"cell-{name}", instanceUid=cell.home["instance"]))

    def fresh(self, *names):
        """The views of the named cells once Fleet sees each as current and ready, or None."""
        views = self.fleet.views()
        good = all(n in views and not views[n]["stale"] and views[n]["ready"] == "True" for n in names)
        return views if good else None

    def adopt(self, name, view):
        if view["mode"] == "observeOnly":
            return
        row, plan = self.fleet.call("POST", "instance-plans", dict(action="adopt", binding=view["binding"]))
        if row["status"] == 200:
            row, _ = self.fleet.call("POST", "instance-adoptions", dict(digest=plan["digest"]))
        if row["status"] != 204:
            raise SystemExit(f"cells-rig: cell {name} was not adopted: HTTP {row['status']} {plan.get('code', '')}")

    def open_directory(self):
        """Observe both cells, adopt them and record where the seeded tenant already lives."""
        self.fleet.register()
        self.fleet.start()
        views = rig.until(lambda: self.fresh("a", "b"), 90, "Fleet does not see both cells as ready")
        ev = {n: dict(expected=self.expected(n), observed=[]) for n in rig.HOMES}
        for name, view in views.items():
            self.adopt(name, view)
            want = self.expected(name)
            row, reply = self.fleet.call("POST", "placements", dict(
                want, id=f"home-of-handoff-{name}", instanceId=view["id"]))
            ev[name]["placement"] = reply
            if row["status"] != 200:
                raise SystemExit(f"cells-rig: the home on cell {name} was not saved: HTTP {row['status']} {reply.get('code', '')}")
        end = time.time() + 50
        while time.time() < end:
            for name, view in self.fleet.views().items():
                ev[name]["observed"].append(view)
            time.sleep(5)
        self.green("directory", "baseline-directory", ev)

    def baseline(self):
        super().baseline()
        self.open_directory()

    def fleet_outage(self):
        """Fleet stops while both cells run: nothing a customer does may depend on it."""
        saved, before = self.fleet.placements(), self.fleet.call("GET", "instances")[0]["status"]
        self.fleet.stop()
        self.say("Fleet is stopped")
        with rig.Sampler(self.fleet.sample_down) as fault:
            work = time.time()
            self.green("journey", "fleetdown-journey-b", self.b.journey(self.cells["b"].home))
            used = self.use_a()
            end = time.time()
        self.green("fleetdown", "fleetdown-fault", dict(before=before, start=work, end=end, samples=fault.samples))
        self.green("routing", "fleetdown-routing", self.routing(used, answered=True))
        self.fleet.start()
        self.green("bindings", "fleetdown-bindings", dict(before=saved, after=self.fleet.placements()))

    def outage(self):
        saved = self.fleet.placements()
        super().outage()
        self.green("bindings", "outage-bindings", dict(before=saved, after=self.fleet.placements()))

    def stages(self):
        super().stages()
        self.fleet_outage()

    def run(self):
        try:
            super().run()
        finally:
            self.fleet.stop()


# ---------------------------------------------------------------------------------------------------
# selftest
# ---------------------------------------------------------------------------------------------------
def good_evidence():
    def cell(name):
        binding = dict(clusterId=f"cell-{name}", enrollmentUid=f"enrolled-{name}", instanceName=f"cell-{name}", instanceUid=f"uid-{name}")
        want = dict(token="handoff", pending=False, https=f"https://{name}", mqtt=f"mqtts://{name}:8883", binding=binding)
        view = dict(id=f"i-{name}", binding=binding, mode="observeOnly", ready="True", stale=False, connected=True)
        return dict(expected=want, observed=[dict(view, observedAt=f"T{i}", t=100 + 15 * i) for i in range(3)],
                    placement=dict(want, id=f"home-{name}"))
    saved = [dict(id="p", https="https://a"), dict(id="q", https="https://b")]
    return dict(
        directory=dict(a=cell("a"), b=cell("b")),
        fleetdown=dict(before=200, start=100, end=120,
                       samples=[dict(t=t, running=False, status=0, error="ConnectionRefusedError") for t in (99, 110, 121)]),
        bindings=dict(before=saved, after=[*saved, dict(id="r", https="https://b")]))


put = rig.put
DEFECTS = [
    ("directory", "a frozen observation", put("b", "observed", 2, "observedAt", "T1"), "Fleet did not keep observing cell b"),
    ("directory", "a stale cell", put("a", "observed", 2, "stale", True), "cell a is not adopted, fresh and ready"),
    ("directory", "a cell nobody adopted", put("a", "observed", 2, "mode", "discovered"), "cell a is not adopted, fresh and ready"),
    ("directory", "a replaced instance", put("a", "observed", 2, "binding", "instanceUid", "uid-new"), "cell a's inventory names another cell"),
    ("directory", "a placement on the wrong UID", put("b", "placement", "binding", dict(instanceUid="uid-a")), "the tenant's placement on cell b is not its home"),
    ("directory", "a placement with another cell's address", put("b", "placement", "https", "https://a"), "the tenant's placement on cell b is not its home"),
    ("directory", "a placement still pending", put("b", "placement", "pending", True), "the tenant's placement on cell b is not its home"),
    ("fleetdown", "a Fleet that never answered", put("before", 503), "Fleet did not answer before it was stopped"),
    ("fleetdown", "a Fleet that came back", put("samples", 1, "status", 200), "Fleet was not down throughout"),
    ("fleetdown", "a refusal by a running Fleet", put("samples", 1, "running", True), "Fleet was not down throughout"),
    ("fleetdown", "a missing sample", lambda ev: ev["samples"].pop(0), "the fault was not sampled before, during and after the work"),
    ("bindings", "a placement that moved", put("after", 0, "https", "https://b"), "a saved placement changed"),
    ("bindings", "a placement that vanished", lambda ev: ev["after"].pop(1), "a saved placement changed"),
    ("bindings", "nothing compared", put("before", []), "no saved placement was compared"),
]

rig.JUDGES.update({n[len("judge_"):]: f for n, f in list(globals().items()) if n.startswith("judge_")})
rig.DEFECTS.extend(DEFECTS)


if __name__ == "__main__":
    if sys.argv[1:] == ["selftest"]:
        rig.selftest({**rig.good_evidence(), **good_evidence()})
    elif sys.argv[1:] == ["run"]:
        FleetRig(Path(os.environ["DC_CELLS_RIG_DIR"])).run()
    else:
        raise SystemExit("usage: cells_fleet.py selftest | run")
