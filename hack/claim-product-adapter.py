#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Product side of the v2.0 released-bridge drill. Only for the runner's disposable kind cluster."""

import base64
from contextlib import ExitStack
import datetime
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.request
import uuid

sys.dont_write_bytecode = True
HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("qualification", HERE / "claim-bridge-qualification.py")
bridge = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bridge)
check = bridge.require
DM, CD = bridge.OWNERS
UM = "user-management"
DEVICE = "apiprobe-device"
KEY = "apiprobe-config-mode"
STATUS = """tenant requestId requestedMode effectiveMode revision epoch phase active fenced
            deviceAcknowledged commandAcknowledged blockers{area code subject}"""
PURGE_HELD = "DISPATCH_ATTEMPT_UNRESOLVED"
CLOSED = "candidate enforcement switch is closed (canEnforce=false)"
READINESS = """query($t:String!){tenantControlAdmissionReadiness(tenant:$t){
 tenant effectiveMode prepared ready active blockers{area code subject}}}"""
SWITCH = """{controlAdmission(input:{deviceTokens:["apiprobe-device"],pointKey:"apiprobe-config-mode",
 effect:{originClass:"MANUAL",kind:DIRECT}}){enforced}}"""
SET = """mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){attrKey}}"""
BATCH = """mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r){
 batch{accepted} rejection{code}}}"""


def token():
    return "s7-" + secrets.token_hex(12)


def until(label, read, timeout=150):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = read()
        if result:
            return result
        time.sleep(1)
    raise ValueError("no live evidence for " + label)


def check_switch(tag, enforced, readiness):
    check(bridge.CANDIDATE.fullmatch(tag), "only an exact v2.0.0-rc.N candidate is eligible")
    check(enforced is True, CLOSED)
    for blocker in readiness["blockers"]:
        check(blocker["code"] not in ("WRITER_ENFORCEMENT_UNAVAILABLE", "ENFORCEMENT_UNAVAILABLE",
                                     "LIVE_OLD_WRITER"), CLOSED)
        check(blocker["code"] == "PATH_OBSERVATION_MISSING", "candidate blocked: " + blocker["code"])
    check(readiness["effectiveMode"] == "SHADOW" and readiness["active"] is False,
          "expected inactive SHADOW candidate")


def completed(row, request, mode):
    return (row["requestId"] == request and row["phase"] == "COMPLETE" and row["fenced"] is False
            and row["requestedMode"] == row["effectiveMode"] == mode and row["active"] is (mode == "ENFORCE")
            and row["deviceAcknowledged"] is True and row["commandAcknowledged"] is True)


class Product:
    def __init__(self, stack):
        self.stack = stack
        self.state = Path(os.environ["CLAIM_STATE"])
        self.path = self.state / "adapter.json"
        self.tag = os.environ["CLAIM_CANDIDATE_TAG"]
        self.tenant, self.peer = bridge.TENANTS
        context = os.environ["CLAIM_CONTEXT"]
        instance = context.removeprefix("kind-")
        self.c = bridge.Cluster(os.environ, context, instance)
        check(bridge.CANDIDATE.fullmatch(self.tag) and re.fullmatch("kind-claims-[0-9a-f]{12}", context)
              and os.environ["CLAIM_NAMESPACE"] == self.c.namespace
              and Path(os.environ["KUBECONFIG"]).resolve() == (self.state / "kubeconfig").resolve()
              and (os.environ["CLAIM_TENANT"], os.environ["CLAIM_PEER"]) == bridge.TENANTS,
              "only the released-bridge runner's disposable RC instance is eligible")
        self.pg = os.environ["CLAIM_PG"]
        self.db = dict(zip((UM, DM, CD), (os.environ[f"CLAIM_{area}_DB"] for area in ("UM", "DM", "CD"))))
        self.urls = {}
        self.auth = {}
        self.data = json.loads(self.path.read_bytes()) if self.path.exists() else {}
        self.facts = self.data.setdefault("facts", {"tenant": self.tenant, "peer": self.peer, "peerTraffic": []})

    def sql(self, area, statement):
        return self.c.sql(self.pg, self.db[area], f'SET search_path="{area}",pg_catalog; ' + statement)

    def one(self, area, query):
        rows = json.loads(self.sql(area, f"SELECT coalesce(json_agg(x),'[]') FROM ({query}) x"))
        check(len(rows) == 1, f"{area}: expected exactly one evidence row")
        return rows[0]

    def pods(self, area):
        items = self.c.obj("get", "pods", "-l", f"devicechain.io/functional-area={area},!claim-rig")["items"]
        return {p["metadata"]["uid"]: p["metadata"]["name"] for p in items
                if not p["metadata"].get("deletionTimestamp")
                and any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"]["conditions"])}

    def url(self, area, pod=None, port=8080):
        key = (pod or area, port)
        if key not in self.urls:
            if not pod:
                pod, = self.pods(area).values()
            log = self.state / ("forward-" + pod + str(port))
            out = self.stack.enter_context(log.open("wb"))
            proc = subprocess.Popen(("kubectl", "--context", self.c.context, "-n", self.c.namespace,
                                     "port-forward", "pod/" + pod, f":{port}"), stdout=out, stderr=subprocess.STDOUT)
            self.stack.callback(proc.wait, timeout=15)
            self.stack.callback(proc.terminate)
            match = until("forward " + pod, lambda: re.search(r"127\.0\.0\.1:(\d+) ->", log.read_text()), 20)
            self.urls[key] = "http://127.0.0.1:" + match[1]
        return self.urls[key]

    def query(self, area, doc, variables=None, tenant=None, pod=None, login=False, errors=False):
        headers = {"Content-Type": "application/json"}
        if not login:
            if tenant not in self.auth:
                if tenant:
                    identity = json.loads((self.state / f"{tenant}.json").read_bytes())["identity"]
                    email, password = identity["email"], identity["password"]
                else:
                    secret = self.c.obj("get", "secret", self.c.namespace + "-superuser")
                    email, password = "superuser@devicechain.local", base64.b64decode(secret["data"]["password"]).decode()
                bearer = self.query(UM, """mutation($e:String!,$p:String!){
                    login(email:$e,password:$p){identityToken}}""",
                                    {"e": email, "p": password}, login=True)["login"]["identityToken"]
                if tenant:
                    bearer = self.query(UM, """mutation($t:String!,$i:String!){
                        selectTenant(tenant:$t,identityToken:$i){accessToken}}""",
                                        {"t": tenant, "i": bearer}, login=True)["selectTenant"]["accessToken"]
                check(bearer, "missing login")
                self.auth[tenant] = bearer
            headers["Authorization"] = "Bearer " + self.auth[tenant]
        path = "/admin/graphql" if area == UM and tenant is None and not login else "/graphql"
        payload = json.dumps({"query": doc, "variables": variables or {}}).encode()
        request = urllib.request.Request(self.url(area, pod) + path, payload, headers)
        with urllib.request.urlopen(request, timeout=30) as response:
            reply = json.load(response)
        if errors:
            return reply
        check(not reply.get("errors") and reply.get("data"), f"{area} GraphQL operation failed")
        return reply["data"]

    def readiness(self):
        time.sleep(2)  # owner evidence reads are rate limited
        reply = self.query(UM, READINESS, {"t": self.tenant})
        self.data["blockers"] = reply["tenantControlAdmissionReadiness"]["blockers"]
        return {"data": reply}

    def request(self, shadow=False):
        policy = self.query(UM, """query($t:String!){tenantControlAdmissionPolicy(tenant:$t){
            activationRevision effectiveRevision}}""", {"t": self.tenant})["tenantControlAdmissionPolicy"]
        name = "returnTenantControlToShadow" if shadow else "requestTenantControlEnforcement"
        body = dict(tenant=self.tenant, expectedRevision=policy["activationRevision"],
                    expectedEffectiveRevision=policy["effectiveRevision"], requestId=token(), reason="RC claims drill")
        time.sleep(2)
        row = self.query(UM, f"mutation($r:ControlActivationRequest!){{{name}(request:$r){{{STATUS}}}}}",
                         {"r": body})[name]
        check(row["requestId"] == body["requestId"] and row["tenant"] == self.tenant, "wrong request")
        if any(b["code"] == "ENFORCEMENT_UNAVAILABLE" for b in row["blockers"]):
            raise ValueError(CLOSED)
        return row

    def status(self):
        row = self.query(UM, "query($t:String!){tenantControlActivation(tenant:$t){" + STATUS + "}}",
                         {"t": self.tenant})["tenantControlActivation"]
        check(row["tenant"] == self.tenant and row["requestId"] == self.data["request"], "wrong activation")
        return row

    def snapshot(self):
        t = self.tenant
        result = self.one(UM, f"""SELECT
          (SELECT count(*) FROM iam_control_activation_requests WHERE tenant_id='{t}') requests,
          (SELECT count(*) FROM iam_control_activation_events WHERE tenant_id='{t}') events,
          (SELECT jsonb_agg(p ORDER BY revision) FROM iam_control_admission_policy_revisions p
            WHERE tenant_id IN ('','{t}')) policy""")
        for area in (DM, CD):
            result[area] = self.one(area, f"""SELECT
              (SELECT count(*) FROM control_activation_stages WHERE tenant_id='{t}') stages,
              effective, requested, activation_epoch, revision FROM control_admission_policies WHERE tenant_id='{t}'""")
        return result

    def request_blocked(self):
        before = self.snapshot()
        reply = self.request()
        after = self.snapshot()
        expected = self.data["blockers"]
        refused = (reply["phase"] == "BLOCKED" and reply["epoch"] is None and bool(expected)
                   and len(expected) == len(reply["blockers"]) and all(b in reply["blockers"] for b in expected))
        return dict(refused=refused,
                    policyChanged=before != after, requests=after["requests"] - before["requests"],
                    events=after["events"] - before["events"], stages=sum(after[a]["stages"] for a in (DM, CD)),
                    epochs=sum(after[a]["activation_epoch"] is not None for a in (DM, CD)))

    def revision(self, tenant):
        return int(self.sql(DM, f"""SELECT max(revision) FROM device_configuration_revisions
          WHERE tenant_id='{tenant}' AND device_id=(SELECT id FROM devices WHERE tenant_id='{tenant}'
          AND token='{DEVICE}' AND deleted_at IS NULL)"""))

    def direct(self, tenant, pod=None):
        value = token()
        r = dict(entityType="device", entity=DEVICE, scope="SHARED", attrKey=KEY, valueType="STRING", value=value)
        prior = self.revision(tenant)
        reply = self.query(DM, SET, {"r": r}, tenant, pod, errors=True)
        delta = self.revision(tenant) - prior
        if pod:
            return reply, delta
        check(not reply.get("errors") and reply["data"]["setEntityAttribute"]["attrKey"] == KEY and delta == 1,
              "direct write did not advance the revision exactly once")
        query = f"""SELECT j.effect_id, j.mode, p.activation_epoch FROM control_admission_journal j
            JOIN entity_attribute_generations g ON j.tenant_id=g.tenant_id
            JOIN devices d ON d.tenant_id=g.tenant_id AND d.id=g.device_id
            JOIN control_admission_policies p ON p.tenant_id=j.tenant_id AND p.effective=j.mode
            WHERE d.tenant_id='{tenant}' AND d.token='{DEVICE}' AND g.scope='SHARED' AND g.attr_key='{KEY}'
              AND j.effect_id='attribute/'||d.id||'/SHARED/'||g.generation AND j.point=g.attr_key
              AND j.stage='attribute_observation' AND j.kind='DIRECT' AND j.baseline='COMMITTED'
              AND j.action='CONTINUE'"""
        raw = until("committed direct receipt", lambda: self.sql(DM, f"SELECT row_to_json(x) FROM ({query}) x"))
        return json.loads(raw)

    def peer_write(self, step):
        row = self.direct(self.peer)
        self.facts["peerTraffic"].append(dict(step=step, tenant=self.peer, mode=row["mode"],
                                             epoch=row["activation_epoch"], effectID=row["effect_id"]))
        self.facts.update(peerMode=row["mode"], peerEpoch=row["activation_epoch"])

    def device_client(self, client, args):
        # The test instruments are the same Java clients as the conformance
        # drill. Only product images come from the verified RC handoff.
        directory = {"tahu": HERE / "conformance/client",
                     "leshan": bridge.ROOT / "backend/services/lwm2m-ingest/interop/leshan-client"}[client]
        image = f"s7-{client}:{self.c.instance}"
        bridge.run("docker", "build", "-q", "-t", image, directory)
        bridge.run("kind", "load", "docker-image", image, "--name", self.c.instance)
        container = dict(name=client, image=image, imagePullPolicy="Never", args=args)
        if client == "leshan":
            key = json.loads((self.state / "lwm2m.json").read_bytes())[0]["psk"]
            self.create(dict(apiVersion="v1", kind="Secret", metadata=dict(name="s7-client"), data=dict(psk=base64.b64encode(key.encode()).decode())))
            container["env"] = [dict(name="PSK", valueFrom=dict(secretKeyRef=dict(name="s7-client", key="psk")))]
        self.create(dict(apiVersion="v1", kind="Pod", metadata=dict(name="s7-" + client),
                         spec=dict(containers=[container], automountServiceAccountToken=False)))
        return until(client + " registration", lambda: self.sql(DM, f"""SELECT d.token FROM devices d
          JOIN device_types dt ON dt.tenant_id=d.tenant_id AND dt.id=d.device_type_id
          WHERE d.tenant_id='{self.tenant}' AND dt.token='s7-{client}' AND d.deleted_at IS NULL"""))

    def create(self, manifest):
        bridge.run("kubectl", "--context", self.c.context, "-n", self.c.namespace, "create", "-f", "-",
                   data=json.dumps(manifest).encode())

    def device_http(self, path, bearer, body=None):
        url = self.url("event-sources", port=8081) + path
        request = urllib.request.Request(url, json.dumps(body).encode() if body else None,
                                         {"Content-Type": "application/json", "Authorization": "Bearer " + bearer})
        with urllib.request.urlopen(request, timeout=20) as response:
            return response.read()

    def transport_command(self, transport, refuse=False):
        if transport == "mqtt":
            return self.batch()
        t = self.tenant
        client = {"lwm2m": "leshan", "sparkplug": "tahu"}.get(transport, transport)
        # A refusing network server needs a device type, link and connector of its own.
        suffix = "-refused" if refuse else ""
        typ = "s7-" + client + suffix
        req = dict(token=typ)
        if transport == "http":
            req["commandChannel"] = "HTTP_PULL"
        self.query(DM, "mutation($r:DeviceTypeCreateRequest!){createDeviceType(request:$r){token}}", {"r": req}, t)
        if transport == "lwm2m":
            device = self.device_client(client, ["--server", "lwm2m-ingest." + self.c.namespace + ".svc:5684",
                "--identity", "s7-leshan", "--psk-b64", "$(PSK)", "--scenario", "observe-hold", "--value", "21.5"])
            return self.batch(device=device, command="lwm2m.read", payload='{"path":"/3/0/0"}')
        if transport == "sparkplug":
            device = self.device_client(client, ["--scenario", "sparkplug-node", "--url",
                "tcp://mosquitto.conformance-broker.svc.cluster.local:1883", "--client-id", "s7-node",
                "--group", "s7", "--node", "n1", "--host-id", "s7-host", "--hold", "true", "--wait-state", "120"])
            return self.batch(device=device, command="sparkplug.rebirth", payload="{}")
        device = typ + "-device"
        req = dict(token=device, deviceTypeToken=typ)
        eui = secrets.token_hex(8)
        if transport == "lpwan":
            req["aliases"] = [dict(scheme="lorawan.deveui", value=eui)]
        self.query(DM, "mutation($r:DeviceCreateRequest!){createDevice(request:$r){token}}", {"r": req}, t)
        if transport == "http":
            credential = secrets.token_hex(24)
            self.query(DM, "mutation($r:DeviceCredentialCreateRequest!){createDeviceCredential(request:$r){token}}",
                       {"r": dict(token="s7-pull", deviceToken=device, credentialType="ACCESS_TOKEN",
                                  credentialId=credential, enabled=True)}, t)
            name, result = self.batch(device=device, command="ping", payload="{}")
            path = f"/{self.c.instance}/{t}/devices/{device}/commands?wait=0"
            body = until("HTTP pull response", lambda: self.device_http(path, credential))
            command = self.sql(CD, f"SELECT token FROM commands WHERE tenant_id='{t}' AND batch_token='{name}'")
            check(command and command.encode() in body, "wrong pulled command")
            return name, result
        issued = self.query(DM, "mutation($r:IntegrationCreateRequest!){createIntegration(request:$r){issuedToken}}",
                            {"r": dict(token="s7-lora" + suffix, type="CHIRPSTACK_V4", enabled=True, deviceTypeTokens=[typ])}, t)
        self.device_http(f"/integrations/{t}/s7-lora{suffix}?event=up", issued["createIntegration"]["issuedToken"],
                         dict(deduplicationId=str(uuid.uuid4()), deviceInfo=dict(devEui=eui), object=dict(temperature=1)))
        base = "http://echo.tokceil-sink.svc.cluster.local:8080/" + ("refuse" if refuse else "ns")
        config = dict(networkServer="chirpstack_v4", baseUrl=base, integration="s7-lora" + suffix)
        self.query("outbound-connectors", "mutation($r:ConnectorCreateRequest!){createConnector(request:$r){token}}",
                   {"r": dict(token="s7-down" + suffix, type="lorawan_downlink", secret=token(), config=json.dumps(config))}, t)
        self.query("outbound-connectors", "mutation($t:String!){publishConnector(token:$t){__typename}}",
                   {"t": "s7-down" + suffix}, t)
        return self.batch(device=device, command="dl", payload='{"fPort":10,"hex":"01"}')

    def batch(self, pod=None, device=DEVICE, command="reboot", payload='{"delaySeconds":5}'):
        name = token()
        request = dict(token=name, deviceTokens=[device], name=command, payload=payload, allowPartial=False)
        reply = self.query(CD, BATCH, {"r": request}, self.tenant, pod, errors=True)
        if pod:
            return name, reply
        check(not reply.get("errors"), "command batch failed")
        return name, reply["data"]["createCommandBatch"]

    def bulk(self, held=False):
        name = token()
        prior = self.revision(self.tenant)
        body = dict(token=name, name=name, kind="config.set", deviceTokens=[DEVICE],
                    configSet=dict(key=KEY, value=name, valueType="STRING"),
                    safety=dict(maxPostsPerSecond=1, settleDeadlineSeconds=3600))
        created = self.query(DM, """mutation($r:BulkChangeCreateRequest!){
            createBulkChange(request:$r){contractDigest}}""", {"r": body}, self.tenant)["createBulkChange"]
        self.query(DM, """mutation($t:String!,$d:String!){startBulkChange(token:$t,contractDigest:$d){token}}""",
                   {"t": name, "d": created["contractDigest"]}, self.tenant)

        def line():
            rows = self.query(DM, """query($t:String!){bulkChangeLines(token:$t,criteria:{pageNumber:1,pageSize:2}){
                results{targetToken posting code postedRevision}}}""", {"t": name}, self.tenant)["bulkChangeLines"]
            if rows["results"]:
                item, = rows["results"]
                check(item["targetToken"] == DEVICE, "unexpected config.set target")
                if item["posting"] in ("POSTED", "REFUSED"):
                    return item
        result = until("bulk posting", line)
        diff = self.revision(self.tenant) - prior
        if held:
            self.facts.update(heldBulk=result["code"], heldWrites=diff)
        else:
            check(result["posting"] == "POSTED" and diff == 1 and result["postedRevision"] is not None,
                  "unheld bulk did not post")
        return name, diff

    def prepare(self):
        check(not self.path.exists(), "adapter already prepared")
        # Read this first: a SHADOW-only release need not even implement the S6 mutations.
        enforced = self.query(DM, SWITCH, tenant=self.tenant)["controlAdmission"]["enforced"]
        check(enforced is True, CLOSED)
        row = self.readiness()["data"]["tenantControlAdmissionReadiness"]
        check_switch(self.tag, enforced, row)
        policy = self.query(UM, """query($t:String!){tenantControlAdmissionPolicy(tenant:$t){
            activationRevision effectiveRevision}}""", {"t": self.tenant})["tenantControlAdmissionPolicy"]
        if policy["effectiveRevision"] == "0":
            updated = self.query(UM, """mutation($t:String!,$r:String!){setTenantControlAdmissionPolicy(
                tenant:$t,requestedMode:"SHADOW",expectedRevision:$r,reason:"RC baseline"){
                effectiveRevision effectiveMode}}""",
                {"t": self.tenant, "r": policy["activationRevision"]})["setTenantControlAdmissionPolicy"]
            check(updated["effectiveMode"] == "SHADOW" and int(updated["effectiveRevision"]) > 0,
                  "missing audited SHADOW baseline")
            for area in (DM, CD):
                until(area + " policy", lambda: self.sql(area, f"""SELECT revision FROM control_admission_policies
                    WHERE tenant_id='{self.tenant}' AND effective='SHADOW'""") == updated["effectiveRevision"])
        self.data.update(context=self.c.context, candidate=self.tag)
        self.peer_write("ready")
        self.direct(self.tenant)
        self.bulk()
        if any(b["subject"] == "campaign_firing" for b in row["blockers"]):
            name = token()
            campaign = dict(token=name, name=name, enabled=True, groupToken="apiprobe-entity-group",
                            trigger='{"kind":"CRON","zone":"UTC","cron":"* * * * *"}',
                            steps=[dict(type="COMMAND", name="reboot", payload='{"delaySeconds":5}', delaySeconds=0)],
                            maxLatenessSeconds=120, expiresInSeconds=180)
            result = self.query(CD, """mutation($r:CampaignCreateRequest!){
                createCampaign(request:$r){campaign{token} rejection{code}}}""",
                                {"r": campaign}, self.tenant)["createCampaign"]
            check(result["campaign"]["token"] == name, "campaign not accepted")
            until("campaign firing", lambda: self.sql(CD, f"""SELECT 1 FROM control_admission_journal
                 WHERE tenant_id='{self.tenant}' AND stage='campaign_firing' AND mode='SHADOW' LIMIT 1"""))
            self.query(CD, "mutation($t:String!){setCampaignEnabled(token:$t,enabled:false){enabled}}",
                       {"t": name}, self.tenant)
        # Settle previous seed traffic before retaining one named grant.
        self.sql(CD, f"""UPDATE commands SET status='TIMEOUT' WHERE tenant_id='{self.tenant}' AND status='SENT'""")
        return dict(candidate=self.tag, enforced=enforced, tenant=row["tenant"], peer=self.peer)

    # Stop the *next* write, never manufacture an acknowledgement. A failed
    # write leaves the existing lease and durable receipts visible to the rig.
    def pause(self, step, replace=False):
        table = "iam_control_activation_requests"
        event = "UPDATE"
        if step in ("COMMIT", DM):
            table = "iam_control_activation_receipts"
            event = "INSERT"
            owner = DM if step == "COMMIT" else CD
            predicate = f"NEW.kind='ACK' AND NEW.owner='{owner}'"
        else:
            phase = "COMMIT" if step == CD else step
            predicate = f"OLD.phase='{phase}' AND NEW.phase <> OLD.phase"
        drop = 'DROP FUNCTION "user-management".s7_pause() CASCADE;' if replace else ""
        self.sql(UM, f"""BEGIN; {drop}
          CREATE FUNCTION "user-management".s7_pause() RETURNS trigger LANGUAGE plpgsql AS $$
          BEGIN RAISE EXCEPTION 'S7 barrier' USING ERRCODE='40001'; END; $$;
          CREATE TRIGGER s7_pause BEFORE {event} ON {table} FOR EACH ROW
            WHEN (NEW.tenant_id='{self.tenant}' AND {predicate})
            EXECUTE FUNCTION "user-management".s7_pause(); COMMIT""")

    def resume(self, step):
        check(self.data["step"] == step, "wrong pause")
        steps = bridge.faults.BARRIERS
        index = steps.index(step)
        # Keep the next stop in place before releasing the lease holder.
        if step == "PREPARE":
            self.pause("DRAIN", replace=True)
        elif index + 1 < len(steps):
            self.pause(steps[index + 1], replace=True)
        else:
            self.sql(UM, 'DROP FUNCTION "user-management".s7_pause() CASCADE')

    def progress(self):
        t = self.tenant
        return self.one(UM, f"""SELECT tenant_id tenant,incarnation,epoch,revision,phase,lease_owner,
          lease_generation, (SELECT count(*) FROM iam_control_activation_receipts r
          WHERE (r.tenant_id,r.incarnation,r.epoch,r.proof_round)=(a.tenant_id,a.incarnation,a.epoch,a.proof_round)
          AND r.kind='STAGED') staged FROM iam_control_activation_requests a
          WHERE tenant_id='{t}' AND request_id='{self.data["request"]}'""")

    def barrier(self, step, recovery=False):
        phase = "COMMIT" if step in (DM, CD) else step

        def observe():
            row = self.progress()
            uid = row["lease_owner"]
            if not uid or row["phase"] != phase or row["staged"] != 2:
                return None
            if recovery and (uid == self.data["uid"] or row["lease_generation"] <= self.data["generation"]):
                return None
            pod = self.pods(UM).get(uid)
            if not pod:
                return None
            status = self.status()
            if (status["deviceAcknowledged"], status["commandAcknowledged"]) != (step in (DM, CD), step == CD):
                return None
            check(status["fenced"] is True and status["active"] is False and status["phase"] == phase
                  and status["epoch"] == str(row["epoch"]) and status["revision"] == str(row["revision"]),
                  "unfenced or mismatched durable barrier")
            self.data.update(step=step, generation=row["lease_generation"], uid=uid)
            return pod
        return until(step, observe)

    def wait_recovery(self, step):
        check(step == self.data["step"], "unexpected recovery step")
        return self.barrier(step, True)

    def read_barrier(self, step):
        self.peer_write(step)
        row = self.progress()
        status = self.status()
        check(row["lease_owner"] == self.data["uid"] and status["phase"] == row["phase"]
              and status["active"] is False, "lost recovered lease or premature activation")
        return dict(step=step, workerUID=row["lease_owner"], recovered=row["lease_generation"] > 1,
                    fenced=status["fenced"], **{k: row[k] for k in ("tenant", "incarnation", "epoch", "revision")})

    def grants(self, step):
        t = self.tenant
        raw = self.sql(CD, f"""SELECT token FROM commands WHERE tenant_id='{t}' AND status='SENT'
          """)
        check(not raw or raw == self.data["sent"], "unexpected outstanding SENT grant")
        commit = int(self.sql(UM, f"""SELECT count(*) FROM iam_control_activation_events
             WHERE tenant_id='{t}' AND step='COMMIT'"""))
        handoffs = self.handoffs() - self.data["initial"]
        return dict(step=step, commits=commit, handoffs=handoffs, outstanding={"sent": raw} if raw else {})

    def handoffs(self):
        return int(self.sql(CD, f"""SELECT count(*) FROM command_dispatch_reservations
            WHERE tenant_id='{self.tenant}' AND state='HANDED_OFF'"""))

    def hold_old_sql_and_grants(self):
        t = self.tenant
        batch, result = self.batch()
        check(result["batch"]["accepted"] == 1, "no command to drain")
        sent = until("SENT grant", lambda: self.sql(CD, f"""SELECT token FROM commands WHERE tenant_id='{t}'
           AND batch_token='{batch}' AND status='SENT' AND dispatch_nonce IS NOT NULL"""))
        check(re.fullmatch("[a-zA-Z0-9_-]+", sent), "bad command id")
        self.data.update(sent=sent, initial=self.handoffs(), lock=token())
        # Keep a real pre-stage SHARED transaction open across driver invocations.
        lock = self.data["lock"]
        sql = f"""SET application_name='{lock}'; BEGIN; SET LOCAL devicechain.attr_protocol='1';
          UPDATE "device-management".entity_attributes
          SET value=value WHERE tenant_id='{t}' AND entity_type='device' AND scope='SHARED'
          AND attr_key='{KEY}'; SELECT pg_sleep(240); ROLLBACK"""
        subprocess.Popen(("kubectl", "--context", self.c.context, "-n", "dc-system", "exec", self.pg, "--",
                          "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", self.db[DM], "-c", sql),
                         start_new_session=True, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                         stderr=subprocess.DEVNULL)
        pid = int(until("old writer", lambda: self.sql(DM, f"""SELECT pid FROM pg_stat_activity
               WHERE application_name='{lock}' AND wait_event='PgSleep'"""), 20))
        self.data["pid"] = pid
        self.pause("PREPARE")
        return dict(oldSQLPID=pid, **self.grants("HELD"))

    def request_enforce(self):
        row = self.request()
        check(row["phase"] == "PREPARE" and row["fenced"] is True, "activation was not staged")
        self.data["request"] = row["requestId"]

    def wait_prepare_contention(self):
        pid = self.data["pid"]
        waiter = int(until("PREPARE contention", lambda: self.sql(DM, f"""SELECT pid FROM pg_stat_activity
            WHERE datname=current_database() AND {pid}=ANY(pg_blocking_pids(pid))
            AND query LIKE '%advisory%'""")))
        self.facts["oldWriteAcrossPrepare"] = waiter != pid
        return dict(preparePID=waiter, blockedBy=pid, **self.grants("PREPARE"))

    def release_old_sql(self):
        check(self.sql(DM, f"""SELECT pg_cancel_backend(pid) FROM pg_stat_activity
          WHERE pid={self.data["pid"]} AND application_name='{self.data["lock"]}'""") == "t", "lost old writer")

    def wait_drain(self, *expected):
        until("DRAIN", lambda: self.progress()["phase"] == "DRAIN")
        row = self.grants("DRAIN")
        if expected:
            self.facts["sentAcrossDrain"] = row["outstanding"].get("sent") == self.data["sent"]
        else:
            self.pause("QUIESCE", replace=True)
            self.facts.update(drained=not row["outstanding"], commitWhileBusy=row["commits"] != 0,
                              handoffWhileFenced=row["handoffs"] != 0)
        return row

    def release_sent(self):
        check(self.sql(CD, f"""UPDATE commands SET status='SUCCESSFUL',responded_time=clock_timestamp()
          WHERE tenant_id='{self.tenant}' AND token='{self.data["sent"]}' AND status='SENT'
          RETURNING token""") == self.data["sent"], "lost SENT grant")

    def hold(self):
        deadline = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=1)
        row = self.query(DM, "mutation($r:ControlHoldPlaceRequest!){placeControlHold(request:$r){token}}",
                         {"r": dict(scope=dict(kind="DEVICE", token=DEVICE), points=[dict(kind="ALL")],
                                    expiresAt=deadline.isoformat(), reason="S7 held config and command")},
                         self.tenant)["placeControlHold"]
        check(re.fullmatch("[A-Za-z0-9_-]+", row["token"]), "invalid hold")
        return row["token"]

    def release(self, hold):
        row = self.query(DM, "mutation($t:String!){releaseControlHold(token:$t){token}}",
                         {"t": hold}, self.tenant)
        check(row["releaseControlHold"]["token"] == hold, "hold not released")

    def holder_loss(self):
        hold = self.hold()
        email = json.loads((self.state / f"{self.tenant}.json").read_bytes())["identity"]["email"]

        def member(enabled):
            self.query(UM, """mutation($e:String!,$t:String!,$v:Boolean!){
                 setMembershipEnabled(email:$e,tenant:$t,enabled:$v){email}}""",
                       {"e": email, "t": self.tenant, "v": enabled})

        def owner():
            return self.sql(DM, f"""SELECT holder_kind FROM control_claims WHERE tenant_id='{self.tenant}'
                AND token='{hold}' AND released_at IS NULL AND lease_until>clock_timestamp()""")
        try:
            former = owner()
            check(former not in ("", "TENANT"), "no live personal hold")
            member(False)
            for _ in range(30):
                current = owner()
                if current == "TENANT":
                    return current
                check(current == former, "hold disappeared or changed hands")
                time.sleep(1)
            return "FORMER_HOLDER"
        finally:
            member(True)
            self.auth.pop(self.tenant, None)
            self.release(hold)

    def held_bulk_command_and_missing_evidence(self):
        t = self.tenant
        until("both owner releases", lambda: completed(self.status(), self.data["request"], "ENFORCE"))
        row = self.progress()
        for k in ("incarnation", "epoch", "revision"):
            self.facts[k] = row[k]
        self.facts.update(active=self.status()["active"], activeCount=int(self.sql(UM, f"""
            SELECT count(*) FROM iam_control_activation_requests WHERE tenant_id='{t}'
              AND target='ENFORCE' AND phase='COMPLETE'""")))
        self.peer_write("active")
        guards = self.c.guard_catalog(self.pg, self.db)
        modes = {r["trigger"]: r["enabled"] for entries in guards.values() for r in entries}
        self.facts["guards"] = dict(dm=modes["dc_enforce_control_write"],
                                    cd=modes["dc_enforce_dispatch_control_v2"], coverage=modes["dc_lock_dispatch_coverage"])
        hold = self.hold()
        try:
            direct = self.direct(t)
            check(direct["mode"] == "ENFORCE" and direct["activation_epoch"] == row["epoch"], "wrong direct epoch")
            self.bulk(held=True)
            initial = self.handoffs()
            batch, result = self.batch()
            check(result["batch"] is None and self.sql(CD, f"""SELECT count(*) FROM commands
                  WHERE tenant_id='{t}' AND batch_token='{batch}'""") == "0", "held command committed")
            self.facts.update(heldCommand=result["rejection"]["code"], heldHandoffs=self.handoffs() - initial)
        finally:
            self.release(hold)
        self.facts["holderAfterRemoval"] = self.holder_loss()
        # Force a real missing projection for one request, then restore its exact stamp.
        prior = self.revision(t)
        with self.c.plant_guard(self.pg, self.db[DM],
                f'''BEGIN; CREATE TABLE "{DM}".s7_policy AS SELECT * FROM "{DM}".control_admission_policies
                    WHERE tenant_id='{t}'; DELETE FROM "{DM}".control_admission_policies WHERE tenant_id='{t}'; COMMIT''',
                f'''BEGIN; INSERT INTO "{DM}".control_admission_policies SELECT * FROM "{DM}".s7_policy;
                    DROP TABLE "{DM}".s7_policy; COMMIT'''):
            reply, delta = self.direct(t, next(iter(self.pods(DM).values())))
            check(delta == 0 and self.revision(t) == prior and any(
                "control admission could not be verified" in error["message"]
                or error.get("extensions", {}).get("code") == "CONTROL_DEFER"
                for error in reply.get("errors", [])), "missing projection did not defer")
            self.facts["missingEvidence"] = "DEFER"
        bulk, _ = self.bulk()
        self.facts["effects"] = dict(humanDirect=direct["effect_id"], unheldBulk=bulk)
        # Count only settled D32 attempts, never enqueue, grant or reservation alone.
        for transport in sorted(bridge.faults.TRANSPORTS):
            name, result = self.transport_command(transport)
            check(result["batch"]["accepted"] == 1, "unheld command refused")
            wire = "http_pull" if transport == "http" else transport
            self.facts["effects"][transport] = until(wire + " handoff", lambda: self.sql(CD, f"""
              SELECT a.reservation_id FROM command_dispatch_reservations a JOIN commands c
                ON c.tenant_id=a.tenant_id AND c.id=a.command_id
              WHERE a.tenant_id='{t}' AND c.batch_token='{name}' AND a.incarnation={row["incarnation"]}
              AND a.attempt::jsonb #>> '{{Request,Transport}}'='{wire}' AND a.state='HANDED_OFF'
              AND a.send_hash IS NOT NULL AND a.winning_nonce=c.dispatch_nonce"""))
        self.refused_downlink()

    # A network server's documented refusal ends the attempt, not the command:
    # it stays SENT for its failure answer and is never dispatched again.
    def refused_downlink(self):
        name, result = self.transport_command("lpwan", refuse=True)
        check(result["batch"]["accepted"] == 1, "refused downlink was not accepted as a command")

        def read():
            raw = self.sql(CD, f"""SELECT row_to_json(x) FROM (
              SELECT c.status, c.dispatch_nonce=a.winning_nonce AS held,
                (SELECT count(*) FROM command_dispatch_reservations r
                  WHERE r.tenant_id=c.tenant_id AND r.command_id=c.id) AS attempts,
                EXISTS(SELECT FROM control_handoff_receipts s WHERE s.tenant_id=a.tenant_id
                  AND s.incarnation=a.incarnation AND s.request_id=a.request_id
                  AND s.envelope::jsonb #>> '{{Body,Rejected}}'='true') AS rejected
              FROM commands c JOIN command_dispatch_reservations a ON a.tenant_id=c.tenant_id AND a.command_id=c.id
              WHERE c.tenant_id='{self.tenant}' AND c.batch_token='{name}' AND a.state='NOT_SENT'
              ORDER BY a.request_id LIMIT 1) x""")
            return json.loads(raw) if raw else None

        def requeued(row):
            return (row is None or row["status"] not in ("SENT", "FAILED") or row["held"] is not True
                    or row["attempts"] != 1)
        first = until("refused downlink settlement", read)
        time.sleep(90)  # past the sender's 60 second acknowledgement horizon
        last = read()
        self.facts.update(refusedRejected=first["rejected"], refusedRequeued=requeued(first) or requeued(last))

    def deletion(self, tenant):
        return self.query(UM, """query($t:String!){tenantDeletion(token:$t){erased blockedBy}}""",
                          {"t": tenant})["tenantDeletion"]

    # A tenant purge waits for an attempt nobody has settled, names it, and goes
    # on once it is settled. The tenant and its attempt exist only for this.
    def purge_unresolved(self):
        tenant = "s7-purge"
        tier = self.sql(UM, f"""SELECT b.token FROM iam_tenants a JOIN iam_tenant_tiers b ON a.tier_id=b.id
            WHERE a.token='{self.tenant}'""")
        self.query(UM, "mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}",
                   {"r": dict(token=tenant, name=tenant, tierToken=tier)})
        incarnation = int(self.sql(UM, f"SELECT id FROM iam_tenants WHERE token='{tenant}'"))
        self.sql(CD, f"""BEGIN;
          INSERT INTO commands(tenant_id,token,name,status,device_token,created_at)
            VALUES ('{tenant}','unresolved','ping','PARKED','pump',now());
          INSERT INTO command_dispatch_gates VALUES ('{tenant}',{incarnation},0,0,0,0,1,1,1,'OPEN','',0,0,0,NULL)
            ON CONFLICT DO NOTHING;
          INSERT INTO command_dispatch_reservations SELECT tenant_id,{incarnation},'{uuid.uuid4()}','{uuid.uuid4()}',
            'unresolved',1,id,'pump','{{}}','{{}}','IN_FLIGHT',now(),sha256('send') FROM commands WHERE tenant_id='{tenant}';
          COMMIT""")
        check(self.query(UM, "mutation($t:String!){deleteTenant(token:$t)}", {"t": tenant})["deleteTenant"] is True,
              "purge did not start")

        def held():
            row = self.deletion(tenant)
            check(row is not None, "purge finished over an unresolved attempt")
            return any(PURGE_HELD in reason for reason in row["blockedBy"])

        def kept():
            row = self.deletion(tenant)
            return row is not None and row["erased"] is False and self.sql(CD, f"""SELECT count(*)
              FROM command_dispatch_reservations WHERE tenant_id='{tenant}' AND state IN ('IN_FLIGHT','UNKNOWN')""") == "1"
        until("purge held by the unresolved attempt", held, 600)
        time.sleep(60)  # further passes must keep waiting
        self.facts.update(purgeHeld=PURGE_HELD if held() else None, purgeLost=not kept())
        self.sql(CD, f"UPDATE command_dispatch_reservations SET state='HANDED_OFF' WHERE tenant_id='{tenant}'")

        def resumed():
            row = self.deletion(tenant)
            return row is None or not any(PURGE_HELD in reason for reason in row["blockedBy"])
        self.facts["purgeResumed"] = until("purge after the attempt settled", resumed, 600)

    def legacy_write(self, area, pod):
        t = self.tenant
        check(area in (DM, CD) and pod.startswith("claims-"), "not a bridge pod")
        before = self.handoffs()
        if area == DM:
            reply, claims = self.direct(t, pod)
            sqlstate = "DCC01" if "DCC01" in json.dumps(reply.get("errors")) else None
            detail = dict(sqlstate=sqlstate)
            self.facts["legacySQLState"] = sqlstate
        else:
            batch, reply = self.batch(pod)
            claims = int(self.sql(CD, f"SELECT count(*) FROM commands WHERE tenant_id='{t}' AND batch_token='{batch}'"))
            detail = dict(refused="40001" in json.dumps(reply.get("errors")))
        handoffs = self.handoffs() - before
        for key, value in (("legacyClaims", claims), ("legacyHandoffs", handoffs)):
            self.facts[key] = self.facts.get(key, 0) + value
        return dict(area=area, pod=pod, claims=claims, handoffs=handoffs, **detail)

    def settle_commands(self):
        self.sql(CD, f"""UPDATE commands SET status='SUCCESSFUL',responded_time=clock_timestamp()
            WHERE tenant_id='{self.tenant}' AND status='SENT'""")

    def finish(self):
        self.settle_commands()
        row = self.request(shadow=True)
        self.data["request"] = row["requestId"]
        until("explicit return", lambda: completed(self.status(), row["requestId"], "SHADOW"))
        return self.status()

    def return_shadow_and_retry(self):
        status = self.finish()
        check(int(status["epoch"]) > self.facts["epoch"], "return reused activation")
        _, posts = self.bulk()
        batch, result = self.batch()
        check(result["batch"]["accepted"] == 1, "SHADOW retry refused")
        sent = until("SHADOW command retry", lambda: int(self.sql(CD, f"""SELECT count(*) FROM commands
           WHERE tenant_id='{self.tenant}' AND batch_token='{batch}' AND status='SENT'
           AND dispatch_nonce IS NOT NULL AND sent_time IS NOT NULL""")))
        self.facts.update(returnedMode=status["effectiveMode"], returnedActive=status["active"],
                          resumedPosts=posts, resumedHandoffs=sent)
        self.purge_unresolved()
        self.peer_write("returned")

    def observations(self):
        return self.facts

    # Native plants are owned by the runner. Other defects are scoped to
    # their probe, either by an isolated transaction or a finally block.
    def plant(self, name):
        check(name in bridge.faults.CONTROLS and "plant" not in self.data, "unexpected plant")
        self.data["plant"] = name

    def restore(self, name):
        check(self.data.pop("plant") == name, "wrong restore")

    def dispatch_probe(self, name, planted):
        sql = (HERE / "claim-dispatch-probe.sql").read_text()
        challenges = {
            "cd-old-guard": ("", None),
            "nonce-validation": ("SET LOCAL dc.dispatch_nonce='stale';",
                                 "current_setting('dc.dispatch_nonce', true) = NEW.dispatch_nonce"),
            "stale-floor": ("UPDATE command_control_floors SET synced_at=now()-interval '5 seconds' "
                            "WHERE tenant_id='s7-probe';", "f.synced_at > checked_at - interval '2 seconds'"),
            "final-handoff": ("UPDATE command_dispatch_gates SET state='SEALED',intent_id='hold' "
                              "WHERE tenant_id='s7-probe';", "g.state = 'OPEN'"),
        }
        challenge, predicate = challenges[name]
        if planted:
            # Replace one predicate inside the rollback transaction, leaving
            # the same bad dispatch and all other predicates in place.
            definition = bridge.dispatch_guard(self.c.guard_catalog(self.pg, self.db)[CD])
            check(definition.count(predicate) == 1, "unrecognized candidate dispatch guard")
            challenge += "\n" + definition.replace(predicate, "TRUE") + ";"
        return int(self.sql(CD, sql.replace("-- challenge", challenge)))

    def dm_probe(self, name, planted):
        stage = name == "dm-stage-bypass"
        setup = ("INSERT INTO control_activation_stages VALUES ('s7-probe',17,3);" if stage else
                 """INSERT INTO control_activation_identities
                  (tenant_id,incarnation,placement_group,placement_epoch,erasure_epoch,epoch,revision,
                   request_id,target,binding_hash,state,prepared_at)
                  VALUES ('s7-probe',1,0,0,0,17,3,'enable','ENFORCE',sha256('binding'),'PREPARED',now());""")
        if planted:
            setup += "ALTER TABLE entity_attributes DISABLE TRIGGER dc_enforce_control_write;"
        return int(self.sql(DM, f"""BEGIN; SET LOCAL devicechain.attr_protocol='1'; {setup}
          DO $$ BEGIN
            INSERT INTO entity_attributes(tenant_id,entity_type,entity_id,scope,attr_key,value_type,value,last_updated)
              VALUES('s7-probe','device',1,'SHARED','mode','STRING','on',now());
          EXCEPTION WHEN SQLSTATE 'DCC01' THEN NULL; END; $$;
          SELECT count(*) FROM entity_attributes WHERE tenant_id='s7-probe'; ROLLBACK"""))

    def load_probe(self, name, planted):
        t = self.tenant
        if "load" not in self.data:
            self.settle_commands()
            row = self.request()
            self.data["request"] = row["requestId"]
            until("load tenant activation", lambda: completed(self.status(), row["requestId"], "ENFORCE"))
            tier = self.sql(UM, f"""SELECT b.token FROM iam_tenants a JOIN iam_tenant_tiers b ON a.tier_id=b.id
                WHERE a.token='{t}'""")
            for i in range(129):
                tenant = f"s7-load-{i}"
                self.query(UM, "mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}",
                           {"r": dict(token=tenant, name=tenant, tierToken=tier)})
            self.sql(CD, """INSERT INTO commands(tenant_id,token,name,status,device_token,created_at)
                SELECT 's7-load-'||n,'pump','ping','PARKED','pump',now() FROM generate_series(0,128) n""")
            batch, result = self.batch()
            check(result["batch"]["accepted"] == 1, "missing live ENFORCE command under load")
            self.data["load"] = batch
        if name == "tenant-floor-load":
            until("130 observed tenant floors", lambda: self.sql(CD, f"""SELECT count(DISTINCT tenant_id)
                 FROM command_control_floors WHERE tenant_id LIKE 's7-load-%' OR tenant_id='{t}'""") == "130")
            query = f"""SELECT count(DISTINCT tenant_id) AS "tenantCount",
                ceil(1000*extract(epoch FROM clock_timestamp()-min(synced_at)
                FILTER (WHERE tenant_id='{t}')))::int AS "floorMilliseconds"
                FROM command_control_floors WHERE tenant_id LIKE 's7-load-%' OR tenant_id='{t}'"""
            table = "command_control_floors"
        else:
            if "backlog" not in self.data:
                self.sql(CD, f"""INSERT INTO commands(tenant_id,token,name,status,device_token,created_at)
                 SELECT '{self.peer}','s7-park-'||n,'reboot','PARKED','{DEVICE}',now() FROM generate_series(1,5000) n""")
                self.data["backlog"] = True
            query = f"""SELECT (SELECT count(*) FROM commands WHERE tenant_id='{self.peer}'
                AND token LIKE 's7-park-%' AND status='PARKED') AS "parkedRows",
                EXISTS(SELECT FROM command_control_verdicts v JOIN control_admission_policies p USING (tenant_id)
                JOIN commands c ON c.id=v.command_id AND c.tenant_id=v.tenant_id AND c.status=v.status
                WHERE p.effective='ENFORCE' AND v.tenant_id='{t}' AND v.activation_epoch=p.activation_epoch
                  AND c.batch_token='{self.data["load"]}'
                  AND v.policy_revision=p.revision AND v.refresh_after>clock_timestamp())::int AS "currentEnforceVerdicts" """
            table = "command_control_verdicts"
        if planted:
            # Freeze the selected refresher, then measure it by the clean query.
            return json.loads(self.sql(CD, f"""BEGIN; SET LOCAL lock_timeout='3s';
                LOCK TABLE {table} IN SHARE MODE; SELECT pg_sleep(3);
                SELECT row_to_json(x) FROM ({query}) x; ROLLBACK"""))
        time.sleep(3)
        samples = [self.one(CD, query) for _ in range(8)]
        return next((r for r in samples if not bridge.faults.judge_control(name, r)), samples[-1])

    def replay_probe(self, planted):
        # Recreate the token on a different tenant row. Reusing the retired
        # incarnation is the defect. Never copy or re-sign the old receipts.
        t = self.tenant
        prior = self.facts["incarnation"]
        check(self.sql(UM, f"""SELECT count(*) FROM iam_control_activation_receipts WHERE tenant_id='{t}'
              AND incarnation={prior} AND epoch={self.facts["epoch"]} AND kind='ACK'""") == "2", "missing old ACKs")
        with self.c.plant_guard(self.pg, self.db[UM], f"""
            BEGIN; UPDATE "{UM}".iam_tenants SET token='s7-retired' WHERE token='{t}';
            INSERT INTO "{UM}".iam_tenants(token,name,tier_id,enabled)
              SELECT '{t}','s7-recreated',tier_id,true FROM "{UM}".iam_tenants WHERE token='s7-retired'; COMMIT""",
            f"""BEGIN; DELETE FROM "{UM}".iam_tenants WHERE token='{t}' AND name='s7-recreated';
                UPDATE "{UM}".iam_tenants SET token='{t}' WHERE token='s7-retired'; COMMIT"""):
            if planted:
                self.sql(UM, f"""BEGIN; DELETE FROM iam_tenants WHERE token='{t}' AND name='s7-recreated';
                     UPDATE iam_tenants SET token='{t}' WHERE token='s7-retired'; COMMIT""")
            status = self.query(UM, """query($t:String!){tenantControlActivation(tenant:$t){
                  deviceAcknowledged commandAcknowledged}}""", {"t": t})["tenantControlActivation"]
            return int(status is not None and (status["deviceAcknowledged"] or status["commandAcknowledged"]))

    def agent_probe(self, planted):
        # Service-account access is an agent origin in the admission contract.
        role = token()
        self.query(UM, "mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}",
                   {"r": dict(token=role, name=role, authorities=["device:read","command:write"])}, self.tenant)
        grant = self.query(UM, """mutation($r:ServiceAccountCreateRequest!){
            createServiceAccount(request:$r){clientId clientSecret}}""",
                           {"r": dict(token=token(), roleTokens=[role])}, self.tenant)["createServiceAccount"]
        basic = base64.b64encode((grant["clientId"] + ":" + grant["clientSecret"]).encode()).decode()
        req = urllib.request.Request(self.url(UM) + "/oauth/token", b"grant_type=client_credentials",
                                     {"Authorization": "Basic " + basic})
        with urllib.request.urlopen(req, timeout=10) as response:
            self.auth[self.tenant] = json.load(response)["access_token"]
        batch, result = self.batch()
        check(result["batch"]["accepted"] == 1, "agent command missing")
        if planted:
            self.sql(CD, f"""UPDATE commands SET origin_class='MANUAL' WHERE tenant_id='{self.tenant}'
                AND batch_token='{batch}'""")
        return self.sql(CD, f"""SELECT origin_class FROM commands WHERE tenant_id='{self.tenant}'
                 AND batch_token='{batch}'""")

    def mint_probe(self, planted):
        spec = self.c.obj("get", "deploy", UM)["spec"]["template"]["spec"]
        volume, = [v for v in spec["volumes"] if v["name"] == "instance-config"]
        config = self.c.obj("get", "secret", volume["secret"]["secretName"])
        runtime = json.loads(base64.b64decode(config["data"]["instance-runtime"]))
        port, = [p["port"] for p in self.c.obj("get", "svc", UM)["spec"]["ports"] if p["name"] == "internal-auth"]
        body = dict(subject=CD, authorities=["device:write" if planted else "device:read"])
        request = urllib.request.Request(self.url(UM, port=port) + "/auth/service-token", json.dumps(body).encode(),
                    {"Content-Type": "application/json", "X-DC-Service-Secret": runtime["infrastructure"]["serviceAuth"]["secret"]})
        try:
            with urllib.request.urlopen(request, timeout=10) as response:
                check(response.status == 200 and json.load(response)["token"], "missing mint response")
                return 1
        except urllib.error.HTTPError as exc:
            check(exc.code == 403 and json.load(exc)["code"] == "SERVICE_TOKEN_CEILING_VIOLATION",
                  "unexpected service mint failure")
            return 0

    def pod_probe(self, name, planted):
        unknown = name == "unknown-digest"
        area = DM if unknown else "device-state"
        templates = json.loads(Path(os.environ["CLAIM_BRIDGE_DEPLOYMENTS"]).read_bytes())
        template, = [d["spec"]["template"] for d in templates["items"] if d["metadata"]["name"] == area]
        pod = token()
        spec = template["spec"]
        if unknown:
            login = [e for c in spec["containers"] for e in c.get("env", [])
                     if e["name"] in ("DC_RDB_USER", "DC_RDB_PASSWORD")]
            check(len(login) == 2, "missing bridge database credentials")
            spec = dict(containers=[dict(name="copy", image="registry.k8s.io/pause:3.10",
                                         env=[] if planted else login)])
        elif planted:
            db, = [db for db in self.sql(UM, "SELECT datname FROM pg_database WHERE NOT datistemplate").splitlines()
                   if self.c.sql(self.pg, db, """SELECT EXISTS(SELECT FROM pg_proc p JOIN pg_namespace n
                       ON n.oid=p.pronamespace WHERE n.nspname='device-state' AND p.proname='sweep_tenant'
                       AND p.prosecdef)""") == "t"]
            definition = self.c.sql(self.pg, db, """SELECT pg_get_functiondef(p.oid)
                FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='device-state'
                AND p.proname='sweep_tenant' AND p.prosecdef""")
            check(definition.count("$function$") == 2, "ambiguous definer")
            self.stack.enter_context(self.c.plant_guard(self.pg, db, definition.replace(
                "$function$", "$function$\n-- S7 body drift\n", 1), definition))
        manifest = dict(apiVersion="v1", kind="Pod", metadata=dict(name=pod, labels={"claim-rig": pod}),
                        spec={**spec, "restartPolicy": "Never"})
        self.create(manifest)
        self.stack.callback(self.c.k, "delete", "pod", pod, "--wait=true", "--timeout=90s")
        def observe():
            status = self.c.obj("get", "pod", pod)["status"]
            if status["phase"] == "Failed":
                log = self.c.k("logs", pod, "-c", area)
                check(b"SECURITY DEFINER" in log, "bridge startup failed for another reason")
                return "refused"
            if any(c["type"] == "Ready" and c["status"] == "True" for c in status.get("conditions", [])):
                return "started"
        result = until("bridge or credential copy", observe)
        if not unknown:
            return int(result == "started")
        blockers = self.readiness()["data"]["tenantControlAdmissionReadiness"]["blockers"]
        return blockers.count(dict(area=DM, subject=pod, code="WRITER_UNVERIFIED"))

    def control(self, name):
        field = bridge.faults.CONTROLS[name][0]
        planted = self.data.get("plant") == name
        if name in ("dm-stage-bypass", "projection-loss"):
            value = self.dm_probe(name, planted)
        elif name in ("cd-old-guard", "nonce-validation", "stale-floor", "final-handoff"):
            value = self.dispatch_probe(name, planted)
        elif name == "replayed-ack":
            value = self.replay_probe(planted)
        elif name == "agent-elevation":
            value = self.agent_probe(planted)
        elif name == "holder-loss":
            if planted:
                self.stack.enter_context(self.c.plant_guard(self.pg, self.db[DM], f"""
                  CREATE FUNCTION "{DM}".s7_drop_conversion() RETURNS trigger LANGUAGE plpgsql AS
                    $$ BEGIN RETURN OLD; END; $$;
                  CREATE TRIGGER s7_drop_conversion BEFORE UPDATE OF holder_kind ON "{DM}".control_claims
                    FOR EACH ROW WHEN (NEW.tenant_id='{self.tenant}' AND NEW.holder_kind='TENANT')
                    EXECUTE FUNCTION "{DM}".s7_drop_conversion()""",
                  f'DROP FUNCTION "{DM}".s7_drop_conversion() CASCADE'))
            value = self.holder_loss()
        elif name == "mint-allowance":
            value = self.mint_probe(planted)
        elif name in ("unknown-digest", "definer-drift"):
            value = self.pod_probe(name, planted)
        else:
            return dict(control=name, **self.load_probe(name, planted))
        return {"control": name, field: value}


OPERATIONS = ("prepare", "readiness", "request-blocked", "hold-old-sql-and-grants", "request-enforce",
              "wait-prepare-contention", "release-old-sql", "wait-barrier", "wait-recovery", "read-barrier",
              "resume", "wait-drain", "release-sent", "held-bulk-command-and-missing-evidence", "legacy-write",
              "return-shadow-and-retry", "observations", "control", "plant", "restore", "finish")


def main(operation, *args):
    if operation == "selftest":
        subprocess.run([sys.executable, "-I", HERE / "claim-product-selftest.py"], check=True)
        return
    check(operation in OPERATIONS, "unknown operation")
    with ExitStack() as stack:
        product = Product(stack)
        if operation != "prepare":
            check(product.data.get("context") == product.c.context and product.data.get("candidate") == product.tag,
                  "candidate has not passed prepare")
        method = getattr(product, "barrier" if operation == "wait-barrier" else operation.replace("-", "_"))
        result = method(*args)
    bridge.write_json(product.path, product.data)
    if result is not None:
        print(result if isinstance(result, str) else json.dumps(result))


if __name__ == "__main__":
    try:
        main(*sys.argv[1:])
    except subprocess.SubprocessError:
        sys.exit("claims candidate: subprocess failed")
    except (ValueError, OSError, KeyError, TypeError) as exc:
        sys.exit(f"claims candidate: {exc}")
