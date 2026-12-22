# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Stamped v1.18 traffic during v20-continuity.

Run selftest for offline controls. For a rig-only change, selftest origin/main
also proves that all production sources and deployment inputs are identical.
"""

from concurrent.futures import ThreadPoolExecutor
import contextlib
import copy
import http.client
import json
from pathlib import Path
import re
import select
import subprocess
import sys
import time

DM = "device-management"
CD = "command-delivery"
MARKERS = {
    DM: ["20270405000105", "20270407000001", "20270411000001", "20270414000201"],
    CD: ["20270405000107", "20270405000110"],
}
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
    # Like the bridge's pgx cache, drop the failed plan after rollback. Preserve
    # the *original* SQLSTATE even though ROLLBACK succeeds. Never log row data.
    statement = "PREPARE warm AS " + READS[kind] + ";"
    return query(rf"""
{statement if prepare else ''}
BEGIN;
\set ON_ERROR_STOP off
EXECUTE warm
\g /dev/null
\set state :SQLSTATE
\set rows :ROW_COUNT
\if :ERROR
  ROLLBACK;
  \set ON_ERROR_STOP on
  DEALLOCATE warm;
  {statement}
\else
  COMMIT;
  \if :ERROR
    \set state :SQLSTATE
  \endif
  \set ON_ERROR_STOP on
\endif
SELECT json_build_array(pg_backend_pid(), :'state', :rows)""")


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
    raw = subprocess.check_output([*kube, "-n", namespace, "get", "pods", "-o", "json", "-l",
                                   f"devicechain.io/functional-area in ({DM},{CD})"], timeout=15)
    return json.loads(subprocess.check_output(["jq", "-c", "-L", str(Path(__file__).parent),
                                               "--arg", "label", label, """
      include "upgrade-image";
      [.items[] | .metadata.labels["devicechain.io/functional-area"] as $area |
       .spec.containers[] as $app | select($app.name==$area) |
       (.status.containerStatuses // [] | map(select(.name==$area)) | .[0]) as $s |
       {area:$area, uid:.metadata.uid, copy:.metadata.labels[$label],
        image:($app.image|split("@")[0]), digest:($s.imageID|runtime_digest),
        ready:($s.ready and .metadata.deletionTimestamp==null), restarts:$s.restartCount}]
    """], input=raw))


def token_at(i):
    return f"rc-overlap-{i:08d}"


def judge(ev, run):
    def check(ok, reason):
        if not ok:
            raise ValueError(reason)

    check(ev["run"] == run and re.fullmatch(r"v1\.18\.\d+", run["baseline"]), "session")
    rounds = ev["rounds"]
    check(len(rounds) >= 3, "samples")
    first = rounds[0]
    check(first["markers"] == {DM: [], CD: []} and rounds[-1]["markers"] == MARKERS, "markers")
    previous = first["markers"]
    for r in rounds:
        current = r["markers"]
        for area in MARKERS:
            check(set(previous[area]) <= set(current[area]) <= set(MARKERS[area]), "marker regression")
        previous = current
    check(any(r["markers"] not in (first["markers"], MARKERS) for r in rounds), "no traffic between migration markers")
    expected = []
    for i, r in enumerate(rounds):
        for kind in READS:
            pid, state, rows = r[kind]
            check(pid > 0 and pid == first[kind][0], kind+" connection")
            check(state == "00000" and rows == 1, f"{kind} #{i} SQLSTATE={state} rows={rows}")
        token = token_at(i)
        check(r["batch"] == dict(token=token, accepted=1), f"batch #{i} {r['batch']}")
        expected.append([token, 1, 1, 1])
    check(ev["stored"] == expected, "batch cardinality")
    check(first["credential"][0] != first["fleet"][0], "shared connection")
    snapshots = ev["pods"]
    check(len(snapshots) >= 2, "pod census")
    old = [p for p in snapshots[0] if p["copy"] == "rc-overlap"]
    check(len(old) == 1 and old[0]["area"] == CD and old[0]["uid"] and old[0]["ready"]
          and old[0]["digest"] and old[0]["image"] == f"{ev['registry']}/{CD}:{run['baseline']}", "old pod")
    check(any(p["area"] == CD and not p["copy"] and p["digest"] == old[0]["digest"]
              for p in snapshots[0]), "baseline digest")
    for sample in snapshots:
        check([p for p in sample if p["copy"] == "rc-overlap"] == old, "old pod changed")
        check(all(p["restarts"] in (None, 0) for p in sample), "pod restart")
    for area in MARKERS:
        for sample, tag in [(snapshots[0], run["baseline"]), (snapshots[-1], run["target"])]:
            group = [p for p in sample if not p["copy"] and p["area"] == area and p["ready"]]
            check(group and all(p["image"] == f"{ev['registry']}/{area}:{tag}" and p["digest"]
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
    print(f"overlap: {sum(r['batch'].get('accepted', 0) for r in good['rounds'])} accepted,"
          f" {len(good['stored'])} stored")
    for i, r in enumerate(good["rounds"]):
        for kind in READS:
            pid, state, rows = r[kind]
            if state != "00000" or rows != 1:
                print(f"{kind} #{i} pid={pid} SQLSTATE={state} rows={rows}", file=sys.stderr)
        if "error" in r["batch"]:
            print(f"batch #{i} SQLSTATE={r['batch']['sqlstate']} {r['batch']['error']}", file=sys.stderr)
    judge(good, run)
    if bad != dict(good, stored=good["stored"][1:]):
        raise ValueError("missing or unrelated dropped-batch control")
    reject(bad, "batch cardinality")


def live(root, context, namespace, pg, dm, cd, port, receipt, registry, label):
    work = root / "overlap"
    tenant = json.loads(Path(receipt).read_text())["tenant"]
    kube = ["kubectl", "--context", context]
    run = json.loads((root / "run.json").read_text())
    ev = dict(run=run, registry=registry, rounds=[], pods=[])
    with contextlib.ExitStack() as stack:
        def connect(area, database):
            cmd = [*kube, "-n", "dc-system", "exec", "-i", pg, "--", "psql", "-U", "postgres", "-d", database]
            return stack.enter_context(session(cmd, tenant, area))

        readers = {kind: connect(DM, dm) for kind in READS}
        db = {DM: readers["fleet"], CD: connect(CD, cd)}
        pool = stack.enter_context(ThreadPoolExecutor(max_workers=3))
        next_census = 0
        with (work / "traffic.jsonl").open("w") as log:
            while True:
                finished = (work / "stop").exists()
                if finished or time.monotonic() >= next_census:
                    ev["pods"].append(pods(kube, namespace, label))
                    next_census = time.monotonic() + 2
                i = len(ev["rounds"])
                r = dict(at=time.time(), markers={a: markers(db[a], a) for a in MARKERS})
                # Start all three before waiting on any blocked writer.
                auth = (work / "auth.hdr").read_text().strip().split(": ", 1)[1]
                write = pool.submit(batch, int(port), auth, token_at(i))
                reads = {k: pool.submit(transaction, q, k, not i) for k, q in readers.items()}
                r.update({k: f.result() for k, f in reads.items()}, batch=write.result())
                ev["rounds"].append(r)
                print(json.dumps(r), file=log, flush=True)
                if not i:
                    if (r["markers"] != {DM: [], CD: []} or r["batch"] != dict(token=token_at(0), accepted=1)
                            or any(r[k][1:] != ["00000", 1] for k in READS)):
                        raise RuntimeError(f"bad baseline: {r}")
                    (work / "ready").write_text("warm")
                if finished:
                    break
                time.sleep(0.3)
        ev["stored"] = db[CD](STORED)
    (root / (FILE+".json")).write_text(json.dumps(ev))
    (root / (FILE+".control.json")).write_text(json.dumps(dict(ev, stored=ev["stored"][1:])))
    report(root, run)


def fixture():
    run = dict(baseline="v1.18.0", target="v2.0.0-rc.1")
    old = dict(area=CD, uid="old", ready=True, restarts=0, digest=run["baseline"],
               image="reg/command-delivery:v1.18.0", copy="rc-overlap")
    samples = [[old.copy()] + [dict(old, area=a, uid=a+tag, image=f"reg/{a}:{tag}", copy=None, digest=tag)
                        for a in MARKERS] for tag in run.values()]
    stages = [{DM: [], CD: []}, {DM: MARKERS[DM], CD: []}, MARKERS]
    rounds = [dict(markers=m, credential=[1, "00000", 1], fleet=[2, "00000", 1],
                   batch=dict(token=token_at(i), accepted=1)) for i, m in enumerate(stages)]
    return dict(run=run, registry="reg", rounds=copy.deepcopy(rounds), pods=samples,
                stored=[[token_at(i), 1, 1, 1] for i in range(3)])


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
        INSERT INTO command_batches SELECT n,'rig','rc-overlap-'||lpad(n::text,8,'0'),1,NULL FROM generate_series(0,2) n;
        INSERT INTO commands SELECT tenant_id,id,token,'rc-overlap-device',NULL FROM command_batches;
    """) as q:
        ev["stored"] = q(STORED)
        judge(ev, ev["run"])
        reject(dict(ev, stored=q("DELETE FROM pg_temp.commands WHERE batch_id=1; "+STORED)), "batch cardinality", name)
    for kind, table in zip(READS, ["device_credentials", "fleet_operation_lines"]):
        with session(cmd, "rig", DM, """
            CREATE TEMP TABLE device_credentials(tenant_id text, token text, enabled bool, deleted_at timestamp);
            INSERT INTO device_credentials VALUES ('rig','rc-held-credential',true,NULL);
            CREATE TEMP TABLE fleet_operations(id int, tenant_id text, token text);
            INSERT INTO fleet_operations VALUES (1,'rig','rc-carry-evidence');
            CREATE TEMP TABLE fleet_operation_lines(operation_id int, tenant_id text);
            INSERT INTO fleet_operation_lines VALUES (1,'rig');
        """) as q:
            before = transaction(q, kind, True)
            q(f"ALTER TABLE pg_temp.{table} ADD COLUMN extra int; SELECT 1")
            broken = transaction(q, kind, False)
            after = transaction(q, kind, False)
            if before[1:] != ["00000", 1] or before != after or broken[:2] != [before[0], "0A000"]:
                raise AssertionError((kind, before, broken, after))
            ev["rounds"][0][kind] = before
            ev["rounds"][1][kind] = broken
            ev["rounds"][2][kind] = after
            reject(ev, kind+" #1 SQLSTATE=0A000", name)
            ev["rounds"][1][kind] = after


def selftest(container=None):
    name = "TestUpgradeOverlapPostgres" if container else "TestUpgradeOverlap"
    start = time.monotonic()
    ev = fixture()
    if container:
        postgres(ev, container, name)
    judge(ev, ev["run"])
    for path, value, reason in [
        (("run", "baseline"), "v1.17.0", "session"),
        (("rounds", 1, "fleet", 2), 0, "fleet #1 SQLSTATE=00000 rows=0"),
        (("pods", 0, 2, "digest"), "unrelated", "baseline digest"),
        (("pods", 1, 0, "uid"), "replacement", "old pod changed"),
        (("pods", 1, 1, "restarts"), 1, "pod restart"),
        (("pods", 1, 2, "ready"), False, "rollout"),
        (("rounds", 1, "markers", CD), ["wrong"], "marker regression"),
        (("rounds", 1, "markers"), MARKERS, "no traffic"),
        (("rounds", 2, "markers", CD), MARKERS[CD][1:], "markers"),
        (("rounds", 1, "batch", "accepted"), 0, "batch #1"),
        (("stored", 1, 0), token_at(0), "batch cardinality"),
        (("stored", 1, 1), 2, "batch cardinality"),
        (("stored", 1, 2), 0, "batch cardinality"),
        (("stored", 1, 3), 0, "batch cardinality"),
        (("rounds", 1, "credential", 0), 99, "credential connection"),
        (("rounds", 1, "fleet", 1), "0A000", "fleet #1 SQLSTATE=0A000"),
        (("rounds", 1, "credential", 1), "55P03", "credential #1 SQLSTATE=55P03"),
    ]:
        bad = copy.deepcopy(ev)
        obj = bad
        for key in path[:-1]:
            obj = obj[key]
        obj[path[-1]] = value
        reject(bad, reason, name)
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
