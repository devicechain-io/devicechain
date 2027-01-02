# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Linux-only live orchestration. No replay mode or file input for observations."""

import base64
import contextlib
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import select
import shlex
import socket
import ssl
import subprocess as sp
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from urllib.parse import urlsplit

LIB = Path(__file__).resolve().parent
NS, GW = "dc-fleet", "fleet-login-gateway"
PROVIDER, IDENTITY = "devicechain-fleet-provider", "devicechain-fleet-identity"
OBSERVER = "devicechain-fleet-manager"
CONSOLE, LOGIN = "fleet.provider.test", "login.provider.test"
# The loopback address the kind node publishes port 443 on. A second cluster on the host needs its own.
EDGE = os.environ.get("DC_PROVIDER_EDGE", "127.0.0.1")
PATHS = ["/.well-known/openid-configuration", "/oauth/jwks", "/oauth/authorize",
         "/oauth/token", "/oauth/userinfo"]
GATEWAY = "gateway.networking.k8s.io/v1"
LABEL = "app.kubernetes.io/name"
CA = "provider-pki/ca.crt"
JUDGES = {"exposure", "certificates", "signin", "isolation", "revocation", "observer", "databases",
          "clusters"}
CONTROLS = {"early-console": "exposure", "early-issuer": "exposure", "wrong-leaf": "certificates",
            "bad-callback": "signin", "extra-grant": "isolation", "surviving-grant": "revocation",
            "changed-spec": "observer", "skip-empty": "databases",
            "owner-login": "clusters", "missing-bundle": "clusters"}
REQUIRED = {"networkPolicy", "backendTLS", "ordinary", "interrupt", "retry", "publication"}
REPOS = {"manager": "operator", "provider": "fleet-provider", "reader": "fleet-provider", "fleet-console": "frontend",
         "user-management": "user-management", "nats": "dc-nats-server"}


def require(ok):
    if not ok:
        raise ValueError("live premise failed")


def run(*args, data=None):
    return sp.run(args, input=data, stdout=sp.PIPE, check=True, text=True).stdout.strip()


def k(*args, data=None):
    return run(*kubectl, *args, data=data)


def get(resource, name=None, ns=NS, *args):
    scope = ["-n", ns] if ns else ["-A"]
    obj = json.loads(k("get", resource, *([name] if name else []), *scope, *args, "-o", "json"))
    require(not obj["metadata"].get("continue"))
    return obj if name else obj["items"]


def create(kind, name, spec, api=GATEWAY):
    k("create", "-f", "-", data=json.dumps(dict(apiVersion=api, kind=kind,
      metadata=dict(name=name, namespace=NS), spec=spec)))


def wait_for(fn, seconds=90):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        value = fn()
        if value:
            return value
        time.sleep(1)
    raise TimeoutError


@contextlib.contextmanager
def forward(ns, resource, remote, local="", address="127.0.0.1", watch=True):
    with sp.Popen([*kubectl, "-n", ns, "port-forward", "--address", address, resource,
                   f"{local}:{remote}"], stdout=sp.PIPE, text=True) as proc:
        try:
            require(select.select([proc.stdout], [], [], 45)[0])
            match = re.match(r"Forwarding from 127\.0\.0\.\d+:(\d+) -> ", proc.stdout.readline())
            require(match and proc.poll() is None)
            yield int(match[1])
            require(not watch or proc.poll() is None)
        finally:
            proc.terminate()


def judge(name, evidence):
    require(name in JUDGES)
    p = sp.run(["jq", "-e", "-L", str(LIB), 'include "provider-console-evidence"; '+name],
               input=json.dumps(evidence), text=True, stdout=sp.PIPE)
    # jq errors, empty input and malformed observations cannot kill a control.
    require((p.returncode, p.stdout.strip()) in [(0, "true"), (1, "false")])
    return p.returncode == 0


class Verdict:
    def __init__(self):
        self.clean, self.red, self.checks = {}, {}, set()

    def green(self, name, obs):
        require(judge(name, obs))
        self.clean[name] = obs

    def control(self, label, obs, repaired, alone=()):
        name = CONTROLS[label]
        # The collector must show the exact fault. Repair just that field
        # in memory and require the complete observation to pass again. A
        # planted fault that disturbs several observations lists each one
        # ALONE (the others repaired): every one must fail the judge by itself,
        # so the credit does not rest on whichever the judge happens to read.
        require(judge(name, self.clean[name]) and judge(name, repaired) and not judge(name, obs))
        require(all(not judge(name, one) for one in alone))
        self.red[label] = obs

    def results(self):
        require(self.clean.keys() == JUDGES and self.red.keys() == CONTROLS.keys()
                and self.checks == REQUIRED)
        for label, evidence in self.red.items():
            for name, clean in self.clean.items():
                expected = name != CONTROLS[label]
                require(judge(name, clean if expected else evidence) == expected)
        return dict(judges=dict.fromkeys(sorted(JUDGES), "passed"),
                    controls=dict.fromkeys(sorted(CONTROLS), "rejected"),
                    checks=dict.fromkeys(sorted(REQUIRED), "passed"))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def fingerprint(obj):
    return dict(uid=obj["metadata"]["uid"], specSHA256=sha(json.dumps(
        {key: obj[key] for key in ("spec", "rules", "subjects", "roleRef", "secrets",
                                   "imagePullSecrets", "automountServiceAccountToken") if key in obj},
        sort_keys=True, separators=(",", ":")).encode()))


def observer():
    objects = {}
    for resource in ("deployment", "serviceaccount", "clusterrole", "clusterrolebinding", "fleetmanager"):
        obj = get(resource, "cluster" if resource == "fleetmanager" else OBSERVER)
        objects[obj["kind"]+"/"+obj["metadata"]["name"]] = fingerprint(obj)
        if resource == "deployment":
            require(obj["status"]["readyReplicas"] == obj["spec"]["replicas"] == 1)
    with forward(NS, "deployment/"+OBSERVER, 8081) as port:
        marker = run("curl", "-qfsS", "--noproxy", "*", "--max-time", "5", f"http://127.0.0.1:{port}/readyz")
    return dict(namespaceUID=get("namespace", NS)["metadata"]["uid"], objects=objects,
                observation=dict(status="ready", marker=marker))


def ordinary(seed=False):
    name = "rig-ordinary"
    ns, host = "dci-"+name, name+".provider.test"
    def secret(src, key):
        return base64.b64decode(get("secret", src, ns)["data"][key])

    Path("ordinary.crt").write_bytes(secret("devicechain-tls", "ca.crt"))
    def gql(query, variables=None, token=None):
        # Pass credentials through stdin only, including the Authorization header.
        body = json.dumps(dict(query=query, variables=variables or {}))
        headers = f'header = "Authorization: Bearer {token}"\n' if token else ""
        path = "/admin/graphql" if token else "/graphql"
        reply = json.loads(run("curl", "-qfsS", "--noproxy", "*", "--max-time", "20",
            "--resolve", host+":443:127.0.0.1", "--cacert", "ordinary.crt", "-K", "-",
            "-H", "Content-Type: application/json", "https://"+host+"/api/user-management"+path,
            data=headers+"data = "+json.dumps(body)+"\n"))
        require(not reply.get("errors"))
        return reply["data"]

    token = gql("mutation($p:String!){login(email:\"superuser@devicechain.local\",password:$p){identityToken}}",
                {"p": secret(ns+"-superuser", "password").decode()})["login"]["identityToken"]
    if seed:
        tier = gql("{tenantTiers{token}}", token=token)["tenantTiers"][0]["token"]
        gql("mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}",
            {"r": dict(token="untouched", name="Ordinary control", tierToken=tier)}, token)
    tenants = gql("{tenants{token name}}", token=token)["tenants"]
    require({"token": "untouched", "name": "Ordinary control"} in tenants)
    return fingerprint(get("instances.core.devicechain.io", name)), tenants


def gateway():
    label = "devicechain.io/fleet-login-gateway"
    k("label", "namespace", "traefik", label+"=true")
    traefik = get("deployment", "traefik", "traefik")
    args = [a for a in traefik["spec"]["template"]["spec"]["containers"][0]["args"]
            if "kubernetesgateway.statusaddress" not in a.lower()]
    args.append("--providers.kubernetesgateway.statusaddress.ip="+EDGE)
    patch = dict(spec=dict(template=dict(metadata=dict(labels={label: "true"}),
                 spec=dict(containers=[dict(name="traefik", args=args)]))))
    k("-n", "traefik", "patch", "deployment", "traefik", "-p", json.dumps(patch))
    k("-n", "traefik", "rollout", "status", "deployment/traefik", "--timeout=300s")
    # An independent 200 at the same edge, also a trusted fallback cert
    # for a Gateway 404 while the TLSRoute is absent.
    create("Service", "control", dict(selector={LABEL: "devicechain-fleet"},
           ports=[dict(port=8081, targetPort=8081)]), "v1")
    gw = json.loads(k("create", "--dry-run=client", "-f", "gateway.yaml", "-o", "json"))
    gw["spec"]["listeners"].append(dict(name="control", hostname="control.provider.test", protocol="HTTPS",
        port=443, tls=dict(mode="Terminate", certificateRefs=[dict(name="fleet-tls")])))
    create("Gateway", GW, gw["spec"])
    route("control", "control.provider.test", "control", 8081, "control", "/readyz")
    create("BackendTLSPolicy", "issuer", dict(targetRefs=[dict(group="", kind="Service", name=IDENTITY)],
        validation=dict(hostname=LOGIN, caCertificateRefs=[dict(group="", kind="ConfigMap", name="provider-rig-ca")])))
    k("-n", NS, "wait", "gateway/"+GW, "--for=condition=Programmed", "--timeout=120s")
    wait_for(lambda: probe("control.provider.test", "/readyz", EDGE)["status"] == 200)


def route(name, host, service, port, section, path=None):
    rule = dict(backendRefs=[dict(name=service, port=port)])
    if path:
        rule["matches"] = [dict(path=dict(type="Exact", value=path))]
    create("HTTPRoute" if path else "TLSRoute", name, dict(hostnames=[host],
           parentRefs=[dict(name=GW, sectionName=section)], rules=[rule]))


def policy_accepted():
    controller = get("gatewayclass", "traefik")["spec"]["controllerName"]
    p = get("backendtlspolicy", "issuer")
    for a in p.get("status", {}).get("ancestors", []):
        ref = a["ancestorRef"]
        if (ref["name"] == GW and ref.get("namespace", NS) == NS and ref.get("kind", "Gateway") == "Gateway"
                and ref.get("sectionName", "fleet-issuer") == "fleet-issuer" and a["controllerName"] == controller
                and any(c["type"] == "Accepted" and c["status"] == "True" and
                        c["observedGeneration"] == p["metadata"]["generation"] for c in a["conditions"])):
            return True
    return False


def probe(host, path, address):
    Path("body").write_bytes(b"")
    p = sp.run(["curl", "-qsS", "--noproxy", "*", "--max-time", "6", "--cacert", CA,
        "--resolve", host+":443:"+address, "-X", "POST" if path.startswith(("/private/", "/provider/")) else "GET",
        "-o", "body", "-w", "%{http_code} %{ssl_verify_result} %{content_type}", "https://"+host+path],
        text=True, stdout=sp.PIPE)
    code, verify, mime = p.stdout.split(" ", 2)
    return dict(address=address, path=path, status=int(code), curlExit=p.returncode,
                tlsVerified=p.returncode == 0 and verify == "0",
                gatewayMiss=mime.startswith("text/plain") and Path("body").read_bytes().strip() == b"404 page not found")


def inventory(items):
    ingresses, routes, direct, ports, services = [], [], [], [], {}
    for obj in items:
        kind, spec, meta = obj["kind"], obj["spec"], obj["metadata"]
        name, local = meta["name"], meta["namespace"] == NS
        if kind == "Service" and local:
            if name in (PROVIDER, IDENTITY):
                services["console" if name == PROVIDER else "identity"] = spec["type"]
            if (spec["type"] != "ClusterIP" or spec.get("externalIPs") or obj.get("status", {}).get("loadBalancer", {}).get("ingress")
                    or any(p.get("nodePort") for p in spec["ports"])):
                direct.append(name)
        if kind == "Pod" and local and (spec.get("hostNetwork") or any(
                p.get("hostPort") for c in spec["containers"]+spec.get("initContainers", []) for p in c.get("ports", []))):
            ports.append(name)
        if kind == "Ingress" or kind.endswith("Route"):
            rules = spec.get("rules", [])
            hosts = spec.get("hostnames", []) if kind != "Ingress" else [r.get("host", "") for r in rules]
            known = (kind == "HTTPRoute" and local and name == "control" and hosts == ["control.provider.test"]
                     and len(rules) == 1 and [b["name"] for b in rules[0]["backendRefs"]] == ["control"])
            if (not known and (local or any(h in ("", LOGIN, CONSOLE, "*.provider.test", "*.test") for h in hosts)
                    or any(b.get("namespace", meta["namespace"]) == NS
                           for r in rules for b in r.get("backendRefs", [])))):
                (ingresses if kind == "Ingress" else routes).append(name)
    return dict(ingressBackends=ingresses, routeBackends=routes, directServices=direct, hostPorts=ports, services=services)


def resources():
    resources = k("api-resources", "--api-group=gateway.networking.k8s.io", "-o", "name").split()
    kinds = [r for r in resources if r.endswith("routes.gateway.networking.k8s.io")]
    require({"httproutes", "tlsroutes", "grpcroutes"} <= {r.split(".")[0] for r in kinds})
    return get(",".join(["ingress", "services", "pods", *kinds]), None, None)


def exposure():
    addresses = [a["value"] for a in get("gateway", GW)["status"]["addresses"]]
    require(addresses == [EDGE])
    return dict(outsideCluster=True, gatewayAddresses=addresses, inventory=inventory(resources()),
        controls=[probe("control.provider.test", "/readyz", a) for a in addresses],
        before=[dict(probe(h, path, a), target=t) for a in addresses
                for h, path, t in [(CONSOLE, "/auth/session", "console"), (LOGIN, PATHS[0], "identity")]],
        privateAfter=private_paths(addresses))


def private_paths(addresses):
    return [probe(LOGIN, path, a) for a in addresses for path in ["/provider/enroll", "/private/fleet/standing"]]


def early_routes(v):
    for target, host, service, path, status in [
            ("console", CONSOLE, PROVIDER, None, 204), ("issuer", LOGIN, IDENTITY, PATHS[0], 200)]:
        base = exposure()
        v.green("exposure", base)
        name = "early-"+target
        kind = "httproute" if path else "tlsroute"
        route(name, host, service, 9443, "fleet-"+target, path)
        try:
            wait_for(lambda: probe(host, path or "/auth/session", EDGE)["status"] == status)
            if path:
                wait_for(policy_accepted)
            bad = exposure()
            i = int(bool(path))
            require(bad["inventory"]["routeBackends"] == [name] and bad["before"][i]["status"] == status
                    and bad["before"][i]["tlsVerified"])
            rows = bad["before"].copy()
            rows[i] = base["before"][i]
            repaired_inventory = dict(bad["inventory"], routeBackends=[])
            # The planted route disturbs two observations at once, the route inventory and the
            # external response. Each must disqualify the exposure by itself.
            v.control(name, bad, dict(bad, before=rows, inventory=repaired_inventory),
                      alone=[dict(bad, inventory=repaired_inventory), dict(bad, before=rows)])
        finally:
            k("-n", NS, "delete", kind, name)
        # Wait for the route to be gone and the Gateway to stop serving it, as plain conditions.
        # The exposure is then collected and judged ONCE (by the next base, or the last green
        # below): a failed verdict is never collected again until it passes.
        wait_for(lambda: not k("-n", NS, "get", kind, name, "--ignore-not-found", "-o", "name")
                 and probe(host, path or "/auth/session", EDGE)["status"] != status)
    v.green("exposure", exposure())


def ready_pods(name):
    pods = get("pods", None, NS, "-l", LABEL+"="+name)
    require(pods and all(not p["metadata"].get("deletionTimestamp") and
            any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"]["conditions"]) for p in pods))
    return {p["metadata"]["uid"]: p for p in pods}


def endpoints(pods, slices, service_uid):
    rows = []
    for s in slices:
        require(any(o["uid"] == service_uid and o.get("controller") for o in s["metadata"]["ownerReferences"]))
        port, = s["ports"]
        require(port["name"] == "https" and port["protocol"] == "TCP")
        for e in s["endpoints"]:
            ref, cond = e["targetRef"], e["conditions"]
            p = pods[ref["uid"]]
            require(cond["ready"] and cond.get("serving", True) and not cond.get("terminating"))
            require(ref["kind"] == "Pod" and ref["namespace"] == NS and ref["name"] == p["metadata"]["name"]
                    and e["addresses"] == [p["status"]["podIP"]])
            rows.append(dict(uid=ref["uid"], address=e["addresses"][0], port=port["port"]))
    require(len(rows) == len(pods) and {e["uid"] for e in rows} == pods.keys())
    return sorted(rows, key=lambda x: x["uid"])


def digest(value):
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", value))
    return value


def runtime_images(pods, indexes, tag):
    found = {}
    for p in pods:
        for prefix in ("", "init"):
            specs, statuses = ("containers", "containerStatuses") if not prefix else ("initContainers", "initContainerStatuses")
            for c in p["spec"].get(specs, []):
                repo = REPOS[c["name"]]
                index, platform = indexes[repo]
                require(c["image"] == f"ghcr.io/devicechain-io/{repo}:{tag}@{index}")
                status, = [s for s in p["status"][statuses] if s["name"] == c["name"]]
                runtime = digest(status["imageID"].split("@")[-1].split("://")[-1])
                require(runtime in (index, platform))
                if prefix:
                    require(status["state"]["terminated"]["exitCode"] == 0)
                else:
                    require(status["ready"] and "running" in status["state"])
                record = dict(index=index, platform=platform, runtime=runtime)
                require(found.setdefault(repo, record) == record)
    return found


def image_evidence():
    pods = [p for name in ("devicechain-fleet", PROVIDER, IDENTITY, IDENTITY+"-nats")
            for p in ready_pods(name).values()]
    evidence = runtime_images(pods, indexes, tag)
    require(set(evidence) == set(REPOS.values()))
    # containerd sometimes reports the parent index as imageID. Link the
    # actual node's config ID to the selected Linux manifest in that case.
    for repo, record in evidence.items():
        if record["runtime"] == record["index"]:
            ref = "ghcr.io/devicechain-io/"+repo+"@"
            details = json.loads(run("docker", "exec", cluster+"-control-plane",
                                     "crictl", "inspecti", ref+record["index"]))
            manifest = json.loads(run("docker", "buildx", "imagetools", "inspect", "--raw",
                                      ref+record["platform"]))
            require(details["status"]["id"] == digest(manifest["config"]["digest"]))
    return evidence


def tls(port, host=CONSOLE):
    return ssl.create_default_context(cafile=CA).wrap_socket(
        socket.create_connection(("127.0.0.1", port), 6), server_hostname=host)


def relay(listener, port):
    # The real, pinned pod must still answer behind the planted TLS terminator.
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain("provider-pki/wrong-leaf.crt", "provider-pki/wrong-leaf.key")
    with ctx.wrap_socket(listener.accept()[0], server_side=True) as client, tls(port) as upstream:
        upstream.sendall(client.recv(4096))
        while data := upstream.recv(4096):
            client.sendall(data)


def session_probe(port, plant):
    with ThreadPoolExecutor(1) as pool, socket.socket() as listener:
        if plant:
            listener.settimeout(8)
            listener.bind(("127.0.0.1", 0))
            listener.listen()
            done = pool.submit(relay, listener, port)
            port = listener.getsockname()[1]
        with tls(port) as sock:
            host = sock.server_hostname
            sock.sendall(f"GET /auth/session HTTP/1.1\r\nHost: {host}\r\nConnection: close\r\n\r\n".encode())
            resp = http.client.HTTPResponse(sock)
            resp.begin()
            result = dict(host=host, sni=host, leafSHA256=sha(sock.getpeercert(True)), tlsVerified=True,
                          sentCookies=False, redirects=0, path="/auth/session", status=resp.status)
        if plant:
            done.result()
        return result


def certificates(plant=False):
    def snapshot():
        pods = ready_pods(PROVIDER)
        slices = get("endpointslices", None, NS, "-l", "kubernetes.io/service-name="+PROVIDER)
        return pods, endpoints(pods, slices, get("service", PROVIDER)["metadata"]["uid"])

    pods, before = snapshot()
    def leaf(name):
        return sha(ssl.PEM_cert_to_DER_cert(Path("provider-pki/"+name+".crt").read_text()))
    expected = dict(host=CONSOLE, leafSHA256=leaf("fleet-tls"), providerImage=indexes["fleet-provider"][1],
                    frontendImage=indexes["frontend"][1])
    probes = []
    for i, e in enumerate(before):
        pod = pods[e["uid"]]
        images = runtime_images([pod], indexes, tag)
        with forward(NS, "pod/"+pod["metadata"]["name"], e["port"]) as port:
            result = session_probe(port, plant and i == 0)
        if plant and i == 0:
            require(result["leafSHA256"] == leaf("wrong-leaf"))
        probes.append(dict(e, **result, providerImage=images["fleet-provider"]["platform"],
                           frontendImage=images["frontend"]["platform"]))
    after_pods, after = snapshot()
    require(pods.keys() == after_pods.keys() and runtime_images(pods.values(), indexes, tag)
            == runtime_images(after_pods.values(), indexes, tag))
    return dict(before=before, after=after, readyPodUIDs=list(pods), probes=probes, expected=expected)


def sql(query, db="rig-provider-fleet", ns="dc-system", cluster="dc-rdb"):
    primary = get("clusters.postgresql.cnpg.io", cluster, ns)["status"]["currentPrimary"]
    return k("-n", ns, "exec", "-i", primary, "-c", "postgres", "--", "psql", "-XqAt", "-U",
             "postgres", "-d", db, "-v", "ON_ERROR_STOP=1", "-f", "-", data=query)


RETRIES = 0


DIAL_SECONDS = 10


def pump(a, b):
    def run(src, dst):
        with contextlib.suppress(OSError):
            while data := src.recv(65536):
                dst.sendall(data)
            dst.shutdown(socket.SHUT_WR)
    side = threading.Thread(target=run, args=(b, a), daemon=True)
    side.start()
    run(a, b)
    side.join(30)


@contextlib.contextmanager
def redial(address, ns, resource, remote):
    # `kubectl port-forward` exits ("lost connection to pod") the first time the pod side resets a
    # connection, which the verifier does on a healthy cluster (its sessions end with a reset). One
    # long-lived forward would therefore die under the check and turn later connections into
    # "TLS connection or authentication failed". Here every client connection gets a forward of its
    # own, so a reset can only end the connection that caused it. Nothing is ever retried on the
    # RESULT: only a forward that never reached "Forwarding from" or never accepted the dial, before
    # a byte passed, is started again (three tries, each counted into the verdict and logged without
    # content to the private log). A connection that failed after bytes passed stays failed, and
    # the check's answer, a refusal included, is taken as it stands.
    global RETRIES
    stop = threading.Event()

    def serve(client):
        global RETRIES
        with client:
            for attempt in range(3):
                started = False
                try:
                    with forward(ns, resource, remote, watch=False) as port, \
                            socket.create_connection(("127.0.0.1", port), DIAL_SECONDS) as upstream:
                        # The timeout bounds the dial only. A pooled connection is idle between its
                        # uses, and a read that timed out would end the pump with the server's
                        # answer unread, leaving the client waiting for ever.
                        upstream.settimeout(None)
                        started = True
                        pump(client, upstream)
                        return
                except (ValueError, OSError):
                    if started:
                        return
                    RETRIES += 1
                    print(f"database forward {address}: not ready in attempt {attempt+1}; starting another",
                          file=sys.stderr, flush=True)

    def accept(listener):
        while not stop.is_set():
            try:
                client = listener.accept()[0]
            except (TimeoutError, OSError):
                continue
            threading.Thread(target=serve, args=(client,), daemon=True).start()

    with socket.socket() as listener:
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        listener.bind((address, remote))
        listener.listen()
        listener.settimeout(0.2)
        acceptor = threading.Thread(target=accept, args=(listener,), daemon=True)
        acceptor.start()
        try:
            yield
        finally:
            stop.set()
            acceptor.join(5)


def pending(mode, binary="check"):
    with redial("127.0.0.2", "dc-system", "svc/dc-rdb-rw", 5432), \
         redial("127.0.0.3", "dci-rig-managed", "svc/dc-tsdb-rw", 5432):
        result = sp.run([*private, "./"+binary, mode], stdout=sp.PIPE, text=True)
    require(result.returncode in (0, 1))
    return dict(exit=result.returncode, problems=json.loads(result.stdout))


def databases(v):
    def catalog(ns, name, db):
        uid = get("clusters.postgresql.cnpg.io", name, ns)["metadata"]["uid"]
        extensions = sql("SELECT extname FROM pg_extension ORDER BY extname;", db, ns, name).splitlines()
        return dict(name=db, clusterUID=uid, extensions=extensions)

    clean = [catalog("dc-system", "dc-rdb", plan[area]["Database"]) for area in ("Identity", "Fleet")]
    template = catalog("dci-rig-managed", "dc-tsdb", "rig_provider_ts_template")
    clone = catalog("dci-rig-managed", "dc-tsdb", "rig-provider-contaminated")
    require(template["clusterUID"] == clone["clusterUID"])
    obs = dict(relationalCluster=dict(namespace="dc-system", name="dc-rdb", uid=clean[0]["clusterUID"]),
               clean=dict(databases=clean, pending=pending("clean")),
               control=dict(clone, template=template["name"], templateExtensions=template["extensions"],
                            pending=pending("control")))
    v.green("databases", obs)
    mutant = pending("control", "mutant")
    require(mutant == dict(exit=0, problems=[]))
    v.control("skip-empty", dict(obs, control=dict(obs["control"], pending=mutant)), obs)
    require(pending("control") == obs["control"]["pending"])


def credentials():
    target = re.fullmatch(r"Target ([0-9a-f]{64})\nRealm [0-9a-f]{64}\n?", Path("clean.plan").read_text())[1]
    Path("target").write_text(target)
    Path("adoption").write_text(json.dumps(dict(a=secrets.token_hex(32))))
    for f in ("passphrase", "temporary", "password"):
        Path(f).write_text(secrets.token_hex(24)+"Aa9!")
    args = ["--from-file=plan=target", "--from-file=db-ca.crt=db-clean/ca.crt"]
    for area in ["Identity", "Fleet"]:
        for role in ["owner", "runtime"]:
            args.append(f"--from-file={area.lower()}-{role}=db-clean/{plan[area]['Database']}.{role}")
    k("-n", NS, "create", "secret", "generic", "fleet-provider-operator", *args,
      "--from-file=broker-ca.crt="+CA, "--from-file=adoption-keys.json=adoption")
    return args


def dc(op, request, *args, stop=False, code=0):
    # The command preflights the databases from this host, by their in-cluster name.
    with redial("127.0.0.2", "dc-system", "svc/dc-rdb-rw", 5432):
        result = sp.run([*private, "./dcctl", *provider, *op.split(), "--plan", "clean.json", "--request", request,
                         "--escrow", "provider.escrow", "--passphrase-file", "passphrase", *args],
                        stdout=sp.PIPE, stderr=sp.PIPE, text=True)
    # The product logs on stderr and answers on stdout: only stdout is a value.
    said = result.stdout + (result.stderr or "")
    if stop:
        # The product's distinct outcome for "private workloads verified, enrolment still to do":
        # exit status 20 and that line alone on stdout. Any other failure, including the same
        # stop joined with another error, exits 1 and never prints it.
        ok = result.returncode == 20 and result.stdout.strip() == "provider-install-outcome: awaiting-enrollment"
        if not ok:
            # The product's own refusal (it prints no credential) goes to the private log only.
            print("provider "+op+" refused: "+" | ".join(said.strip().splitlines()[-6:])[:1200],
                  file=sys.stderr, flush=True)
        require(ok)
    else:
        require(result.returncode == code)
    return result.stdout.strip()


def listeners():
    return {int(cols[1].split(":")[1], 16) for row in Path("/proc/net/tcp").read_text().splitlines()[1:]
            if (cols := row.split())[3] == "0A" and cols[1].startswith("0100007F:")}


def enrollment_port(before):
    # Other programs on this host open ports too. dcctl makes itself non-dumpable before its
    # first prompt, so /proc cannot say which sockets it holds. Its forward is the one new
    # port that answers TLS with this rig's own identity leaf.
    leaf = ssl.PEM_cert_to_DER_cert(Path("provider-pki/fleet-identity-tls.crt").read_text())
    found = []
    for port in listeners()-before:
        with contextlib.suppress(OSError), tls(port, LOGIN) as sock:
            if sock.getpeercert(True) == leaf:
                found.append(port)
    require(len(found) == 1)
    return found[0]


def enroll(interrupt):
    import fcntl
    import pty
    import termios

    master, slave = pty.openpty()
    def terminal():
        os.setsid()
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)

    def echo():
        return bool(termios.tcgetattr(slave)[3] & termios.ECHO)

    def until(label, seconds=30):
        end = time.monotonic()+seconds
        buf = b""
        while label not in buf:
            require(select.select([master], [], [], max(0, end-time.monotonic()))[0])
            buf += os.read(master, 4096)

    def prompt(label):
        until(label)
        wait_for(lambda: not echo(), 3)

    prefix = "abort-" if interrupt else ""
    before = listeners()
    require(echo())
    with sp.Popen(["./dcctl", *provider, "enroll", "--plan", "clean.json", "--subject", plan["First"],
                   "--builtin-ca", CA, "--temporary-file", "temporary", "--seed-file", prefix+"seed",
                   "--recovery-file", prefix+"recovery"], stdin=slave, stdout=slave, stderr=slave,
                  preexec_fn=terminal) as proc:
        try:
            for label in (b"New password", b"Repeat new password"):
                prompt(label+b" (hidden):")
                os.write(master, Path("password").read_bytes()+b"\n")
            prompt(b"Current six-digit code (hidden):")
            port = enrollment_port(before)
            if interrupt:
                os.write(master, b"\x03")
                require(proc.wait(timeout=5) == 1)
                until(b"enrollment interrupted before confirmation", 1)
            else:
                os.write(master, run("./check", "totp").encode()+b"\n")
                require(proc.wait(timeout=30) == 0)
            require(echo() and port not in listeners() and Path(prefix+"seed").stat().st_size > 0)
            require((Path(prefix+"recovery").stat().st_size == 0) == interrupt)
        finally:
            if proc.poll() is None:
                proc.kill()
            os.close(master)
            os.close(slave)


def dex_subject(email):
    # Dex v2.41 encodes (user_id, connector_id) as a protobuf in the OIDC subject.
    raw = email.encode()
    return base64.urlsafe_b64encode(bytes([10, len(raw)])+raw+b"\x12\x05proxy").decode().rstrip("=")


def seed_inventory():
    # Only GET the managed Instance. No executor, adoption or changes to either Instance.
    obj = get("instances.v1beta1.core.devicechain.io", "rig-managed")
    meta = obj["metadata"]
    require(re.fullmatch("[0-9a-f-]+", meta["uid"]) and int(meta["generation"]) > 0)
    def encoded(field):
        return base64.b64encode(json.dumps(obj[field]).encode()).decode()

    bob = dex_subject("bob@provider.test")
    sql(f"""BEGIN;
    SET LOCAL search_path=fleet;
    INSERT INTO provider_projects(id) VALUES ('b');
    INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid,current_enrollment_uid,connected,enrollment_verified)
      VALUES ('managed','a','one','one',true,true),('second','b','two','two',true,true);
    INSERT INTO provider_instances(id,project_id,cluster_id,enrollment_uid,instance_name,instance_uid,generation,observed_at,spec,status)
      VALUES ('inventory-a','a','managed','one','rig-managed','{meta["uid"]}',{int(meta["generation"])},now(),
        convert_from(decode('{encoded("spec")}','base64'),'UTF8')::jsonb,
        convert_from(decode('{encoded("status")}','base64'),'UTF8')::jsonb),
        ('inventory-b','b','second','two','rig-second','second-uid',1,now(),'{{}}','{{}}');
    INSERT INTO provider_project_grants(project_id,issuer,subject,incarnation,permission)
      VALUES ('b','{plan["ExternalIssuer"]}','{bob}','oidc1.dc-rig','inventory:read');
    COMMIT;""")
    return dict(a=dict(subject=plan["First"], marker="inventory-a"), b=dict(subject=bob, marker="inventory-b"))


def revocation(before, after, other, subject):
    def single(row):
        marker, = row["markers"]
        return dict(subject=row["subject"], project=row["project"], status=row["status"], marker=marker)
    return dict(before=single(before), after=after, otherUser=single(other),
                revoke=dict(subject=subject, project="a", exit=0))


def browser_tests(v, ask):
    projects = seed_inventory()
    # Enrollment consumes the current code. Wait for a fresh step.
    time.sleep(31-time.time() % 30)
    alice = ask(actor="a", subject=plan["First"], password=Path("password").read_text(), code=run("./check", "totp"))
    external = dict(actor="b", subject=projects["b"]["subject"])
    with forward("dex", "svc/dex", 5556, 5556):
        bob = ask(**external)
    v.green("signin", dict(flows=[alice, bob]))

    subjects = {a: p["subject"] for a, p in projects.items()}
    def read(a, b):
        row = ask(actor=a, project=b)
        require(row["sessionStatus"] == 200 and row["subject"] == subjects[a] and row["sameBrowserSession"])
        return row

    def matrix():
        return dict(projects=projects, requests=[read(a, b) for a in "ab" for b in "ab"])

    base = matrix()
    v.green("isolation", base)
    grant = ["--permission", "inventory:read", "--issuer", plan["ExternalIssuer"], "--subject", external["subject"]]
    dc("grant", "extra", *grant)
    bad = matrix()
    require(bad["requests"][2]["markers"] == ["inventory-a"] and bad["requests"][2]["status"] == 200)
    rows = bad["requests"].copy()
    rows[2] = base["requests"][2]
    v.control("extra-grant", bad, dict(bad, requests=rows))
    dc("revoke", "remove-extra", *grant)
    v.green("isolation", matrix())

    # A third binding keeps both isolation subjects' grants unchanged throughout.
    subjects["c"] = dex_subject("carol@provider.test")
    reader = [*grant[:-1], subjects["c"]]
    dc("grant", "second-reader", *reader)
    with forward("dex", "svc/dex", 5556, 5556):
        carol = ask(actor="c", subject=subjects["c"])
    require(judge("signin", dict(flows=[alice, carol])))
    for plant in (False, True):
        before = read("c", "a")
        require(before["markers"] == read("a", "a")["markers"] == ["inventory-a"])
        dc("revoke", "planted" if plant else "clean", *reader)
        if plant:
            dc("grant", "survive", *reader)
        result = revocation(before, read("c", "a"), read("a", "a"), subjects["c"])
        if plant:
            require(result["after"]["status"] == 200 and result["after"]["markers"] == ["inventory-a"])
            v.control("surviving-grant", result, dict(result, after=v.clean["revocation"]["after"]))
        else:
            v.green("revocation", result)
            dc("grant", "restore", *reader)
    dc("revoke", "remove-reader", *reader)
    v.green("isolation", matrix())

    def register(config):
        k("-n", "dex", "patch", "configmap", "dex", "--type=merge", "-p", json.dumps({"data": {"config.yaml": config}}))
        k("-n", "dex", "rollout", "restart", "deployment/dex")
        k("-n", "dex", "rollout", "status", "deployment/dex", "--timeout=180s")

    config = get("configmap", "dex", "dex")["data"]["config.yaml"]
    require(config.count("/auth/callback/external") == 1)
    register(config.replace("/auth/callback/external", "/wrong"))
    try:
        with forward("dex", "svc/dex", 5556, 5556):
            broken = ask(**external, broken=True)
        require(broken["anonymous"] == bob["anonymous"] and broken["session"]["status"] == 204)
        v.control("bad-callback", dict(flows=[alice, broken]), dict(flows=[alice, bob]))
        v.green("isolation", matrix())
    finally:
        register(config)


def browser(v):
    # Only public roots and the driver are mounted. Credentials arrive on
    # stdin after dependencies and the Chromium trust store are installed.
    cmd = """set -eu
    cd /tmp
    apt-get update >&2
    apt-get install -y --no-install-recommends libnss3-tools >&2
    for dir in "$HOME/.pki/nssdb" "$HOME/.local/share/pki/nssdb"; do
      mkdir -p "$dir"
      certutil -N --empty-password -d sql:"$dir"
      for ca in provider dex; do certutil -A -d sql:"$dir" -n "$ca" -t C,, -i "/$ca.crt"; done
    done >&2
    npm install --silent --no-audit --no-fund --ignore-scripts playwright@"$1" >&2
    exec node browser.mjs"""
    with sp.Popen(["docker", "run", "--rm", "-i", "--network", "host", "--name", cluster+"-browser",
                   "-e", "DC_PROVIDER_EDGE="+EDGE,
                   "-v", f"{Path(CA).resolve()}:/provider.crt:ro", "-v", f"{Path('ca.crt').resolve()}:/dex.crt:ro",
                   "-v", f"{LIB}/provider-console-browser.mjs:/tmp/browser.mjs:ro", image, "sh", "-c", cmd,
                   "sh", os.environ["playwright_version"]], stdin=sp.PIPE, stdout=sp.PIPE, text=True) as proc:
        def answer(timeout):
            require(select.select([proc.stdout], [], [], timeout)[0])
            return json.loads(proc.stdout.readline())

        def ask(**request):
            print(json.dumps(request), file=proc.stdin, flush=True)
            return answer(110)

        try:
            require(answer(360) == {"ready": True})
            browser_tests(v, ask)
        finally:
            proc.stdin.close()
            if proc.poll() is None:
                try:
                    proc.wait(timeout=15)
                except sp.TimeoutExpired:
                    run("docker", "stop", cluster+"-browser")
        require(proc.returncode == 0)


def enforce():
    # Probe the same ready workload from another pod, allow/deny/allow.
    image_ref = "curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b"
    k("-n", NS, "run", "witness", "--image="+image_ref, "--restart=Never", "--command", "--", "sleep", "600")
    k("-n", NS, "wait", "pod/witness", "--for=condition=Ready", "--timeout=180s")
    def status():
        return k("-n", NS, "exec", "witness", "--", "sh", "-c",
                 "curl -s --max-time 3 -o /dev/null -w '%{http_code}' http://control:8081/readyz; echo :$?")
    wait_for(lambda: status() == "200:0")
    create("NetworkPolicy", "deny", dict(podSelector=dict(matchLabels={LABEL: "devicechain-fleet"}),
           policyTypes=["Ingress"]), "networking.k8s.io/v1")
    wait_for(lambda: status() in ("000:28", "000:7"))
    k("-n", NS, "delete", "networkpolicy", "deny")
    wait_for(lambda: status() == "200:0")
    k("-n", NS, "delete", "pod", "witness", "--grace-period=1")
    k("annotate", "namespace", NS, "devicechain.io/network-policy-enforced=true")


OBSERVER_ROLE = "rig-provider-fleet_fleet_observer"
WHERE = ["--remote-context", "remote", "--cluster-id", "live"]


def cluster_view():
    row = json.loads(sql(f"""SELECT json_build_object('state', registration_state,
      'generation', registration_generation, 'connected', connected, 'checked', extract(epoch FROM checked_at),
      'observer', EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND usename = '{OBSERVER_ROLE}'),
      'instances', (SELECT coalesce(json_agg(instance_name ORDER BY instance_name), '[]') FROM fleet.provider_instances
        WHERE cluster_id = 'live' AND NOT deleting)) FROM fleet.provider_clusters WHERE id = 'live';"""))
    names = k("-n", "dc-executor-system", "get", "serviceaccounts,clusterroles,clusterrolebindings", "-o", "name").splitlines()
    bundle = json.loads(k("-n", NS, "get", "secret", "fleet-readers", "--ignore-not-found", "-o", "json") or "{}")
    return dict(row, accounts=sorted(n for n in names if n.split("/")[1].startswith("dc-reader-")),
                bundle=sorted(bundle.get("data") or {}))


def instance_lists():
    # The database refuses a removed reader's writes, so only the API server can tell
    # whether it still asks. Everything else on this cluster watches Instances.
    return sum(float(line.rsplit(" ", 1)[1]) for line in k("get", "--raw", "/metrics").splitlines()
               if line.startswith("apiserver_request_total{") and 'group="core.devicechain.io"' in line
               and 'resource="instances"' in line and 'verb="LIST"' in line)


def cluster_watch():
    # Two polls of the reader fit between the two views.
    before, lists = cluster_view()["checked"], instance_lists()
    time.sleep(40)
    lists = instance_lists() - lists
    return dict(cluster_view(), checkedBefore=before, lists=lists)


def cluster_removed():
    # The first view is what the command itself left. The kubelet then projects the changed Secret.
    first = cluster_view()
    time.sleep(120)
    return dict(cluster_watch(), atOnce={key: first[key] for key in ("state", "bundle", "accounts")})


def cluster_settled():
    # The kubelet projects a changed Secret within about a minute and a half.
    start = cluster_view()["checked"] or 0
    def advanced():
        now = cluster_view()
        return now["connected"] and (now["checked"] or 0) > start
    wait_for(advanced, 240)


def restart_provider():
    k("-n", NS, "delete", "pod", "-l", LABEL+"="+PROVIDER)
    k("-n", NS, "rollout", "status", "deployment/"+PROVIDER, "--timeout=300s")


def replace_secret(obj):
    meta = {key: obj["metadata"][key] for key in ("name", "namespace", "labels", "annotations")}
    k("replace", "--force", "-f", "-", data=json.dumps(dict(obj, metadata=meta)))


def generation(output):
    return re.search(r" generation (\S+) expires ", output)[1]


def remote_context():
    # kind publishes the API on loopback, where no pod can reach it. The node's own address is in
    # the server certificate, and both this host and the pods reach it.
    config = json.loads(k("config", "view", "--raw", "-o", "json"))
    node, = get("nodes", None, None)
    address = next(a["address"] for a in node["status"]["addresses"] if a["type"] == "InternalIP")
    base, = [c["cluster"] for c in config["clusters"] if c["name"] == "kind-"+cluster]
    config["clusters"].append(dict(name="remote", cluster=dict(base, server=f"https://{address}:6443")))
    config["contexts"].append(dict(name="remote", context=dict(cluster="remote", user="kind-"+cluster)))
    Path("kubeconfig").write_text(json.dumps(config))


def clusters(v):
    """Register this cluster through dcctl, renew it and remove it, and watch the reader container."""
    remote_context()
    password = secrets.token_hex(32)
    sql(f"""SET log_statement = 'none';
    CREATE ROLE "{OBSERVER_ROLE}" LOGIN PASSWORD '{password}' CONNECTION LIMIT 25;
    GRANT CONNECT ON DATABASE "{plan["Fleet"]["Database"]}" TO "{OBSERVER_ROLE}";""")
    k("-n", NS, "patch", "secret", "fleet-provider-operator", "--type=merge", "--patch-file=/dev/stdin",
      data=json.dumps(dict(stringData={"fleet-observer": password})))
    run("./dcctl", "executor", "enroll", "--kube-context", "kind-"+cluster, "--owner", "provider-rig",
        "--image", "ghcr.io/devicechain-io/operator@"+indexes["operator"][0])
    first = generation(dc("cluster add", "cluster-add", *WHERE))
    cluster_settled()
    added = cluster_watch()
    second = generation(dc("cluster add", "cluster-renew", *WHERE, "--renew", "--generation", first))
    require(added["generation"] == first)
    cluster_settled()

    # Two planted faults. Each restarts the pod, so that the reader starts on it.
    planted = {}
    database, bundle = get("secret", "fleet-observer-db"), get("secret", "fleet-readers")
    dsn = urlsplit(base64.b64decode(database["data"]["dsn"]).decode())
    owner = plan["Fleet"]["Database"]
    login = owner+":"+Path("db-clean/"+owner+".owner").read_text()
    wrong = dsn._replace(netloc=login+"@"+dsn.netloc.rsplit("@", 1)[1]).geturl()
    replace_secret(dict(database, data=dict(database["data"], dsn=base64.b64encode(wrong.encode()).decode())))
    restart_provider()
    wait_for(lambda: "fleet observer database unverified" in
             k("-n", NS, "logs", "deployment/"+PROVIDER, "-c", "reader"), 60)
    planted["owner-login"] = cluster_watch()
    replace_secret(database)
    k("-n", NS, "delete", "secret", "fleet-readers")
    restart_provider()
    time.sleep(30)
    planted["missing-bundle"] = cluster_watch()
    replace_secret(bundle)
    restart_provider()
    cluster_settled()
    renewed = cluster_watch()

    dc("cluster remove", "cluster-remove", *WHERE, "--generation", second)
    removed = cluster_removed()  # judged before anything can repair it
    dc("cluster remove", "cluster-remove", *WHERE, "--generation", second)
    third = generation(dc("cluster add", "cluster-again", *WHERE))
    gone = ["--remote-context", "gone", *WHERE[2:]]
    accounts = cluster_view()["accounts"]
    output = dc("cluster remove", "cluster-offline", *gone, "--generation", third, code=1)
    command = shlex.split(next(x for x in output.splitlines() if x.startswith("kubectl ")))
    require(command[:3] == ["kubectl", "--context", "gone"])
    # The account still works and the pod reaches the cluster: only the reader itself can stop.
    stranded = cluster_removed()
    k(*command[3:])
    offline = dict(refused=True, accounts=accounts, stranded=stranded, left=cluster_watch())
    dc("cluster remove", "cluster-offline", *WHERE, "--generation", third)

    evidence = dict(added=added, renewed=renewed, removed=removed, offline=offline)
    v.green("clusters", evidence)
    for label, bad in planted.items():
        # Repair every observation but one: the faulty one must fail the judge by itself.
        stale = dict(renewed, checked=bad["checked"], checkedBefore=bad["checkedBefore"])
        silent = dict(renewed, lists=bad["lists"])
        other = "observer" if label == "owner-login" else "bundle"
        v.control(label, dict(evidence, renewed=bad), evidence,
                  alone=[dict(evidence, renewed=one) for one in (stale, silent, dict(renewed, **{other: bad[other]}))])


def published(v):
    items = resources()
    for kind, name, host, service, section in [
            ("HTTPRoute", "devicechain-fleet-issuer", LOGIN, IDENTITY, "fleet-issuer"),
            ("TLSRoute", "devicechain-fleet-console", CONSOLE, PROVIDER, "fleet-console")]:
        route_obj, = [o for o in items if o["kind"] == kind and o["metadata"]["namespace"] == NS
                      and o["metadata"]["name"] == name]
        items.remove(route_obj)
        spec = route_obj["spec"]
        parent, = spec["parentRefs"]
        rule, = spec["rules"]
        backend, = rule["backendRefs"]
        require(spec["hostnames"] == [host] and parent["name"] == GW and parent["sectionName"] == section
                and backend["name"] == service and backend["port"] == 9443 and backend.get("namespace", NS) == NS)
        if kind == "HTTPRoute":
            require(sorted(m["path"]["value"] for m in rule["matches"]) == sorted(PATHS)
                    and all(m["path"]["type"] == "Exact" for m in rule["matches"]))
    require(inventory(items) == v.clean["exposure"]["inventory"])
    addr = v.clean["exposure"]["gatewayAddresses"]
    require([a["value"] for a in get("gateway", GW)["status"]["addresses"]] == addr)
    for a in addr:
        for path, code in zip(PATHS, [200, 200, 400, 400, 401], strict=True):
            response = probe(LOGIN, path, a)
            require(response["tlsVerified"] and response["status"] == code)
        response = probe(CONSOLE, "/auth/session", a)
        require(response["tlsVerified"] and response["status"] == 204)
    v.green("exposure", dict(v.clean["exposure"], privateAfter=private_paths(addr)))
    require(policy_accepted())
    v.checks.add("publication")


def live():
    v = Verdict()
    print("Checking Gateway and NetworkPolicy", flush=True)
    gateway()
    enforce()
    v.checks.add("networkPolicy")
    ordinary_before, observer_before = ordinary(True), observer()
    print("Checking pending databases", flush=True)
    databases(v)
    finalizer = credentials()
    dex = plan["ExternalIssuer"]
    with forward("dex", "svc/dex", 5556, 5556):
        doc = json.loads(run("curl", "-qfsS", "--noproxy", "*", "--cacert", "ca.crt", "--resolve",
                         "dex.dex.svc.cluster.local:5556:127.0.0.1", dex+PATHS[0]))
        pins = dict(DiscoveryURL=dex+PATHS[0], JWKSURL=dex+"/keys", AuthorizationURL=dex+"/auth",
                    TokenURL=dex+"/token", UserinfoURL=dex+"/userinfo", Callback="https://"+CONSOLE+"/auth/callback/external")
        for key, field in zip(("issuer", "jwks_uri", "authorization_endpoint", "token_endpoint", "userinfo_endpoint"),
                              (dex, pins["JWKSURL"], pins["AuthorizationURL"], pins["TokenURL"], pins["UserinfoURL"]), strict=True):
            require(doc[key] == field)
        Path("pins").write_text(json.dumps(pins))
    install = ["install", "initial", "--builtin-ca", CA, "--console-ca", CA, "--external-ca", "ca.crt", "--external-pins", "pins"]
    print("Checking private rollout and enrollment interrupt", flush=True)
    dc(*install, "--temporary-file", "temporary", stop=True)
    resolve = ["--subject", plan["First"]]
    old = dc("resolve", "before", *resolve)
    require(re.fullmatch(r"inc1\.[A-Za-z0-9_-]{43}", old))
    enroll(True)
    require(dc("resolve", "interrupted", *resolve) == old)
    v.checks.add("interrupt")
    enroll(False)
    incarnation = dc("resolve", "enrolled", *resolve)
    require(incarnation != old and re.fullmatch(r"inc1\.[A-Za-z0-9_-]{43}", incarnation)
            and Path("abort-seed").read_bytes() != Path("seed").read_bytes())
    Path("temporary").unlink()
    v.checks.add("retry")
    k("-n", NS, "create", "secret", "generic", "fleet-provider-finalizer", *finalizer)
    dc("finalize", "finalize")
    print("Checking early routes, endpoints and backend TLS acceptance", flush=True)
    early_routes(v)
    v.green("certificates", certificates())
    bad = certificates(True)
    probes = bad["probes"].copy()
    probes[0] = dict(probes[0], leafSHA256=bad["expected"]["leafSHA256"])
    v.control("wrong-leaf", bad, dict(bad, probes=probes))
    v.green("certificates", certificates())
    images = image_evidence()
    wait_for(policy_accepted)
    v.checks.add("backendTLS")
    require("Provider sign-in: https://"+CONSOLE in dc(*install))
    published(v)
    print("Checking browser sign-in, isolation and revocation", flush=True)
    browser(v)
    require(images == image_evidence())
    v.green("observer", dict(before=observer_before, after=observer()))
    for delta in [1, 0]:
        k("-n", NS, "patch", "deployment", OBSERVER, "--type=merge", "-p",
          json.dumps(dict(spec=dict(minReadySeconds=delta))))
        current = dict(before=observer_before, after=observer())
        if delta:
            key = "Deployment/"+OBSERVER
            objects = current["after"]["objects"].copy()
            objects[key] = dict(objects[key], specSHA256=observer_before["objects"][key]["specSHA256"])
            v.control("changed-spec", current, dict(current, after=dict(current["after"], objects=objects)))
        else:
            v.green("observer", current)
    print("Checking a registered cluster and its reader", flush=True)
    clusters(v)
    require(ordinary() == ordinary_before)
    v.checks.add("ordinary")
    return dict(v.results(), images=images, retries=RETRIES)


def platform_digest(index, arch):
    child, = [m for m in index["manifests"] if m["platform"]["os"] == "linux"
              and m["platform"]["architecture"] == arch]
    return digest(child["digest"])


def release_indexes():
    refs = json.loads(os.environ["PROVIDER_REFS"])
    require(set(refs) == set(REPOS.values()))
    node, = get("nodes", None, None)
    arch = node["status"]["nodeInfo"]["architecture"]
    require(arch == "amd64")
    result = {}
    for repo, ref in refs.items():
        index = digest(ref.split("@")[-1])
        require(ref == f"ghcr.io/devicechain-io/{repo}@{index}")
        child = platform_digest(json.loads(run("docker", "buildx", "imagetools", "inspect", "--raw", ref)), arch)
        result[repo] = index, child
    return result


def main():
    global kubectl, private, provider, plan, cluster, image, indexes, tag
    os.chdir(os.environ["rig_tmp"])
    cluster, tag = os.environ["cluster"], os.environ["DC_RIG_STAMPED_TAG"]
    context = "kind-"+cluster
    kubectl = ["kubectl", "--kubeconfig", os.environ["KUBECONFIG"], "--context", context]
    plan = json.loads(Path("clean.json").read_text())
    indexes = release_indexes()
    provider = ["fleet-manager", "--kube-context", context, "--namespace", NS, "provider"]
    image = os.environ["browser_image"]
    # Docker's private hosts file lets dcctl use the very same FQDN, port
    # and CNPG certificate as the workloads. Never edit the host resolver.
    control = json.loads(Path("control.json").read_text())
    private = ["docker", "run", "--rm", "--network", "host", "--user", f"{os.getuid()}:{os.getgid()}",
               "--add-host", plan["Identity"]["Host"]+":127.0.0.2",
               "--add-host", control["Fleet"]["Host"]+":127.0.0.3",
               "-e", "PGSSLROOTCERT=/work/db-clean/ca.crt", "-e", "KUBECONFIG=/work/kubeconfig",
               "-e", "HOME=/work", "-v", str(Path.cwd())+":/work", "-w", "/work", image]
    evidence = live()
    with open("verdict.json", "x") as out:
        json.dump(evidence, out)


if __name__ == "__main__":
    try:
        main()
    except Exception:
        # all tears down private diagnostics. Give the lane the failing
        # source location without printing command arguments or responses.
        tb = sys.exc_info()[2]
        while tb.tb_next and tb.tb_next.tb_frame.f_code.co_filename == __file__:
            tb = tb.tb_next
        print(f"provider-console failed in {tb.tb_frame.f_code.co_name} at line {tb.tb_lineno}", flush=True)
        raise
