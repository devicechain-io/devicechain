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
        result = subprocess.CompletedProcess([], 1, "Error: private rollout ready. Complete provider enroll")
        with patch.object(rig, "private", [], create=True), patch.object(rig, "provider", [], create=True), \
                patch.object(subprocess, "run", return_value=result), \
                patch.object(rig, "redial", return_value=contextlib.nullcontext()):
            rig.dc("install", "initial", stop=True)
            result.stdout = "Error: provider database preflight failed"
            with self.assertRaises(ValueError):
                rig.dc("install", "initial", stop=True)
            result.returncode = 0
            with self.assertRaises(ValueError):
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
