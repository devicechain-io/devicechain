# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Fleet over the two cells of hack/cells-rig.sh: a real fleet-provider with its own database and its
own signing key, watching both clusters through read-only credentials.

Same rules as cells_rig.py: a judge takes one evidence record and returns what is wrong with it.
"""
import base64
import calendar
import contextlib
import ctypes
import hashlib
import json
import os
import secrets
import signal
import ssl
import subprocess as sp
import sys
import tempfile
import time
import uuid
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


def moment(text):
    """An observation time as whole seconds since the epoch."""
    return calendar.timegm(time.strptime(text[:19], "%Y-%m-%dT%H:%M:%S"))


def judge_observer(ev):
    """Within a minute A is seen as gone, while B's own observations keep advancing."""
    bad, seen = [], [s for s in ev["samples"] if s["t"] <= ev["since"] + 60]
    if not seen:
        return ["the observer was not watched"]
    a, b = seen[-1]["a"], seen[-1]["b"]
    if a["connected"] or not a["stale"] or a["ready"] != "Unknown":
        bad.append("cell A was not disconnected, stale and unknown within 60 seconds")
    if any(moment(s["a"]["observedAt"]) > ev["pausedAt"] for s in ev["samples"]):
        bad.append("Fleet claims an observation of the paused cell")
    if len({s["b"]["observedAt"] for s in seen if moment(s["b"]["observedAt"]) > ev["since"]}) < 2:
        bad.append("cell B's observations did not advance twice within 60 seconds")
    if b["stale"] or not b["connected"] or b["ready"] != "True":
        bad.append("cell B was not current")
    return bad


# What Fleet may answer about the customer link of cell A's tenant, by what happened to the cell.
LINKS = dict(up=["available"], down=["disconnected", "stale"], removed=["removed"], rebuilt=["rebuilt"])


def judge_links(ev):
    """Cell A's customer link is offered only while its own instance is up. Cell B's always is."""
    bad = []
    if ev["links"].get("a") not in LINKS[ev["a"]]:
        bad.append(f"cell A is {ev['a']} and its customer link is {ev['links'].get('a')}")
    if ev["links"].get("b") != "available":
        bad.append("cell B's customer link was withheld")
    return bad


STALE = dict(status=409, code="StaleBinding")


def wire(body):
    """A request as the contract takes it. `pending` is what the rig expects to read back, never sent."""
    return {k: v for k, v in body.items() if k != "pending"}


def judge_placement(ev):
    """The dead cell takes no placement, new or held, and the living one takes a whole one."""
    bad, b = [], ev["b"]
    if ev["newOnA"] != STALE:
        bad.append("a new placement on the dead cell was not refused as stale")
    if ev["confirmOnA"] != STALE:
        bad.append("confirming on the dead cell was not refused as stale")
    if ev["newOnARead"] != 404:
        bad.append("the refused placement was saved")
    if ev["heldOnA"] != dict(status=200, pending=True, retired=False):
        bad.append("the held reservation did not stay held")
    if (b["reserve"], b["confirm"]) != (200, 200) or b["tenant"] != b["requested"]:
        bad.append("the placement on the living cell did not complete")
    if {k: b["read"].get(k) for k in b["expected"]} != b["expected"]:
        bad.append("the new placement is not on its cell")
    return bad


def judge_recovery(ev):
    """The very requests refused during the outage are accepted once the cell is back."""
    bad = []
    if ev["sameNewOnA"] != 200:
        bad.append("the refused placement was not valid in the first place")
    if ev["sameConfirmOnA"] != 200 or {k: ev["read"].get(k) for k in ev["expected"]} != ev["expected"]:
        bad.append("the held reservation could not be completed on its cell")
    return bad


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
        """What is saved. `home` is the live view of the instance, which an outage is meant to change."""
        saved = self.call("GET", "placements?limit=100")[1]["items"]
        return [{k: v for k, v in p.items() if k != "home"} for p in saved if not p["pending"]]

    def links(self, a):
        """The verdict on each seeded tenant's customer link, beside what happened to cell A."""
        saved = self.call("GET", "placements?limit=100")[1]["items"]
        return dict(a=a, links={p["id"][-1]: p.get("home", {}).get("link") for p in saved
                                if p["id"].startswith("home-of-handoff-")})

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
            row, reply = self.fleet.call("POST", "placements", wire(dict(
                want, id=f"home-of-handoff-{name}", instanceId=view["id"])))
            ev[name]["placement"] = reply
            if row["status"] != 200:
                raise SystemExit(f"cells-rig: the home on cell {name} was not saved: HTTP {row['status']} {reply.get('code', '')}")
        end = time.time() + 50
        while time.time() < end:
            for name, view in self.fleet.views().items():
                ev[name]["observed"].append(view)
            time.sleep(5)
        self.green("directory", "baseline-directory", ev)
        self.green("links", "baseline-links", self.fleet.links("up"))
        self.tier = self.administer("b", "{tenantTiers{token}}")[0]["tenantTiers"][0]["token"]

    def baseline(self):
        super().baseline()
        self.open_directory()

    # --- placements ------------------------------------------------------------------------------
    def request_for(self, name):
        """A complete, valid reservation of a tenant that does not exist yet on one cell."""
        token = "placed-" + secrets.token_hex(6)
        want = self.expected(name)
        return dict(want, id=token, token=token, name="Placed " + token, tier=self.tier, requestId=str(uuid.uuid4()),
                    instanceId=self.fleet.views()[name]["id"])

    def ask(self, step, body):
        row, reply = self.fleet.call("POST", "placements/" + step, wire(body))
        return row["status"], reply

    def refusal(self, step, body):
        status, reply = self.ask(step, body)
        return dict(status=status, code=reply.get("code", ""))

    def read(self, body):
        row, reply = self.fleet.call("GET", "placements/" + body["id"])
        return row["status"], reply

    def hold(self, name):
        body = self.request_for(name)
        status, reply = self.ask("reserve", body)
        if status != 200 or not reply["pending"]:
            raise SystemExit(f"cells-rig: the reservation on cell {name} was not held: HTTP {status} {reply.get('code', '')}")
        return body

    def administer(self, name, query):
        cell, customer = self.cells[name], self.a if name == "a" else self.b
        password = base64.b64decode(cell.kube("-n", f"dci-cell-{name}", "get", "secret", f"dci-cell-{name}-superuser",
                                              "-o", "jsonpath={.data.password}")).decode()
        identity = customer.login("superuser@devicechain.local", password)[1]["login"]["identityToken"]
        return customer.gql("user-management/admin", query, {}, identity)[1], password

    def create_tenant(self, name, body):
        """The cell's operator creates the reserved tenant with dcctl, then reads it back from the cell."""
        _, password = self.administer(name, "{__typename}")
        host, directory = f"cell-{name}.cells.test", self.cells[name].dir
        with tempfile.TemporaryDirectory(dir=self.fleet.dir) as home:
            Path(home, "password").write_text(password)
            # A private hosts file sends the public name to this cell. The host's own is not edited.
            sp.run(["docker", "run", "--rm", "--network", "host", "--user", f"{os.getuid()}:{os.getgid()}",
                    "--add-host", f"{host}:{rig.HOMES[name][0]}", "-e", "HOME=/work", "-e", "SSL_CERT_FILE=/ca.crt",
                    "-v", f"{home}:/work", "-v", f"{directory}/ca.crt:/ca.crt:ro", "-v", f"{self.dir}/bin/dcctl:/dcctl:ro",
                    "--entrypoint", "sh", (self.fleet.dir / "image").read_text().strip(), "-c",
                    'exec /dcctl tenant create --server "$1" --tls --email superuser@devicechain.local '
                    '--password "$(cat /work/password)" --id "$2" --name "$3" --tier "$4"',
                    "sh", host, body["id"], body["name"], body["tier"]], check=True, stdout=sp.DEVNULL)
        rows = self.administer(name, "{tenants{token name enabled tier{token}}}")[0]["tenants"]
        return next((dict(t, tier=t["tier"]["token"]) for t in rows if t["token"] == body["id"]), {})

    def placement(self, held):
        """Everything Fleet is asked to place while cell A is down. Returns the refused request too."""
        new, b = self.request_for("a"), self.request_for("b")
        ev = dict(newOnA=self.refusal("reserve", new), confirmOnA=self.refusal("confirm", held), newOnARead=self.read(new)[0])
        status, kept = self.read(held)
        ev["heldOnA"] = dict(status=status, pending=kept.get("pending"), retired="retiredAt" in kept)
        answers = dict(reserve=self.ask("reserve", b)[0], tenant=self.create_tenant("b", b), confirm=self.ask("confirm", b)[0])
        ev["b"] = dict(answers, read=self.read(b)[1], expected=b,
                       requested=dict(token=b["id"], name=b["name"], enabled=True, tier=b["tier"]))
        return ev, new

    # --- stages ----------------------------------------------------------------------------------
    def watch(self):
        """Both cells as Fleet serves them, every few seconds."""
        return rig.Sampler(lambda: dict(self.fleet.views(), t=time.time()), every=3)

    def outage(self):
        saved, held = self.fleet.placements(), self.hold("a")
        with self.a_paused("outage") as start:
            with self.watch() as seen:
                rig.until(lambda: self.fleet.views()["a"]["stale"], 60, "Fleet did not notice the paused cell")
                self.green("links", "outage-links", self.fleet.links("down"))
                placed, refused = self.placement(held)
                self.green("placement", "outage-placement", placed)
                self.green("journey", "outage-journey-b", self.b.journey(self.cells["b"].home))
                used = self.use_a()
                time.sleep(max(0, start + 50 - time.time()))
            self.green("observer", "outage-observer", dict(since=start, pausedAt=start, samples=seen.samples))
        self.green("journey", "recovered-journey-a", self.a.journey(self.cells["a"].home))
        self.green("routing", "outage-routing", self.routing(used, answered=False))
        rig.until(lambda: self.fresh("a", "b"), 90, "Fleet does not see cell A as ready again")
        self.green("links", "recovered-links", self.fleet.links("up"))
        again = self.ask("reserve", refused)[0]
        self.create_tenant("a", held)
        self.green("recovery", "outage-recovery", dict(
            sameNewOnA=again, sameConfirmOnA=self.ask("confirm", held)[0], read=self.read(held)[1], expected=held))
        self.green("bindings", "outage-bindings", dict(before=saved, after=self.fleet.placements()))

    def fleet_outage(self):
        """Fleet stops while both cells run: nothing a customer does may depend on it."""
        saved, before, home = self.fleet.placements(), self.fleet.call("GET", "instances")[0]["status"], self.cells["b"].home
        self.fleet.stop()
        self.say("Fleet is stopped")
        with rig.Sampler(self.fleet.sample_down) as fault:
            work = time.time()
            self.green("journey", "fleetdown-journey-b", self.b.journey(home))
            used = self.use_a()
            # Planted: a client that asks Fleet for its home before it signs in.
            asks_first = self.b.journey(home, before=lambda: self.fleet.call("GET", "placements/home-of-handoff-b")[0]["status"] == 200)
            self.red("journey", "planted-fleet-lookup", asks_first, "the journey did not complete")
            self.green("journey", "repaired-fleet-lookup", self.b.journey(home))
            end = time.time()
        self.green("fleetdown", "fleetdown-fault", dict(before=before, start=work, end=end, samples=fault.samples))
        self.green("routing", "fleetdown-routing", self.routing(used, answered=True))
        self.fleet.start()
        self.green("bindings", "fleetdown-bindings", dict(before=saved, after=self.fleet.placements()))

    def restart(self, binary):
        self.fleet.stop()
        self.fleet.start(binary)

    def observed(self, since, paused):
        with self.watch() as seen:
            time.sleep(max(0, since + 57 - time.time()))
        return dict(since=since, pausedAt=paused, samples=seen.samples)

    def planted_outage(self):
        """One more outage of cell A, under three planted defects. Each is repaired and judged again."""
        self.restart("provider-serial")
        rig.until(lambda: self.fresh("a", "b"), 90, "the planted Fleet does not see both cells as ready")
        spoiled, held = self.hold("a"), self.hold("a")
        with self.a_paused("planted") as paused:
            # Planted: one reader at a time, so cell B waits for cell A to answer.
            self.red("observer", "planted-serial-readers", self.observed(paused, paused),
                     "cell B's observations did not advance twice within 60 seconds")
            self.restart("provider")
            self.green("observer", "repaired-serial-readers", self.observed(time.time(), paused))
            # Planted: a Fleet that does not check how old its observation is.
            self.restart("provider-stale")
            rig.until(lambda: self.fresh("b"), 60, "the planted Fleet does not see cell B")
            self.red("placement", "planted-stale-write", self.placement(spoiled)[0],
                     "a new placement on the dead cell was not refused as stale")
            self.red("links", "planted-stale-link", self.fleet.links("down"), "cell A is down and its customer link is available")
            self.restart("provider")
            rig.until(lambda: self.fresh("b"), 60, "Fleet does not see cell B")
            self.green("links", "repaired-stale-link", self.fleet.links("down"))
            self.green("placement", "repaired-stale-write", self.placement(held)[0])
            # Planted: a client of cell A that tries cell B when A does not answer.
            falls_back, stays = self.use_a(fall_back=True), self.use_a()
        self.red("routing", "planted-fallback", self.routing(falls_back, answered=False), "cell B received cell A's traffic")
        self.green("routing", "repaired-fallback", self.routing(stays, answered=False))

    def rebuilt(self):
        """Last, because cell A is not repaired: its instance is replaced under the same name and addresses."""
        a, kind = self.cells["a"], "instances.core.devicechain.io"
        old = json.loads(a.kube("get", kind, "cell-a", "-o", "json"))
        # The finalizer is dcctl's, and dcctl does not take part here.
        a.kube("patch", kind, "cell-a", "--type=merge", "-p", '{"metadata":{"finalizers":null}}')
        a.kube("delete", kind, "cell-a", "--timeout=60s")
        def becomes(state):
            rig.until(lambda: self.fleet.links(state)["links"]["a"] == state, 60, f"Fleet did not see cell A's instance as {state}")
            self.green("links", f"{state}-links", self.fleet.links(state))
        becomes("removed")
        keep = {k: old["metadata"][k] for k in ("name", "labels", "annotations") if k in old["metadata"]}
        rig.output(*a.kubectl, "create", "-f", "-", data=json.dumps(dict(
            apiVersion=old["apiVersion"], kind=old["kind"], metadata=keep, spec=old["spec"])))
        becomes("rebuilt")
        # Planted: a Fleet that takes the instance with the same name for the tenant's home.
        self.restart("provider-byname")
        self.red("links", "planted-home-by-name", self.fleet.links("rebuilt"), "cell A is rebuilt and its customer link is notAdopted")
        self.restart("provider")
        self.green("links", "repaired-home-by-name", self.fleet.links("rebuilt"))

    def stages(self):
        super().stages()
        self.fleet_outage()
        self.planted_outage()
        self.rebuilt()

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
    def at(seconds):
        return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(seconds))
    gone = dict(connected=False, stale=True, ready="Unknown", observedAt=at(95))
    live = dict(connected=True, stale=False, ready="True")
    tenant = dict(token="t", name="T", enabled=True, tier="silver")
    return dict(
        directory=dict(a=cell("a"), b=cell("b")),
        fleetdown=dict(before=200, start=100, end=120,
                       samples=[dict(t=t, running=False, status=0, error="ConnectionRefusedError") for t in (99, 110, 121)]),
        bindings=dict(before=saved, after=[*saved, dict(id="r", https="https://b")]),
        observer=dict(since=100, pausedAt=100, samples=[dict(t=t, a=gone, b=dict(live, observedAt=at(t - 2))) for t in (115, 130, 145)]),
        placement=dict(newOnA=STALE, confirmOnA=STALE, newOnARead=404, heldOnA=dict(status=200, pending=True, retired=False),
                       b=dict(reserve=200, confirm=200, tenant=tenant, requested=tenant, expected=saved[1], read=saved[1])),
        links=dict(a="down", links=dict(a="disconnected", b="available")),
        recovery=dict(sameNewOnA=200, sameConfirmOnA=200, expected=saved[0], read=saved[0]))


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
    ("observer", "frozen B timestamps", lambda ev: [s["b"].update(observedAt="1970-01-01T00:01:53Z") for s in ev["samples"]], "cell B's observations did not advance twice within 60 seconds"),
    ("observer", "a B that went stale with A", put("samples", 2, "b", "stale", True), "cell B was not current"),
    ("observer", "an A still shown as connected", put("samples", 2, "a", "connected", True), "cell A was not disconnected, stale and unknown within 60 seconds"),
    ("observer", "an A still shown as ready", put("samples", 2, "a", "ready", "True"), "cell A was not disconnected, stale and unknown within 60 seconds"),
    ("observer", "an observation of the paused cell", put("samples", 1, "a", "observedAt", "1970-01-01T00:02:00Z"), "Fleet claims an observation of the paused cell"),
    ("observer", "no samples in the first minute", put("samples", []), "the observer was not watched"),
    ("placement", "an accepted write on the dead cell", put("newOnA", dict(status=200, code="")), "a new placement on the dead cell was not refused as stale"),
    ("placement", "a conflict for another reason", put("newOnA", "code", "PlacementConflict"), "a new placement on the dead cell was not refused as stale"),
    ("placement", "a confirmation refused for another reason", put("confirmOnA", "code", "PlacementConflict"), "confirming on the dead cell was not refused as stale"),
    ("placement", "a refusal that saved the row", put("newOnARead", 200), "the refused placement was saved"),
    ("placement", "a reservation lost to the outage", put("heldOnA", "retired", True), "the held reservation did not stay held"),
    ("placement", "a tenant nobody created", put("b", "tenant", {}), "the placement on the living cell did not complete"),
    ("placement", "a new placement on the other cell", put("b", "read", dict(id="q", https="https://a")), "the new placement is not on its cell"),
    ("links", "a link to a dead cell", put("links", "a", "available"), "cell A is down and its customer link is available"),
    ("links", "a cell without a verdict", put("links", "a", None), "cell A is down and its customer link is None"),
    ("links", "a rebuilt cell called unreachable", put("a", "rebuilt"), "cell A is rebuilt and its customer link is disconnected"),
    ("links", "a link still withheld after recovery", put("a", "up"), "cell A is up and its customer link is disconnected"),
    ("links", "a living cell without its link", put("links", "b", "stale"), "cell B's customer link was withheld"),
    ("recovery", "a request that was never valid", put("sameNewOnA", 400), "the refused placement was not valid in the first place"),
    ("recovery", "a reservation that stayed blocked", put("sameConfirmOnA", 409), "the held reservation could not be completed on its cell"),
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
