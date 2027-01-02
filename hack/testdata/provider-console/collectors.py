# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Exercise the live reducers with sanitized command-shaped captures, offline."""

import contextlib
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "lib"))
import provider_console as rig

GOOD = json.loads((HERE / "good.json").read_text())
INDEX, CHILD = ("sha256:"+c*64 for c in "ab")
TAG = "v2.0.0-rc.1"


class Collectors(unittest.TestCase):
    def test_live_leaf_control_on_loopback(self):
        # Exercise the actual SNI/TLS/HTTP probe and the one-connection
        # terminator. The peer checks the cookie-free request on both calls.
        with tempfile.TemporaryDirectory() as temp, contextlib.chdir(temp):
            Path("provider-pki").mkdir()
            for name in ("fleet-tls", "wrong-leaf"):
                prefix = "provider-pki/"+name
                subprocess.run(["openssl", "req", "-x509", "-nodes", "-newkey", "rsa:2048",
                    "-days", "1", "-subj", "/CN="+rig.CONSOLE, "-addext", "subjectAltName=DNS:"+rig.CONSOLE,
                    "-keyout", prefix+".key", "-out", prefix+".crt"], stderr=subprocess.PIPE, check=True)
            Path(rig.CA).write_bytes(b"".join(Path("provider-pki/"+n+".crt").read_bytes()
                                              for n in ("fleet-tls", "wrong-leaf")))
            server = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            server.load_cert_chain("provider-pki/fleet-tls.crt", "provider-pki/fleet-tls.key")
            with socket.socket() as listener, rig.ThreadPoolExecutor(1) as pool:
                listener.bind(("127.0.0.1", 0))
                listener.settimeout(5)
                listener.listen()
                def serve():
                    with server.wrap_socket(listener.accept()[0], server_side=True) as conn:
                        request = conn.recv(4096)
                        self.assertIn(b"GET /auth/session HTTP/1.1\r\nHost: fleet.provider.test", request)
                        self.assertNotIn(b"cookie", request.lower())
                        conn.sendall(b"HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
                for plant in (False, True):
                    done = pool.submit(serve)
                    result = rig.session_probe(listener.getsockname()[1], plant)
                    done.result()
                    self.assertEqual(result["status"], 204)
                    name = "wrong-leaf" if plant else "fleet-tls"
                    raw = ssl.PEM_cert_to_DER_cert(Path("provider-pki/"+name+".crt").read_text())
                    self.assertEqual(result["leafSHA256"], rig.sha(raw))

    def test_enrollment_port_ignores_foreign_listeners(self):
        with tempfile.TemporaryDirectory() as temp, contextlib.chdir(temp):
            Path("provider-pki").mkdir()
            for name in ("fleet-identity-tls", "foreign"):
                prefix = "provider-pki/"+name
                subprocess.run(["openssl", "req", "-x509", "-nodes", "-newkey", "rsa:2048",
                    "-days", "1", "-subj", "/CN="+rig.LOGIN, "-addext", "subjectAltName=DNS:"+rig.LOGIN,
                    "-keyout", prefix+".key", "-out", prefix+".crt"], stderr=subprocess.PIPE, check=True)
            Path(rig.CA).write_bytes(b"".join(Path("provider-pki/"+n+".crt").read_bytes()
                                              for n in ("fleet-identity-tls", "foreign")))

            def handshake(listener, context):
                with contextlib.suppress(OSError):
                    conn = listener.accept()[0]
                    if context is None:  # not a TLS server at all
                        conn.close()
                    else:
                        with context.wrap_socket(conn, server_side=True) as peer:
                            peer.recv(1)

            def pick(*names):
                with rig.ThreadPoolExecutor(len(names)) as pool:
                    sockets, ports = [], {}
                    try:
                        for name in names:
                            listener = socket.socket()
                            sockets.append(listener)
                            listener.bind(("127.0.0.1", 0))
                            listener.settimeout(5)
                            listener.listen()
                            context = None
                            if name != "plain":
                                context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
                                context.load_cert_chain(f"provider-pki/{name}.crt", f"provider-pki/{name}.key")
                            ports[name] = listener.getsockname()[1]
                            pool.submit(handshake, listener, context)
                        with patch.object(rig, "listeners", return_value={1, *ports.values()}):
                            return rig.enrollment_port({1}), ports
                    finally:
                        for listener in sockets:
                            with contextlib.suppress(OSError):
                                listener.shutdown(socket.SHUT_RDWR)
                            listener.close()

            port, ports = pick("plain", "fleet-identity-tls", "foreign")
            self.assertEqual(port, ports["fleet-identity-tls"])
            # dcctl opened nothing: foreign ports, or none at all, do not stand in for it.
            with self.assertRaises(Exception):
                pick("plain", "foreign")
            with patch.object(rig, "listeners", return_value={1}), self.assertRaises(Exception):
                rig.enrollment_port({1})

    def test_curl(self):
        response = subprocess.CompletedProcess([], 0, "404 0 text/plain; charset=utf-8")
        with patch.object(subprocess, "run", return_value=response), patch.object(Path, "write_bytes"), \
                patch.object(Path, "read_bytes", return_value=b"404 page not found\n"):
            miss = rig.probe(rig.LOGIN, "/provider/enroll", "127.0.0.1")
            self.assertTrue(miss["gatewayMiss"] and miss["tlsVerified"])
            response.returncode, response.stdout = 60, "000 20 "
            failure = rig.probe(rig.CONSOLE, "/auth/session", "127.0.0.1")
            self.assertFalse(failure["tlsVerified"] or failure["gatewayMiss"])

    def test_gateway_acceptance(self):
        condition = dict(type="Accepted", status="True", observedGeneration=2)
        parent = dict(name=rig.GW, namespace=rig.NS, sectionName="fleet-issuer")
        ancestor = dict(ancestorRef=parent, controllerName="traefik.io/gateway-controller", conditions=[condition])
        policy = dict(metadata=dict(generation=2), status=dict(ancestors=[ancestor]))
        with patch.object(rig, "get", side_effect=lambda resource, _: policy if resource == "backendtlspolicy"
                          else {"spec": {"controllerName": "traefik.io/gateway-controller"}}):
            self.assertTrue(rig.policy_accepted())
            condition["observedGeneration"] = 1
            self.assertFalse(rig.policy_accepted())
            condition["observedGeneration"] = 2
            parent["sectionName"] = "fleet-console"
            self.assertFalse(rig.policy_accepted())

    def test_private_boundary(self):
        line = "provider-install-outcome: awaiting-enrollment"
        result = subprocess.CompletedProcess([], 20, line + "\n")
        with patch.object(rig, "private", [], create=True), patch.object(rig, "provider", [], create=True), \
                patch.object(subprocess, "run", return_value=result), \
                patch.object(rig, "redial", return_value=contextlib.nullcontext()):
            rig.dc("install", "initial", stop=True)
            # Only the exact exit status with the exact single line counts as the stop.
            for code, out in ((1, "Error: private rollout ready. Complete provider enroll"),
                              (1, line + "\n"), (20, ""), (20, line + "\nextra\n"),
                              (20, "Error: provider database preflight failed"), (0, line + "\n"), (0, "")):
                result.returncode, result.stdout = code, out
                with self.assertRaises(ValueError, msg=(code, out)):
                    rig.dc("install", "initial", stop=True)

    def test_redial(self):
        import socket
        import threading
        up = socket.socket()
        up.bind(("127.0.0.1", 0))
        up.listen()
        def echo():
            while True:
                try:
                    conn = up.accept()[0]
                except OSError:
                    return
                with conn:
                    conn.sendall(conn.recv(16).upper())
        threading.Thread(target=echo, daemon=True).start()
        with socket.socket() as probe:
            probe.bind(("127.0.0.1", 0))
            port = probe.getsockname()[1]
        calls = []
        @contextlib.contextmanager
        def forward(*args, **kwargs):
            calls.append(args)
            if len(calls) == 1:
                raise ValueError("live premise failed")  # a forward that never became ready
            yield up.getsockname()[1]
        before = rig.RETRIES
        with patch.object(rig, "forward", forward), rig.redial("127.0.0.1", "ns", "svc/x", port):
            for _ in range(3):
                with socket.create_connection(("127.0.0.1", port), 5) as c:
                    c.sendall(b"ok")
                    self.assertEqual(c.recv(16), b"OK")
        up.close()
        self.assertEqual(len(calls), 4)  # one forward per connection, plus the one that was not ready
        self.assertEqual(rig.RETRIES - before, 1)

    def test_redial_keeps_an_idle_connection_alive(self):
        # A pooled database connection is idle between uses, for longer than the dial timeout.
        # The answer to its next request must still arrive.
        import socket
        import threading
        up = socket.socket()
        up.bind(("127.0.0.1", 0))
        up.listen()
        def late_echo():
            conn = up.accept()[0]
            with conn:
                conn.sendall(conn.recv(16).upper())
                data = conn.recv(16)  # the second request, after the idle gap
                conn.sendall(data.upper())
        threading.Thread(target=late_echo, daemon=True).start()
        with socket.socket() as probe:
            probe.bind(("127.0.0.1", 0))
            port = probe.getsockname()[1]
        @contextlib.contextmanager
        def forward(*args, **kwargs):
            yield up.getsockname()[1]
        with patch.object(rig, "forward", forward), patch.object(rig, "DIAL_SECONDS", 0.3), \
                rig.redial("127.0.0.1", "ns", "svc/x", port):
            with socket.create_connection(("127.0.0.1", port), 5) as c:
                c.sendall(b"one")
                self.assertEqual(c.recv(16), b"ONE")
                time.sleep(1.2)
                c.sendall(b"two")
                self.assertEqual(c.recv(16), b"TWO")
        up.close()

    def test_routes(self):
        def resource(kind, name, **spec):
            return dict(kind=kind, metadata=dict(namespace=rig.NS, name=name), spec=spec)
        services = [resource("Service", name, type="ClusterIP", ports=[{"port": 9443}])
                    for name in [rig.PROVIDER, rig.IDENTITY]]
        self.assertEqual(rig.inventory(services), GOOD["exposure"]["inventory"])
        for kind, field, spec in [
            ("Ingress", "ingressBackends", {"rules": [{"host": rig.CONSOLE}]}),
            ("Pod", "hostPorts", {"containers": [{"ports": [{"hostPort": 443}]}]}),
            ("Service", "directServices", {"type": "NodePort"}),
            *[(kind+"Route", "routeBackends", {"rules": [{"backendRefs": [{"name": rig.IDENTITY}]}]})
              for kind in ("GRPC", "TLS", "HTTP", "TCP", "UDP")],
        ]:
            found = rig.inventory(services+[resource(kind, "leak", **spec)])
            self.assertEqual(found[field], ["leak"])
            self.assertFalse(rig.judge("exposure", dict(GOOD["exposure"], inventory=found)))

    def test_early_route_controls_fail_for_their_own_reason(self):
        # Each of the two disturbances alone must fail the exposure judge, with the rest clean.
        good = GOOD["exposure"]
        for i, status, path in ((0, 204, "/auth/session"), (1, 200, "/.well-known/openid-configuration")):
            rows = [dict(r) for r in good["before"]]
            rows[i] = dict(rows[i], status=status, curlExit=0, tlsVerified=True, gatewayMiss=False)
            route_only = dict(good, inventory=dict(good["inventory"], routeBackends=["early"]))
            response_only = dict(good, before=rows)
            self.assertTrue(rig.judge("exposure", good))
            self.assertFalse(rig.judge("exposure", route_only), path)
            self.assertFalse(rig.judge("exposure", response_only), path)

    def test_control_demands_each_partial_fault_alone(self):
        v = rig.Verdict()
        good = GOOD["exposure"]
        v.clean["exposure"] = good
        bad = dict(good, inventory=dict(good["inventory"], routeBackends=["early"]))
        # A partial that passes the judge on its own means the credit is not single-reason.
        with self.assertRaises(ValueError):
            v.control("early-console", bad, good, alone=[good])
        v.control("early-console", bad, good, alone=[bad])

    def test_early_routes_never_retry_a_red_exposure(self):
        # After the planted route is deleted the exposure is collected once per judgement:
        # a red observation must fail the run, never be collected again until it passes.
        good = GOOD["exposure"]
        def row(i, **kw):
            rows = [dict(r) for r in good["before"]]
            rows[i] = dict(rows[i], **kw)
            return rows
        planted = dict(good, inventory=dict(good["inventory"], routeBackends=["early-console"]),
                       before=row(0, status=204, curlExit=0, tlsVerified=True, gatewayMiss=False))
        leaked = dict(good, before=row(0, status=204, curlExit=0, tlsVerified=True, gatewayMiss=False))
        seen = []
        def exposure():
            seen.append(1)
            return [good, planted, leaked, good][len(seen)-1]
        v = rig.Verdict()
        with patch.object(rig, "exposure", side_effect=exposure), patch.object(rig, "route"), \
                patch.object(rig, "wait_for"), patch.object(rig, "policy_accepted"), \
                patch.object(rig, "k", return_value=""), patch.object(rig, "probe", return_value={}), \
                patch.dict(rig.CONTROLS, {"early-console": "exposure"}):
            with self.assertRaises(ValueError):
                rig.early_routes(v)
        self.assertEqual(len(seen), 3)

    def test_browser_failures_carry_no_values(self):
        # Drive the real browser driver against a stub Playwright whose pages answer with a
        # secret in every body, URL and error. No failure may print it, and every one must
        # still fail the driver.
        stub = """
const secret = 'SECRET-TOKEN-VALUE';
const response = status => ({ status: () => status, url: () => 'https://fleet.provider.test/auth/callback/builtin?code=' + secret,
  text: async () => 'body ' + secret });
const locator = { first() { return this; }, click: async () => {}, fill: async () => {}, press: async () => {},
  waitFor: async () => { if (process.env.STUB_WAIT_FAILS) throw new Error('locator ' + secret + ' timed out'); } };
export const chromium = { launch: async () => ({ close: async () => {}, newPage: async () => ({
  setExtraHTTPHeaders: async () => {}, goto: async () => {}, waitForURL: async () => {}, close: async () => {},
  waitForResponse: async () => response(Number(process.env.STUB_STATUS || 200)),
  locator: () => locator, getByText: () => locator,
  evaluate: async (fn, arg) => arg.path === '/auth/session' ? { status: 200, data: { binding: 'b', subject: 'x' } }
    : { status: 404, data: { code: 'NotFound', leak: secret } } }) }) };
"""
        cases = [
            ("broken callback", dict(STUB_STATUS="200"), [dict(actor="b", subject="x", broken=True)], "login b"),
            ("locator error carrying a value", dict(STUB_WAIT_FAILS="1"), [dict(actor="b", subject="x")], "login b"),
            ("404 carrying a value", {}, [dict(actor="b", subject="x"), dict(actor="b", project="p")], "read b"),
        ]
        for label, env, requests, where in cases:
            with tempfile.TemporaryDirectory() as temp:
                root = Path(temp)
                (root / "node_modules" / "playwright").mkdir(parents=True)
                (root / "node_modules" / "playwright" / "package.json").write_text(
                    '{"name":"playwright","type":"module","exports":"./index.js"}')
                (root / "node_modules" / "playwright" / "index.js").write_text(stub)
                (root / "browser.mjs").write_bytes((HERE.parents[1] / "lib" / "provider-console-browser.mjs").read_bytes())
                done = subprocess.run(["node", "browser.mjs"], cwd=root, text=True, capture_output=True, timeout=60,
                                      input="".join(json.dumps(r) + "\n" for r in requests),
                                      env=dict(os.environ, **env))
                combined = done.stdout + done.stderr
                self.assertNotEqual(done.returncode, 0, label)
                self.assertNotIn("SECRET-TOKEN-VALUE", combined, label)
                self.assertIn("browser failed at " + where, done.stderr, label)

    def test_endpoint_and_image(self):
        pod = dict(metadata={"name": "provider-1"}, status={"podIP": "10.0.0.2"})
        ref = dict(kind="Pod", uid="pod-a", name="provider-1", namespace=rig.NS)
        slices = [dict(metadata={"ownerReferences": [{"uid": "svc", "controller": True}]},
                       ports=[dict(name="https", protocol="TCP", port=9443)],
                       endpoints=[dict(addresses=["10.0.0.2"], targetRef=ref, conditions={"ready": True})])]
        self.assertEqual(rig.endpoints({"pod-a": pod}, slices, "svc"), GOOD["certificates"]["before"][:1])
        ref["name"] = "stale"
        with self.assertRaises(ValueError):
            rig.endpoints({"pod-a": pod}, slices, "svc")
        index = dict(manifests=[dict(platform=dict(os="linux", architecture="amd64"), digest=CHILD)])
        self.assertEqual(rig.platform_digest(index, "amd64"), CHILD)
        image = "ghcr.io/devicechain-io/fleet-provider"
        pod["spec"] = dict(containers=[dict(name="provider", image=image+":"+TAG+"@"+INDEX)])
        status = dict(name="provider", imageID=image+"@"+CHILD, ready=True, state={"running": {}})
        pod["status"]["containerStatuses"] = [status]
        args = [pod], {"fleet-provider": (INDEX, CHILD)}, TAG
        self.assertEqual(rig.runtime_images(*args)["fleet-provider"]["runtime"], CHILD)
        status["imageID"] = "sha256:"+"c"*64
        with self.assertRaises(ValueError):
            rig.runtime_images(*args)

    def test_observer(self):
        obj = dict(metadata=dict(uid="observer", resourceVersion="2"), spec=dict(replicas=1))
        before = rig.fingerprint(obj)
        obj["metadata"]["resourceVersion"] = "3"
        self.assertEqual(before, rig.fingerprint(obj))
        obj["spec"]["minReadySeconds"] = 1
        self.assertNotEqual(before, rig.fingerprint(obj))

    def test_databases(self):
        record = GOOD["databases"]
        def get(_, name, ns):
            uid = record["relationalCluster"]["uid"] if ns == "dc-system" else record["control"]["clusterUID"]
            return dict(metadata=dict(uid=uid))
        def extensions(_, db, ns, cluster):
            return "plpgsql" if ns == "dc-system" else "plpgsql\ntimescaledb"
        plan = {key: dict(Database="rig-provider-"+key.lower()) for key in ("Identity", "Fleet")}
        v = rig.Verdict()
        empty = dict(exit=0, problems=[])
        refusal = record["control"]["pending"]
        with patch.object(rig, "get", get), patch.object(rig, "sql", extensions), \
                patch.object(rig, "plan", plan, create=True), \
                patch.object(rig, "pending", side_effect=[empty, refusal, empty, refusal]):
            rig.databases(v)
        self.assertIn("skip-empty", v.red)

    def test_databases_refuse_an_undetermined_emptiness(self):
        # A pending check that could not READ the database must not be credited as the contaminated
        # control: the control's refusal is exactly the two "not empty" problems, exit 1.
        record = GOOD["databases"]
        owner, runtime = ("fleet %s pending database %s" % (role, what) for role, what in
                          (("owner", "not empty"), ("runtime", "not empty")))
        undetermined = ["fleet owner pending database emptiness not determined",
                        "fleet runtime pending database emptiness not determined"]
        self.assertEqual(record["control"]["pending"], dict(exit=1, problems=[owner, runtime]))
        for label, pending in (
                ("both undetermined", dict(exit=1, problems=undetermined)),
                ("one undetermined", dict(exit=1, problems=[owner, undetermined[1]])),
                ("undetermined with exit 0", dict(exit=0, problems=undetermined)),
                ("identity area refused instead", dict(exit=1, problems=[
                    "user-management owner pending database not empty",
                    "user-management runtime pending database not empty"])),
                ("a third problem", dict(exit=1, problems=[owner, runtime, undetermined[0]]))):
            bad = dict(record, control=dict(record["control"], pending=pending))
            self.assertFalse(rig.judge("databases", bad), label)
        self.assertTrue(rig.judge("databases", record))

    def test_clusters(self):
        good = GOOD["clusters"]
        one, two = good["added"], good["renewed"]
        stale = dict(two, checked=two["checkedBefore"], lists=0)
        watches = [one, dict(stale, observer=False), dict(stale, bundle=[]), two, good["offline"]["left"]]
        calls, commands = [], []

        def dc(op, request, *args, code=0):
            calls.append((op, request, *args, code))
            if code:
                self.assertIn("gone", args)
                return "Cluster live is disconnected here.\nkubectl --context gone -n ns delete clusterrole,serviceaccount dc-reader-three"
            made = {"cluster-add": "gen-1", "cluster-renew": "gen-2", "cluster-again": "gen-4"}.get(request)
            return f"Cluster live active generation {made} expires 2027-01-01T00:00:00Z." if made else "removed"

        def get(kind, name):
            dsn = b"postgres://reader:secret@db.example:5432/rig-provider-fleet?sslmode=verify-full"
            meta = dict(name=name, namespace="n", labels={}, annotations={}, uid="u", resourceVersion="7")
            return dict(metadata=meta, data=dict(dsn=rig.base64.b64encode(dsn).decode()))

        def k(*args, data=None):
            commands.append((args, data))
            return "fleet observer database unverified"

        def removed():
            # Taken after the first command and before its repetition or the printed one.
            done = [c[1] for c in calls if c[0] == "cluster remove"]
            ran = any("dc-reader-three" in args for args, _ in commands)
            if done[-1] == "cluster-remove":
                self.assertEqual(done.count("cluster-remove"), 1)
                return good["removed"]
            self.assertEqual((done.count("cluster-offline"), ran), (1, False))
            return good["offline"]["stranded"]

        def run_clusters(rows):
            calls.clear()
            commands.clear()
            v = rig.Verdict()
            with patch.object(rig, "cluster_watch", side_effect=rows), \
                    patch.object(rig, "cluster_removed", removed), patch.object(rig, "dc", dc), \
                    patch.object(rig, "get", get), patch.object(rig, "k", k), patch.object(rig, "sql"), \
                    patch.object(rig, "run"), patch.object(rig, "remote_context"), patch.object(rig, "cluster_settled"), \
                    patch.object(rig, "restart_provider"), patch("time.sleep"), \
                    patch.object(rig, "cluster_view", return_value=dict(accounts=good["offline"]["accounts"])), \
                    patch.object(rig, "plan", dict(Fleet=dict(Database="rig-provider-fleet")), create=True), \
                    patch.object(rig, "cluster", "c", create=True), \
                    patch.object(rig, "indexes", dict(operator=(INDEX, CHILD)), create=True), \
                    patch.object(Path, "read_text", return_value="owner-secret"):
                rig.clusters(v)
            return v

        v = run_clusters(watches)
        self.assertEqual(v.clean["clusters"], good)
        self.assertEqual(set(v.red), {"owner-login", "missing-bundle"})
        self.assertIn(("cluster remove", "cluster-remove", *rig.WHERE, "--generation", "gen-2", 0), calls)
        self.assertIn((("-n", "ns", "delete", "clusterrole,serviceaccount", "dc-reader-three"), None), commands)
        swapped = json.loads(next(data for args, data in commands if args[0] == "replace"))
        self.assertEqual(set(swapped["metadata"]), {"name", "namespace", "labels", "annotations"})
        self.assertEqual(rig.base64.b64decode(swapped["data"]["dsn"]).decode(),
                         "postgres://rig-provider-fleet:owner-secret@db.example:5432/rig-provider-fleet?sslmode=verify-full")
        # A planted fault that changed nothing earns no credit.
        for i in (1, 2):
            with self.assertRaises(ValueError):
                run_clusters([two if n == i else row for n, row in enumerate(watches)])

    def test_browser_protocol(self):
        grants = {"a": True, "b": False}
        def dc(op, request, *args):
            grants["b" if "actor-b" in args else "c"] = op == "grant"
        def ask(actor, project=None, broken=False, **kwargs):
            if not project:
                flow = GOOD["signin"]["flows"][int(actor == "b")]
                if actor == "c":
                    flow = GOOD["signin"]["flows"][1]
                    return dict(flow, expectedSubject="actor-c", session=dict(flow["session"], subject="actor-c"))
                return dict(flow, session={"status": 204}, callback=None) if broken else flow
            allowed = grants[actor] if project == "a" else actor == "b"
            return dict(subject="actor-"+actor, project=project, actor=actor, status=200 if allowed else 404,
                        markers=["inventory-"+project] if allowed else [], code=None if allowed else "NotFound",
                        sessionStatus=200, sameBrowserSession=True)

        v = rig.Verdict()
        with patch.object(rig, "dex_subject", return_value="actor-c"), \
                patch.object(rig, "seed_inventory", return_value=GOOD["isolation"]["projects"]), \
                patch.object(rig, "dc", dc), patch.object(rig, "forward", return_value=contextlib.nullcontext()), \
                patch.object(rig, "plan", dict(First="actor-a", Issuer="i", ExternalIssuer="e"), create=True), \
                patch.object(rig, "get", return_value={"data": {"config.yaml": "/auth/callback/external"}}), \
                patch.object(rig, "run"), patch.object(rig, "k"), patch.object(Path, "read_text"), patch("time.sleep"):
            rig.browser_tests(v, ask)
        self.assertEqual(set(v.red), {"bad-callback", "extra-grant", "surviving-grant"})

    def test_receipt(self):
        v = rig.Verdict()
        with self.assertRaises(ValueError):
            v.results()
        refs = {r: "ghcr.io/devicechain-io/"+r+"@"+INDEX for r in rig.REPOS.values()}
        doc = dict(session="session", archive=CHILD, manifest=INDEX, retries=0,
                   checks=dict.fromkeys(rig.REQUIRED, "passed"), judges=dict.fromkeys(rig.JUDGES, "passed"),
                   controls=dict.fromkeys(rig.CONTROLS, "rejected"),
                   images=dict.fromkeys(refs, dict(index=INDEX, runtime=CHILD, platform=CHILD)))
        def valid(data):
            return subprocess.run(["jq", "-es", "-L", str(rig.LIB), "--arg", "session", "session",
                "-f", str(rig.LIB/"provider-console-receipt.jq")], input=json.dumps(data), text=True,
                stdout=subprocess.DEVNULL, env=dict(os.environ, PROVIDER_ARCHIVE_SHA=CHILD[7:],
                    PROVIDER_MANIFEST=INDEX, PROVIDER_REFS=json.dumps(refs))).returncode == 0
        self.assertTrue(valid(doc))
        for key in doc:
            self.assertFalse(valid({k: v for k, v in doc.items() if k != key}))
        for key in ("checks", "judges", "controls", "images"):
            for name in doc[key]:
                self.assertFalse(valid(dict(doc, **{key: dict(doc[key], **{name: "skipped"})})))
        self.assertFalse(valid(dict(doc, session="stale")))
        self.assertFalse(valid(dict(doc, cookie="private")))


if __name__ == "__main__":
    unittest.main()
