#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Upgrade a provider console from the published v2.2.0 to a v2.3.0 built from this tree.

  provider-upgrade-rig.py up | run | down | selftest

`up` creates its own kind cluster and registry, installs a console with the published v2.2.0 dcctl
and signs in. `run` upgrades it: first with a dcctl with the wrong fleet-provider index (the planted
defect, which must turn the verdict red and change nothing), then with the real one, killed part
way and run again. `down` removes the cluster, the registry and the work directory.
`selftest` needs no cluster: it checks the release pair, the migrations in ADDED, the planted digest and
the verdict on images.

Linux only. Needs docker, kind, kubectl, tofu, jq, openssl, go and ko. Set DC_PROVUP_WORK to a
private directory that does not exist yet, and DC_PROVUP_SOURCE to the published linux/amd64
v2.2.0 dcctl. The work directory holds credentials: never publish it.
"""

import contextlib
import json
import os
import re
import shutil
import subprocess as sp
import sys
import threading
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
EDGE = os.environ.setdefault("DC_PROVIDER_EDGE", "127.0.0.20")
sys.dont_write_bytecode = True  # a __pycache__ would make the checkout dirty
sys.path.insert(0, str(ROOT/"hack/lib"))
import provider_console as pc  # noqa: E402

CLUSTER, REGISTRY_NAME, PORT = "dc-provup", "dc-provup-registry", 5077
SOURCE, TARGET = "v2.2.0", "v2.3.0"
REGISTRY, PUBLISHED = f"localhost:{PORT}", "ghcr.io/devicechain-io"
RELEASE = ROOT/"backend/cli/bootstrap/provider_upgrade_release.go"
SCHEMAS = ROOT/"backend/cli/bootstrap/provider_upgrade_database.go"
FLEET_INDEX = "sha256:b7a40a927a866a09a84e5e9c34abbb748c1bd88069a821d0155703d36f8f0edc"
LEDGERS = {"rig-provider-identity": "user_management_migrations", "rig-provider-fleet": "fleet_migrations"}
# What the upgrade adds to each ledger, as providerSchemasFromV22 has it.
ADDED = {"rig-provider-identity": [
    "20270622000101",
], "rig-provider-fleet": ["20270701000001", "20270701000002"]}
MODULES = {"operator": ("backend/k8s", "./", {}), "user-management": ("backend/services/user-management", "./", {}),
           "fleet-provider": ("backend/fleet", "./provider/cmd/fleet-provider", {}),
           "dc-nats-server": ("backend/broker/dc-nats-server", "./", dict(GOWORK="off", GOFLAGS="-buildvcs=false"))}
# What the target runs. Its console pod has the provider twice: the server and the cluster reader.
WORKLOADS = {"deployment/"+pc.IDENTITY: ["user-management"], "deployment/"+pc.PROVIDER: ["fleet-provider", "fleet-provider", "frontend"],
             "statefulset/"+pc.IDENTITY+"-nats": ["dc-nats-server"], "deployment/"+pc.OBSERVER: ["operator"]}
work = Path(os.environ.get("DC_PROVUP_WORK", ""))
results = []


def say(text):
    print(time.strftime("%H:%M:%S"), text, flush=True)


def check(name, ok, detail=""):
    results.append((name, bool(ok)))
    say(("PASS " if ok else "FAIL ")+name+(" | "+str(detail)[:400] if detail else ""))


def sh(*args, cwd=None, data=None, **env):
    p = sp.run(args, cwd=cwd, input=data, text=True, stdout=sp.PIPE, stderr=sp.PIPE, env={**os.environ, **env})
    if p.returncode:
        raise SystemExit(f"{args[0]} {args[1] if len(args) > 1 else ''} failed: {(p.stdout+p.stderr)[-1500:]}")
    return p.stdout


def fixture(script):
    """Run the provider console rig's shell fixtures against this cluster."""
    return sh("bash", "-euc", f'''say() {{ echo "$*" >&2; }}; fail() {{ say "$1"; exit 1; }}
k() {{ kubectl --kubeconfig "$KUBECONFIG" --context kind-{CLUSTER} "$@"; }}
rig_tmp="$PWD"; source "{ROOT}/hack/lib/provider-console-fixtures.sh"; {script}''')


def free_disk():
    pc.require(shutil.disk_usage("/").free > 60 << 30)


def agrees(source):
    """Exactly our pair, with the recorded migrations and the published console index."""
    block = re.search(r"^var qualifiedProviderPairs = providerPairs\{.*?^\}$", source, re.M | re.S)
    return bool(block and re.findall(r'\{"([^"]+)", "([^"]+)"\}', block[0]) == [(SOURCE, TARGET)]
                and f'Tag: "{SOURCE}"' in block[0] and 'schemas: providerSchemasFromV22,' in block[0]
                and f'provider: "{FLEET_INDEX}"' in block[0])


def added(source):
    """The migrations providerSchemasFromV22 adds: identity's, then fleet's. None without that list."""
    block = re.search(r"^var providerSchemasFromV22 = \[2\]providerUpgradeSchema\{\{added: \[\]string\{([^}]*)\}\}, \{\n"
                      r"\tadded:  \[\]string\{([^}]*)\},\n\tgrants: provider\.RuntimeGrantsV22\(\),\n\}\}$", source, re.M)
    return block and [re.findall(r'"(\d+)"', one) for one in block.groups()]


def migrated(ledger):
    """The ledgers after the migrations of this upgrade."""
    return {db: sorted(ids+ADDED[db]) for db, ids in ledger.items()}


def plant(source):
    """A wrong source index disagrees with the installed Helm revision before the first write."""
    return source.replace(FLEET_INDEX, "sha256:"+"0"*64)


def selftest():
    source = RELEASE.read_text(encoding="utf-8")
    def need(ok, text):
        if not ok:
            raise SystemExit("FAIL selftest: "+text)
    need(agrees(source), f"expected {SOURCE} to {TARGET}, the recorded migrations and the published fleet-provider index")
    for version in (SOURCE, TARGET):
        need(not agrees(source.replace(version, "v2.3.1")), f"a pair without {version} was accepted")
    need(not agrees(source.replace("providerSchemasFromV22,", "other,")), "another schema list was accepted")
    lists, mine = SCHEMAS.read_text(encoding="utf-8"), list(ADDED.values())
    need(added(lists) == mine, f"dcctl expects {added(lists)}, this rig expects {mine}")
    for one in sum(mine, []):
        need(added(lists.replace(f'"{one}"', '"1"')) != mine, f"a list without {one} was accepted")
    need(added(lists.replace("added: []string{", 'added: []string{"1", ')) != mine, "a list with one more migration was accepted")
    need(added("") != mine, "a source without the list was accepted")
    need(source.count(FLEET_INDEX) == 1 and not agrees(plant(source)), "the planted digest was accepted")
    say(f"PASS selftest: {SOURCE} to {TARGET}, {len(sum(mine, []))} migrations as in dcctl; the planted fleet-provider index disagrees")


def build():
    digests = {}
    for repo, (module, package, env) in MODULES.items():
        free_disk()
        ref = sh(str(ROOT/"hack/ko-build.sh"), "--bare", "--tags", TARGET, "--platform", "linux/amd64", package,
                 cwd=ROOT/module, KO_DOCKER_REPO=f"{REGISTRY}/{repo}", **env)
        digests[repo] = pc.digest(ref.strip().split("@")[-1])
    free_disk()
    image = f"{REGISTRY}/frontend:{TARGET}"
    sh("docker", "build", "--network", "host", "-t", image, str(ROOT/"frontend"))
    digests["frontend"] = pc.digest(re.search(r"digest: (sha256:[0-9a-f]{64})", sh("docker", "push", image))[1])
    Path("target.json").write_text(json.dumps(digests))
    cli, dcctl = ROOT/"backend/cli", "github.com/devicechain-io/dcctl"
    sign = [dict(artifact=r, path=r, kind="image") for r in digests]+[dict(artifact="chart", path="charts/devicechain", kind="chart")]
    for r, d in {**digests, "chart": "sha256:"+"1"*64}.items():
        Path(f"refs/ref-{r}").mkdir(parents=True)
        Path(f"refs/ref-{r}/ref.txt").write_text(f"{REGISTRY}/{'charts/devicechain' if r == 'chart' else r}@{d}\n")
    stamp = re.search("DC_RELEASE_MANIFEST=(.*)", sh("go", "run", "./releasemanifest/cmd/releasemanifest", "generate",
        "--release", TARGET, "--registry", REGISTRY, "--sign", json.dumps(sign), "--refs", str(work/"refs"), cwd=cli))[1]
    source = RELEASE
    selftest()
    planted = plant(source.read_text())
    Path("planted.go").write_text(planted)
    Path("overlay.json").write_text(json.dumps(dict(Replace={str(source): str(work/"planted.go")})))
    flags = f"-X {dcctl}/cmd.Version={TARGET[1:]} -X {dcctl}/bootstrap.DefaultImageVersion={TARGET} -X {dcctl}/bootstrap.DefaultReleaseManifest={stamp}"
    for name, extra in (("dcctl-target", []), ("dcctl-planted", ["-overlay", str(work/"overlay.json")])):
        sh("go", "build", *extra, "-o", str(work/name), "-ldflags", flags, ".", cwd=cli, CGO_ENABLED="0")
    sh("go", "build", "-o", str(work/"check"), "./internal/providerrig", cwd=cli, CGO_ENABLED="0")


def up():
    source = Path(os.environ["DC_PROVUP_SOURCE"])
    pc.require(CLUSTER not in sh("kind", "get", "clusters").split())
    pc.require(f"images: {SOURCE}" in re.sub(" +", " ", sh(str(source), "version")))
    work.mkdir(mode=0o700)
    os.chdir(work)
    shutil.copy(source, "dcctl")
    say("target images and dcctl")
    sh("docker", "run", "-d", "--name", REGISTRY_NAME, "-p", f"127.0.0.1:{PORT}:5000", "registry:3.1.2")
    build()
    home()
    say("cluster, with the published dcctl")
    free_disk()
    sh("kind", "create", "cluster", "--name", CLUSTER, "--kubeconfig", os.environ["KUBECONFIG"], "--wait", "180s", "--config", "-", data=f'''
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."{REGISTRY}"]
      endpoint = ["http://{REGISTRY_NAME}:5000"]
nodes:
  - role: control-plane
    labels: {{ingress-ready: "true"}}
    extraPortMappings: [{{containerPort: 443, hostPort: 443, listenAddress: "{EDGE}", protocol: TCP}}]
''')
    sh("docker", "network", "connect", "kind", REGISTRY_NAME)
    sh("./dcctl", "install", "local", "--cluster", CLUSTER, "--compact", "--no-tls=false", "--yes")
    sh("./dcctl", "fleet-manager", "install", "--kube-context", "kind-"+CLUSTER, "--namespace", pc.NS)
    connect()
    pc.k("-n", pc.NS, "rollout", "status", "deployment/"+pc.OBSERVER, "--timeout=300s")
    fixture(f"provider_private_pki {pc.NS}; provider_gateway_manifest {pc.NS} >gateway.yaml")
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=unused", "-keyout", "unused.key", "-out", "ca.crt")
    host = "dc-rdb-rw.dc-system.svc.cluster.local"
    plan = dict(ClusterUID=pc.get("namespace", "kube-system")["metadata"]["uid"], Namespace=pc.NS, Project="a",
                First="alice@provider.test", Managed=[], Issuer="https://"+pc.LOGIN, Client="fleet",
                Callback="https://"+pc.CONSOLE+"/auth/callback/builtin",
                Identity=dict(Host=host, Port=5432, Database="rig-provider-identity"),
                Fleet=dict(Host=host, Port=5432, Database="rig-provider-fleet"))
    Path("clean.json").write_text(json.dumps(plan))
    Path("clean.plan").write_text(sh("./dcctl", *pc.provider, "plan", "--plan", "clean.json"))
    fixture("provider_db_fixture clean "+re.search("Realm ([0-9a-f]{64})", Path("clean.plan").read_text())[1])
    # The database at the node's own address, so that nothing has to listen on this host's port 5432:
    # other jobs on a shared machine publish theirs there.
    pc.k("apply", "-f", "-", data=json.dumps(dict(apiVersion="v1", kind="Service", metadata=dict(name="provup-rdb", namespace="dc-system"),
        spec=dict(selector={"cnpg.io/cluster": "dc-rdb", "cnpg.io/instanceRole": "primary"}, externalIPs=[node()], ports=[dict(port=5432)]))))
    connect()
    pc.gateway()
    pc.enforce()
    finalizer = pc.credentials()
    say("console install")
    pc.dc("install", "initial", *TRUST, "--temporary-file", "temporary", stop=True)
    pc.enroll(False)
    Path("temporary").unlink()
    pc.k("-n", pc.NS, "create", "secret", "generic", "fleet-provider-finalizer", *finalizer)
    pc.dc("finalize", "finalize")
    publish()


def publish():
    # Traefik reports on the issuer's TLS policy only once a route uses it, and dcctl publishes
    # only behind an accepted policy.
    pc.route("early", pc.LOGIN, pc.IDENTITY, 9443, "fleet-issuer", pc.PATHS[0])
    pc.wait_for(pc.policy_accepted)
    pc.k("-n", pc.NS, "delete", "httproute", "early")
    pc.wait_for(lambda: pc.probe(pc.LOGIN, pc.PATHS[0], EDGE)["gatewayMiss"])
    pc.require("Provider sign-in: https://"+pc.CONSOLE in pc.dc("install", "initial", *TRUST))
    pc.sql("""SET search_path=fleet;
      INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid,current_enrollment_uid,connected,enrollment_verified)
        VALUES ('managed','a','one','one',true,true);
      INSERT INTO provider_instances(id,project_id,cluster_id,enrollment_uid,instance_name,instance_uid,generation,observed_at,spec,status)
        VALUES ('kept','a','managed','one','rig','uid',1,now(),'{}','{}');""")
    say(f"up: console {SOURCE} published")


TRUST = ["--builtin-ca", pc.CA, "--console-ca", pc.CA]


def home():
    """Keep dcctl's own files in the work directory."""
    os.environ.setdefault("DOCKER_CONFIG", str(Path.home()/".docker"))
    os.environ["HOME"] = str(work)


def node():
    return sh("docker", "inspect", "-f", "{{.NetworkSettings.Networks.kind.IPAddress}}", CLUSTER+"-control-plane").strip()


def connect():
    """Give the shared collectors their cluster, plan and commands."""
    pc.cluster, context = CLUSTER, "kind-"+CLUSTER
    pc.kubectl = ["kubectl", "--kubeconfig", os.environ["KUBECONFIG"], "--context", context]
    pc.provider = ["fleet-manager", "--kube-context", context, "--namespace", pc.NS, "provider"]
    pc.image, os.environ["playwright_version"] = sh("bash", "-c", f'source "{ROOT}/hack/lib/rig-browser.sh"; echo "$browser_image $playwright_version"').split()
    if Path("clean.json").exists():
        pc.plan = json.loads(Path("clean.json").read_text())
        pc.redial = lambda *_: contextlib.nullcontext()
        pc.private = ["docker", "run", "--rm", "--name", CLUSTER+"-dcctl", "--network", "host", "--user", f"{os.getuid()}:{os.getgid()}",
                      "--add-host", pc.plan["Identity"]["Host"]+":"+node(), "-e", "PGSSLROOTCERT=/work/db-clean/ca.crt",
                      "-e", "KUBECONFIG=/work/kubeconfig", "-e", "HOME=/work", "-v", f"{work}:/work", "-w", "/work", pc.image]


def upgrade(binary):
    """One `provider upgrade` with the same request each time. Returns its exit status and output."""
    p = sp.run([*pc.private, "./"+binary, *pc.provider, "upgrade", "--plan", "clean.json", "--request", "to-v23", "--escrow",
                "provider.escrow", "--passphrase-file", "passphrase", *TRUST], stdout=sp.PIPE, stderr=sp.STDOUT, text=True)
    with open("upgrade.log", "a") as log:
        log.write(f"\n== {binary}: exit {p.returncode}\n{p.stdout}")
    return p.returncode, p.stdout


def reclaim():
    """Free the lock of a run this rig killed, as its message says: name the holder that is gone."""
    lease = pc.get("lease", "dcctl", "dc-k8s-system")
    print(sh("./dcctl-target", "instances", "reclaim", "--kube-context", "kind-"+CLUSTER, data=lease["spec"]["holderIdentity"]+"\n"))


def receipt():
    return json.loads(pc.get("configmap", "fleet-provider-lifecycle")["data"]["receipt.json"])


def state():
    """What the cluster and the databases hold now, whatever dcctl said."""
    images, ready = {}, []
    for name in WORKLOADS:
        obj = json.loads(pc.k("-n", pc.NS, "get", name, "-o", "json"))
        spec, status = obj["spec"], obj["status"]
        images[name] = [c["image"] for k in ("containers", "initContainers") for c in spec["template"]["spec"].get(k, [])]
        ready.append(status.get("readyReplicas") == status.get("updatedReplicas", 1) == status.get("replicas") == 1)
    ledger = {db: pc.sql(f'SELECT id FROM "{"fleet" if "fleet" in db else "user-management"}".{table} ORDER BY id', db).split()
              for db, table in LEDGERS.items()}
    return dict(version=receipt()["Version"], images=images, ready=all(ready), ledger=ledger,
                public=[pc.probe(pc.CONSOLE, "/auth/session", EDGE)["status"], pc.probe(pc.LOGIN, pc.PATHS[0], EDGE)["status"]])


def usage_readable():
    """The new console does not start unless its login may read every usage table."""
    rows = pc.sql("""SELECT c.relname, has_table_privilege('rig-provider-fleet_fleet', c.oid, 'SELECT')
      FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
      WHERE n.nspname='fleet' AND c.relkind='r' AND c.relname LIKE 'provider_usage_%' ORDER BY 1""").split()
    return len(rows) == 4 and all(r.endswith("|t") for r in rows), rows


def judge(exit_status, s, before, target=None):
    """The verdict on an upgrade: the names of what is wrong, none when it is complete."""
    target = target or json.loads(Path("target.json").read_text())
    def expect(repo):
        return f"{REGISTRY}/{repo}:{TARGET}@{target[repo]}"
    bad = [] if exit_status == 0 else ["dcctl exit status"]
    if s["version"] != TARGET:
        bad.append("receipt version")
    for name, repos in WORKLOADS.items():
        # The observer keeps the image it was installed with.
        want = before["images"][name] if name.endswith(pc.OBSERVER) else [expect(r) for r in repos]
        if sorted(s["images"][name]) != sorted(want):
            bad.append("image of "+name)
    if s["ledger"] != migrated(before["ledger"]):
        bad.append("migration ledgers")
    if not s["ready"]:
        bad.append("workloads ready")
    if s["public"] != [204, 200]:
        bad.append("public sign-in address")
    return bad


class Overlap:
    """Watch the identity and console pods during the roll, and ask each of them directly.

    Both serve when the API server's own event order shows an old and a new pod Ready together, and
    the old pod still answered over verified TLS after the new one first did.
    """

    def __init__(self):
        self.pods, self.answers, self.together, self.asking = {}, {}, {}, []
        sh("docker", "cp", pc.CA, CLUSTER+"-control-plane:/provup-ca.crt")
        self.watch = sp.Popen([*pc.kubectl, "-n", pc.NS, "get", "pods", "-w", "-o", "json", "-l",
                               f"{pc.LABEL} in ({pc.IDENTITY},{pc.PROVIDER})"], stdout=sp.PIPE, text=True)
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        decoder, text = json.JSONDecoder(), ""
        for line in self.watch.stdout:
            text += line
            if line.rstrip() != "}":
                continue
            pod, _ = decoder.raw_decode(text)
            text = ""
            self.event(pod)

    def event(self, pod):
        meta, uid = pod["metadata"], pod["metadata"]["uid"]
        main = pod["spec"]["containers"][0]["image"]
        self.pods[uid] = dict(app=meta["labels"][pc.LABEL], new=main.startswith(REGISTRY),
            ready=not meta.get("deletionTimestamp") and any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"].get("conditions", [])))
        for app in (pc.IDENTITY, pc.PROVIDER):
            if {p["new"] for p in self.pods.values() if p["app"] == app and p["ready"]} == {True, False}:
                self.together[app] = True
        if pod["status"].get("phase") == "Running" and pod["status"].get("podIP") and uid not in self.answers:
            self.answers[uid] = []
            threading.Thread(target=self.ask, args=(uid, self.pods[uid], pod["status"]["podIP"]), daemon=True).start()

    def ask(self, uid, pod, address):
        # From the node, as the kubelet does, so that no port-forward has to start first.
        host, path, want = (pc.CONSOLE, "/auth/session", 204) if pod["app"] == pc.PROVIDER else (pc.LOGIN, pc.PATHS[0], 200)
        loop = f"""while :; do c=$(curl -s --max-time 2 --cacert /provup-ca.crt --resolve {host}:9443:{address} -o /dev/null \\
          -w '%{{http_code}}' https://{host}:9443{path}); [ "$c" = {want} ] && date +%s.%N; sleep 0.05; done"""
        self.asking.append(sp.Popen(["docker", "exec", CLUSTER+"-control-plane", "timeout", "900", "bash", "-c", loop], stdout=sp.PIPE, text=True))
        for line in self.asking[-1].stdout:
            self.answers[uid].append(float(line))

    def finish(self):
        for proc in [self.watch, *self.asking]:
            proc.terminate()
        out = {}
        for app in (pc.IDENTITY, pc.PROVIDER):
            old, new = ([t for u, p in self.pods.items() if p["app"] == app and p["new"] == n for t in self.answers.get(u, [])] for n in (False, True))
            out[app] = dict(together=self.together.get(app, False), seconds=round(max(old)-min(new), 2) if old and new else None)
        return out


def overlapped(evidence):
    # The old console leaves within a tenth of a second of the new one being ready, about as long as
    # one question takes. So the console may miss the overlap by one question, never by half a second.
    return all(e["together"] and e["seconds"] is not None and e["seconds"] > (0 if app == pc.IDENTITY else -0.5)
               for app, e in evidence.items())


def sign_in():
    """The account enrolled on v2.2.0 signs in with a browser and reads its project."""
    found = {}
    def flow(_, ask):
        time.sleep(31-time.time() % 30)
        ask(actor="a", subject=pc.plan["First"], password=Path("password").read_text(), code=pc.run("./check", "totp"))
        found.update(ask(actor="a", project="a"))
    pc.browser_tests = flow
    pc.browser(None)
    return found


def run():
    connect()
    before = state()
    pc.require(before["version"] == SOURCE and before["ready"] and before["public"] == [204, 200])
    first = sign_in()
    check(f"P1 the {SOURCE} console works before the upgrade", first["markers"] == ["kept"])

    original = receipt()
    code, said = upgrade("dcctl-planted")
    after = state()
    bad = judge(code, after, before)
    check("N1 a wrong fleet-provider index turns the verdict red", code == 1 and "Helm revision" in said and bool(bad), bad)
    check("N2 and it changed nothing", after == before and receipt() == original, said.strip().splitlines()[-1:])
    check("P2 the source already has the usage grants", usage_readable()[0])
    idle = Overlap()
    time.sleep(5)
    check("N3 with no upgrade running, the overlap check is red", not overlapped(idle.finish()))

    say("the upgrade, killed after the migrations")
    overlap = Overlap()
    killed = threading.Thread(target=lambda: results_of.append(upgrade("dcctl-target")))
    results_of = []
    killed.start()
    def both_done():
        return not killed.is_alive() or ((receipt()["Operation"].get("Upgrade") or {}).get("Migrated") == 2
                                         and any(p["new"] for p in list(overlap.pods.values())))
    pc.wait_for(both_done, 600)
    sp.run(["docker", "kill", "-s", "KILL", CLUSTER+"-dcctl"], stdout=sp.DEVNULL)
    killed.join()
    middle = state()
    check("I0 both databases were recorded as migrated", receipt()["Operation"]["Upgrade"]["Migrated"] == 2)
    check("I1 it was killed part way", results_of[0][0] == 137 and middle["version"] == SOURCE, dict(exit=results_of[0][0], phase=receipt()["Operation"]["Phase"]))
    check("I2 the verdict is red until it is finished", judge(results_of[0][0], middle, before), judge(results_of[0][0], middle, before))
    check("I3 sign-in is closed meanwhile", 204 not in middle["public"] and 200 not in middle["public"], middle["public"])

    since = time.time()
    time.sleep(3)
    late = sum(at > since for u, p in list(overlap.pods.items()) if p["app"] == pc.PROVIDER and not p["new"] for at in overlap.answers[u])
    check("I6 the old console answers on the migrated databases, beside the new identity service", late > 0 and
          middle["ledger"] == migrated(before["ledger"]) and
          middle["images"]["deployment/"+pc.IDENTITY] != before["images"]["deployment/"+pc.IDENTITY], late)
    old_console = middle["images"]["deployment/"+pc.PROVIDER] == before["images"]["deployment/"+pc.PROVIDER]
    readable, rows = usage_readable()
    check("I5 the usage grants are there before a new console pod is", old_console and readable, rows)

    say("the same command again")
    code, said = upgrade("dcctl-target")
    check("I4 the killed run's lock is named, not taken", code == 1 and "dcctl cluster lease unavailable" in said, said.strip().splitlines()[-1:])
    reclaim()
    code, said = upgrade("dcctl-target")
    evidence, after = overlap.finish(), state()
    bad = judge(code, after, before)
    check("U1 the upgrade completed", not bad, bad or said.strip().splitlines()[-1:])
    check("U2 old and new pods served together", overlapped(evidence), evidence)
    code, said = upgrade("dcctl-target")
    check("U3 once more is a no-op", code == 0 and "already completed" in said and state() == after)
    last = sign_in()
    check("U4 the same account signs in and reads the same project", last["markers"] == ["kept"] and last["subject"] == first["subject"])
    failed = [n for n, ok in results if not ok]
    say(f"VERDICT {len(results)-len(failed)} of {len(results)} passed; failed: {failed}")
    sys.exit(bool(failed))


def verdicts():
    """The verdict on images, without a cluster: a correct rollout passes, and each wrong one names its workload."""
    console, observer = "deployment/"+pc.PROVIDER, "deployment/"+pc.OBSERVER
    target = {repo: "sha256:"+repo for repo in {*MODULES, "frontend"}}
    def images(registry, tag):
        def ref(repo):
            return f"{registry}/{repo}:{tag}@{target[repo]}"
        # As the chart renders it, written out here so that WORKLOADS cannot vouch for itself.
        return {"deployment/"+pc.IDENTITY: [ref("user-management")], console: [ref("fleet-provider"), ref("fleet-provider"), ref("frontend")],
                "statefulset/"+pc.IDENTITY+"-nats": [ref("dc-nats-server")], observer: [ref("operator")]}
    before = dict(images=images(PUBLISHED, SOURCE), ledger={db: ["1"] for db in ADDED})
    before["images"][console].pop(1)  # the published source has no reader
    new = images(REGISTRY, TARGET)
    new[observer] = before["images"][observer]
    good = dict(version=TARGET, images=new, ready=True, public=[204, 200],
                ledger=migrated(before["ledger"]))
    check("S1 a correct rollout passes", judge(0, good, before, target) == [], judge(0, good, before, target))
    old, wrong = before["images"][console], new[console]
    for name, workload, planted in [
            ("S2 a reader on the source image", console, [wrong[0], old[0], wrong[2]]),
            ("S3 a missing reader", console, [wrong[0], wrong[2]]),
            ("S4 a console still on the source", console, old),
            ("S5 an observer that moved to the target", observer, images(REGISTRY, TARGET)[observer])]:
        got = judge(0, dict(good, images={**new, workload: planted}), before, target)
        check(name+" is refused", got == ["image of "+workload], got)
    return not all(ok for _, ok in results)


def down():
    sh("kind", "delete", "cluster", "--name", CLUSTER, "--kubeconfig", os.environ["KUBECONFIG"])
    sp.run(["docker", "rm", "-fv", REGISTRY_NAME], stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    sp.run(["docker", "image", "rm", f"{REGISTRY}/frontend:{TARGET}"], stdout=sp.DEVNULL, stderr=sp.DEVNULL)
    shutil.rmtree(work, ignore_errors=True)
    say("down")


if __name__ == "__main__":
    if sys.argv[1:] == ["selftest"]:
        selftest()
        sys.exit(verdicts())
    pc.require(sys.platform == "linux" and work.is_absolute())
    os.umask(0o077)
    os.environ["KUBECONFIG"] = str(work/"kubeconfig")
    command = dict(up=up, run=run, down=down)[sys.argv[1]]
    if command is run:
        os.chdir(work)
        home()
    command()
