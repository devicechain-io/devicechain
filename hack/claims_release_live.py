# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""The live steps, on an installed instance with both tenants seeded by apiprobe.

They use the served APIs as an operator would and read the stores to check them. Only the observations named
in claims_qualification.py leave the working directory. No credential is among them.
"""

from contextlib import ExitStack
import json
import socket
import ssl
import struct
import time
from urllib.request import Request, urlopen
import uuid

import claims_qualification as q
from claims_qualification import CD, DEVICE, DM, EAST, UM, WEST
import claims_release_install as release

OTA = "update-management"

STATUS = "tenant phase requestedMode effectiveMode epoch active fenced deviceAcknowledged commandAcknowledged " \
         "blockers{area code subject}"
# Owners answer these while a tenant's barrier or a dispatch is still settling. Both name a retry.
SETTLING = ("control admission could not be verified", "control hold pending")


class Refused(ValueError):
    pass


def until(what, read, seconds, every=1):
    end = time.monotonic() + seconds
    while True:
        if result := read():
            return result
        q.check(time.monotonic() < end, "timed out waiting for " + what)
        time.sleep(every)


def gql(url, query, variables, auth=""):
    headers = {"Content-Type": "application/json", **({"Authorization": "Bearer " + auth} if auth else {})}
    with urlopen(Request(url, json.dumps({"query": query, "variables": variables}).encode(), headers),
                 timeout=45) as response:
        body = json.load(response)
    if body.get("errors"):
        raise Refused("; ".join(e["message"] for e in body["errors"]))
    result, = body["data"].values()
    return result


def publish(port, instance, tenant, topic, messages):
    """Connect as apiprobe's device over MQTT 3.1.1, publish each message at QoS 1, wait for the answers and leave."""
    def text(value):
        return struct.pack(">H", len(value.encode())) + value.encode()

    def packet(kind, body):
        size, left = b"", len(body)
        while True:
            left, digit = divmod(left, 128)
            size += bytes([digit | (128 if left else 0)])
            if not left:
                return bytes([kind]) + size + body
    context = ssl.create_default_context()
    context.check_hostname, context.verify_mode = False, ssl.CERT_NONE  # the tunnel ends on this host
    with socket.create_connection(("127.0.0.1", port), 20) as plain, context.wrap_socket(plain) as conn:
        stream = conn.makefile("rb")
        conn.sendall(packet(0x10, text("MQTT") + bytes([4, 0xC2, 0, 60]) + text(f"{instance}:{tenant}:{DEVICE}")
                            + text(f"{tenant}:{DEVICE}") + text("apiprobe-secret-0001")))
        q.check(stream.read(4) == b"\x20\x02\x00\x00", "the broker refused the device")
        for number, message in enumerate(messages, 1):
            conn.sendall(packet(0x32, text(topic) + struct.pack(">H", number) + json.dumps(message).encode()))
            q.check(stream.read(4) == b"\x40\x02" + struct.pack(">H", number), "the broker did not take a response")
        conn.sendall(b"\xe0\x00")


def soon(offset):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() + offset))


class Drill:
    def __init__(self, cluster, state, password):
        self.cluster, self.state, self.password = cluster, state, password
        self.pg = cluster.postgres()
        self.dbs = cluster.databases(self.pg)
        self.nonce = uuid.uuid4().hex[:8]
        self.doc = {"seconds": {}}
        self.last = time.monotonic()

    def tick(self, name):
        now = time.monotonic()
        self.doc["seconds"][name] = max(1, round(now - self.last))
        self.last = now

    def judged(self, *names):
        for name in names:
            q.check(q.judge(name, self.doc), name + " is red: " + json.dumps(self.doc, sort_keys=True))
            print("green", name, flush=True)

    def sql(self, area, query):
        return json.loads(self.cluster.sql(self.pg, self.dbs[area], f"""SET search_path="{area}";
            SELECT coalesce(jsonb_agg(r ORDER BY r::text),'[]') FROM ({query}) q(r)"""))

    def login(self, email, password):
        return gql(self.url[UM], "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
                   {"e": email, "p": password})["identityToken"]

    def admin(self, query, **variables):
        # Sign in for each call. Activation can outlast an identity token.
        return gql(self.url[UM].replace("/graphql", "/admin/graphql"), query, variables,
                   self.login("superuser@devicechain.local", self.password))

    def call(self, area, tenant, query, **variables):
        """One tenant request, repeated while the owner says that admission is still settling."""
        identity = json.loads((self.state / (tenant + ".json")).read_bytes())["identity"]
        access = gql(self.url[UM], "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t)"
                     "{accessToken}}", {"i": self.login(**identity), "t": tenant})["accessToken"]

        def attempt():
            try:
                return [gql(self.url[area], query, variables, access)]
            except Refused as exc:
                if any(text in str(exc) for text in SETTLING):
                    return None
                raise
        return until("admission to settle", attempt, 300)[0]

    def use_paths(self):
        """Make one real effect on every path that readiness wants to have seen in SHADOW."""
        self.call(DM, EAST, "mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){attrKey}}", r=dict(
            entityType="device", entity=DEVICE, scope="SHARED", attrKey="apiprobe-config-mode", valueType="STRING",
            value="direct-" + self.nonce))
        change = dict(token="claims-" + self.nonce, name="claims release check", kind="config.set",
                      configSet=dict(key="apiprobe-config-mode", value="bulk-" + self.nonce, valueType="STRING"),
                      deviceTokens=[DEVICE], safety=dict(maxPostsPerSecond=10, settleDeadlineSeconds=3600))
        made = self.call(DM, EAST, "mutation($r:BulkChangeCreateRequest!){createBulkChange(request:$r)"
                         "{token contractDigest}}", r=change)
        self.call(DM, EAST, "mutation($t:String!,$d:String!){startBulkChange(token:$t,contractDigest:$d){token}}",
                  t=made["token"], d=made["contractDigest"])
        sent = self.call(CD, EAST, "mutation($r:CommandCreateRequest!){createCommand(request:$r)"
                         "{command{token} rejection{code}}}", r=dict(
                             token="direct-" + self.nonce, name="reboot", payload='{"delaySeconds":5}', deviceToken=DEVICE))
        q.check(sent["rejection"] is None, "the direct command was refused")
        group = "claims-" + self.nonce
        self.call(DM, EAST, "mutation($r:EntityGroupCreateRequest){createEntityGroup(request:$r){token}}", r=dict(
            token=group, name=group, memberType="device", membershipMode="static"))
        self.call(DM, EAST, "mutation($r:[EntityRelationshipCreateRequest!]!){createEntityRelationships(requests:$r)"
                  "{token}}", r=[dict(token=group, sourceType="group", source=group, targetType="device",
                                      target=DEVICE, relationshipType="member")])
        due = soon(120)
        campaign = self.call(CD, EAST, "mutation($r:CampaignCreateRequest!){createCampaign(request:$r)"
                             "{campaign{token} rejection{code}}}", r=dict(
                                 token=group, groupToken=group, steps=[dict(type="COMMAND", name="reboot",
                                                                            payload='{"delaySeconds":5}')],
                                 trigger=json.dumps(dict(kind="CALENDAR", zone="UTC", dates=[due[:10]],
                                                         times=[due[11:16]]))))
        q.check(campaign["rejection"] is None, "the campaign was refused")

        def seen():
            # The query names what readiness counts. A path that was never used stays absent.
            self.doc["paths"] = sorted([area, *row] for area in (DM, CD) for row in self.sql(area, f"""
                SELECT DISTINCT jsonb_build_array(stage,kind,baseline) FROM control_admission_journal
                WHERE tenant_id='{EAST}' AND mode='SHADOW' AND action='CONTINUE'""") if [area, *row] in q.PATHS)
            return q.judge("paths", self.doc)
        try:
            until("the five SHADOW paths", seen, 420)
        finally:
            print("paths", json.dumps(self.doc["paths"]), flush=True)

    def finish_work(self):
        """End what the routes wait for: apiprobe's queued update, and each sent command, answered as the device would."""
        found = self.call(OTA, EAST, "query($c:UpdateAssignmentSearchCriteria!){updateAssignments(criteria:$c)"
                          "{results{token}}}", c=dict(pageNumber=1, pageSize=100))
        for row in found["results"]:
            self.call(OTA, EAST, "mutation($t:String!){cancelUpdate(assignmentToken:$t){token}}", t=row["token"])

        def settled():
            sent = self.sql(CD, f"""SELECT jsonb_build_object('commandToken',token,'dispatchNonce',dispatch_nonce,
                'success',true) FROM commands WHERE tenant_id='{EAST}' AND status='SENT'""")
            if not sent:
                return True
            with self.cluster.forward("svc/dc-nats", 1883) as port:
                publish(port, self.cluster.instance, EAST, f"{self.cluster.instance}/{EAST}/command-responses/{DEVICE}",
                        sent)
            time.sleep(3)
        until("the sent commands to be answered", settled, 120)
        # The device has left, so what the campaign still had for it is held. Call that off too.
        self.call(CD, EAST, "mutation($d:String!){cancelDeviceCommands(deviceToken:$d){cancelled}}", d=DEVICE)

    def owners(self, tenant):
        row = {}
        for area in (DM, CD):
            row[area], = self.sql(area, f"""SELECT jsonb_build_array(effective,activation_epoch)
                FROM control_admission_policies WHERE tenant_id='{tenant}'""")
        return row

    def request(self, mutation, **confirm):
        """Send one audited request, and repeat it under the same ID while its routes are still closing."""
        policy = self.admin("query($t:String!){tenantControlAdmissionPolicy(tenant:$t)"
                            "{activationRevision effectiveRevision}}", t=EAST)
        body = dict(tenant=EAST, expectedRevision=policy["activationRevision"], requestId=str(uuid.uuid4()),
                    expectedEffectiveRevision=policy["effectiveRevision"], reason="claims release check", **confirm)

        def send():
            status = self.admin("mutation($r:ControlActivationRequest!){" + mutation + "(request:$r){" + STATUS + "}}",
                                r=body)
            print(mutation, status["phase"], [b["subject"] for b in status["blockers"]], flush=True)
            return status["phase"] != "CLOSING_ROUTES" and status
        return until("the routes to close", send, 600, 5)

    def confirm_claims(self):
        """A return waits until an operator confirms the claims it ends. apiprobe's own is one."""
        row = self.admin("query($t:String!){tenantControlClaims(tenant:$t)"
                         "{generation live incarnation requestId epoch confirmed}}", t=EAST)
        if row["requestId"] and not row["confirmed"]:
            print("confirming", row["live"], "live claims", flush=True)
            self.admin("mutation($r:ControlClaimsConfirmationRequest!){confirmTenantControlClaims(request:$r){phase}}",
                       r=dict(tenant=EAST, requestId=row["requestId"], expectedIncarnation=row["incarnation"],
                              expectedEpoch=row["epoch"], claimGeneration=row["generation"],
                              reason="claims release check", incident="claims release check"))

    def settled(self, mode):
        """Wait for the requested activation or return to finish, then read both owners of both tenants."""
        def read():
            status = self.admin("query($t:String!){tenantControlActivation(tenant:$t){" + STATUS + "}}", t=EAST)
            print(mode, status["phase"], [b["code"] for b in status["blockers"]], flush=True)
            q.check(status["phase"] not in ("ABORTED", "BLOCKED", "RECOVERY_REQUIRED"), json.dumps(status))
            if any(b["code"] == "CLAIMS_UNCONFIRMED" for b in status["blockers"]):
                self.confirm_claims()
            return status["phase"] == "COMPLETE" and status["requestedMode"] == mode and status
        status = until(mode, read, 900, 5)  # each look reads the owners, which answer one evidence read a second
        until(mode + " at both owners", lambda: all(v[0] == mode for v in self.owners(EAST).values()), 120)
        return dict(status=status, owners=self.owners(EAST), peer=self.owners(WEST))

    def readiness(self):
        def read():
            row = self.doc["readiness"] = self.admin(
                "query($t:String!){tenantControlAdmissionReadiness(tenant:$t)"
                "{tenant effectiveMode ready prepared active blockers{area code subject}}}", t=EAST)
            return q.judge("readiness", self.doc)
        try:
            until("readiness", read, 300, 5)
        except ValueError:
            pass  # The judge reports what still blocks.

    def place_hold(self, tenant):
        hold = dict(scope=dict(kind="DEVICE", token=DEVICE), points=[dict(kind="ALL")], reason="claims release check")
        token = self.call(DM, tenant, "mutation($r:ControlHoldPlaceRequest!){placeControlHold(request:$r){token}}",
                          r=dict(hold, requestId=str(uuid.uuid4()), expiresAt=soon(3600)))["token"]
        return hold, token

    def batch(self, tenant, token, **row):
        """Ask for one command batch and read back everything stored under its token."""
        api = self.call(CD, tenant, "mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r)"
                        "{batch{token accepted} rejection{code}}}", r=dict(
                            token=token, name="reboot", payload='{"delaySeconds":5}', deviceTokens=[DEVICE],
                            allowPartial=False))

        def read():
            scope = f"tenant_id='{tenant}' AND batch_token='{token}'"
            row.update(
                commands=self.sql(CD, f"""SELECT jsonb_build_object('token',token,'device',device_token,'batch',
                    batch_token) FROM commands WHERE {scope}"""),
                batches=self.sql(CD, f"""SELECT to_jsonb(token) FROM command_batches
                    WHERE tenant_id='{tenant}' AND token='{token}'"""),
                journal=self.sql(CD, f"""SELECT jsonb_build_array(effect_id,kind,mode,result,action,baseline)
                    FROM control_admission_journal WHERE tenant_id='{tenant}' AND stage='command_enqueue'
                    AND effect_id IN (SELECT token FROM commands WHERE {scope})"""))
            return row["journal"]
        if api["batch"]:
            until("the batch's journal row", read, 60)
        else:
            read()
        return dict(row, tenant=tenant, token=token, api=api)

    def held(self):
        token = "held-" + self.nonce
        holds = {tenant: self.place_hold(tenant) for tenant in (EAST, WEST)}
        self.doc["refused"] = self.batch(EAST, token, hold=holds[EAST][0])
        self.doc["peer"] = self.batch(WEST, token, hold=holds[WEST][0])
        self.judged("refusal", "peer")
        for tenant, (_, claim) in holds.items():
            self.call(DM, tenant, "mutation($t:String!){releaseControlHold(token:$t){token}}", t=claim)
        self.doc["retried"] = self.batch(EAST, token, released=True)
        self.judged("retry")

    def steps(self):
        with ExitStack() as ports:
            self.url = {area: "http://127.0.0.1:%d/graphql" % ports.enter_context(
                self.cluster.forward("svc/" + area, 8080)) for area in (UM, DM, CD, OTA)}
            # An inherited policy has no revision to activate from. State SHADOW explicitly.
            self.request("returnTenantControlToShadow")
            until("the explicit SHADOW policy", lambda: self.owners(EAST), 120)
            self.use_paths()
            self.judged("paths")
            self.finish_work()
            time.sleep(65)  # an idle tenant stays ready
            self.tick("paths")
            self.readiness()
            self.judged("readiness")
            status = self.request("requestTenantControlEnforcement", confirmRouteClosures=True)
            q.check(status["phase"] != "BLOCKED", "activation refused: " + json.dumps(status))
            self.doc["activation"] = self.settled("ENFORCE")
            self.judged("activation")
            self.tick("activation")
            self.held()
            self.tick("hold")
            self.request("returnTenantControlToShadow")
            self.doc["returned"] = self.settled("SHADOW")
            self.judged("returned", "isolation")
            self.tick("return")


def probe(doc):
    """The callback for claims_release_install.qualify. It fills doc."""
    started = time.monotonic()

    def steps(cluster, state, password):
        drill = Drill(cluster, state, password)
        drill.last = started
        drill.tick("install")
        drill.steps()
        version = cluster.sql(drill.pg, "postgres", "SHOW server_version_num")
        doc.update(drill.doc, pg=int(version) // 10000, finished=drill.last)
    return steps
