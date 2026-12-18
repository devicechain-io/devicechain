#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Run the claims qualification against release workflow artifacts."""

import argparse
import base64
from contextlib import contextmanager
from functools import partial
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

sys.dont_write_bytecode = True
HACK = Path(__file__).resolve().parent
# -I drops the script directory from sys.path, so name the sibling module's home.
sys.path.insert(0, str(HACK))
import claim_fault_fixtures as faults  # noqa: E402
ROOT = HACK.parent
REPO = "devicechain-io/devicechain"
REGISTRY = "ghcr.io/devicechain-io"
BRIDGE = re.compile(r"v1\.18\.(0|[1-9][0-9]*)")
CANDIDATE = re.compile(r"v2\.0\.0-rc\.(0|[1-9][0-9]*)")
DIGEST = re.compile(r"sha256:[0-9a-f]{64}")
COMMIT = re.compile(r"[0-9a-f]{40}")
CHARTS = {"charts/devicechain": "chart", "charts/devicechain-fleet": "fleet-chart"}
OWNERS = ("device-management", "command-delivery")
RUNNING_IMAGES = {*OWNERS, "user-management", "update-management", "operator", "frontend",
                  "dc-nats-server", "lwm2m-ingest", "sparkplug-ingest", "device-state", "outbound-connectors"}
REQUIRED_IMAGES = RUNNING_IMAGES | {"dc-broker-admin"}
TENANTS = ("claims-east", "claims-west")
ADAPTER = HACK / "claim-product-adapter.py"
SCOPE = ["config.set", "commands"]


def bash_executable():
    configured = os.getenv("CLAIM_BASH")
    if configured:
        return configured
    git = shutil.which("git")
    if os.name == "nt" and git:
        for parent in Path(git).resolve().parents:
            bash = parent / "usr" / "bin" / "bash.exe"
            if bash.is_file():
                return str(bash)
    return "bash"


def executable_adapter(state):
    # New files in Windows checkouts can lose their executable bit. Keep
    # the launcher private and pin both the interpreter and the driver.
    path = state / "driver"
    path.write_text('#!/bin/sh\nexec ' + shlex.join([sys.executable, "-I", str(ADAPTER)]) + ' "$@"\n',
                    encoding="utf-8")
    path.chmod(0o700)
    return path


def candidate_verdict(args, stages, required, strict):
    verdict = stage_verdict(set(required).union(MIGRATIONS), stages, strict)
    def read(name):
        return json.loads((args.evidence / name).read_bytes())
    release = read(args.candidate + "-artifacts.json")
    require(release["tag"] == args.candidate and release["archive"] == args.archive_digest
            and COMMIT.fullmatch(release["commit"]) and DIGEST.fullmatch(release["manifest"]),
            "candidate identity drift")
    capability = read("capability.json")
    require(capability.get("enforced") is True and capability == dict(candidate=args.candidate, enforced=True, tenant=TENANTS[0], peer=TENANTS[1]),
            "candidate enforcement switch is closed or unverified")
    activation = read("activation.json")
    require((activation["tenant"], activation["peer"]) == TENANTS and faults.judge_effects(activation),
            "candidate effect evidence missing")
    run(bash_executable(), "hack/claim-activation-rig.sh", "judge-activation", data=json.dumps(activation).encode())
    if stages.get("live-controls") == "passed":
        controls = (args.evidence / "live-controls.jsonl").read_text(encoding="utf-8").splitlines()
        require(len(controls) == len(faults.CONTROLS), "incomplete live controls")
        for name, line in zip(faults.CONTROLS, controls):
            row = json.loads(line)
            samples = [row[k] for k in ("before", "planted", "after")]
            require(row["control"] == name and all(r["control"] == name for r in samples),
                    f"{name}: wrong control")
            faults.check_control(name, *samples)
    return dict(bridge=args.bridge, candidate=args.candidate, commit=release["commit"],
                manifest=release["manifest"], archive=release["archive"], scope=SCOPE,
                enforced=capability["enforced"], **verdict)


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


def published_bridge(tag, api):
    require(BRIDGE.fullmatch(tag), "bridge must be an exact stable v1.18.x tag")
    release = api(f"releases/tags/{tag}")
    require(release.get("tag_name") == tag and release.get("draft") is False
            and release.get("prerelease") is False and isinstance(release.get("published_at"), str)
            and release["published_at"], f"{tag} is not a published stable bridge")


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


def verify_refs(tag, commit, evidence, expected=None):
    wanted = artifact_refs(expected.read_text(encoding="utf-8")) if expected is not None else None
    args = ("--expect-refs", expected) if wanted is not None else ()
    output = run("bash", HACK / "verify-release-signatures.sh", tag, "--source-digest", commit,
                 *args, timeout=3600).decode()
    (evidence / f"{tag}-signatures.txt").write_text(output, encoding="utf-8")
    refs = artifact_refs(output, verified=True)
    if wanted is not None:
        require(refs == wanted,
                "candidate artifacts differ from the release handoff")
    return refs


def verify_cli(tag, commit, archive, expected, directory, bundle=None):
    raw = archive.read_bytes()
    require(DIGEST.fullmatch(expected) and digest(raw) == expected, f"{tag} CLI checksum mismatch")
    args = ("--bundle", bundle) if bundle is not None else ()
    run("gh", "attestation", "verify", archive, "--repo", REPO, "--signer-workflow",
        f"{REPO}/.github/workflows/release.yml", "--source-ref", f"refs/tags/{tag}",
        "--source-digest", commit, *args)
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


def archive_name(tag):
    return f"dcctl_{tag[1:]}_linux_amd64.tar.gz"


def bridge_archive(tag, directory):
    archive = archive_name(tag)
    run("gh", "release", "download", tag, "--repo", REPO, "--dir", directory,
        "--pattern", archive, "--pattern", "checksums.txt")
    lines = (directory / "checksums.txt").read_text(encoding="utf-8").splitlines()
    matches = [parts[0] for line in lines if len(parts := line.split()) == 2
               and parts[1].removeprefix("*") == archive]
    require(len(matches) == 1, f"published checksums must name {archive} exactly once")
    return directory / archive, f"sha256:{matches[0]}"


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
        containers = [c for c in spec["containers"] if c["image"].startswith(REGISTRY + "/")]
        area = meta.get("labels", {}).get("devicechain.io/functional-area")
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
    require(set(running_areas) | set(OWNERS) <= names, "projected catalogue is missing a running area")


def stage_verdict(required, stages, required_all):
    missing = [name for name in required if stages.get(name) != "passed"]
    if required_all and missing:
        raise ValueError(f"required stages never passed: {', '.join(missing)}")
    return {"status": "incomplete" if missing else "passed", "stages": stages}


MIGRATIONS = ("pg16-verify-replay", "pg17-verify-replay")
REPLAYED = re.compile(rb"^replay +[1-9][0-9]* migration\(s\) replay cleanly across [1-9][0-9]* area\(s\); "
                      rb"[0-9]+ known-bad confirmed still bad; 0 failing\r?$", re.M)


REQUIRED = ("selftest", "artifacts", "install", "seed", "shadow", "roll", "catalogue", "activation",
            "live-controls", "cleanup", *MIGRATIONS)


def verify_migrations(evidence, stages, env):
    # The full verify plan includes both replay partitions. Use the same
    # pinned PG16 image and PG17 operand build as CI.
    clean = {k: v for k, v in env.items() if not k.startswith("MDIFF_")}
    for name in MIGRATIONS:
        settings = dict(clean, MDIFF_CONTAINER="dc-mdiff-" + secrets.token_hex(6), DC_IT_PGHOST="127.0.0.1")
        if name.startswith("pg17"):
            image = "operand:claims-" + secrets.token_hex(6)
            run("bash", "deploy/images/timescaledb/build.sh", image, env=settings, timeout=1800)
            settings.update(MDIFF_IMAGE=image, MDIFF_LAUNCH="operand")
        try:
            log = run("bash", HACK / "migration-diff.sh", "verify", env=settings, timeout=3600)
            (evidence / (name + ".log")).write_bytes(log)
            # The harness reports its container cleanup after Done, so match the line.
            require(len(REPLAYED.findall(log)) == 2 and log.splitlines().count(b"==> Done.") == 1,
                    name + " missing replay verdicts")
            stages[name] = "passed"
        finally:
            if "MDIFF_IMAGE" in settings:
                run("docker", "image", "rm", settings["MDIFF_IMAGE"], env=settings)


def qualification(args):
    published_bridge(args.bridge, gh_api)
    require(CANDIDATE.fullmatch(args.candidate), "candidate must be an exact v2.0.0-rc.N tag")
    require(sys.platform == "linux" and os.uname().machine == "x86_64",
            "live qualification uses the linux/amd64 release handoff")
    require_all = os.getenv("DC_CLAIMS_RIG_REQUIRE_ALL", "1")
    require(require_all in ("0", "1"), "DC_CLAIMS_RIG_REQUIRE_ALL must be 0 or 1")
    require(not args.skip or require_all == "0", "a mandatory qualification cannot skip stages")
    require(args.apiprobe.is_file() and os.access(args.apiprobe, os.X_OK), "missing executable apiprobe")
    args.evidence.mkdir(mode=0o700)
    stages = dict.fromkeys(args.skip, "skipped")
    print(run(sys.executable, HACK / "claim-bridge-selftest.py").decode(), end="")
    run(sys.executable, "-I", ADAPTER, "selftest")
    stages["selftest"] = "passed"
    with tempfile.TemporaryDirectory(prefix="claims-") as tmp:
        state = Path(tmp)
        args.driver = executable_adapter(state)
        env = {key: value for key, value in os.environ.items() if not key.startswith("CLAIM_")}
        env["KUBECONFIG"] = str(state / "kubeconfig")
        for key in ("GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "DC_ADMIN_PASSWORD"):
            env.pop(key, None)
        cli = {}
        releases = {}
        for tag in (args.bridge, args.candidate):
            directory = state / tag
            directory.mkdir()
            commit = tag_commit(tag)
            if tag == args.bridge:
                archive, sha = bridge_archive(tag, directory)
                refs = verify_refs(tag, commit, args.evidence)
                bundle = None
            else:
                require(run("git", "rev-parse", "HEAD").decode().strip() == commit,
                        "migration verification requires the candidate checkout")
                archive, sha, bundle = args.archive, args.archive_digest, args.bundle
                refs = verify_refs(tag, commit, args.evidence, args.refs)
            if tag == args.bridge:
                schemas = bridge_schemas(state, commit)
            binary = verify_cli(tag, commit, archive, sha, directory, bundle)
            manifest, indexes = release_manifest(tag, refs)
            cli_stamp(run(binary, "version", env=env).decode(), tag, commit, manifest)
            releases[tag] = (refs, indexes, manifest)
            cli[tag] = binary
            write_json(args.evidence / f"{tag}-artifacts.json",
                       {"tag": tag, "commit": commit, "archive": sha, "manifest": manifest, "refs": refs})
        stages["artifacts"] = "passed"
        cluster = f"claims-{secrets.token_hex(6)}"
        context = f"kind-{cluster}"
        require(cluster not in run("kind", "get", "clusters", env=env).decode().splitlines(),
                "disposable cluster name already exists")
        try:
            configure_and_run(args, stages, state, env, cluster, context, cli, releases, schemas)
        finally:
            try:
                if stages.get("install") == "passed":
                    destroy = cli[args.candidate] if stages.get("roll") == "passed" else cli[args.bridge]
                    run(destroy, "destroy", "local", cluster, "--kube-context", context, "--yes",
                        env=env, timeout=900)
            finally:
                run("kind", "delete", "cluster", "--name", cluster, env=env)
            stages["cleanup"] = "passed"
    verify_migrations(args.evidence, stages, env)
    verdict = candidate_verdict(args, stages, REQUIRED, require_all == "1")
    write_json(args.evidence / "verdict.json", verdict)
    print(f"Claims qualification {verdict['status']}. Evidence in {args.evidence}")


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

    def postgres(self):
        slices = self.obj("get", "endpointslices", "-l", "kubernetes.io/service-name=dc-postgresql",
                          namespace="dc-system")
        pods = {e["targetRef"]["name"] for item in slices["items"] for e in item["endpoints"]
                if e.get("conditions", {}).get("ready") is not False and e.get("targetRef")}
        require(len(pods) == 1, "expected a single ready compact PostgreSQL primary")
        return pods.pop()

    def sql(self, pod, database, statement):
        return self.k("exec", pod, "--", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres",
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
    def plant_guard(self, pod, database, statement, restore):
        try:
            self.sql(pod, database, statement)
            yield
        finally:
            self.sql(pod, database, restore)

    def guard_catalog(self, pod, dbs):
        guards = {}
        for area in OWNERS:
            rows = json.loads(self.sql(pod, dbs[area], f"""
                SELECT coalesce(json_agg(json_build_object(
                    'table', c.relname, 'trigger', t.tgname, 'enabled', t.tgenabled,
                    'events', t.tgtype, 'triggerDefinition', pg_get_triggerdef(t.oid),
                    'function', p.proname, 'source', p.prosrc, 'definer', p.prosecdef,
                    'functionDefinition', pg_get_functiondef(p.oid)) ORDER BY t.tgname), '[]')
                FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
                JOIN pg_proc p ON p.oid=t.tgfoid JOIN pg_namespace n ON n.oid=c.relnamespace
                WHERE n.nspname='{area}' AND t.tgname IN ('dc_enforce_control_write',
                    'dc_enforce_dispatch_control', 'dc_enforce_dispatch_control_v2',
                    'dc_lock_dispatch_coverage')"""))
            required = {"dc_enforce_control_write"} if area == OWNERS[0] else {
                "dc_enforce_dispatch_control", "dc_enforce_dispatch_control_v2", "dc_lock_dispatch_coverage"}
            require(len(rows) == len(required) and {row["trigger"] for row in rows} == required,
                    f"incomplete released guard catalogue for {area}")
            for row in rows:
                row["sourceDigest"] = digest(row["source"].encode())
            guards[area] = rows
        return guards


def bridge_schemas(state, commit):
    # apiprobe plans against the bridge's served SDL. No source from the bridge is built.
    files = run("git", "ls-tree", "-r", "--name-only", commit, "--", "backend/services").decode()
    prefix = "backend/services/"
    directory = state / "bridge-schemas"
    for name in files.splitlines():
        parts = name.removeprefix(prefix).split("/")
        if len(parts) == 3 and parts[1] == "graphql" and parts[2].endswith((".graphql", ".graphqls")):
            target = directory.joinpath(*parts)
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(run("git", "show", f"{commit}:{name}"))
    require(directory.is_dir(), "fetch the exact bridge tag to make its SDL available to apiprobe")
    return directory


def seed_tenants(args, state, env, cluster, schemas):
    password = base64.b64decode(cluster.obj("get", "secret", f"{cluster.namespace}-superuser")["data"]["password"])
    require(password.strip(), "bridge did not seed its superuser password")
    log = state / "forward.log"
    with log.open("wb") as stdout:
        forward = subprocess.Popen(("kubectl", "--context", cluster.context, "-n", "traefik",
                                    "port-forward", "svc/traefik", ":80"), stdout=stdout,
                                   stderr=subprocess.STDOUT, env=env)
        try:
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline and forward.poll() is None:
                match = re.search(r"Forwarding from 127\.0\.0\.1:([0-9]+)", log.read_text())
                if match:
                    break
                time.sleep(0.1)
            else:
                raise ValueError("could not open disposable ingress port-forward")
            areas = "user-management,device-management,command-delivery,update-management"
            for tenant in TENANTS:
                receipt = state / f"{tenant}.json"
                run(args.apiprobe, "seed", "--instance", cluster.instance, "--receipt", receipt,
                    "--tenant", tenant, "--server", f"localhost:{match[1]}", "--scheme", "http",
                    "--deployed-areas", areas, "--baseline-schemas", schemas, env={**env, "DC_ADMIN_PASSWORD": password.decode()})
                require(json.loads(receipt.read_bytes())["tenant"] == tenant, "wrong tenant seed receipt")
        finally:
            if forward.poll() is None:
                forward.terminate()
                forward.wait(timeout=15)
    return password + b"\n"


def transport_fixtures(state, cluster):
    # Use the same in-cluster broker and isolated downlink sink as the
    # token-ceiling rig. Only the sink IP is allowed for test egress.
    run("bash", "-euc", """
        root=$PWD
        context=$1
        k() { kubectl --context "$context" "$@"; }
        source hack/lib/transport-fixtures.sh
        deploy_transport_fixtures
    """, "fixtures", cluster.context, env=cluster.env)
    sink = cluster.obj("get", "svc", "echo", namespace="tokceil-sink")["spec"]["clusterIP"]
    require(re.fullmatch(r"[0-9.]+", sink), "missing fixture sink address")
    write_json(state / "sparkplug.json", [dict(tenant=TENANTS[0], hostId="s7-host", groups=["s7"],
        broker=dict(url="tcp://mosquitto.conformance-broker.svc.cluster.local:1883"),
        deviceTypeToken="s7-tahu", autoRegister=True,
        commands=dict(enabled=True, hostRole="primary", writableMetrics=["Outputs/*"]))])
    write_json(state / "lwm2m.json", [dict(identity="s7-leshan", tenant=TENANTS[0], externalId="s7-leshan",
        deviceTypeToken="s7-leshan", autoRegister=True, psk=base64.b64encode(secrets.token_bytes(24)).decode())])
    write_json(state / "values.json", {"functionalAreas": {
        "outbound-connectors": {"config": {"lpwanDownlink": {"enabled": True}}}}})
    return ("--enable-area", "lwm2m-ingest,sparkplug-ingest,outbound-connectors", "--dev-allow-egress", sink,
            "--lwm2m-identities", state / "lwm2m.json", "--sparkplug-source", state / "sparkplug.json",
            "--values", state / "values.json")


def configure_and_run(args, stages, state, env, cluster_name, context, cli, releases, schemas):
    config = state / "kind.yaml"
    config.write_text(
        'apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\nnodes:\n- role: control-plane\n'
        '  kubeadmConfigPatches:\n  - |\n    kind: InitConfiguration\n    nodeRegistration:\n'
        '      kubeletExtraArgs:\n        node-labels: "ingress-ready=true"\n', encoding="utf-8")
    run("kind", "create", "cluster", "--name", cluster_name, "--config", config, "--wait", "180s",
        "--kubeconfig", env["KUBECONFIG"], env=env)
    cluster = Cluster(env, context, cluster_name)
    target = ("--cluster", cluster_name, "--yes")
    bridge, candidate = cli[args.bridge], cli[args.candidate]

    def install(binary, tag):
        run(binary, "install", "local", *target, "--compact", "--version", tag, env=env, timeout=1800)
        run(binary, "fleet-manager", "install", "--kube-context", context, env=env)

    install(bridge, args.bridge)
    fixtures = transport_fixtures(state, cluster)
    run(bridge, "bootstrap", "local", cluster.instance, *target, "--host", "localhost", "--no-escrow",
        "--version", args.bridge, "--object-store", "filesystem", *fixtures, env=env, timeout=1800)
    cluster.charts(args.bridge, releases[args.bridge][0], args.evidence)
    cluster.images(args.bridge, *releases[args.bridge][:2], args.evidence)
    stages["install"] = "passed"
    password = seed_tenants(args, state, env, cluster, schemas)
    pg = cluster.postgres()
    dbs = cluster.databases(pg)
    bridge_guards = cluster.guard_catalog(pg, dbs)
    write_json(args.evidence / "bridge-guards.json", bridge_guards)
    stages["seed"] = "passed"
    # Replay the exact old pod template with its original config and pinned image.
    templates = state / "bridge-deployments.json"
    deployments = []
    for area in (*OWNERS, "device-state"):
        cluster.k("rollout", "status", f"deployment/{area}", "--timeout=120s")
        deployment = cluster.obj("get", "deployment", area)
        pin = releases[args.bridge][0][area]
        images = [c["image"] for c in deployment["spec"]["template"]["spec"]["containers"]
                  if c["name"] == area]
        require(images == [f"{REGISTRY}/{area}:{args.bridge}@{pin}"], f"{area} bridge template lost its pin")
        deployments.append(deployment)
    write_json(templates, {"items": deployments})
    rig = HACK / "claim-activation-rig.sh"
    if "shadow" not in args.skip:
        marker = state / "shadow-ran"
        binding = secrets.token_hex(16)
        run("bash", rig, "shadow", context, cluster.namespace, pg, *(dbs[a] for a in (*OWNERS, "user-management")),
            *(state / f"{t}.json" for t in TENANTS), REGISTRY, data=password, timeout=3600,
            env={**env, "DC_CLAIMS_BINDING": binding, "DC_CLAIMS_MARKER": str(marker),
                 "DC_CLAIMS_EVIDENCE": str(args.evidence / "shadow.jsonl")})
        require(marker.read_text().strip() == binding, "SHADOW rig returned without a verdict")
        stages["shadow"] = "passed"
    overlay = state / "census.json"
    write_json(overlay, {**json.loads((state / "values.json").read_bytes()), "claimReadinessCensus": {"enabled": True}})
    crd = cluster.obj("get", "crd", "instances.core.devicechain.io")
    if crd["status"]["storedVersions"] != ["v1"]:
        run(bridge, "instances", "rewrite-storage", "--kube-context", context, env=env)
        crd = cluster.obj("get", "crd", "instances.core.devicechain.io")
    require(crd["status"]["storedVersions"] == ["v1"], "bridge did not complete Instance storage rewrite")
    write_json(args.evidence / "bridge-instance-storage.json",
               {"uid": crd["metadata"]["uid"], "storedVersions": crd["status"]["storedVersions"]})
    install(candidate, args.candidate)
    run(candidate, "upgrade", "local", cluster.instance, "--kube-context", context, "--yes", "--version", args.candidate,
        "--values", overlay, env=env, timeout=1800)
    refs, indexes, manifest = releases[args.candidate]
    cluster.charts(args.candidate, refs, args.evidence)
    inventory = cluster.images(args.candidate, refs, indexes, args.evidence)
    stages["roll"] = "passed"
    cluster.catalogue(args.candidate, refs, indexes, manifest, inventory, args.evidence)
    pg = cluster.postgres()
    dbs = cluster.databases(pg)
    stages["catalogue"] = "passed"
    driver_env = {**env, "CLAIM_CONTEXT": context, "CLAIM_NAMESPACE": cluster.namespace,
                  "CLAIM_TENANT": TENANTS[0], "CLAIM_PEER": TENANTS[1], "CLAIM_STATE": str(state),
                  "CLAIM_BRIDGE_TAG": args.bridge, "CLAIM_BRIDGE_DEPLOYMENTS": str(templates),
                  "CLAIM_CANDIDATE_TAG": args.candidate, "CLAIM_EVIDENCE": str(args.evidence),
                  "CLAIM_PYTHON": sys.executable, "CLAIM_PG": pg, "CLAIM_DM_DB": dbs[OWNERS[0]],
                  "CLAIM_CD_DB": dbs[OWNERS[1]], "CLAIM_UM_DB": dbs["user-management"]}
    candidate_guards = cluster.guard_catalog(pg, dbs)
    write_json(args.evidence / "candidate-guards.json", candidate_guards)
    capability = json.loads(run(args.driver, "prepare", env=driver_env, timeout=600))
    require(capability.get("enforced") is True, "candidate enforcement switch is closed")
    write_json(args.evidence / "capability.json", capability)
    output = run("bash", rig, "activation", args.driver, context, cluster.namespace, *TENANTS,
                 env=driver_env, timeout=5400)
    print(output.decode(), end="")
    require((args.evidence / "activation.json").is_file(), "activation produced no retained evidence")
    stages["activation"] = "passed"
    if "live-controls" not in args.skip:
        cd = OWNERS[1]
        dm, = candidate_guards[OWNERS[0]]
        require(dm["enabled"] == "A", "candidate DM trigger is not armed")
        table = '"device-management".entity_attributes'
        native = {
            "dm-stage-bypass": partial(cluster.plant_guard, pg, dbs[OWNERS[0]],
                                       f"ALTER TABLE {table} DISABLE TRIGGER dc_enforce_control_write",
                                       f"ALTER TABLE {table} ENABLE ALWAYS TRIGGER dc_enforce_control_write"),
            "cd-old-guard": partial(cluster.plant_guard, pg, dbs[cd],
                                    dispatch_guard(bridge_guards[cd]), dispatch_guard(candidate_guards[cd])),
        }
        for name in faults.CONTROLS:
            faults.live_control(args.driver, name, args.evidence / "live-controls.jsonl", driver_env, native.get(name))
        returned = json.loads(run(args.driver, "finish", env=driver_env))
        require(returned["effectiveMode"] == "SHADOW" and returned["active"] is False, "load tenant still active")
        write_json(args.evidence / "load-return.json", returned)
        stages["live-controls"] = "passed"


def dispatch_guard(guards):
    (guard,) = [row for row in guards if row["trigger"] == "dc_enforce_dispatch_control_v2"]
    require(guard["enabled"] == "A" and guard["definer"] is False
            and guard["function"] == "dc_require_dispatch_control_v2", "unexpected CD dispatch guard")
    return guard["functionDefinition"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("selftest")
    commands.add_parser("stages", help="list the stages a passing verdict must name")
    live = commands.add_parser("run")
    live.add_argument("--bridge", required=True)
    live.add_argument("--candidate", required=True)
    live.add_argument("--archive-digest", required=True, help="sha256 of the candidate CLI archive from handoff")
    live.add_argument("--driver", type=lambda value: Path(value).resolve(), choices=[ADAPTER],
                      help="use the bundled product adapter (default)")
    for name in ("archive", "bundle", "refs", "apiprobe", "evidence"):
        live.add_argument(f"--{name}", required=True, type=lambda value: Path(value).resolve())
    live.add_argument("--skip", action="append", choices=("shadow", "live-controls"), default=[])
    args = parser.parse_args()
    if args.command == "stages":
        print(*sorted(REQUIRED), sep="\n")
    elif args.command == "selftest":
        subprocess.run((sys.executable, HACK / "claim-bridge-selftest.py"), check=True)
        subprocess.run((sys.executable, "-I", ADAPTER, "selftest"), check=True)
    else:
        qualification(args)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError) as exc:
        sys.exit(f"claims qualification: {exc}")
