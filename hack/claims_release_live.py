# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Disposable-cluster probes. Only allowlisted observations leave the working directory.

Serving driver extension to claim-shadow-verification.md. Use its CLAIM_* environment
plus CLAIM_CD_DB. Keep state across invocations in CLAIM_STATE. Return one JSON object
per call, exit nonzero on missing instrumentation. No fixture mode on the serving path.

* race-ready prepares the fresh CLAIM_TENANT for a CD PREPARE. race-activate attempts
  that actual operation once (no simulated lock), returning tenant, operation PREPARE,
  observed backend pid and result LOCK_TIMEOUT. Leave the tenant retryable in SHADOW.
* prepare, readiness and control follow the existing serving driver contract.
* boundary PREPARE pauses at admission before owner stages. resume PREPARE advances
  to both prepared, boundary STAGE holds them there. Return {step,tenant,paused:true}
  for each boundary. resume STAGE releases the fixture.
* refresh STEP POD UID waits for this replacement's admission decision and attempts
  a policy refresh under its bridge login. Return step, tenant, writerUID, outcome
  (REFUSED or ADMITTED), refresh (REFUSED or APPLIED), and committed writes (integer).
  A connection failure, failed startup or a blocked readiness request is not refusal.
  plant/restore writer-admission bypasses/restores only the replacement interlock.
"""

import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, ExitStack
import importlib
import ipaddress
import json
from pathlib import Path
import re
import subprocess
import tempfile
import time
from urllib.request import Request, urlopen

import claims_qualification as q

bridge = importlib.import_module("claim-bridge-qualification")
DM, CD = bridge.OWNERS
UM = "user-management"
EAST, WEST = bridge.TENANTS


def until(read, seconds=30):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        result = read()
        if result:
            return result
        time.sleep(.15)
    raise ValueError("timeout waiting for " + read.__name__)


def post(url, payload, **headers):
    req = Request(url, json.dumps(payload).encode(), {"Content-Type": "application/json", **headers})
    with urlopen(req, timeout=45) as response:
        return json.load(response)


def gql(url, query, variables, auth="", tenant="", race=False):
    headers = {"Authorization": "Bearer " + auth} if auth else {}
    if tenant:
        headers["X-DC-Tenant"] = tenant
    body = post(url, {"query": query, "variables": variables}, **headers)
    if body.get("errors"):
        errors = body["errors"]
        q.check(race and len(errors) == 1 and not body.get("data")
                and errors[0]["message"] == q.RETRY, "unexpected GraphQL error or unclassified contention")
        return {"error": q.RETRY}
    result, = body["data"].values()
    return result


def enqueue(url, access, kind, token, expiry=None, race=False):
    req = dict(token=token, name="reboot", payload='{"delaySeconds":5}')
    if expiry:
        req["expiresAt"] = expiry
    if kind == "direct":
        req["deviceToken"] = q.DEVICE
        query = """mutation($r:CommandCreateRequest!){createCommand(request:$r){
                   command{token deviceToken batchToken status} rejection{code}}}"""
    else:
        req.update(deviceTokens=[q.DEVICE], allowPartial=False)
        query = """mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r){
                   batch{token accepted} rejection{code}}}"""
    return gql(url, query, {"r": req}, access, race=race)


def triple(before, planted, after):
    return dict(before=before, planted=planted, after=after)


class Drill:
    def __init__(self, args, cluster, env, dbs, releases):
        self.args, self.cluster, self.dbs = args, cluster, dbs
        self.env = {**env, "CLAIM_CD_DB": dbs[CD]}
        self.state = Path(env["CLAIM_STATE"])
        self.pg, self.releases = env["CLAIM_PG"], releases
        self.doc = args.doc
        self.controls = self.doc["controls"]
        self.templates = {d["metadata"]["name"]: d["spec"]["template"]
                          for d in json.loads(Path(env["CLAIM_BRIDGE_DEPLOYMENTS"]).read_bytes())["items"]}

    def sql(self, query, area=CD):
        return self.cluster.sql(self.pg, self.dbs[area],
                                f"""SET search_path="{area}"; SET statement_timeout='10s'; {query}""")

    def driver(self, *cmd, tenant=EAST):
        raw = bridge.run(self.args.driver, *cmd, timeout=180, env={**self.env, "CLAIM_TENANT": tenant})
        return json.loads(raw, object_pairs_hook=q.unique)

    def ready(self, area):
        selector = "devicechain.io/functional-area=" + area
        pod, = self.cluster.obj("get", "pods", "-l", selector)["items"]
        return pod["metadata"]["name"]

    def inspect(self, name, tag):
        pod = self.cluster.obj("get", "pod", name)
        meta, status = pod["metadata"], pod["status"]
        spec, = [c for c in pod["spec"]["containers"] if c["name"] == CD]
        app, = [c for c in status["containerStatuses"] if c["name"] == CD]
        refs, indexes, _ = self.releases[tag]
        running = bridge.platform_digest(name, spec, app, refs, indexes, "linux/amd64", tag)
        return dict(uid=meta["uid"], pod=name, ip=str(ipaddress.ip_address(status["podIP"])),
                    ready=not meta.get("deletionTimestamp") and app["ready"]
                    and any(c["type"] == "Ready" and c["status"] == "True" for c in status["conditions"]),
                    running=running["imageID"].split("@")[-1], index=refs[CD], amd64=indexes[CD]["linux/amd64"])

    @contextmanager
    def forward(self, pod, port=8080):
        with tempfile.TemporaryFile() as log:
            cmd = ["kubectl", "--context", self.cluster.context, "-n", self.cluster.namespace,
                   "port-forward", "--address=127.0.0.1", "pod/" + pod, f":{port}"]
            proc = subprocess.Popen(cmd, stdout=log, stderr=subprocess.STDOUT, env=self.cluster.env)
            try:
                def forwarded():
                    q.check(proc.poll() is None, "lost port-forward")
                    log.seek(0)
                    return re.search(rb"Forwarding from 127\.0\.0\.1:(\d+)", log.read())
                yield "http://127.0.0.1:" + until(forwarded)[1].decode() + ("/graphql" if port == 8080 else "")
            finally:
                proc.terminate()
                proc.wait(timeout=10)

    @contextmanager
    def replacement(self, name, wait=False):
        template = self.templates[CD]
        manifest = {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name,
                    "labels": {**template["metadata"]["labels"], "claim-copy": name}},
                    "spec": template["spec"]}
        # Avoid adoption by the Deployment's ReplicaSet (no pod-template-hash).
        created = json.loads(bridge.run("kubectl", "--context", self.cluster.context, "-n",
                             self.cluster.namespace, "create", "-f", "-", "-o", "json",
                             data=json.dumps(manifest).encode(), env=self.cluster.env))
        try:
            if wait:
                self.cluster.k("wait", "--for=condition=Ready", "pod/" + name, "--timeout=240s")
            yield created["metadata"]["uid"]
        finally:
            self.cluster.k("delete", "pod", name, "--wait=true", "--timeout=120s")

    def login(self, tenant):
        identity = json.loads((self.state / (tenant + ".json")).read_bytes())["identity"]
        login = gql(self.um, """mutation($email:String!,$password:String!){
                    login(email:$email,password:$password){identityToken}}""", identity)
        return gql(self.um, """mutation($i:String!,$t:String!){
                   selectTenant(identityToken:$i,tenant:$t){accessToken}}""",
                   dict(i=login["identityToken"], t=tenant))["accessToken"]

    def provision(self, tenant):
        access = self.login(tenant)
        for kind, request in (
            ("DeviceType", dict(token=q.DEVICE, name="Drill pull", profileToken="apiprobe-device-profile",
                                commandChannel="HTTP_PULL")),
            ("Device", dict(token=q.DEVICE, name="Drill device", deviceTypeToken=q.DEVICE)),
        ):
            created = gql(self.dm, "mutation($r:" + kind + "CreateRequest!){create" + kind
                          + "(request:$r){token}}", {"r": request}, access)
            q.check(created == {"token": q.DEVICE}, "missing HTTP_PULL device")
        return access

    def machine(self):
        # Same internal mint and subject as event-sources' HTTP_PULL adapter.
        template = self.cluster.obj("get", "deployment", UM)["spec"]["template"]
        credential = self.runtime(template)["infrastructure"]["serviceAuth"]["secret"]
        return post(self.internal + "/auth/service-token",
                    {"subject": "event-sources", "authorities": ["command:claim"]},
                    **{"X-DC-Service-Secret": credential})["token"]

    def runtime(self, pod):
        volume, = [v for v in pod["spec"]["volumes"] if v["name"] == "instance-config"]
        data = self.cluster.obj("get", "secret", volume["secret"]["secretName"])["data"]
        return json.loads(base64.b64decode(data["instance-runtime"]))

    def snapshot(self, tenant, token=None, plant=""):
        # A single MVCC snapshot. In a race read ALL of this dedicated device's
        # receipts, even if the transaction left no command to join them to.
        scope = f"tenant_id='{tenant}'"
        batch = command = journal = ""
        if token:
            batch = f" AND token='{token}'"
            command = f" AND (token='{token}' OR batch_token='{token}')"
            journal = " AND (effect_id IN (SELECT token FROM c) OR related_effect_id IN (SELECT token FROM c))"
        statement = f"""
          WITH c AS (SELECT * FROM commands WHERE {scope} AND device_token='{q.DEVICE}' {command}),
          j AS (SELECT * FROM control_admission_journal WHERE {scope} AND device='{q.DEVICE}' {journal})
          SELECT jsonb_build_object(
            'commands',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'token',token,'device',device_token,
              'batch',batch_id,'batchToken',batch_token,'name',name,'status',status,
              'attempts',coalesce(delivery_attempts,0),'delivery',delivery_evidence) ORDER BY id) FROM c),'[]'),
            'batches',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'token',token,
              'accepted',accepted,'resolved',resolved)) FROM command_batches WHERE {scope} {batch}
              AND (id IN (SELECT batch_id FROM c) OR token LIKE 'collision-%' OR token LIKE 'probe-%')),'[]'),
            'journal',coalesce((SELECT jsonb_agg(jsonb_build_array(attempt,effect_id,kind,mode,action,baseline)
              ORDER BY attempt) FROM j WHERE stage='command_enqueue' AND point='reboot'),'[]'),
            'dispatch',coalesce((SELECT jsonb_agg(jsonb_build_array(related_effect_id,baseline_reason,baseline))
              FROM j WHERE stage='command_dispatch'),'[]'))"""
        if plant:
            # As the area's own login: above the writer floor the database admits no superuser.
            writer = f"""DO $$ BEGIN PERFORM set_config('session_authorization', regexp_replace(o, 'migrate$', 'serve'), true),
              set_config('role', o, true) FROM (SELECT pg_get_userbyid(nspowner)::text o FROM pg_namespace
              WHERE nspname = '{CD}') n; END $$"""
            return json.loads(self.sql(f"BEGIN; {writer}; {plant}; {statement}; ROLLBACK"))
        def committed():
            db = json.loads(self.sql(statement))
            if (db["commands"] and len(db["journal"]) >= len(db["commands"])
                    and len(db["dispatch"]) >= sum(c["attempts"] for c in db["commands"])):
                return db
        return until(committed, 12)

    def expiry_setup(self, ip):
        # Keep both pods Ready. Only the bridge IP may expire the named rows.
        # A suppressed update records an actual sweep attempt, not a sleep.
        self.sql(f"""
          CREATE TABLE drill_expiry(token text, client inet, allowed boolean);
          GRANT INSERT, SELECT ON drill_expiry TO PUBLIC;
          CREATE FUNCTION drill_expire() RETURNS trigger LANGUAGE plpgsql AS $$
          DECLARE ok boolean;
          BEGIN
            IF NEW.tenant_id='{EAST}' AND NEW.token LIKE 'probe-expiry-%' AND NEW.status='EXPIRED' THEN
              ok := inet_client_addr()='{ip}'::inet AND NEW.expires_at <= clock_timestamp()
                    AND (NEW.token <> 'probe-expiry-planted' OR EXISTS (
                      SELECT FROM "command-delivery".drill_expiry WHERE token='resume'));
              INSERT INTO "command-delivery".drill_expiry VALUES (NEW.token,inet_client_addr(),ok);
              IF NOT ok THEN RETURN NULL; END IF;
            END IF;
            RETURN NEW;
          END $$;
          CREATE TRIGGER drill_expire BEFORE UPDATE ON commands FOR EACH ROW EXECUTE FUNCTION drill_expire()""")

    def action(self, action, phase, access, machine):
        tenant = WEST if action == "peer" else EAST
        pod = self.doc["pods"]["rc" if tenant == WEST else "old"]
        url = self.rc if tenant == WEST else self.old
        token = f"probe-{action}-{phase}"
        expiry = self.sql("""SELECT to_char(clock_timestamp() AT TIME ZONE 'UTC' + interval '8 seconds',
                                           'YYYY-MM-DD"T"HH24:MI:SS"Z"')""") if action == "expiry" else None
        api = enqueue(url, access, "batch" if action == "batch" else "direct", token, expiry)
        db = self.snapshot(tenant, token)
        cmd, = db["commands"]
        row = dict(uid=pod["uid"], tenant=tenant, round=phase, api=api, db=db,
                   queued=[cmd["id"], cmd["status"], cmd["attempts"]])
        planted = phase == "planted"
        if action == "cancel":
            row["cancel"] = None
            if not planted:
                row["cancel"] = gql(url, "mutation($t:String!){cancelCommand(token:$t){token status}}",
                                    {"t": token}, access)
        elif action == "expiry":
            sweeps = f"""SELECT jsonb_agg(jsonb_build_array(host(client),allowed)) FROM drill_expiry
                         WHERE token='{token}' AND allowed IS {'FALSE' if planted else 'TRUE'}"""
            row["sweeps"] = json.loads(until(lambda: self.sql(sweeps), 180))
        else:
            def pull():
                return gql(url, "mutation($d:String!){pullCommands(deviceToken:$d){token name attempt}}",
                           {"d": q.DEVICE}, machine, tenant)
            row["pull"] = pull()
            claimed, = self.snapshot(tenant, token)["commands"]
            row["claimed"] = [claimed["id"], claimed["status"], claimed["attempts"]]
            row["again"] = pull()
            row["answer"] = None
            if not planted or action != "direct":
                row["answer"] = gql(url, """mutation($t:String!,$d:String!){
                    respondToPulledCommand(token:$t,deviceToken:$d,success:true)}""",
                    {"t": cmd["token"], "d": q.DEVICE}, machine, tenant)
        row["db"] = self.snapshot(tenant, token)
        if planted:
            if action == "batch":
                q.lifecycle(action, row, self.doc["pods"])
                row["db"] = self.snapshot(tenant, token, f"""DELETE FROM control_admission_journal
                    WHERE tenant_id='{tenant}' AND stage='command_enqueue' AND attempt={int(cmd['id'])}""")
                q.lifecycle(action, {**row, "db": self.snapshot(tenant, token)}, self.doc["pods"])
            elif action == "expiry":
                self.sql("INSERT INTO drill_expiry(token) VALUES ('resume')")
                until(lambda: self.sql(sweeps.replace("IS FALSE", "IS TRUE")), 180)
            elif action == "direct":
                gql(url, """mutation($t:String!,$d:String!){
                    respondToPulledCommand(token:$t,deviceToken:$d,success:true)}""",
                    {"t": cmd["token"], "d": q.DEVICE}, machine, tenant)
            elif action == "cancel":
                gql(url, "mutation($t:String!){cancelCommand(token:$t){token status}}", {"t": token}, access)
        return row

    def shadow(self, tenant):
        return {area: json.loads(self.sql(f"""SELECT jsonb_build_array(effective,activation_epoch,
                (SELECT count(*) FROM control_activation_stages WHERE tenant_id='{tenant}'),
                (SELECT count(*) FROM control_activation_identities WHERE tenant_id='{tenant}'))
                FROM control_admission_policies WHERE tenant_id='{tenant}'""", area)) for area in (DM, CD)}

    def lifecycle(self):
        access, peer = self.provision(EAST), self.provision(WEST)
        name = "claims-bridge"
        with self.replacement(name, wait=True) as uid, self.forward(name) as self.old:
            def endpoints():
                old = self.inspect(name, self.args.bridge)
                rc = self.inspect(self.rc_name, self.args.candidate)
                return dict(old=old, rc=rc, endpoint=old, peer=rc)
            pods = self.doc["pods"] = endpoints()
            q.check(q.identity(pods) and pods["old"]["uid"] == uid, "bridge identity")
            self.expiry_setup(pods["old"]["ip"])
            life = self.doc["lifecycle"] = {}
            life["peer"] = self.action("peer", "before", peer, self.machine())
            q.lifecycle("peer", life["peer"], pods)
            self.controls["identity"] = triple(pods, {**pods, "endpoint": pods["peer"]}, endpoints())
            for action, name_of_control in (("direct", "settlement"), ("batch", "receipt"),
                                            ("cancel", "cancel"), ("expiry", "expiry")):
                samples = {}
                for phase in ("before", "planted", "after"):
                    samples[phase] = self.action(action, phase, access, self.machine())
                    q.check(endpoints() == pods, "writer changed during lifecycle")
                    if phase != "planted":
                        q.lifecycle(action, samples[phase], pods)
                q.control(name_of_control, samples, pods)
                self.controls[name_of_control] = samples
                life[action] = samples["after"]
            self.sql("DROP TRIGGER drill_expire ON commands; DROP FUNCTION drill_expire(); DROP TABLE drill_expiry")
            self.doc["shadow"] = {t: self.shadow(t) for t in (EAST, WEST)}
        self.doc["retired"] = uid
        refs, indexes, _ = self.releases[self.args.candidate]
        inventory = self.cluster.images(self.args.candidate, refs, indexes, self.args.evidence)
        self.doc["remaining"] = [p["uid"] for p in inventory if p["area"] == CD]
        q.check(self.doc["remaining"] == [pods["rc"]["uid"]], "old writer still present")

    @contextmanager
    def barrier(self, tenant):
        # Observe the actual member BEFORE the unique index can wait or abort.
        # The first writer stops AFTER the release's statement-level guard
        # (alphabetic trigger order), holding both its insert and owner fence.
        self.sql(f"""
          CREATE FUNCTION drill_mark() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN
            IF NEW.tenant_id='{tenant}' AND NEW.device_token='{q.DEVICE}' THEN
              IF NEW.batch_id IS NULL THEN
                PERFORM pg_advisory_xact_lock(436301,0);
              ELSE
                IF NEW.token <> 'dcb'||NEW.batch_id::text||'-000000' THEN
                  RAISE EXCEPTION 'wrong member token';
                END IF;
                PERFORM pg_advisory_xact_lock(436302,NEW.batch_id::int);
              END IF;
            END IF;
            RETURN NEW;
          END $$;
          CREATE TRIGGER drill_mark BEFORE INSERT ON commands FOR EACH ROW EXECUTE FUNCTION drill_mark();
          CREATE FUNCTION drill_wait() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN
            IF EXISTS (SELECT FROM inserted WHERE tenant_id='{tenant}' AND device_token='{q.DEVICE}') THEN
              PERFORM pg_advisory_xact_lock(436303,0);
            END IF;
            RETURN NULL;
          END $$;
          CREATE TRIGGER zz_drill_wait AFTER INSERT ON commands REFERENCING NEW TABLE AS inserted
            FOR EACH STATEMENT EXECUTE FUNCTION drill_wait()""")
        cmd = ["kubectl", "--context", self.cluster.context, "-n", "dc-system", "exec", "-i", self.pg,
               "--", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", self.dbs[CD]]
        with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, env=self.cluster.env) as proc:
            try:
                proc.stdin.write(b"BEGIN; SET idle_in_transaction_session_timeout='35s'; "
                                 b"SELECT pg_advisory_xact_lock(436303,0);\n")
                proc.stdin.flush()
                yield int(until(lambda: self.sql("""SELECT pid FROM pg_locks WHERE locktype='advisory'
                    AND classid=436303 AND objid=0 AND objsubid=2 AND granted"""), 5))
            finally:
                proc.communicate(b"ROLLBACK;\n", timeout=10)
                q.check(proc.returncode == 0, "barrier session lost")
                self.sql("""DROP TRIGGER zz_drill_wait ON commands; DROP FUNCTION drill_wait();
                            DROP TRIGGER drill_mark ON commands; DROP FUNCTION drill_mark()""")

    def marker(self, kind):
        key = 436301 if kind == "direct" else 436302
        return json.loads(until(lambda: self.sql(f"""SELECT jsonb_build_array(pid,objid::bigint)
            FROM pg_locks WHERE locktype='advisory' AND granted AND classid={key} AND objsubid=2"""), 6))

    def observe(self, tenant, order, pids):
        first = pids[order]
        second = pids["batch" if order == "direct" else "direct"]
        # The production owner sets lock_timeout to 500ms. Poll *inside*
        # Postgres, avoiding a kubectl round trip per sample.
        query = f"""
          DO $$
          DECLARE stop_at timestamptz := clock_timestamp()+interval '5 seconds';
                  waiter int; key bigint := hashtextextended('{tenant}',20270405000106);
          BEGIN LOOP
            SELECT l.pid INTO waiter FROM pg_locks l JOIN pg_stat_activity a ON l.pid=a.pid
             WHERE l.locktype='advisory' AND l.mode='ExclusiveLock' AND NOT l.granted AND l.objsubid=1
               AND l.database=(SELECT oid FROM pg_database WHERE datname=current_database())
               AND l.classid::bigint=(key>>32 & 4294967295) AND l.objid::bigint=(key & 4294967295)
               AND a.client_addr='{self.doc["pods"]["rc"]["ip"]}'::inet
               AND {first}=ANY(pg_blocking_pids(l.pid));
            IF waiter IS NOT NULL THEN
              PERFORM set_config('drill.wait',jsonb_build_array(waiter,pg_blocking_pids(waiter),
                      pg_blocking_pids({pids["batch"]}),pg_blocking_pids({pids["direct"]}))::text,true);
              EXIT;
            END IF;
            IF clock_timestamp()>stop_at THEN RAISE EXCEPTION 'owner wait missing'; END IF;
            PERFORM pg_stat_clear_snapshot(); PERFORM pg_sleep(0.01);
          END LOOP; END $$;
          SELECT current_setting('drill.wait')"""
        with ThreadPoolExecutor(1) as pool:
            sample = pool.submit(self.sql, query)
            call = self.driver("race-activate", tenant=tenant)
            waiter, blockers, batch, direct = json.loads(sample.result())
        q.check(call["tenant"] == tenant and call["operation"] == "PREPARE"
                and call["result"] == "LOCK_TIMEOUT" and waiter != second, "activation probe")
        return dict(order=order, pids={**pids, "activation": waiter}, driverPID=call["pid"],
                    ownerWait=True, blocking=dict(activation=blockers, direct=direct, batch=batch))

    def race(self, order):
        tenant = "race-" + order
        bridge.seed_tenants(self.args, self.state, self.cluster.env, self.cluster,
                            self.state / "bridge-schemas", (tenant,))
        access = self.provision(tenant)
        self.driver("race-ready", tenant=tenant)
        other = "direct" if order == "batch" else "batch"
        tokens = {"batch": "collision-" + order}
        # Prediction only for direct-first. An intervening sequence consumer
        # invalidates the run; the trigger's NEW.batch_id is authoritative.
        if order == "direct":
            predicted = int(self.sql("""SELECT pg_sequence_last_value(
                          pg_get_serial_sequence('command_batches','id')::regclass)+1"""))
            tokens["direct"] = q.derived(predicted)

        def send(kind):
            return enqueue(self.rc, access, kind, tokens[kind], race=True)

        with ThreadPoolExecutor(2) as pool:
            with self.barrier(tenant) as holder:
                first = pool.submit(send, order)
                pid, batch_id = self.marker(order)
                until(lambda: self.sql(f"SELECT 1 WHERE {holder}=ANY(pg_blocking_pids({pid}))"), 5)
                if order == "batch":
                    tokens["direct"] = q.derived(batch_id)
                second = pool.submit(send, other)
                pid2, observed = self.marker(other)
                if other == "batch":
                    batch_id = observed
                q.check(tokens["direct"] == q.derived(batch_id), "unexpected batch row ID")
                pids = {order: pid, other: pid2, "barrier": holder}
                wait = self.observe(tenant, order, pids)
                q.check(q.overlap(wait), "missing concurrent insert/owner wait")
                if order == "direct":
                    absent = json.loads(self.sql(f"SELECT to_jsonb(pg_blocking_pids({int(wait['driverPID'])}))"))
                    q.check(absent == [], "activation still waiting")
                    omitted = {**wait, "ownerWait": False, "blocking": {**wait["blocking"], "activation": absent}}
                    self.controls["overlap"] = triple(wait, omitted, self.observe(tenant, order, pids))
            winner, loser = first.result(), second.result()
        row = dict(**wait, **tokens, tenant=tenant, batchID=batch_id, member=q.derived(batch_id),
                   ordinal=0, winner=winner, loser=loser, uid=self.doc["pods"]["rc"]["uid"])
        row["initial"] = self.snapshot(tenant)
        row["retry"] = send(other) if loser == {"error": q.RETRY} else None
        row["final"] = self.snapshot(tenant)
        q.check(q.classification(row) and q.atomic(row), order + " race or retry")
        if order == "batch":
            orphan = self.snapshot(tenant, plant=f"""DELETE FROM commands WHERE tenant_id='{tenant}'
                                                  AND device_token='{q.DEVICE}'""")
            restored = {**row, "initial": self.snapshot(tenant)}
            self.controls["atomicity"] = triple(row, {**row, "initial": orphan}, restored)
            self.controls["classification"] = triple(row, {**row, "loser": {"error": "23505"}}, restored)
            different = enqueue(self.rc, access, "direct", "wrong-member")
            q.check(different == q.success("direct", "wrong-member"), "token plant")
            self.controls["token"] = triple(row, {**row, "direct": different["command"]["token"]}, restored)
        return row

    def projection(self):
        result = {}
        for area in (DM, CD):
            query = f"""SELECT jsonb_build_object('requested',requested,'effective',effective,
                'revision',revision,'activation_epoch',activation_epoch,'synced_at',synced_at)
                FROM control_admission_policies WHERE tenant_id='{EAST}'"""
            result[area] = json.loads(self.sql(query, area))
        return result

    def legacy_refresh(self, pod):
        # The v1.18.0 pod mounts the shared runtime document. Authenticate a
        # fresh session as that login, like area-rig's role_login_as. SET ROLE
        # would test the wrong session_user. Roll back even an admitted plant.
        cfg = self.runtime(pod)["persistence"]["rdb"]["configuration"]
        sql = f"""
          BEGIN;
          SET LOCAL search_path="command-delivery";
          SET LOCAL statement_timeout='5s';
          DO $$
          BEGIN
            INSERT INTO control_admission_policies AS p
              (tenant_id,requested,effective,revision,synced_at)
            SELECT tenant_id,requested,effective,revision,synced_at+interval '1 second'
              FROM control_admission_policies WHERE tenant_id='{EAST}'
            ON CONFLICT (tenant_id) DO UPDATE SET requested=excluded.requested,
              effective=excluded.effective,revision=excluded.revision,synced_at=excluded.synced_at
            WHERE p.revision<=excluded.revision;
            IF NOT FOUND THEN RAISE EXCEPTION 'missing legacy projection'; END IF;
            PERFORM set_config('drill.refresh','APPLIED',true);
          EXCEPTION WHEN SQLSTATE 'DCA01' THEN
            PERFORM set_config('drill.refresh',SQLSTATE,true);
          END $$;
          SELECT jsonb_build_object('login',session_user,'result',current_setting('drill.refresh'),
            'projection',jsonb_build_object('requested',requested,'effective',effective,'revision',revision,
                'activation_epoch',activation_epoch,'synced_at',synced_at))
            FROM control_admission_policies WHERE tenant_id='{EAST}';
          ROLLBACK;"""
        raw = bridge.run("kubectl", "--context", self.cluster.context, "-n", "dc-system", "exec", "-i",
                         self.pg, "-c", "postgres", "--", "sh", "-ec",
                         'read -r PGPASSWORD; export PGPASSWORD; exec psql -XAtq -v ON_ERROR_STOP=1 '
                         '-h 127.0.0.1 -U "$1" -d "$2" -c "$3"', "sh", cfg["username"], self.dbs[CD],
                         sql, data=(cfg["password"] + "\n").encode(), env=self.cluster.env, timeout=15)
        observation = json.loads(raw)
        q.check(observation["login"] == cfg["username"], "wrong bridge session")
        return observation

    def boundary(self):
        request = json.loads(self.sql(f"""SELECT jsonb_build_array(phase,epoch,revision)
             FROM iam_control_activation_requests WHERE tenant_id='{EAST}' AND finished_at IS NULL
             AND target='ENFORCE'""", UM))
        stages = [json.loads(self.sql(f"""SELECT coalesce(jsonb_agg(jsonb_build_array(
             prepared_epoch,prepared_revision)),'[]') FROM control_activation_stages
             WHERE tenant_id='{EAST}'""", area)) for area in (DM, CD)]
        return request, stages

    def attempt(self, step, phase, census):
        before = self.projection()
        request, stages = self.boundary()
        name = f"replacement-{step.lower()}-{phase}"
        with self.replacement(name) as uid:
            # No arbitrary kubectl failure, readiness timeout or driver verdict
            # counts. Match the admission decision to this exact new pod.
            result = self.driver("refresh", step, name, uid)
            pod = self.cluster.obj("get", "pod", name)
            spec, = [c for c in pod["spec"]["containers"] if c["name"] == CD]
            pin = self.releases[self.args.bridge][0][CD]
            q.check(spec["image"] == f"{bridge.REGISTRY}/{CD}:{self.args.bridge}@{pin}"
                    and pod["metadata"]["uid"] == uid and result["step"] == step
                    and result["tenant"] == EAST, "wrong replacement")
            sql = self.legacy_refresh(pod)
            after = self.projection()
            q.check((request, stages) == self.boundary(), "boundary moved")
            return dict(step=step, tenant=EAST, prepared=True, census=census, index=pin,
                        attemptUID=uid, request=request, stages=stages, before=before, after=after,
                        sqlstate=sql["result"], observed=sql["projection"],
                        **{k: result[k] for k in ("writerUID", "outcome", "refresh", "writes")})

    def admission(self, old, rc):
        self.driver("prepare")
        report = self.driver("readiness")
        ready = report["data"]["tenantControlAdmissionReadiness"]
        q.check(not report.get("errors") and ready["tenant"] == EAST and ready["prepared"] is True
                and ready["ready"] is True and ready["active"] is False and ready["blockers"] == []
                and ready["effectiveMode"] == "SHADOW", "no clean serving census; PR5 blocked")
        census = [p["metadata"]["uid"] for p in self.cluster.obj("get", "pods")["items"]]
        self.doc["admission"] = {}
        for step in q.BOUNDARIES:
            boundary = self.driver("boundary", step)
            q.check(boundary == {"step": step, "tenant": EAST, "paused": True}, "boundary not held")
            before = self.attempt(step, "before", census)
            q.check(q.admission(before) and q.stable(before), "replacement admitted or projection changed")
            self.doc["admission"][step] = before
            if step == "PREPARE":
                with bridge.faults.driver_plant(self.args.driver, "writer-admission", self.env):
                    bad = self.attempt(step, "planted", census)
                after = self.attempt(step, "after", census)
                q.check(q.stable(after), "admission plant not restored")
                self.controls["admission"] = triple(before, bad, after)
                with bridge.faults.driver_plant(self.args.driver, "writer-admission", self.env):
                    changed = self.attempt(step, "projection", census)
                restored = self.attempt(step, "restored", census)
                q.check(q.admission(restored), "projection plant not restored")
                self.controls["projection"] = triple(after, changed, restored)
            else:
                path = self.state / "guard-controls.jsonl"
                for name, plant in bridge.guard_plants(self.cluster, self.pg, self.dbs, old, rc).items():
                    bridge.faults.live_control(self.args.driver, name, path, self.env, plant)
                    measured = json.loads(path.read_text().splitlines()[-1])
                    field = bridge.faults.CONTROLS[name][0]
                    self.controls[name] = {k: {field: measured[k][field]} for k in ("before", "planted", "after")}
                q.check(self.cluster.guard_catalog(self.pg, self.dbs) == rc, "guard restoration")
            self.driver("resume", step)


def tick(args, name):
    now = time.monotonic()
    args.doc["seconds"][name] = max(1, round(now - args.last))
    args.last = now


def probe(args, cluster, env, dbs, releases, old, rc):
    drill = Drill(args, cluster, env, dbs, releases)
    tick(args, "upgrade")
    doc = args.doc
    doc["pg"] = int(drill.sql("SHOW server_version_num")) // 10000
    doc["artifacts"], doc["guards"] = {}, {}
    for key, tag, guards in (("old", args.bridge, old), ("rc", args.candidate, rc)):
        doc["artifacts"][key] = json.loads((args.evidence / (tag + "-artifacts.json")).read_bytes())
        doc["guards"][key] = {g["trigger"]: g["sourceDigest"] for rows in guards.values() for g in rows}
    with ExitStack() as ports:
        drill.rc_name = drill.ready(CD)
        um = drill.ready(UM)
        drill.um = ports.enter_context(drill.forward(um))
        drill.internal = ports.enter_context(drill.forward(um, 8082))
        drill.dm = ports.enter_context(drill.forward(drill.ready(DM)))
        drill.rc = ports.enter_context(drill.forward(drill.rc_name))
        drill.lifecycle()
        tick(args, "lifecycle")
        doc["races"] = {order: drill.race(order) for order in q.ORDERS}
        tick(args, "race")
        drill.admission(old, rc)
        tick(args, "admission")
