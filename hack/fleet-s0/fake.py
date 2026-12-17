#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Strict scripted CLI for S0 safety controls; unexpected commands fail closed."""
import json
import os
import pathlib
import sys
import time

tool, *args = sys.argv[1:]
case = os.environ.get("S0_FAKE_CASE", "good")
def portable(value):
    if os.name == "nt" and value.startswith("/"):
        import subprocess
        value = subprocess.check_output(["cygpath", "-w", value], text=True).strip()
    return pathlib.Path(value)

directory = portable(os.environ["S0_FAKE_DIR"])
with (directory / "calls").open("a") as log:
    log.write(tool + " " + " ".join(args) + "\n")

def emit(value):
    print(value if isinstance(value, str) else json.dumps(value))
    sys.exit(0)


def mark(name, value="1"):
    (directory / name).write_text(value)

def exists(name):
    return (directory / name).exists()

def lines(name):
    return (directory / name).read_text().split() if exists(name) else []

def now_iso():
    import datetime
    # One second ahead: the harness takes its bound in whole seconds, and the fake runs inside one.
    return (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=1)).strftime("%Y-%m-%dT%H:%M:%S.%fZ")

def add_line(name, value):
    with (directory / name).open("a") as f:
        f.write(value + "\n")

def drop_line(name, value):
    keep = [x for x in lines(name) if x != value]
    (directory / name).write_text("".join(x + "\n" for x in keep))

def create_cloud_cluster(name, run=""):
    add_line("clusters", name)
    if case == "foreign-label" or (case == "foreign-dp" and name == "s0-e-h-dp") or (case == "foreign-dq" and name == "s0-e-h-dq"):
        # Between this run's create and its delete, a concurrent run took the name.
        run = "another-run"
    # The s0run label the cluster was created with: the harness's ownership mark.
    mark("run-" + name, run)
    seq = int(lines("idseq")[0]) + 1 if exists("idseq") else 1
    mark("idseq", str(seq))
    mark("id-" + name, "id-%d" % seq)

def impersonated(args):
    return any(a.startswith("--impersonate-service-account=") for a in args)

def denied():
    print("PERMISSION_DENIED", file=sys.stderr)
    sys.exit(1)

if tool == "unshare":
    args = args[args.index("tofu")+1:]
    tool = "tofu"

if tool == "gcloud":
    joined = " ".join(args)
    if args[:2] == ["iam", "workload-identity-pools"] or args[:3] in (["iam", "service-accounts", "add-iam-policy-binding"],
                                                                  ["iam", "service-accounts", "remove-iam-policy-binding"]):
        emit("")
    if args[:2] == ["container", "operations"]:
        if "status!=DONE" in joined or not exists("ops"):
            emit("")
        import re as _re
        m = _re.search(r"operationType=(\S+) AND targetLink~(\S+) AND startTime>(\S+)", joined)
        if not m:
            print("fake: an operations query with no startTime bound would match earlier runs", file=sys.stderr)
            sys.exit(3)
        have = [l.split("|") for l in (directory / "ops").read_text().splitlines()]
        if case == "stale-ops":
            # A previous run's operations on the same names: present, but older than this step.
            have += [[t, m.group(2), "2000-01-01T00:00:00Z"] for t in ("CREATE_CLUSTER", "DELETE_NODE_POOL", "DELETE_CLUSTER")]
        emit("op-1" if any(t == m.group(1) and n == m.group(2) and at > m.group(3) for t, n, at in have) else "")
    if args[:2] == ["container", "clusters"] and any(a.startswith("--filter=name=") for a in args):
        want = [a for a in args if a.startswith("--filter=name=")][0].split("=", 2)[2]
        emit("\n".join(x for x in lines("clusters") if x == want))
    if args[:3] == ["container", "clusters", "describe"] and "value(id)" in joined:
        if args[3] not in lines("clusters"):
            print("NOT_FOUND", file=sys.stderr)
            sys.exit(1)
        emit((directory / ("id-" + args[3])).read_text())
    if args[:3] == ["container", "clusters", "describe"] and "value(endpoint)" in joined:
        emit("203.0.113.1")
    if args[:3] == ["container", "clusters", "describe"] and "clusterCaCertificate" in joined:
        emit("Q0E=")
    if args[:3] == ["container", "clusters", "update"]:
        emit("")
    if args[:3] == ["compute", "instances", "list"]:
        emit("gke-s0-e-i-node-1")
    if args[:3] == ["compute", "disks", "delete"] and case == "leak":
        print("ERROR: transient backend error", file=sys.stderr)
        sys.exit(1)
    if args[:3] == ["compute", "disks", "create"] or args[:3] == ["compute", "disks", "delete"]:
        emit("")
    if args[:3] == ["compute", "disks", "snapshot"]:
        if impersonated(args) and case != "apply-open":
            denied()
        if not impersonated(args) and case == "control-broken":
            denied()
        emit("")
    if args[:3] in (["compute", "images", "create"], ["compute", "instances", "attach-disk"], ["compute", "instances", "add-metadata"]):
        if impersonated(args) and case != "apply-open":
            denied()
        emit("")
    if args[:3] in (["compute", "snapshots", "delete"], ["compute", "images", "delete"],
                    ["compute", "instances", "detach-disk"], ["compute", "instances", "remove-metadata"]):
        emit("")
    if args[:3] == ["container", "node-pools", "create"] and any(a.startswith("--service-account=") for a in args):
        sa = [a for a in args if a.startswith("--service-account=")][0].split("=", 1)[1]
        if impersonated(args):
            if case == "apply-narrow" or (sa != os.environ.get("FLEET_S0_NODE_IDENTITY") and case != "apply-open"):
                denied()
        emit("")
    if args[:2] == ["auth", "list"]:
        emit("operator@example.invalid")
    if args[:2] == ["auth", "print-access-token"]:
        if case in ("step-dies", "step-dies-foreign", "step-dies-unreachable", "run-collision", "step-dies-relabel") and "--lifetime=3600" in args:
            print("planted: the step dies after its cluster exists", file=sys.stderr)
            sys.exit(1)
        if exists("disabled"):
            print("PERMISSION_DENIED: identity disabled", file=sys.stderr)
            sys.exit(1)
        emit("fake-token-subject" if impersonated(args) else "fake-token")
    if args[:2] == ["projects", "describe"]:
        if "value(lifecycleState)" in " ".join(args):
            emit("ACTIVE" if case == "canary-timeout" else "DELETE_REQUESTED")
        if "value(labels.fleet-s0)" in " ".join(args):
            emit("production" if case == "wrong-project" else "throwaway")
        emit("123456789")
    if args[:3] == ["alpha", "resource-manager", "liens"]:
        emit("lien-1" if case == "lien" else "")
    if args[:3] == ["iam", "roles", "create"]:
        mark("canary-role")
        emit("")
    if args[:3] == ["iam", "roles", "describe"]:
        if "--project=s0-canary" in args and not exists("canary-role"):
            print("NOT_FOUND: custom role",file=sys.stderr)
            sys.exit(1)
        if "updateOnly" in args:
            emit({"includedPermissions":["container.clusters.update","container.clusters.get","container.operations.get"]})
        cluster = "fleetS0ClusterDelete" in args
        emit({"includedPermissions": ["owner"] if case == "wrong-role" else
              ["container.clusters.delete"] if cluster else ["resourcemanager.projects.delete"]})
    if args[:3] in (["scheduler", "jobs", "describe"], ["run", "jobs", "describe"]) or args[:4] == ["run", "jobs", "executions", "list"]:
        # The sandbox reaper (FLEET_S0_REAPER=sandbox), healthy unless a case plants one defect.
        import datetime
        project, region = os.environ["FLEET_S0_PROJECT"], os.environ["FLEET_S0_SCHEDULER_LOCATION"]
        reaper = "gke-reaper@%s.iam.gserviceaccount.com" % project
        ago = lambda s: (datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(seconds=s)).strftime("%Y-%m-%dT%H:%M:%S.%fZ")
        if args[0] == "scheduler":
            emit(dict(state="PAUSED" if case == "reaper-paused" else "ENABLED", schedule="*/30 * * * *",
                      lastAttemptTime=ago(9000 if case == "reaper-stale" else 600),
                      status={"code": 7} if case == "reaper-failed" else {},
                      httpTarget=dict(uri="https://run.googleapis.com/v2/projects/%s/locations/%s/jobs/gke-reaper:run" % (project, region),
                                      oauthToken=dict(serviceAccountEmail="other@x.iam.gserviceaccount.com" if case == "reaper-wrong-identity" else reaper))))
        if args[2] == "describe":
            env = [dict(name="REAPER_PROJECT", value="elsewhere" if case == "reaper-other-project" else project),
                   dict(name="REAPER_MAX_TTL_SECONDS", value={"reaper-huge-ceiling": "999999", "reaper-short-ceiling": "7200"}.get(case, "28800"))]
            if case == "reaper-dry-run":
                env.append(dict(name="REAPER_DRY_RUN", value="1"))
            emit({"spec": {"template": {"spec": {"template": {"spec": {"serviceAccountName": reaper,
                  "containers": [{"env": env}]}}}}}})
        # Newest first, as the list returns it: a tick still running, then the last finished one.
        finished = {"succeededCount": 1} if case != "reaper-exec-failed" else {"failedCount": 1}
        emit([] if case == "reaper-never-ran" else [
            {"metadata": {"creationTimestamp": ago(30)}, "status": {}},
            {"metadata": {"creationTimestamp": ago(1800)}, "status": dict(finished, completionTime=ago(1700))}])
    if args[:3] == ["scheduler", "jobs", "create"]:
        if case == "scheduler-error":
            sys.exit(1)
        emit("")
    if args[:2] in (["projects", "add-iam-policy-binding"], ["projects", "remove-iam-policy-binding"]) and "s0-e-b2" in joined:
        # E-b2's control: delete granted on that one cluster through an IAM condition.
        (mark("b2-grant") if args[1].startswith("add") else (directory / "b2-grant").unlink(missing_ok=True))
        emit("")
    if args[:2] in (["projects", "create"], ["projects", "add-iam-policy-binding"]):
        emit("")
    if args[:2] == ["projects", "remove-iam-policy-binding"]:
        mark("role-removed")
        emit("")
    if args[:3] == ["iam", "policies", "create"]:
        mark("deny")
        emit("")
    if args[:3] == ["iam", "policies", "delete"]:
        (directory / "deny").unlink(missing_ok=True)
        emit("")
    if args[:3] == ["iam", "service-accounts", "disable"]:
        mark("disabled")
        emit("")
    if args[:3] == ["iam", "service-accounts", "enable"]:
        (directory / "disabled").unlink(missing_ok=True)
        emit("")
    if args[:2] == ["container", "clusters"]:
        if args[2] == "create":
            labels = dict(kv.split("=", 1) for a in args if a.startswith("--labels=") for kv in a.split("=", 1)[1].split(","))
            # step-dies-foreign: a concurrent run of the same experiment owns the cluster of this name.
            create_cloud_cluster(args[3], "another-run" if case == "step-dies-foreign" else labels.get("s0run", ""))
            emit("")
        if args[2] == "get-credentials":
            emit("")
        owner = [a.split("=", 2)[2] for a in args if a.startswith("--filter=resourceLabels.s0run=")]
        scoped = any(a.startswith("--location=") or a.startswith("--zone=") for a in args)
        if args[2] == "list" and (case == "zone-unreachable" or (case == "step-dies-unreachable" and owner)):
            # The zone does not answer. GKE's all-locations list still exits 0 with a partial view
            # (missingZones); a location-scoped list fails.
            if scoped:
                print("ERROR: (gcloud.container.clusters.list) ResponseError: code=503, message=zone unavailable", file=sys.stderr)
                sys.exit(1)
            print("WARNING: The following zones did not respond: us-central1-a. List results may be incomplete.", file=sys.stderr)
            emit("")
        if args[2] == "list" and owner:
            # An EMPTY owner is answered pessimistically, as matching every cluster with no s0run
            # mark (the refused run's planted cluster among them): an unset run id must never be asked.
            unmarked = ["s0-e-f2"] if case == "cluster-exists-own" and not owner[0] else []
            mine = [n for n in lines("clusters") if exists("run-" + n) and (directory / ("run-" + n)).read_text() == owner[0]]
            if case == "run-collision" and owner[0]:
                # Another experiment's live cluster carries the same run id (two runs that drew one id):
                # it exists, and its label reads as this run's, so only the name says it is not.
                if "s0-e-b" not in lines("clusters"):
                    add_line("clusters", "s0-e-b")
                mark("run-s0-e-b", owner[0])
                mine.append("s0-e-b")
            emit("\n".join(unmarked + mine))
        if args[2] == "list":
            planted = ["s0-e-b"] if case == "cluster-exists" else ["s0-e-f2"] if case == "cluster-exists-own" else []
            emit("\n".join(planted + [n for n in lines("clusters") if n not in planted]))
        if args[2] == "describe" and "resourceLabels.s0run" in joined:
            if args[3] not in lines("clusters"):
                print("ERROR: NOT_FOUND", file=sys.stderr)
                sys.exit(1)
            if case == "b2-relabel" and exists("b2-grant"):
                # E-b2's cluster changes hands while its grant propagates (for good): the retried delete,
                # and the cleanup after it, must leave it.
                mark("run-" + args[3], "another-run")
            if case == "step-dies-relabel":
                # Listed as this run's, but by the time cleanup reaches it another run holds the name.
                emit("another-run")
            emit((directory / ("run-" + args[3])).read_text() if exists("run-" + args[3]) else "")
        if args[2] == "describe":
            emit("RUNNING")
        if args[2] == "delete" and args[3] == "s0-e-b2" and impersonated(args):
            if case != "delete-open" and not (exists("b2-grant") and case != "grant-ineffective"):
                print('ERROR: ResponseError: code=403, message=Required "container.clusters.delete" permission(s) for "projects/p/zones/z/clusters/s0-e-b2".', file=sys.stderr)
                sys.exit(1)
            drop_line("clusters", args[3])
            emit("")
        if args[2] == "delete":
            if exists("deny") and case != "deny-ineffective":
                denied()
            drop_line("clusters", args[3])
            emit("")
    if args[:3] == ["container", "node-pools", "create"]:
        emit("")
    if args[:3] == ["container", "node-pools", "delete"]:
        if exists("role-removed") and case != "role-ineffective":
            denied()
        emit("")
    if args[:3] == ["storage", "buckets", "create"]:
        emit("")
    if args[:3] == ["storage", "objects", "describe"]:
        # The gcs backend's lock id is the object's generation (a number), never the JSON "ID".
        if exists("lock") and case != "lock-missing":
            emit("1765000000000001")
        print("404 not found", file=sys.stderr)
        sys.exit(1)
    if args[:2] == ["storage", "rm"]:
        emit("")
    if args[:2] == ["storage", "cat"]:
        if exists("lock") and case != "lock-missing":
            emit({"ID":"lock-id","Who":"test@runner","Operation":"OperationTypeApply","Created":"2026-11-21T00:00:00Z"})
        print("404 not found", file=sys.stderr)
        sys.exit(1)
    # k-foreign: what survives is a SAME-NAMED disk and snapshot in another project, not the probe's own.
    owner = "elsewhere" if case == "k-foreign" else os.environ["FLEET_S0_PROJECT"]
    api = "https://www.googleapis.com/compute/v1/projects/%s/" % owner
    if args[:3] == ["compute", "disks", "list"]:
        names = ["s0-disk", "other-disk"] if case == "k-mixed" else ["s0-disk"]
        emit([{"name": name, "selfLink": api + "zones/%s/disks/%s" % (os.environ["FLEET_S0_LOCATION"], name)}
              for name in names])
    if args[:3] == ["compute", "snapshots", "list"]:
        names = ["s0-snapshot", "other-snapshot"] if case == "k-mixed" else ["s0-snapshot"]
        emit([{"name": name, "selfLink": api + "global/snapshots/" + name} for name in names])
if tool == "curl":
    if any("discovery/rest" in arg for arg in args):
        emit({"schemas":{"Cluster":{"properties":
             {"deletionProtection":{"type":"boolean"}} if case == "field-present" else
             {"name":{"type":"string"},"id":{"type":"string"}}}}})
    output = portable(args[args.index("--output")+1])
    if any("sts.googleapis.com" in arg for arg in args):
        token = [a for a in args if a.startswith("subject_token=")][0].split("=", 1)[1]
        bad = (case == "wif-baseline-refused" or
               (token.endswith("wrongaud") and case != "wif-aud-open") or
               (token.startswith("eyJ") and case != "wif-iss-open"))
        output.write_text(json.dumps({"error": {"status": "INVALID_ARGUMENT"}} if bad else {"access_token": "fed-" + token, "expires_in": 3599}))
        emit("400" if bad else "200")
    if any("iamcredentials.googleapis.com" in arg for arg in args):
        header = [a for a in args if a.startswith("Authorization: Bearer ")][0].split("Bearer ", 1)[1]
        other = "s0-wif-other" in header and case != "wif-subject-open"
        output.write_text(json.dumps({"error": {"status": "PERMISSION_DENIED"}} if other else {"accessToken": "acc"}))
        emit("403" if other else "200")
    if any("testIamPermissions" in arg for arg in args) and any(("getCredentials" in a or "osAdminLogin" in a) for a in args):
        perm = "container.clusters.getCredentials" if any("getCredentials" in a for a in args) else "compute.instances.osAdminLogin"
        subject = any("fake-token-subject" in a for a in args)
        output.write_text(json.dumps({"permissions": [perm] if (not subject or case == "apply-open") else []}))
        emit("200")
    if any("testIamPermissions" in arg for arg in args) and any("container.clusters.create" in a for a in args):
        held = ["container.clusters.create", "container.clusters.update"]
        if case == "console-has-delete" or (case == "grant-project-wide" and exists("b2-grant")):
            held.append("container.clusters.delete")
        output.write_text(json.dumps({"permissions": held}))
        emit("200")
    if any("testIamPermissions" in arg for arg in args):
        output.write_text(json.dumps({"permissions":[] if exists("deny") and case != "deny-ineffective" else ["container.clusters.delete"]}))
        emit("200")
    if any("container.googleapis.com" in arg for arg in args):
        status = "503" if case == "token-server-error" else "403" if exists("disabled") else "200"
        output.write_text(json.dumps({"error":{"status":"PERMISSION_DENIED"}} if status=="403" else {}))
        emit(status)
if tool == "tofu" and args and args[0].startswith("-chdir=") and portable(args[0].split("=",1)[1]).parent.name == "h":
    d = portable(args[0].split("=",1)[1])
    action = args[1]
    name = None
    names = []
    for a in args:
        if a.startswith("-var=names="):
            names = json.loads(a.split("=", 2)[2])
    run_label = next((a.split("=", 2)[2] for a in args if a.startswith("-var=run=")), "")
    if names:
        name = names[0]
    state = d / "terraform.tfstate"
    resources = state.read_text().split() if state.exists() else []
    def write_state(items):
        state.write_text("\n".join(items))
    if action == "init":
        emit("")
    if action == "state" and args[2] == "list":
        emit("\n".join(resources))
    if action == "state" and args[2] == "show":
        emit("tainted" if case == "failed-create-tainted" else "")
    if action == "import":
        # Real tofu: ADDR ID are the last two arguments, and a flag after them is a usage error.
        tail = args[args.index("import")+1:]
        if len(tail) < 2 or any(a.startswith("-") for a in tail[-2:]) or any(not a.startswith("-") for a in tail[:-2]):
            print("The import command expects two arguments.", file=sys.stderr)
            sys.exit(1)
        write_state(resources + ["google_container_cluster.c"])
        emit("")
    if action == "plan":
        if "google_container_cluster.c" in resources or not name:
            emit("")
        print(json.dumps({"type": "planned_change", "change": {"resource": {"addr": 'google_container_cluster.c["%s"]' % name}, "action": "create"}}, separators=(",", ":")))
        sys.stdout.flush()
        sys.exit(2 if "-detailed-exitcode" in args else 0)
    if action == "apply":
        protect = "-var=protect=true" in args
        if d.name in ("pdp", "pdq"):
            # pdp holds the protected cluster, pdq the unprotected control: each its own root and name.
            owned = "s0-e-h-dp" if d.name == "pdp" else "s0-e-h-dq"
            flag = "protect-" + d.name
            if name and name not in lines("clusters"):
                create_cloud_cluster(name, run_label)
            if name:
                mark(flag, "true" if protect else "false")
                emit("")
            held = exists(flag) and (directory / flag).read_text() == "true"
            if (held and case != "protect-ineffective") or (not held and case == "dp-control-ineffective"):
                print("Error: Instance cannot be destroyed: deletion_protection is set to true", file=sys.stderr)
                sys.exit(1)
            drop_line("clusters", owned)
            emit("")
        if d.name == "pfc":
            create_cloud_cluster(name, run_label)
            if case == "provider-deletes":
                add_line("ops", "DELETE_CLUSTER|%s|%s" % (name, now_iso()))
                drop_line("clusters", name)
            print("Error: timeout while waiting for state to become DONE", file=sys.stderr)
            sys.exit(1)
        if d.name == "p1b":
            create_cloud_cluster(name, run_label)
            write_state(["google_container_cluster.c"])
            emit("")
        first = not (d / "applies").exists()
        (d / "applies").write_text("1")
        if first:
            point = int(d.name[1:])
            create_cloud_cluster(name, run_label)
            print(json.dumps({"type": "apply_start", "hook": {"resource": {"addr": 'google_container_cluster.c["%s"]' % name}}}))
            sys.stdout.flush()
            add_line("ops", "CREATE_CLUSTER|%s|%s" % (name, now_iso()))
            if point == 2:
                add_line("ops", "DELETE_NODE_POOL|%s|%s" % (name, now_iso()))
            events = {3: ["google_container_cluster.c"], 4: ["google_container_cluster.c", "google_container_node_pool.p1"],
                      5: ["google_container_cluster.c", "google_container_node_pool.p1", "google_container_node_pool.p2"]}.get(point, [])
            write_state(events)
            for r in events:
                print(json.dumps({"type": "apply_complete", "hook": {"resource": {"addr": r + '["%s"]' % name}}}))
                sys.stdout.flush()
            deadline = time.time() + 120
            while time.time() < deadline:
                time.sleep(0.05)
            sys.exit(1)
        if "google_container_cluster.c" in resources:
            write_state(["google_container_cluster.c", "google_container_node_pool.p1", "google_container_node_pool.p2"])
            emit("")
        if case == "dup-create":
            create_cloud_cluster(name, run_label)
            emit("")
        print("Error: googleapi: Error 409: Already exists: cluster " + name, file=sys.stderr)
        sys.exit(1)
    emit("")
if tool == "tofu":
    if args == ["version","-json"]:
        emit({"terraform_version":"1.10.10"})
    d = portable(args[0].split("=",1)[1])
    action = args[1]
    if d.name.startswith("encryption") and not os.environ.get("TF_ENCRYPTION") and action in ("plan","show","apply") and case != "encryption-ineffective":
        print("Error: encryption key provider missing\n  on encryption.tf line 2",file=sys.stderr)
        sys.exit(1)
    if d.name == "encryption" and action == "init" and "-backend=false" in args:
        # measured on tofu 1.10.10: an existing encrypted local state is read by init
        print("Error refreshing state: Unsupported state file format",file=sys.stderr)
        sys.exit(1)
    if d.name == "pg" and action == "plan" and exists("noinherit") and case != "noinherit-ineffective":
        print("pq: permission denied for schema s0",file=sys.stderr)
        sys.exit(1)
    if action in ("init","validate","test","plan","show","force-unlock"):
        if action == "plan":
            for arg in args:
                if arg.startswith("-out="): (d/arg.split("=",1)[1]).write_text("fake saved plan")
        if action == "force-unlock":
            if not args[-1].isdigit():
                print("Failed to unlock state: Lock ID should be numerical value", file=sys.stderr)
                sys.exit(1)
            (directory/"lock").unlink(missing_ok=True)
        emit("")
    if action == "apply":
        live = "-var=pause=true" in args or d.name == "gcs"
        if live:
            if d.name=="gcs": mark("lock")
            (d/"started").touch()
            import time
            while not (d/"release").exists(): time.sleep(0.01)
            if exists("revoked") and case != "cut-ineffective":
                print("Error: Failed to persist state to backend\nError: Error releasing the state lock\ncannot reconnect: role is not permitted to log in",file=sys.stderr)
                sys.exit(1)
            (d/"after").write_text("provider-called")
            mark("pg-state","changed")
            if d.name=="gcs": (directory/"lock").unlink(missing_ok=True)
        else:
            mark("pg-state","initial")
        emit("")
if tool == "psql":
    sql = args[args.index("-c")+1] if "-c" in args else sys.stdin.read()
    if "CREATE ROLE" in sql:
        (directory/"revoked").unlink(missing_ok=True)
        (directory/"sessions-dropped").unlink(missing_ok=True)
    if "ALTER ROLE" in sql and "NOLOGIN" in sql:
        mark("revoked")
    if "WITH INHERIT FALSE" in sql:
        mark("noinherit")
    elif "WITH INHERIT TRUE" in sql:
        (directory/"noinherit").unlink(missing_ok=True)
    if "md5(data)" in sql:
        emit((directory/"pg-state").read_text() if exists("pg-state") else "empty")
    if "pg_terminate_backend" in sql and "WHERE stopped" in sql:
        mark("sessions-dropped")
        emit("1")
    if "pg_locks" in sql:
        emit("0" if exists("sessions-dropped") else "1")
    if "SELECT count(*)" in sql:
        emit("0")
    if "SELECT * FROM other.secret" in sql:
        if case == "cross-schema-open": emit("secret")
        print("permission denied for schema other",file=sys.stderr)
        sys.exit(1)
    if sql.strip() == "SELECT 1":
        if exists("revoked"):
            print("role is not permitted to log in",file=sys.stderr)
            sys.exit(1)
        emit("1")
    if "SHOW server_version" in sql: emit("16.0")
    if any(x in sql for x in ("REVOKE","DROP ROLE","CREATE DATABASE","CREATE ROLE","ALTER ROLE","pg_terminate_backend","DROP DATABASE")):
        emit("")
if tool == "unshare":
    os.execvp("tofu",args[args.index("tofu")+1:])
if tool == "kind":
    if args[:2] == ["get","kubeconfig"]: emit("fake kubeconfig")
    if args[:2] in (["create","cluster"],["delete","cluster"]): emit("")
if tool == "docker":
    if args[0]=="inspect": emit("127.0.0.2")
    if "iptables" in args or "ip6tables" in args: emit("")
    if "crictl" in args and "ps" in args:
        emit({"containers":[{"id":"container","labels":{"io.kubernetes.pod.uid":"pod-uid"}}]})
    if "crictl" in args and "exec" in args and any(x.endswith("chain.log") for x in args):
        now = int(time.time())
        cut = int(lines("cutat")[0]) if exists("cutat") else None
        control = args[1].endswith("-worker2")
        out = ["L sts 3599", "L access 600"]
        if cut is None:
            out.append("%d 200" % (now - 30))
        else:
            refuse_at = {"late-refusal": 5000, "no-refusal": None}.get(case, 4000)
            for off in range(-30, 6001, 300):
                code = 200
                if not control and refuse_at is not None and off >= refuse_at:
                    code = 403
                if control and case == "ctl-dead" and off >= 100:
                    code = 403
                out.append("%d %d" % (cut + off, code))
        emit("\n".join(out))
    if "crictl" in args and "exec" in args:
        value=int((directory/"heartbeat").read_text())+1 if exists("heartbeat") else 1
        mark("heartbeat",str(value))
        emit(str(value))
if tool == "kubectl":
    if args[0].startswith("--kubeconfig="):
        kc = portable(args[0].split("=", 1)[1]).read_text()
        if "fake-token-subject" in kc and case != "apply-open":
            print('Error from server (Forbidden): secrets is forbidden: User cannot list resource "secrets"', file=sys.stderr)
            sys.exit(1)
        emit("NAME TYPE")
    if args[:2] == ["get", "--raw"]:
        key = {"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256", "n": "abc", "e": "AQAB"}
        if case == "jwks-private":
            key["d"] = "secret"
        emit({"keys": [key]})
    if args[:1] == ["exec"]:
        emit("tok-" + args[1] + "-" + args[-1].rsplit("/", 1)[1])
    if args[:2] == ["create", "serviceaccount"]:
        emit("")
    if args[:1] == ["delete"] and len(args) > 1 and args[1] == "pod" and "--force" in args:
        mark("cutat", str(int(time.time())))
        emit("")
    if args[:2] == ["get", "pod"] and "-o" in args and args[args.index("-o") + 1].startswith("jsonpath"):
        emit("pod-uid")
    if args[:2] == ["version","-o"]:
        emit({"serverVersion":{"gitVersion":"v1.34.1"}})
    if args[:2] == ["delete","node"]:
        mark("node-deleted")
        emit("")
    if args[0] in ("apply","wait","delete"):
        emit("")
    if args[:2] == ["get","pod"]:
        terminated=exists("node-deleted") and case=="forged-termination"
        metadata={"uid":"pod-uid","finalizers":["fleet-s0.devicechain.io/observe"]}
        if exists("node-deleted"): metadata["deletionTimestamp"]="2026-11-21T00:00:00Z"
        emit({"metadata":metadata,"status":{"phase":"Failed" if terminated else "Running",
            "conditions":[],"containerStatuses":[{"state":{"terminated":{}} if terminated else {"running":{}}}]}})
    if args[:2] == ["get","pv"]:
        emit({"items":[] if case=="no-disk" else [{"spec":{"csi":{"volumeHandle":"projects/%s/zones/%s/disks/s0-disk" % (os.environ["FLEET_S0_PROJECT"], os.environ["FLEET_S0_LOCATION"])}}}]})
    if args[:2] == ["get","volumesnapshotcontent"]:
        emit({"items":[{"status":{"snapshotHandle":"projects/%s/global/snapshots/s0-snapshot" % os.environ["FLEET_S0_PROJECT"]}}]})
print("scripted fake: unexpected command: " + tool + " " + " ".join(args), file=sys.stderr)
sys.exit(97)
