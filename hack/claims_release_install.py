# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Verify a release candidate's artifacts and install exactly those on a disposable kind cluster."""

import base64
from contextlib import contextmanager
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import secrets
import socket
import ssl
import subprocess
import sys
import tarfile
import tempfile
import time

HACK = Path(__file__).resolve().parent
ROOT = HACK.parent
REPO = "devicechain-io/devicechain"
REGISTRY = "ghcr.io/devicechain-io"
CANDIDATE = re.compile(r"v2\.0\.0-rc\.(0|[1-9][0-9]*)")
DIGEST = re.compile(r"sha256:[0-9a-f]{64}")
COMMIT = re.compile(r"[0-9a-f]{40}")
CHARTS = {"charts/devicechain": "chart", "charts/devicechain-fleet": "fleet-chart"}
OWNERS = ("device-management", "command-delivery")
RUNNING_IMAGES = {*OWNERS, "user-management", "update-management", "operator", "frontend",
                  "dc-nats-server", "lwm2m-ingest", "sparkplug-ingest"}
# The event store runs this one. It is published apart from the releases, so none signs it.
STORE_IMAGE = f"{REGISTRY}/postgresql-timescaledb"
REQUIRED_IMAGES = RUNNING_IMAGES | {"dc-broker-admin"}
TENANTS = ("claims-east", "claims-west")


def require(condition, message):
    if not condition:
        raise ValueError(message)


def run(*command, env=None, data=None, timeout=900):
    result = subprocess.run(command, cwd=ROOT, env=env, input=data, stdout=subprocess.PIPE,
                            timeout=timeout, check=True)
    return result.stdout


def write_json(path, value):
    path.write_text(json.dumps(value, indent=2) + "\n", encoding="utf-8")


def digest(raw):
    return "sha256:" + hashlib.sha256(raw).hexdigest()


def gh_api(path):
    return json.loads(run("gh", "api", f"repos/{REPO}/{path}", timeout=60))


def tag_commit(tag):
    ref = gh_api(f"git/ref/tags/{tag}")
    require(ref["ref"] == f"refs/tags/{tag}", "GitHub did not resolve the exact tag")
    obj = ref["object"]
    for _ in range(8):
        require(COMMIT.fullmatch(obj["sha"]), "invalid tag object digest")
        if obj["type"] == "commit":
            return obj["sha"]
        require(obj["type"] == "tag", "tag does not point to a commit")
        obj = gh_api(f"git/tags/{obj['sha']}")["object"]
    raise ValueError("tag did not peel to a commit")


def artifact_refs(lines, *, verified=False):
    refs = {}
    for line in lines.splitlines():
        line = line.strip().removeprefix("oci://")
        if verified and not line.startswith(f"{REGISTRY}/"):
            continue
        match = re.fullmatch(rf"{re.escape(REGISTRY)}/([a-z0-9/-]+)@(sha256:[0-9a-f]{{64}})", line)
        require(match, "invalid artifact digest reference")
        name, sha = match.groups()
        require(name not in refs, f"duplicate release artifact {name}")
        refs[name] = sha
    require(REQUIRED_IMAGES | CHARTS.keys() <= refs.keys(), "missing required release artifacts")
    return refs


def verify_refs(tag, commit, evidence, expected):
    wanted = artifact_refs(expected.read_text(encoding="utf-8"))
    output = run("bash", HACK / "verify-release-signatures.sh", tag, "--source-digest", commit,
                 "--expect-refs", expected, timeout=3600).decode()
    (evidence / f"{tag}-signatures.txt").write_text(output, encoding="utf-8")
    refs = artifact_refs(output, verified=True)
    require(refs == wanted, "candidate artifacts differ from the release handoff")
    return refs


def verify_cli(tag, commit, archive, expected, directory, bundle):
    raw = archive.read_bytes()
    require(DIGEST.fullmatch(expected) and digest(raw) == expected, f"{tag} CLI checksum mismatch")
    run("gh", "attestation", "verify", archive, "--repo", REPO, "--signer-workflow",
        f"{REPO}/.github/workflows/release.yml", "--source-ref", f"refs/tags/{tag}",
        "--source-digest", commit, "--bundle", bundle)
    with tarfile.open(fileobj=io.BytesIO(raw), mode="r:gz") as tar:
        members = [member for member in tar if member.name == "dcctl"]
        require(len(members) == 1 and members[0].isfile() and members[0].size > 0,
                f"{tag} archive must contain one regular dcctl")
        with tar.extractfile(members[0]) as binary:
            cli = directory / "dcctl"
            cli.write_bytes(binary.read())
    cli.chmod(0o700)
    return cli


def published_templates(repository, ref):
    repo = f"{REGISTRY}/{repository}"
    raw = run("oras", "manifest", "fetch", "--output", "-", f"{repo}@{ref}")
    require(digest(raw) == ref, f"{repository}: wrong OCI manifest")
    (layer,) = [item["digest"] for item in json.loads(raw)["layers"]
                if item["mediaType"] == "application/vnd.cncf.helm.chart.content.v1.tar+gzip"]
    require(DIGEST.fullmatch(layer), f"{repository}: Helm layer has no digest")
    package = run("oras", "blob", "fetch", "--output", "-", f"{repo}@{layer}")
    require(digest(package) == layer, f"{repository}: wrong Helm layer")
    chart = repository.rsplit("/", 1)[1]
    prefixes = (f"{chart}/templates/", f"{chart}/crds/")
    with tarfile.open(fileobj=io.BytesIO(package), mode="r:gz") as tar:
        templates = {member.name.removeprefix(chart + "/"): digest(tar.extractfile(member).read())
                     for member in tar if member.isfile() and member.name.startswith(prefixes)}
    require(templates, f"{repository}: no chart templates")
    return templates


def installed_templates(secret):
    release = base64.b64decode(base64.b64decode(secret["data"]["release"]))
    chart = json.loads(gzip.decompress(release))["chart"]
    files = chart["templates"] + [row for row in (chart.get("files") or []) if row["name"].startswith("crds/")]
    return {row["name"]: digest(base64.b64decode(row["data"])) for row in files}


def release_manifest(tag, refs):
    artifacts = []
    indexes = {}
    for name, sha in refs.items():
        chart = name in CHARTS
        item = {"name": CHARTS.get(name, name), "kind": "chart" if chart else "image",
                "repository": name, "digest": sha}
        if not chart:
            raw = run("oras", "manifest", "fetch", "--output", "-", f"{REGISTRY}/{name}@{sha}")
            require(digest(raw) == sha, f"{name} index bytes differ from the verified digest")
            children = {}
            for descriptor in json.loads(raw)["manifests"]:
                platform = descriptor["platform"]
                child = descriptor["digest"]
                key = f"{platform['os']}/{platform['architecture']}"
                if platform.get("variant"):
                    key += f"/{platform['variant']}"
                require(key not in children and DIGEST.fullmatch(child), f"{name}: invalid image child")
                children[key] = child
            require(children, f"{name}: no image index children")
            indexes[name] = children
            item["index"] = base64.b64encode(raw).decode("ascii")
        artifacts.append(item)
    manifest = {"schema": 2, "release": tag, "registry": REGISTRY,
                "artifacts": sorted(artifacts, key=lambda a: a["name"])}
    return digest(json.dumps(manifest, separators=(",", ":")).encode()), indexes


def cli_stamp(output, tag, commit, manifest):
    lines = output.splitlines()
    require(lines and lines[0].split() == ["dcctl", tag[1:]], f"wrong dcctl version for {tag}")
    for label, value, exact in (("images:", tag, True), ("commit:", commit[:12], True),
                                ("manifest:", manifest, False)):
        matches = [line.split()[1:] for line in lines if line.strip().startswith(label)]
        require(len(matches) == 1 and matches[0][:1] == [value] and (not exact or matches[0] == [value]),
                f"{tag} dcctl {label} stamp disagrees with the verified artifacts")


def platform_digest(pod, spec, status, refs, indexes, platform, tag):
    image = spec["image"]
    repository, sep, declared = image.partition("@")
    name = repository.split(":")[0].removeprefix(REGISTRY + "/")
    require(sep and name in indexes and declared == refs[name]
            and repository in (f"{REGISTRY}/{name}", f"{REGISTRY}/{name}:{tag}"),
            f"{pod}/{spec['name']} does not declare a verified image index")
    image_id = status.get("imageID", "").split("://")[-1]
    running_repo, _, running = image_id.rpartition("@")
    require(running_repo in (f"{REGISTRY}/{name}", f"{REGISTRY}/{name}:{tag}")
            and running in {refs[name], indexes[name].get(platform)}
            and DIGEST.fullmatch(running) and status["state"].get("running") is not None,
            f"{pod}/{spec['name']} did not report its verified running digest")
    return {"container": spec["name"], "image": image, "imageID": image_id}


def rollout_evidence(pods, nodes, refs, indexes, tag):
    inventory = []
    seen = set()
    for pod in pods:
        spec, meta = pod["spec"], pod["metadata"]
        if pod["status"]["phase"] in ("Succeeded", "Failed"):
            continue
        area = meta.get("labels", {}).get("devicechain.io/functional-area")
        containers = [c for c in spec["containers"] if c["image"].startswith(REGISTRY + "/")
                      and (area or re.split("[:@]", c["image"])[0] != STORE_IMAGE)]
        if area:
            require(any(c["name"] == area for c in containers), f"{meta['name']} has no release area image")
        if not containers:
            continue
        require(not meta.get("deletionTimestamp") and spec["nodeName"] in nodes
                and any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"]["conditions"]),
                f"{meta['name']} still rolling")
        statuses = {c["name"]: c for c in pod["status"]["containerStatuses"]}
        records = [platform_digest(meta["name"], c, statuses[c["name"]], refs, indexes,
                                   nodes[spec["nodeName"]], tag) for c in containers]
        seen.update(c["image"].split("@")[0].split(":")[0].removeprefix(REGISTRY + "/")
                    for c in containers)
        inventory.append({"pod": meta["name"], "uid": meta["uid"], "namespace": meta["namespace"],
                          "area": area, "images": records})
    require(RUNNING_IMAGES <= seen, f"running release images missing: {sorted(RUNNING_IMAGES - seen)}")
    return inventory


def check_catalogue(catalogue, tag, manifest, refs, indexes, running_areas):
    require(catalogue["schema"] == 1 and catalogue["release"] == tag
            and catalogue["manifestDigest"] == manifest and catalogue["registry"] == REGISTRY,
            "projected release catalogue does not identify the candidate")
    names = set()
    for image in catalogue["images"]:
        name = image["name"]
        children = image["children"]
        require(name not in names and image["repository"] == name and name in indexes
                and image["digest"] == refs[name] and len(children) == len(indexes[name])
                and {c["platform"]: c["digest"] for c in children} == indexes[name],
                f"unverified projected image {name}")
        names.add(name)
    # The console carries an area label but is no service: dcctl never clears it by digest.
    require((set(running_areas) | set(OWNERS)) - {"frontend"} <= names, "projected catalogue is missing a running area")


def qualify(tag, commit, archive, sha, bundle, refs_file, apiprobe, evidence, probe):
    """Verify the candidate, install it fresh, seed two tenants, run probe(cluster, state, password), clean up.

    Returns the verified artifacts. Any failure raises, after the cluster is gone."""
    require(CANDIDATE.fullmatch(tag), "candidate must be an exact v2.0.0-rc.N tag")
    require(sys.platform == "linux" and os.uname().machine == "x86_64",
            "live qualification uses the linux/amd64 release handoff")
    require(apiprobe.is_file() and os.access(apiprobe, os.X_OK), f"missing executable {apiprobe}")
    evidence.mkdir(mode=0o700)
    with tempfile.TemporaryDirectory(prefix="claims-") as tmp:
        state = Path(tmp)
        env = {**os.environ, "KUBECONFIG": str(state / "kubeconfig")}
        for key in ("GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "DC_ADMIN_PASSWORD"):
            env.pop(key, None)
        require(tag_commit(tag) == commit, "candidate tag moved")
        refs = verify_refs(tag, commit, evidence, refs_file)
        cli = verify_cli(tag, commit, archive, sha, state, bundle)
        manifest, indexes = release_manifest(tag, refs)
        cli_stamp(run(cli, "version", env=env).decode(), tag, commit, manifest)
        name = f"claims-{secrets.token_hex(6)}"
        cluster = Cluster(env, f"kind-{name}", name)

        def exists():
            return name in run("kind", "get", "clusters", env=env).decode().splitlines()

        require(not exists(), "disposable cluster name already exists")
        installed = False
        try:
            install(cli, tag, cluster, state)
            installed = True
            cluster.charts(tag, refs, evidence)
            inventory = cluster.images(tag, refs, indexes, evidence)
            cluster.catalogue(tag, refs, indexes, manifest, inventory, evidence)
            cluster.owners_answer()
            probe(cluster, state, seed_tenants(apiprobe, state, cluster))
        finally:
            try:
                if installed:
                    run(cli, "destroy", "local", name, "--kube-context", cluster.context, "--yes", env=env)
            finally:
                run("kind", "delete", "cluster", "--name", name, env=env)
                require(not exists(), "disposable cluster survived cleanup")
    return {"tag": tag, "commit": commit, "archive": sha, "manifest": manifest, "refs": refs}


class Cluster:
    def __init__(self, env, context, instance):
        self.env = env
        self.context = context
        self.instance = instance
        self.namespace = f"dci-{instance}"

    def k(self, *args, namespace=None):
        return run("kubectl", "--context", self.context, "-n", namespace or self.namespace, *args, env=self.env)

    def obj(self, *args, namespace=None):
        return json.loads(self.k(*args, "-o", "json", namespace=namespace))

    def charts(self, tag, refs, evidence):
        receipts = {}
        for repo, name, namespace in (
                ("charts/devicechain", f"dc-{self.instance}", "default"),
                ("charts/devicechain-fleet", "devicechain-fleet", "dc-fleet")):
            listing = self.obj("get", "secrets", "-l", f"owner=helm,name={name},status=deployed",
                               namespace=namespace)["items"]
            require(len(listing) == 1, f"{name} has no unique deployed Helm release")
            expected = published_templates(repo, refs[repo])
            require(installed_templates(listing[0]) == expected, f"{name} differs from the verified chart")
            receipts[name] = {"reference": f"{REGISTRY}/{repo}@{refs[repo]}", "templates": expected}
        write_json(evidence / f"{tag}-charts.json", receipts)

    def images(self, tag, refs, indexes, evidence):
        nodes = {n["metadata"]["name"]: n["status"]["nodeInfo"]["operatingSystem"] + "/"
                 + n["status"]["nodeInfo"]["architecture"] for n in self.obj("get", "nodes")["items"]}
        pods = self.obj("get", "pods", "--all-namespaces")["items"]
        inventory = rollout_evidence(pods, nodes, refs, indexes, tag)
        write_json(evidence / f"{tag}-pods.json", inventory)
        # Helm removes the successful broker-admin Job. Read its pinned hook
        # image from the deployed release instead of requiring a running Job.
        hooks = run("helm", "get", "hooks", f"dc-{self.instance}", "--namespace", "default",
                    "--kube-context", self.context, env=self.env).decode()
        admin = f"{REGISTRY}/dc-broker-admin"
        pin = refs["dc-broker-admin"]
        images = [line.partition(":")[2].strip().strip('"')
                  for line in hooks.splitlines() if line.strip().startswith("image:")]
        broker_images = [image for image in images if image.startswith(admin)]
        require(broker_images and all(image in {f"{admin}@{pin}", f"{admin}:{tag}@{pin}"}
                                      for image in broker_images), "broker-admin hook did not use the verified pin")
        write_json(evidence / f"{tag}-hooks.json", broker_images)
        return inventory

    def catalogue(self, tag, refs, indexes, manifest, inventory, evidence):
        coordinators = [p for p in inventory if p["area"] == "user-management"]
        require(coordinators, "no user-management pod with a verified image")
        areas = {p["area"] for p in inventory if p["area"]}
        projections = []
        for pod in coordinators:
            spec = self.obj("get", "pod", pod["pod"])["spec"]
            projected = [src["configMap"]["name"]
                         for vol in spec["volumes"]
                         for src in vol.get("projected", {}).get("sources", [])
                         if any(i["key"] == "release.json" and i["path"] == "release.json"
                                for i in src.get("configMap", {}).get("items", []))
                         and any(c["name"] == "user-management"
                                 and any(m["name"] == vol["name"] and m.get("readOnly") is True
                                         for m in c.get("volumeMounts", []))
                                 for c in spec["containers"])]
            require(len(projected) == 1, f"{pod['pod']}: no unique read-only catalogue projection")
            cm = self.obj("get", "configmap", projected[0])
            require(cm.get("immutable") is True, "release catalogue ConfigMap is mutable")
            catalogue = json.loads(cm["data"]["release.json"])
            check_catalogue(catalogue, tag, manifest, refs, indexes, areas)
            projections.append({"pod": pod["pod"], "uid": pod["uid"], "configMap": projected[0],
                                "catalogue": catalogue})
        write_json(evidence / "catalogue.json", projections)

    def owners_answer(self, seconds=300):
        """Wait until each owner pod serves its port. It asks for its certificate 30 s after it starts, and again
        every 30 s, so bootstrap can end first. Until then, a new tenant and a route request are refused."""
        end = time.monotonic() + seconds
        for area in OWNERS:
            pods = self.obj("get", "pods", "-l", f"devicechain.io/functional-area={area}")["items"]
            require(pods, f"no {area} pod")
            for pod in pods:
                name = pod["metadata"]["name"]
                while not self.has_certificate(name):
                    require(time.monotonic() < end, f"{name} did not get its owner certificate")
                    time.sleep(2)

    def has_certificate(self, pod):
        context = ssl.create_default_context()
        context.check_hostname, context.verify_mode = False, ssl.CERT_NONE  # only whether it has one
        with self.forward(f"pod/{pod}", 8445) as port:
            try:
                with context.wrap_socket(socket.create_connection(("127.0.0.1", port), 10)):
                    return True
            except OSError:
                return False

    def postgres(self):
        slices = self.obj("get", "endpointslices", "-l", "kubernetes.io/service-name=dc-postgresql",
                          namespace="dc-system")
        pods = {e["targetRef"]["name"] for item in slices["items"] for e in item["endpoints"]
                if e.get("conditions", {}).get("ready") is not False and e.get("targetRef")}
        require(len(pods) == 1, "expected a single ready compact PostgreSQL primary")
        return pods.pop()

    def sql(self, pod, database, statement):
        return self.k("exec", pod, "-c", "postgres", "--", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres",
                      "-d", database, "-c", statement, namespace="dc-system").decode().strip()

    def databases(self, pod):
        tables = dict(zip((*OWNERS, "user-management"),
                          ("entity_attributes", "command_control_verdicts", "iam_control_activation_events")))
        dbs = self.sql(pod, "postgres", "SELECT datname FROM pg_database WHERE NOT datistemplate").splitlines()
        found = {}
        for area, table in tables.items():
            matches = [db for db in dbs if self.sql(pod, db,
                       f"""SELECT to_regclass('"{area}".{table}') IS NOT NULL""") == "t"]
            require(len(matches) == 1, f"expected a unique database containing {area}.{table}")
            found[area] = matches[0]
        return found

    @contextmanager
    def forward(self, target, port, namespace=None):
        """Yield the local port that reaches target's port."""
        with tempfile.TemporaryFile() as log:
            proc = subprocess.Popen(("kubectl", "--context", self.context, "-n", namespace or self.namespace,
                                     "port-forward", "--address=127.0.0.1", target, f":{port}"),
                                    stdout=log, stderr=subprocess.STDOUT, env=self.env)
            try:
                deadline = time.monotonic() + 30
                while True:
                    require(proc.poll() is None and time.monotonic() < deadline, f"no port-forward to {target}")
                    log.seek(0)
                    if match := re.search(rb"Forwarding from 127\.0\.0\.1:(\d+)", log.read()):
                        break
                    time.sleep(.15)
                yield int(match[1])
            finally:
                proc.terminate()
                proc.wait(timeout=15)


def seed_tenants(apiprobe, state, cluster):
    """Seed both tenants as apiprobe seeds one, and return the superuser password."""
    secret = cluster.obj("get", "secret", f"{cluster.namespace}-superuser")["data"]["password"]
    password = base64.b64decode(secret).decode().strip()
    require(password, "the instance has no superuser password")
    with cluster.forward("svc/traefik", 80, "traefik") as port:
        for tenant in TENANTS:
            receipt = state / f"{tenant}.json"
            run(apiprobe, "seed", "--instance", cluster.instance, "--receipt", receipt, "--tenant", tenant,
                "--server", f"localhost:{port}", "--scheme", "http", "--deployed-areas",
                # Every area of the default profile that apiprobe writes to.
                "command-delivery,dashboard-management,device-management,notification-management,"
                "update-management,user-management",
                env={**cluster.env, "DC_ADMIN_PASSWORD": password})
            require(json.loads(receipt.read_bytes())["tenant"] == tenant, "wrong tenant seed receipt")
    return password


def install(cli, tag, cluster, state):
    config = state / "kind.yaml"
    config.write_text(
        'apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\nnodes:\n- role: control-plane\n'
        '  kubeadmConfigPatches:\n  - |\n    kind: InitConfiguration\n    nodeRegistration:\n'
        '      kubeletExtraArgs:\n        node-labels: "ingress-ready=true"\n', encoding="utf-8")
    name, env = cluster.instance, cluster.env
    run("kind", "create", "cluster", "--name", name, "--config", config, "--wait", "180s",
        "--kubeconfig", env["KUBECONFIG"], env=env)
    # Readiness judges the running writers against the census, so the instance starts with it.
    census = state / "census.json"
    write_json(census, {"claimReadinessCensus": {"enabled": True}})
    target = ("--cluster", name, "--yes")
    run(cli, "install", "local", *target, "--compact", "--version", tag, env=env, timeout=1800)
    run(cli, "fleet-manager", "install", "--kube-context", cluster.context, env=env)
    run(cli, "bootstrap", "local", name, *target, "--host", "localhost", "--no-escrow", "--version", tag,
        "--object-store", "filesystem", "--enable-area", "lwm2m-ingest", "--enable-area", "sparkplug-ingest",
        "--values", census, env=env, timeout=1800)
