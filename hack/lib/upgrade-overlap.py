# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Stamped v1.18 traffic during v20-continuity.

Run selftest for offline controls. For a rig-only change, selftest origin/main
also proves that all production sources and deployment inputs are identical.
"""

from concurrent.futures import ThreadPoolExecutor
import base64
import contextlib
import copy
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import select
import subprocess
import sys
import threading
import time

DM = "device-management"
CD = "command-delivery"
CHANGES = {
    "credential": [
        ("20270407000001", ["prior_unit boolean"]),
        ("20270414000201", ["replacement_generation bigint"]),
    ],
    "fleet": [("20270411000001", ["last_error_at timestamp with time zone", "last_error_attempt integer"])],
}
TABLE = {"credential": "device_credentials", "fleet": "fleet_operation_lines"}
CACHED = "cached plan must not change result type"
MAX_RECOVERY_MS = 1000
MARKERS = {
    DM: ["20270405000105", *sorted(m for changes in CHANGES.values() for m, _ in changes)],
    CD: ["20270405000107", "20270405000110"],
}
# The credential and fleet probes only read, so they cannot prove that no edit was lost.
READS = {
    "credential": "SELECT * FROM device_credentials WHERE tenant_id=:'tenant' "
                  "AND token='rc-held-credential' AND enabled AND deleted_at IS NULL FOR UPDATE",
    "fleet": "SELECT * FROM fleet_operation_lines WHERE tenant_id=:'tenant' AND operation_id="
             "(SELECT id FROM fleet_operations WHERE tenant_id=:'tenant' AND token='rc-carry-evidence')",
}
STORED = """
SELECT coalesce(json_agg(json_build_array(b.token,b.accepted,
  (SELECT count(*) FROM commands c WHERE c.tenant_id=b.tenant_id AND c.batch_id=b.id
    AND c.deleted_at IS NULL),
  (SELECT count(*) FROM commands c WHERE c.tenant_id=b.tenant_id AND c.batch_id=b.id
    AND c.batch_token=b.token AND c.device_token='rc-overlap-device' AND c.deleted_at IS NULL))
  ORDER BY b.token),'[]')
FROM command_batches b WHERE b.tenant_id=:'tenant' AND b.token LIKE 'rc-overlap-%'
  AND b.deleted_at IS NULL
"""
FILE = "held-replay-overlap"  # included by the stamped held-replay*.json artifact glob


@contextlib.contextmanager
def session(command, tenant, area, setup=""):
    # One psql process and server backend for the entire run. No pool checkouts.
    with subprocess.Popen([*command, "-XAtq", "-v", "VERBOSITY=verbose", "-v", "ON_ERROR_STOP=1", "-v", "tenant="+tenant],
                          text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        def query(sql):
            print(sql + ";", file=proc.stdin, flush=True)
            if not select.select([proc.stdout], [], [], 35)[0]:
                raise TimeoutError(f"{area} PostgreSQL session stalled")
            result = proc.stdout.readline()
            if not result:
                raise RuntimeError(f"{area} lost PostgreSQL session")
            return json.loads(result)

        try:
            query(f"""SET search_path="{area}"; SET statement_timeout='20s';
                      {setup}
                      SELECT pg_backend_pid()""")
            yield query
        finally:
            proc.stdin.close()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


def transaction(query, kind, prepare):
    # Take the table lock before the savepoint so undoing a failed EXECUTE
    # keeps the observed descriptor pinned through the retry. Time from just
    # before EXECUTE to bound the entire gap, including the failed attempt.
    statement = "PREPARE warm AS " + READS[kind] + ";"
    return query(rf"""
BEGIN;
LOCK TABLE {TABLE[kind]} IN {'ROW SHARE' if kind == 'credential' else 'ACCESS SHARE'} MODE;
SELECT pg_backend_pid() AS pid, json_agg(attname || ' ' || format_type(atttypid, atttypmod) ORDER BY attnum) AS signature
FROM pg_attribute WHERE attrelid='{TABLE[kind]}'::regclass AND attnum>0 AND NOT attisdropped
\gset
{statement if prepare else ''}
\set phase EXECUTE
\set message ''
\set reprepared false
\set recovery null
SAVEPOINT attempt;
SELECT clock_timestamp() AS started
\gset
\set ON_ERROR_STOP off
EXECUTE warm
\g /dev/null
\set state :SQLSTATE
\set rows :ROW_COUNT
\if :ERROR
  \set message :LAST_ERROR_MESSAGE
  \set ON_ERROR_STOP on
  ROLLBACK TO attempt;
  SELECT :'state' = '0A000' AND :'message' = '{CACHED}' AS retry
  \gset
  \if :retry
    DEALLOCATE warm;
    {statement}
    \set reprepared true
    EXECUTE warm
    \g /dev/null
    SELECT json_build_object('pid', pg_backend_pid(), 'state', :'SQLSTATE', 'rows', :ROW_COUNT,
      'gap_ms', 1000 * extract(epoch FROM clock_timestamp() - :'started'::timestamptz)) AS recovery
    \gset
  \endif
  COMMIT;
\else
  \set phase COMMIT
  COMMIT;
  \set state :SQLSTATE
  \if :ERROR
    \set message :LAST_ERROR_MESSAGE
  \endif
  \set ON_ERROR_STOP on
\endif
SELECT json_build_object('pid', :pid, 'state', :'state', 'rows', :rows, 'recovery', :'recovery'::json,
    'phase', :'phase', 'message', :'message', 'reprepared', :reprepared, 'signature', :'signature'::json)""")


def markers(query, area):
    table = area.replace("-", "_") + "_migrations"
    return query(f"SELECT coalesce(json_agg(id ORDER BY id),'[]') FROM {table} "
                 f"WHERE id IN {tuple(MARKERS[area])}")


def batch(port, auth, token):
    body = {"query": "mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r)"
                     "{batch{token accepted} rejection{code}}}",
            "variables": {"r": {"token": token, "name": "rc.ping", "payload": "{}",
                                "deviceTokens": ["rc-overlap-device"], "allowPartial": False}}}
    try:
        with contextlib.closing(http.client.HTTPConnection("127.0.0.1", port, timeout=20)) as conn:
            conn.request("POST", "/graphql", json.dumps(body),
                         {"Authorization": auth, "Content-Type": "application/json"})
            reply = conn.getresponse()
            data = json.load(reply)
            result = (data.get("data") or {}).get("createCommandBatch") or {}
            if reply.status == 200 and not data.get("errors") and not result.get("rejection") and result.get("batch"):
                return result["batch"]
            # Some bridge errors redact the database cause. Never invent a SQLSTATE.
            codes = re.findall(r'SQLSTATE[": =]+([A-Z0-9]{5})\b', json.dumps(data.get("errors")), re.I)
            return dict(token=token, error=(result.get("rejection") or {}).get("code") or reply.status,
                        sqlstate=codes or "unavailable")
    except (OSError, http.client.HTTPException, ValueError) as exc:
        return dict(token=token, error=type(exc).__name__, sqlstate="unavailable")


def pods(kube, namespace, label):
    # The replacement-preflight Job has no functional-area label. Keep Jobs
    # in the restart census without letting them stand in for serving pods.
    raw = subprocess.check_output([*kube, "-n", namespace, "get", "pods", "-o", "json"], timeout=15)
    return json.loads(subprocess.check_output(["jq", "-c", "-L", str(Path(__file__).parent),
                                               "--arg", "label", label, """
      include "upgrade-image";
      [.items[] | .metadata.labels as $l |
       ([.metadata.ownerReferences[]? | select(.kind=="Job") | .name][0]) as $job |
       .spec.containers[] as $app |
       (if $l["devicechain.io/component"]=="replacement-preflight" then "device-management"
        else $l["devicechain.io/functional-area"] // $l["devicechain.io/area"] end) as $area |
       select($job or (($area=="device-management" or $area=="command-delivery") and $app.name==$area)) |
       ([.status.containerStatuses[]? | select(.name==$app.name)][0]) as $s |
       ($app.image|split("@")[0]) as $ref |
       {area:$area, uid:.metadata.uid, copy:$l[$label], job:$job, container:$app.name, node:.spec.nodeName,
        hook:($l["devicechain.io/component"]=="replacement-preflight" and $app.args==["replacement-preflight"]),
        started:($s.state.running!=null or $s.state.terminated!=null),
        pending:(($s==null or $s.state.waiting!=null) and ($s.imageID // "")==""),
        image:$ref, pin:(if ($app.image|release_image($ref)) then ($app.image|split("@")[1]) else null end),
        digest:($s.imageID|runtime_digest), exit:$s.state.terminated.exitCode,
        ready:($s.ready and .metadata.deletionTimestamp==null), restarts:$s.restartCount}]
    """], input=raw))


def token_at(i):
    return f"rc-overlap-{i:08d}"


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def committed(read):
    return (read["phase"] == "COMMIT" and read["state"] == "00000" and read["rows"] == 1
            and read["message"] == "" and read["reprepared"] is False)


def judge_reads(rounds, kind):
    first = rounds[0][kind]
    check(isinstance(first, dict), kind+" missing execution evidence")
    pid, base = first["pid"], first["signature"]
    check(type(pid) is int and pid > 0, kind+" connection")
    check(isinstance(base, list) and base and all(isinstance(c, str) and len(c.split()) >= 2 for c in base),
          kind+" signature")
    names = {c.split()[0] for c in base}
    check(len(names) == len(base), kind+" duplicate columns")
    changes = CHANGES[kind]
    shapes = [base]
    for _, columns in changes:
        check(all(c.split()[0] not in names for c in columns), kind+" baseline")
        shapes.append(shapes[-1] + columns)

    # DDL can precede its ledger entry. The final marker check guarantees it
    # eventually landed. Conversely a marker already visible requires its DDL.
    previous = 0
    accepted = []
    for i, r in enumerate(rounds):
        read = r.get(kind)
        where = f"{kind} #{i}"
        check(isinstance(read, dict), where+" missing execution")
        check(type(read["pid"]) is int and read["pid"] == pid, where+" connection")
        check(type(read["rows"]) is int, where+" row count")
        check(read["signature"] in shapes, where+" unexpected columns")
        current = shapes.index(read["signature"])
        check(current >= previous, where+" shape regression")
        if not committed(read):
            detail = f"{where} SQLSTATE={read['state']} rows={read['rows']} phase={read['phase']}"
            check(read["phase"] == "EXECUTE" and read["state"] == "0A000" and read["rows"] == 0
                  and read["message"] == CACHED and read["reprepared"] is True, detail)
            check(current > previous, detail+" without shape change")
            recovery = read.get("recovery")
            check(isinstance(recovery, dict) and type(recovery["pid"]) is int and recovery["pid"] == pid
                  and recovery["state"] == "00000" and type(recovery["rows"]) is int
                  and recovery["rows"] == 1, detail+" failed recovery")
            gap = recovery.get("gap_ms")
            check(type(gap) in (float, int) and 0 <= gap <= MAX_RECOVERY_MS, detail+f" recovery gap {gap} ms")
            migrations = ",".join(m for m, _ in changes[previous:current])
            accepted.append(f"accepted {detail} pid={pid} migrations={migrations} recovered in {gap} ms")
        check(all(m not in r["markers"][DM] for m, _ in changes[current:]), where+" marker without columns")
        # A single observation may span both credential additions. Never bank
        # an unused transition, even when the read succeeded.
        previous = current
    return accepted


def host_image(image):
    registry, _, path = image.partition("/")
    return "localhost:5000/"+path if registry == "kind-registry:5000" else image


def release_images(run):
    # Use the verified CLI pair from release-cli-candidate.sh. As in
    # gateway-handoff-rig.sh, read the stamp from the binary. dcctl version
    # validates the embedded indexes before reporting the manifest hash.
    from provider_console import platform_digest

    images = {}
    for key, env in [("baseline", "DC_BASELINE_CLI"), ("target", "DC_TARGET_CLI")]:
        cli = os.environ[env]
        info = subprocess.check_output(["go", "version", "-m", cli])
        stamp, = re.findall(rb"DefaultReleaseManifest=([A-Za-z0-9_-]+)", info)
        raw = base64.urlsafe_b64decode(stamp + b"===")
        version = subprocess.check_output([cli, "version"], text=True)
        digest, = re.findall(r"(?m)^\s*manifest:\s+(sha256:[0-9a-f]{64})\s", version)
        manifest = json.loads(raw)
        check(digest == "sha256:"+hashlib.sha256(raw).hexdigest() and manifest["schema"] == 2
              and manifest["release"] == run[key], "release manifest "+key)
        for item in manifest["artifacts"]:
            if item["kind"] == "image" and item["repository"] in MARKERS:
                ref = f"{manifest['registry']}/{item['repository']}:{run[key]}"
                index = json.loads(base64.b64decode(item["index"]))
                images[ref] = dict(pin=item["digest"], children={
                    "linux/"+arch: platform_digest(index, arch) for arch in ("amd64", "arm64")})
    return images


def judge(ev, run):
    check(ev["run"] == run and re.fullmatch(r"v1\.18\.\d+", run["baseline"]), "session")
    rounds = ev["rounds"]
    check(len(rounds) >= 3, "samples")
    first = rounds[0]
    check(first["markers"] == {DM: [], CD: []} and rounds[-1]["markers"] == MARKERS, "markers")
    previous = first["markers"]
    overlap = False
    for r in rounds:
        before, after = r["batch_markers"]
        for current in (r["markers"], before, after):
            for area in MARKERS:
                check(set(previous[area]) <= set(current[area]) <= set(MARKERS[area]), "marker regression")
            previous = current
        # Prove migration had started before the send and was still underway at the answer.
        overlap |= before != first["markers"] and after != MARKERS
    check(overlap, "no traffic between migration markers for command batches")
    accepted = [line for kind in READS for line in judge_reads(rounds, kind)]
    check(first["credential"]["pid"] != first["fleet"]["pid"], "shared connection")
    expected = []
    for i, r in enumerate(rounds):
        token = token_at(i)
        check(r["batch"] == dict(token=token, accepted=1) and type(r["batch"]["accepted"]) is int,
              f"batch #{i} {r['batch']}")
        expected.append([token, 1, 1, 1])
    check(ev["stored"] == expected and all(type(n) is int for row in ev["stored"] for n in row[1:]),
          "batch cardinality")
    judge_pods(ev, run)
    return accepted


def judge_pods(ev, run):
    snapshots = ev["pods"]
    check(len(snapshots) >= 2, "pod census")
    old = [p for p in snapshots[0] if p["copy"] == "rc-overlap"]
    check(len(old) == 1 and not old[0]["job"] and old[0]["area"] == CD and old[0]["uid"] and old[0]["ready"]
          and old[0]["digest"] and old[0]["image"] == f"{ev['registry']}/{CD}:{run['baseline']}", "old pod")
    check(any(p["area"] == CD and not p["job"] and not p["copy"] and p["ready"]
              and p["image"] == old[0]["image"] and p["pin"] == old[0]["pin"]
              for p in snapshots[0]), "baseline digest")
    initial_uids = {p["uid"] for p in snapshots[0]}
    hook_seen = False
    for sample in snapshots:
        check([p for p in sample if p["copy"] == "rc-overlap"] == old, "old pod changed")
        check(all(p["restarts"] in (None, 0) for p in sample), "pod restart")
        for p in sample:
            check(not p["job"] or p["exit"] in (None, 0), "job failed")
            area = p["area"]
            if area not in MARKERS:
                continue
            image = host_image(p["image"])
            target = f"{ev['target_registry']}/{area}:{run['target']}"
            baseline = f"{ev['registry']}/{area}:{run['baseline']}"
            check(image == target or (not p["job"] and image == baseline), "pod image "+area)
            artifact = ev["images"].get(image)
            check(artifact and p["pin"] == artifact["pin"], "pod pin "+area)
            if p["pending"] and not p["ready"] and not p["started"] and p["digest"] is None:
                continue
            child = artifact["children"].get(ev["nodes"].get(p["node"]))
            check(child and p["digest"] in (p["pin"], child), "pod digest "+area)
            if (p["job"] and p["hook"] and p["container"] == "migrate" and area == DM
                    and p["uid"] and p["uid"] not in initial_uids and p["started"]):
                hook_seen = True
    check(hook_seen, "replacement preflight never ran")
    for area in MARKERS:
        for sample, reg, tag in [(snapshots[0], ev["registry"], run["baseline"]),
                                 (snapshots[-1], ev["target_registry"], run["target"])]:
            group = [p for p in sample if not p["job"] and not p["copy"] and p["area"] == area and p["ready"]]
            check(group and all(host_image(p["image"]) == f"{reg}/{area}:{tag}" and p["digest"]
                                and p["restarts"] == 0 for p in group), "rollout "+area)


def reject(ev, reason, name="TestUpgradeOverlap"):
    try:
        judge(ev, ev["run"])
    except ValueError as exc:
        if str(exc).startswith(reason):
            print(f"--- FAIL: {name} ({exc}) [expected planted defect]")
            return
        raise
    raise AssertionError("missed defect: "+reason)


def report(root, run):
    good, bad = [json.loads((root / (FILE+suffix)).read_text()) for suffix in (".json", ".control.json")]
    check(good["images"] == release_images(run), "release inventory")
    print(f"overlap: {sum(r['batch'].get('accepted', 0) for r in good['rounds'])} accepted,"
          f" {len(good['stored'])} stored")
    for i, r in enumerate(good["rounds"]):
        if "error" in r["batch"]:
            print(f"batch #{i} SQLSTATE={r['batch']['sqlstate']} {r['batch']['error']}", file=sys.stderr)
    for line in judge(good, run):
        print(line)
    if bad != dict(good, stored=good["stored"][1:]):
        raise ValueError("missing or unrelated dropped-batch control")
    reject(bad, "batch cardinality")


def timed_batch(snapshot, send, errors):
    """Send one batch between two marker snapshots. A batch error is recorded and printed as soon
    as the answer arrives, so a marker query that fails afterwards cannot erase it."""
    before = snapshot()
    result = send()
    if "error" in result:
        errors.append(result)
        print(f"batch SQLSTATE={result.get('sqlstate')} {result['error']}", file=sys.stderr, flush=True)
    return result, [before, snapshot()]


def live(root, context, namespace, pg, dm, cd, port, receipt, registry, target_registry, label):
    work = root / "overlap"
    tenant = json.loads(Path(receipt).read_text())["tenant"]
    kube = ["kubectl", "--context", context]
    run = json.loads((root / "run.json").read_text())
    nodes = json.loads(subprocess.check_output([*kube, "get", "nodes", "-o", "json"], timeout=15))
    platforms = {}
    for node in nodes["items"]:
        info = node["status"]["nodeInfo"]
        platforms[node["metadata"]["name"]] = info["operatingSystem"]+"/"+info["architecture"]
    ev = dict(run=run, registry=registry, target_registry=target_registry, rounds=[], pods=[], batch_errors=[],
              nodes=platforms, images=release_images(run))
    with contextlib.ExitStack() as stack:
        def connect(area, database):
            cmd = [*kube, "-n", "dc-system", "exec", "-i", pg, "--", "psql", "-U", "postgres", "-d", database]
            return stack.enter_context(session(cmd, tenant, area))

        readers = {kind: connect(DM, dm) for kind in READS}
        db = {DM: connect(DM, dm), CD: connect(CD, cd)}
        pool = stack.enter_context(ThreadPoolExecutor(max_workers=4))
        stop = threading.Event()
        stack.callback(stop.set)

        def snapshot_markers():
            return {area: markers(query, area) for area, query in db.items()}

        def write_batch(auth, token):
            return timed_batch(snapshot_markers, lambda: batch(int(port), auth, token), ev["batch_errors"])

        # A short-lived hook can start and finish while a read waits on DDL.
        def follow_pods():
            while not stop.wait(0.5):
                ev["pods"].append(pods(kube, namespace, label))

        ev["pods"].append(pods(kube, namespace, label))
        census = pool.submit(follow_pods)
        with (work / "traffic.jsonl").open("w") as log:
            while True:
                finished = (work / "stop").exists()
                if census.done():
                    census.result()  # propagate a failed sample
                i = len(ev["rounds"])
                auth = (work / "auth.hdr").read_text().strip().split(": ", 1)[1]
                r = dict(at=time.time(), markers=snapshot_markers())
                write = pool.submit(write_batch, auth, token_at(i))
                reads = {kind: pool.submit(transaction, query, kind, not i) for kind, query in readers.items()}
                r.update({kind: read.result() for kind, read in reads.items()})
                r["batch"], r["batch_markers"] = write.result()
                ev["rounds"].append(r)
                print(json.dumps(r), file=log, flush=True)
                if not i:
                    if (r["markers"] != {DM: [], CD: []} or r["batch"] != dict(token=token_at(0), accepted=1)
                            or any(not committed(r[k]) for k in READS)):
                        raise RuntimeError(f"bad baseline: {r}")
                    (work / "ready").write_text("warm")
                if finished:
                    break
                time.sleep(0.3)
        stop.set()
        census.result()
        ev["pods"].append(pods(kube, namespace, label))
        ev["stored"] = db[CD](STORED)
    (root / (FILE+".json")).write_text(json.dumps(ev))
    (root / (FILE+".control.json")).write_text(json.dumps(dict(ev, stored=ev["stored"][1:])))
    report(root, run)


def fixture():
    run = dict(baseline="v1.18.0", target="v2.0.0-rc.1")
    old = dict(area=CD, uid="old", ready=True, restarts=0, digest="sha256:"+"1"*64, job=None,
               node="kind", pending=False, started=True, hook=False,
               image="reg/command-delivery:v1.18.0", copy="rc-overlap")
    old["pin"] = old["digest"]
    samples = []
    images = {}
    for n, (reg, tag) in enumerate(zip(["reg", "kind-registry:5000"], run.values())):
        sample = [old.copy()]
        for j, area in enumerate(MARKERS):
            digest = "sha256:"+str(2*n+j)*64
            image = f"{reg}/{area}:{tag}"
            child = "sha256:"+str(4+2*n+j)*64
            images[host_image(image)] = dict(pin=digest, children={"linux/amd64": child, "linux/arm64": "sha256:"+"a"*64})
            sample.append(dict(old, area=area, uid=area+tag, image=image,
                               copy=None, digest=child, pin=digest))
        samples.append(sample)
    samples[-1].append(dict(samples[-1][1], job="rc-replacement-preflight", uid="job", container="migrate",
                            hook=True, ready=False, exit=0))
    stages = [{DM: [], CD: []}, {DM: MARKERS[DM], CD: []}, MARKERS, MARKERS, MARKERS]
    rounds = []
    for i, markers_seen in enumerate(stages):
        r = dict(markers=copy.deepcopy(markers_seen), batch=dict(token=token_at(i), accepted=1),
                 batch_markers=[copy.deepcopy(markers_seen) for _ in range(2)])
        for pid, kind in enumerate(READS, 1):
            signature = ["tenant_id text"]
            if i:
                for _, columns in CHANGES[kind]:
                    signature.extend(columns)
            r[kind] = dict(pid=pid, signature=signature, phase="COMMIT", state="00000",
                           rows=1, message="", reprepared=False)
            if i == 1:
                r[kind].update(phase="EXECUTE", state="0A000", rows=0, message=CACHED, reprepared=True,
                               recovery=dict(pid=pid, state="00000", rows=1, gap_ms=2))
        rounds.append(r)
    return dict(run=run, registry="reg", target_registry="localhost:5000", rounds=rounds, pods=samples,
                images=images, nodes={"kind": "linux/amd64"}, stored=[[token_at(i), 1, 1, 1] for i in range(len(rounds))])


def postgres(ev, container, name):
    # Only temporary tables, on migration-diff's already running PG16/17.
    cmd = ["docker", "exec", "-i", container, "psql", "-U", "postgres", "-d", "postgres"]
    for area in MARKERS:
        table = area.replace("-", "_") + "_migrations"
        with session(cmd, "rig", area, f"CREATE TEMP TABLE {table}(id text);") as q:
            ev["rounds"][0]["markers"][area] = markers(q, area)
            q(f"INSERT INTO {table} SELECT unnest(ARRAY{MARKERS[area]}); SELECT 1")
            ev["rounds"][-1]["markers"][area] = markers(q, area)
    with session(cmd, "rig", CD, """
        CREATE TEMP TABLE command_batches(id int, tenant_id text, token text, accepted int, deleted_at timestamp);
        CREATE TEMP TABLE commands(tenant_id text, batch_id int, batch_token text, device_token text, deleted_at timestamp);
        INSERT INTO command_batches SELECT n,'rig','rc-overlap-'||lpad(n::text,8,'0'),1,NULL FROM generate_series(0,4) n;
        INSERT INTO commands SELECT tenant_id,id,token,'rc-overlap-device',NULL FROM command_batches;
    """) as q:
        ev["stored"] = q(STORED)
        judge(ev, ev["run"])
        reject(dict(ev, stored=q("DELETE FROM pg_temp.commands WHERE batch_id=1; "+STORED)), "batch cardinality", name)
    for kind, table in TABLE.items():
        with session(cmd, "rig", DM, """
            CREATE TEMP TABLE device_credentials(tenant_id text, token text, enabled bool, deleted_at timestamp);
            INSERT INTO device_credentials VALUES ('rig','rc-held-credential',true,NULL);
            CREATE TEMP TABLE fleet_operations(id int, tenant_id text, token text);
            INSERT INTO fleet_operations VALUES (1,'rig','rc-carry-evidence');
            CREATE TEMP TABLE fleet_operation_lines(operation_id int, tenant_id text);
            INSERT INTO fleet_operation_lines VALUES (1,'rig');
        """) as q:
            ev["rounds"][0][kind] = transaction(q, kind, True)
            for _, additions in CHANGES[kind]:
                ddl = ", ".join("ADD COLUMN "+column for column in additions)
                q(f"ALTER TABLE pg_temp.{table} {ddl}; SELECT 1")
            for r in ev["rounds"][1:]:
                r[kind] = transaction(q, kind, False)
            check(ev["rounds"][1][kind]["state"] == "0A000", kind+" plan did not invalidate")
            judge(ev, ev["run"])
            q(f"ALTER TABLE pg_temp.{table} ADD COLUMN extra int; SELECT 1")
            bad = copy.deepcopy(ev)
            bad["rounds"][3][kind] = transaction(q, kind, False)
            bad["rounds"][4][kind] = transaction(q, kind, False)
            reject(bad, kind+" #3 unexpected columns", name)


def cached_controls(ev, i, name):
    rounds = ev["rounds"]
    failure = rounds[i]["credential"]
    recovery = failure["recovery"]
    reason = f"credential #{i} SQLSTATE=0A000 rows=0 phase=EXECUTE"
    for defect, index, read, expected in [
        ("Consecutive", i, dict(failure, recovery=failure), reason+" failed recovery"),
        ("OtherState", i, dict(failure, state="55P03"), f"credential #{i} SQLSTATE=55P03"),
        ("NoChange", i, dict(failure, signature=rounds[i-1]["credential"]["signature"]), reason+" without shape"),
        ("ChangedPID", i, dict(failure, recovery=dict(recovery, pid=failure["pid"]+1)), reason+" failed recovery"),
        ("HourLate", i, dict(failure, recovery=dict(recovery, gap_ms=3600000)), reason+" recovery gap"),
        ("NoTiming", i, dict(failure, recovery=dict(recovery, gap_ms=None)), reason+" recovery gap"),
        ("Reuse", i+2, failure, f"credential #{i+2} SQLSTATE=0A000 rows=0 phase=EXECUTE without shape"),
        ("MissingRecovery", i, dict(failure, recovery=None), reason+" failed recovery"),
        ("Commit", i, dict(failure, phase="COMMIT"), f"credential #{i} SQLSTATE=0A000 rows=0 phase=COMMIT"),
        ("Message", i, dict(failure, message=CACHED+"!"), reason),
        ("NoReprepare", i, dict(failure, reprepared=False), reason),
        ("Nonzero", i, dict(failure, rows=1), f"credential #{i} SQLSTATE=0A000 rows=1"),
    ]:
        bad = copy.deepcopy(ev)
        bad["rounds"][index]["credential"] = read
        reject(bad, expected, name+"/"+defect)
    reject(dict(ev, stored=ev["stored"][1:]), "batch cardinality", name+"/DroppedBatch")
    bad = copy.deepcopy(ev)
    target = next(p for p in bad["pods"][-1] if not p["job"] and p["area"] == DM and p["ready"])
    target["digest"] = "sha256:"+"f"*64
    reject(bad, "pod digest "+DM, name+"/WrongDigest")
    bad = copy.deepcopy(ev)
    bad["pods"] = [[p for p in sample if not p["hook"]] for sample in bad["pods"]]
    reject(bad, "replacement preflight never ran", name+"/AbsentHook")
    judge(ev, ev["run"])


def selftest(container=None):
    name = "TestUpgradeOverlapPostgres" if container else "TestUpgradeOverlap"
    start = time.monotonic()
    ev = fixture()
    if container:
        postgres(ev, container, name)
    accepted = judge(ev, ev["run"])
    check(len(accepted) == 2, "coalesced transitions")
    for line in accepted:
        print(line)
    cached_controls(ev, 1, name)
    # A successful read consumes the transition, even if its marker lands
    # later. The marker alone cannot explain an error on the same columns.
    clean = copy.deepcopy(ev)
    for kind in READS:
        clean["rounds"][1][kind] = clean["rounds"][2][kind].copy()
    clean["rounds"][1]["markers"][DM] = MARKERS[DM][:1]
    check(not judge(clean, ev["run"]), "clean reads")
    clean["rounds"][2]["credential"] = ev["rounds"][1]["credential"]
    reject(clean, "credential #2 SQLSTATE=0A000 rows=0 phase=EXECUTE without shape", name+"/LateMarker")

    # A re-warmed credential plan can fail twice. Observe each addition
    # before its marker, with a successful execution between them.
    split = copy.deepcopy(ev)
    rounds = split["rounds"]
    rounds[3]["credential"] = copy.deepcopy(rounds[1]["credential"])
    for i in (1, 2):
        rounds[i]["credential"]["signature"].pop()
    for i, count in [(1, 1), (2, 3), (3, 3)]:
        r = rounds[i]
        for sample in (r["markers"], *r["batch_markers"]):
            sample[DM] = MARKERS[DM][:count]
    check(len(judge(split, ev["run"])) == 3, "separate transitions")
    for r in rounds[2:4]:
        for sample in (r["markers"], *r["batch_markers"]):
            sample[DM] = MARKERS[DM]
    reject(split, "credential #2 marker without columns", name+"/EarlyMarker")
    for path, value, reason in [
        (("run", "baseline"), "v1.17.0", "session"),
        (("rounds", 3, "fleet", "rows"), 0, "fleet #3 SQLSTATE=00000 rows=0"),
        (("pods", 0, 2, "digest"), "unrelated", "pod digest"),
        (("pods", 1, 3, "digest"), "sha256:"+"a"*64, "pod digest"),
        (("pods", 1, 1, "pin"), "sha256:"+"f"*64, "pod pin"),
        (("pods", 1, 3, "started"), False, "replacement preflight never ran"),
        (("pods", 1, 0, "uid"), "replacement", "old pod changed"),
        (("pods", 1, 1, "restarts"), 1, "pod restart"),
        (("pods", 1, 3, "restarts"), 1, "pod restart"),
        (("pods", 1, 3, "exit"), 1, "job failed"),
        (("pods", 1, 1, "ready"), False, "rollout"),
        (("pods", 1, 1, "image"), "other/device-management:"+ev["run"]["target"], "pod image"),
        (("pods", 1, 2, "ready"), False, "rollout"),
        (("rounds", 1, "markers", CD), ["wrong"], "marker regression"),
        (("rounds", 1, "batch_markers"), [MARKERS, MARKERS], "no traffic"),
        (("rounds", 1, "batch_markers", 1), MARKERS, "no traffic"),
        (("rounds", -1, "markers", CD), MARKERS[CD][1:], "markers"),
        (("rounds", 1, "batch", "accepted"), 0, "batch #1"),
        (("rounds", 1, "batch", "accepted"), True, "batch #1"),
        (("stored", 1, 0), token_at(0), "batch cardinality"),
        (("stored", 1, 1), 2, "batch cardinality"),
        (("stored", 1, 2), 0, "batch cardinality"),
        (("stored", 1, 3), 0, "batch cardinality"),
        (("rounds", 1, "credential", "pid"), -1, "credential #1 connection"),
        (("rounds", 1, "fleet", "signature", -1), "other integer", "fleet #1 unexpected columns"),
        (("rounds", 3, "fleet", "state"), "0A000", "fleet #3 SQLSTATE=0A000"),
    ]:
        bad = copy.deepcopy(ev)
        obj = bad
        for key in path[:-1]:
            obj = obj[key]
        obj[path[-1]] = value
        reject(bad, reason, name)
    # A batch error must survive a failed marker query that follows the answer.
    errors, calls = [], []
    def snapshot():
        calls.append(1)
        if len(calls) > 1:
            raise RuntimeError("marker query failed")
        return {}
    try:
        timed_batch(snapshot, lambda: dict(error="deadlock detected", sqlstate="40P01"), errors)
    except RuntimeError:
        pass
    else:
        sys.exit("--- FAIL: "+name+"/BatchErrorKept: the marker failure was not raised")
    if errors != [dict(error="deadlock detected", sqlstate="40P01")]:
        sys.exit("--- FAIL: "+name+"/BatchErrorKept: the batch error was lost")
    print(f"--- PASS: {name} ({time.monotonic()-start:.3f}s)")


def off_matches(base):
    # Explicit comparison only. CI release checkouts may have neither the
    # remote ref nor the same production changes as the rig development base.
    git = ["git", "-C", str(Path(__file__).resolve().parents[2])]
    paths = ["--", "backend", "deploy", "go.work", "go.work.sum"]
    tracked = subprocess.check_output([*git, "diff", "--name-only", base, *paths])
    new = subprocess.check_output([*git, "ls-files", "--others", "--exclude-standard", *paths])
    if tracked or new:
        sys.exit("--- FAIL: TestOverlapOffMatchesMain " + (tracked + new).decode())
    print("--- PASS: TestOverlapOffMatchesMain against", base)


if __name__ == "__main__":
    mode, *args = sys.argv[1:]
    if mode == "live":
        live(Path(args[0]), *args[1:])
    elif mode == "report":
        report(Path(args[0]), json.loads(args[1]))
    elif mode == "TestUpgradeOverlapPostgres":
        selftest(args[0])
    elif mode == "selftest":
        selftest()
        if args:
            off_matches(*args)
    else:
        sys.exit("expected live, report, TestUpgradeOverlapPostgres or selftest")
