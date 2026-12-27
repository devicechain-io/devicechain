#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Token-ceiling rig drivers. Runs INSIDE the rig cluster as a Job (stdlib only).

Two phases:
  seed   the rig tenant and the fixtures every driver needs, idempotently;
  drive  one pass of every per-caller driver for one leg.

Every service-token mint is lazy and per client, so a driver is the cheapest real
workflow that makes one (caller, grant set) pair query its peer. The drivers do not
read the mint counters: the rig's sampler and judge do. What a driver reports is its
own workflow outcome, one line each:

    WF <name> ok|fail <detail>

The superuser password, the member password and every device credential stay in this
pod. Derived values are HMACs of the superuser password, so nothing has to be stored
between Jobs, and nothing secret is ever printed.
"""

import base64
import hashlib
import hmac
import json
import os
import socket
import ssl
import struct
import sys
import time
import urllib.error
import urllib.request
import uuid

INSTANCE = os.environ["DC_INSTANCE"]
NS = f"dci-{INSTANCE}"
TENANT = os.environ.get("DC_TENANT", "tokceil")
SINK = os.environ.get("DC_SINK", "http://echo.tokceil-sink.svc.cluster.local:8080")
SU_PASSWORD = os.environ["SU_PASSWORD"]
NATS_CA = os.environ.get("NATS_CA", "/nats/ca.crt")
# "0" only on a skew leg whose dashboard-management runs a baseline without share links.
# "refused" only on skew's K2, where dashboard-management runs HEAD and user-management a
# baseline without the share issuer: issuing must then be refused. Any other value, or none,
# drives the share-link path and expects it to work.
SHARE_LINKS = os.environ.get("DC_TOKCEIL_SHARE_LINKS", "1")

PROFILE = "tokceil-profile"
SENSOR_TYPE = "tokceil-sensor"     # profile with the detection rule and the cool-down command
PLAIN_TYPE = "tokceil-type"        # no profile; also the Sparkplug and LwM2M auto-register type
PULL_TYPE = "tokceil-pull"
LORA_TYPE = "tokceil-lora"
GROUP = "tokceil-solar"
CUSTOMER_TYPE = "tokceil-customer-type"
CUSTOMER = "tokceil-customer"
CHANNEL = "tokceil-webhook"
POLICY = "tokceil-policy"
PROVIDER = "tokceil-ai"
INTEGRATION = "tokceil-lora"
CONNECTOR = "tokceil-lora-dl"
SHARE_DEVICE = "tc-share"         # owned by CUSTOMER through a tracked relationship: a share link shows it
SHARE_OWNS = "tokceil-owns"
DEVEUI = "70b3d57ed0000001"
RULE = "tokceil-rule"

failures = []


def say(*parts):
    print(*parts, flush=True)


def workflow(name, ok, detail=""):
    detail = " ".join(str(detail).split())[:200]
    say(f"WF {name} {'ok' if ok else 'fail'} {detail}".rstrip())
    if not ok:
        failures.append(name)


def derive(label, n=32):
    return hmac.new(SU_PASSWORD.encode(), label.encode(), hashlib.sha256).hexdigest()[:n]


def url(area, path="/graphql", port=8080):
    return f"http://{area}.{NS}.svc:{port}{path}"


class GqlError(Exception):
    def __init__(self, safe_message, error_text=""):
        super().__init__(safe_message)
        text = error_text.lower()
        self.already_exists = any(word in text for word in ("already", "exist", "duplicate", "conflict", "unique"))
        self.profile_unchanged = "change" in text or "nothing" in text
        self.connector_unchanged = "change" in text or "already" in text
        self.claims_readiness_unsupported = 'cannot query field "tenantcontroladmissionreadiness"' in text


def post(target, body, headers=None, timeout=30):
    req = urllib.request.Request(target, data=body, method="POST",
                                 headers={"Content-Type": "application/json", **(headers or {})})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def get(target, headers=None, timeout=30):
    req = urllib.request.Request(target, method="GET", headers=headers or {})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read()
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read()


def gql(area, token, query, variables=None, path="/graphql"):
    headers = {"Authorization": f"Bearer {token}"} if token else {}
    status, raw = post(url(area, path), json.dumps({"query": query, "variables": variables or {}}).encode(), headers)
    try:
        doc = json.loads(raw)
    except ValueError:
        raise GqlError(f"{area}: HTTP {status}, no GraphQL body") from None
    if doc.get("errors"):
        first = doc["errors"][0]
        code = (first.get("extensions") or {}).get("code", "")
        raise GqlError(f"{area}: GraphQL request refused (HTTP {status})", f"{code} {first.get('message', '')}")
    return doc["data"]


def idem(area, token, query, variables=None, path="/graphql"):
    """Create-if-absent: an 'already exists' answer means a previous seed got here."""
    try:
        return gql(area, token, query, variables, path)
    except GqlError as exc:
        if exc.already_exists:
            return None
        raise


# ---------------------------------------------------------------- sessions

def login(email, password):
    data = gql("user-management", None, "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
               {"e": email, "p": password})
    return data["login"]["identityToken"]


MEMBER = f"tokceil-rig@{TENANT}.test"


def member_password():
    return derive("member") + "Aa1!"


_session = {}


def admin():
    if "admin" not in _session or time.time() - _session["admin_at"] > 600:
        _session["admin"] = login("superuser@devicechain.local", SU_PASSWORD)
        _session["admin_at"] = time.time()
    return _session["admin"]


def tenant():
    if "tenant" not in _session or time.time() - _session["tenant_at"] > 600:
        ident = login(MEMBER, member_password())
        data = gql("user-management", None,
                   "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}",
                   {"i": ident, "t": TENANT})
        _session["tenant"] = data["selectTenant"]["accessToken"]
        _session["tenant_at"] = time.time()
    return _session["tenant"]


def adm(query, variables=None, area="user-management"):
    return idem(area, admin(), query, variables, "/admin/graphql")


def dm(query, variables=None, create=False):
    return (idem if create else gql)("device-management", tenant(), query, variables)


# ---------------------------------------------------------------- devices

def credential(device):
    return "tc" + derive("credential/" + device, 40)


def share_board():
    """A board a share link can carry: one latest-value card on the customer's device."""
    return json.dumps({
        "schemaVersion": 3, "title": "Token-ceiling rig",
        "canvas": {"grid": {"columns": 12, "gutter": 8}, "breakpoints": {"base": 0}},
        "widgets": [{"id": "w-temp", "type": "latest-card",
                     "layout": {"base": {"mode": "grid", "col": 0, "row": 0, "cols": 3, "rows": 2}},
                     "datasource": {"kind": "device", "deviceToken": SHARE_DEVICE, "measurements": ["temperature"]},
                     "options": {"measurement": "temperature"}}]})


def make_device(device, device_type, aliases=None):
    request = {"token": device, "deviceTypeToken": device_type}
    if aliases:
        request["aliases"] = aliases
    dm("mutation($r:DeviceCreateRequest!){createDevice(request:$r){token}}", {"r": request}, create=True)
    dm("mutation($r:DeviceCredentialCreateRequest!){createDeviceCredential(request:$r){token}}",
       {"r": {"token": f"{device}-cred", "deviceToken": device, "credentialType": "ACCESS_TOKEN",
              "credentialId": credential(device), "enabled": True}}, create=True)


def post_measurement(device, value):
    body = {"device": device, "eventType": "Measurement",
            "payload": {"entries": [{"measurements": {"temperature": str(value)}}]},
            "credentialType": "ACCESS_TOKEN", "credentialId": credential(device)}
    return post(url("event-sources", f"/{INSTANCE}/{TENANT}/events", 8081), json.dumps(body).encode())[0]


def rule_definition(threshold):
    return json.dumps({
        "name": "tokceil hot", "type": "threshold", "severity": "critical",
        "when": {"metric": "temperature", "op": "gt", "threshold": threshold},
        "actions": [
            {"type": "raiseAlarm", "raiseAlarm": {"alarmKey": "tokceil-hot"}},
            {"type": "sendCommand", "sendCommand": {"command": "cool-down", "payload": "{\"targetC\":55}",
                                                    "expiresAfter": "15m"}},
            {"type": "httpCall", "httpCall": {"url": f"{SINK}/rule", "bodyTemplate": "'fired'"}},
        ]})


# ---------------------------------------------------------------- MQTT (3.1.1, TLS, connect only)

def _utf8(text):
    raw = text.encode()
    return struct.pack("!H", len(raw)) + raw


def _remaining(n):
    out = bytearray()
    while True:
        byte, n = n % 128, n // 128
        out.append(byte | (0x80 if n else 0))
        if not n:
            return bytes(out)


def mqtt_connect_hold(device, hold=4.0):
    """Connect with the plain broker client id (presence ignores discriminated ids), hold, disconnect."""
    variable = _utf8("MQTT") + bytes([4, 0x80 | 0x02]) + struct.pack("!H", 30)
    payload = _utf8(f"{INSTANCE}:{TENANT}:{device}") + _utf8(f"{TENANT}:{credential(device)}")
    packet = bytes([0x10]) + _remaining(len(variable) + len(payload)) + variable + payload
    ctx = ssl.create_default_context(cafile=NATS_CA)
    host = f"dc-nats.{NS}.svc"
    with socket.create_connection((host, 1883), timeout=15) as raw:
        with ctx.wrap_socket(raw, server_hostname=host) as sock:
            sock.sendall(packet)
            ack = sock.recv(4)
            if len(ack) < 4 or ack[0] != 0x20 or ack[3] != 0:
                return f"CONNACK {ack.hex()}"
            time.sleep(hold)
            sock.sendall(bytes([0xE0, 0]))
    return "accepted"


# ---------------------------------------------------------------- GraphQL subscription (graphql-transport-ws)

def _ws_send(sock, doc):
    data, mask = json.dumps(doc).encode(), os.urandom(4)
    n = len(data)
    head = bytes([0x81]) + (bytes([0x80 | n]) if n < 126 else bytes([0x80 | 126]) + struct.pack("!H", n))
    sock.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))


def _ws_exact(sock, n):
    out = b""
    while len(out) < n:
        chunk = sock.recv(n - len(out))
        if not chunk:
            raise ConnectionError("subscription socket closed")
        out += chunk
    return out


def _ws_recv(sock):
    """One server message as a dict; None for a close frame. Server frames are unmasked."""
    while True:
        first, second = _ws_exact(sock, 2)
        n = second & 0x7F
        if n == 126:
            n = struct.unpack("!H", _ws_exact(sock, 2))[0]
        elif n == 127:
            n = struct.unpack("!Q", _ws_exact(sock, 8))[0]
        payload = _ws_exact(sock, n)
        opcode = first & 0x0F
        if opcode == 0x8:
            return None
        if opcode == 0x1:
            doc = json.loads(payload)
            if doc.get("type") == "ping":
                _ws_send(sock, {"type": "pong"})
                continue
            return doc


def measurement_stream(device, value):
    """Subscribe to device's measurementStream on event-management, post one reading, and
    wait for it to arrive. Admission consults the tenant tier's subscription allowance, which
    is event-management's {tenant:read} mint. Returns the outcome."""
    host = f"event-management.{NS}.svc"
    with socket.create_connection((host, 8080), timeout=30) as sock:
        key = base64.b64encode(os.urandom(16)).decode()
        sock.sendall((f"GET /graphql HTTP/1.1\r\nHost: {host}:8080\r\nUpgrade: websocket\r\n"
                      f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n"
                      "Sec-WebSocket-Protocol: graphql-transport-ws\r\n\r\n").encode())
        head = b""
        while b"\r\n\r\n" not in head:
            chunk = sock.recv(1)
            if not chunk:
                return "upgrade closed"
            head += chunk
        if not head.startswith(b"HTTP/1.1 101"):
            return "upgrade " + head.split(b"\r\n", 1)[0].decode(errors="replace")
        _ws_send(sock, {"type": "connection_init", "payload": {"Authorization": f"Bearer {tenant()}"}})
        ack = _ws_recv(sock)
        if not ack or ack.get("type") != "connection_ack":
            return f"init {ack}"
        _ws_send(sock, {"id": "1", "type": "subscribe", "payload": {
            "query": "subscription($d:String!){measurementStream(deviceToken:$d){name}}",
            "variables": {"d": device}}})
        time.sleep(3)
        status = post_measurement(device, value)
        if not 200 <= status < 300:
            return f"post HTTP {status}"
        while True:
            message = _ws_recv(sock)
            if message is None:
                return "closed before a reading arrived"
            if message.get("type") == "next" and message.get("id") == "1":
                _ws_send(sock, {"id": "1", "type": "complete"})
                return "received"
            if message.get("type") in ("error", "complete"):
                return f"{message.get('type')} {message.get('payload')}"


# ---------------------------------------------------------------- seed

def seed():
    tiers = gql("user-management", admin(), "{tenantTiers{token}}", path="/admin/graphql")["tenantTiers"]
    adm("mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}",
        {"r": {"token": TENANT, "name": "Token-ceiling rig", "tierToken": tiers[0]["token"]}})
    adm("mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}",
        {"e": MEMBER, "p": member_password()})
    adm("mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:[\"tenant-admin\"]){email}}",
        {"e": MEMBER, "t": TENANT})
    workflow("seed-tenant", bool(tenant()))

    dm("mutation($r:DeviceProfileCreateRequest!){createDeviceProfile(request:$r){token}}",
       {"r": {"token": PROFILE, "name": "Token-ceiling rig"}}, create=True)
    dm("mutation($r:MetricDefinitionCreateRequest!){createMetricDefinition(request:$r){token}}",
       {"r": {"token": "tokceil-temperature", "deviceProfileToken": PROFILE, "metricKey": "temperature",
              "dataType": "DOUBLE"}}, create=True)
    dm("mutation($r:CommandDefinitionCreateRequest!){createCommandDefinition(request:$r){token}}",
       {"r": {"token": "tokceil-cool-down", "deviceProfileToken": PROFILE, "commandKey": "cool-down",
              "impact": "NORMAL"}}, create=True)
    dm("mutation($r:DetectionRuleCreateRequest!){createDetectionRule(request:$r){token}}",
       {"r": {"token": RULE, "deviceProfileToken": PROFILE, "definition": rule_definition(95),
              "enabled": True}}, create=True)
    try:
        dm("mutation($t:String!){publishDeviceProfile(token:$t,label:\"seed\"){version}}", {"t": PROFILE})
    except GqlError as exc:
        if not exc.profile_unchanged:
            raise
    for token, extra in ((SENSOR_TYPE, {"profileToken": PROFILE}), (PLAIN_TYPE, {}),
                         (PULL_TYPE, {"commandChannel": "HTTP_PULL"}), (LORA_TYPE, {})):
        dm("mutation($r:DeviceTypeCreateRequest!){createDeviceType(request:$r){token}}",
           {"r": {"token": token, **extra}}, create=True)

    for device in ("tc-pull",):
        make_device(device, PULL_TYPE)
    for device in ("tc-wake", "tc-cmd", "tc-sol-1", "tc-sol-2"):
        make_device(device, PLAIN_TYPE)
    dm("mutation($r:EntityGroupCreateRequest!){createEntityGroup(request:$r){token}}",
       {"r": {"token": GROUP, "memberType": "device"}}, create=True)
    for n, device in enumerate(("tc-sol-1", "tc-sol-2")):
        dm("mutation($t:String!,$p:InstalledPositionInput!){setInstalledPosition(family:DEVICE,token:$t,position:$p){latitude}}",
           {"t": device, "p": {"latitude": 52.5 + n / 100, "longitude": 13.4}})
        dm("mutation($r:[EntityRelationshipCreateRequest!]!){createEntityRelationships(requests:$r){token}}",
           {"r": [{"token": f"{GROUP}-{device}", "sourceType": "group", "source": GROUP, "targetType": "device",
                   "target": device, "relationshipType": "member"}]}, create=True)
    dm("mutation($r:CustomerTypeCreateRequest!){createCustomerType(request:$r){token}}",
       {"r": {"token": CUSTOMER_TYPE}}, create=True)
    dm("mutation($r:CustomerCreateRequest!){createCustomer(request:$r){token}}",
       {"r": {"token": CUSTOMER, "customerTypeToken": CUSTOMER_TYPE}}, create=True)
    # A share link shows only devices its customer owns through a TRACKED relationship.
    dm("mutation($r:EntityRelationshipTypeCreateRequest!){createEntityRelationshipType(request:$r){token}}",
       {"r": {"token": SHARE_OWNS, "name": "Owned by", "tracked": True}}, create=True)
    make_device(SHARE_DEVICE, SENSOR_TYPE)
    dm("mutation($r:[EntityRelationshipCreateRequest!]!){createEntityRelationships(requests:$r){token}}",
       {"r": [{"token": f"{SHARE_DEVICE}-owner", "sourceType": "device", "source": SHARE_DEVICE,
               "targetType": "customer", "target": CUSTOMER, "relationshipType": SHARE_OWNS}]}, create=True)
    workflow("seed-device-model", True)

    idem("notification-management", tenant(),
         "mutation($r:NotificationChannelCreateRequest!){createNotificationChannel(request:$r){token}}",
         {"r": {"token": CHANNEL, "channelType": "webhook", "enabled": True,
                "config": json.dumps({"url": f"{SINK}/hook", "auth": "none"})}})
    idem("notification-management", tenant(),
         "mutation($r:NotificationPolicyCreateRequest!){createNotificationPolicy(request:$r){token}}",
         {"r": {"token": POLICY, "enabled": True, "escalateAfterSeconds": 30, "maxEscalations": 1,
                "rules": [{"severity": "*", "channelToken": CHANNEL}]}})
    workflow("seed-notification", True)

    adm("mutation($r:AiProviderCreateRequest!){createAiProvider(request:$r){token}}",
        {"r": {"token": PROVIDER, "kind": "openai-compatible", "endpoint": f"{SINK}/ai", "model": "tokceil",
               "enabled": True, "secret": "tokceil-not-a-key"}}, area="ai-inference")
    gql("ai-inference", admin(), "mutation($t:String!,$p:String!){grantAiProviderToTenant(tenant:$t,provider:$p)}",
        {"t": TENANT, "p": PROVIDER}, "/admin/graphql")
    gql("ai-inference", admin(),
        "mutation($t:String!,$p:String!){setAiFunctionModel(tenant:$t,function:\"rule-drafting\",provider:$p)}",
        {"t": TENANT, "p": PROVIDER}, "/admin/graphql")
    gql("user-management", admin(),
        "mutation($t:String!,$r:AdminTenantUpdateRequest!){updateTenant(token:$t,request:$r){token}}",
        {"t": TENANT, "r": {"aiExternalEnabled": True}}, "/admin/graphql")
    workflow("seed-ai-provider", True)

    # LoRaWAN: an integration (its bearer is shown once), a device behind it, one uplink so
    # device-state records the integration as the device's source, and the published downlink link.
    created = dm("mutation($r:IntegrationCreateRequest!){createIntegration(request:$r){issuedToken}}",
                 {"r": {"token": INTEGRATION, "type": "CHIRPSTACK_V4", "enabled": True,
                        "deviceTypeTokens": [LORA_TYPE]}}, create=True)
    make_device("tc-lora", LORA_TYPE, [{"scheme": "lorawan.deveui", "value": DEVEUI}])
    if created:
        body = {"deduplicationId": str(uuid.uuid4()), "deviceInfo": {"devEui": DEVEUI}, "object": {"temperature": 1}}
        status, _ = post(url("event-sources", f"/integrations/{TENANT}/{INTEGRATION}?event=up", 8081),
                         json.dumps(body).encode(),
                         {"Authorization": f"Bearer {created['createIntegration']['issuedToken']}"})
        workflow("seed-lora-uplink", 200 <= status < 300, f"HTTP {status}")
    idem("outbound-connectors", tenant(), "mutation($r:ConnectorCreateRequest!){createConnector(request:$r){token}}",
         {"r": {"token": CONNECTOR, "type": "lorawan_downlink", "secret": "tokceil-not-a-key",
                "config": json.dumps({"networkServer": "chirpstack_v4", "baseUrl": f"{SINK}/ns",
                                      "integration": INTEGRATION})}})
    try:
        gql("outbound-connectors", tenant(), "mutation($t:String!){publishConnector(token:$t){__typename}}",
            {"t": CONNECTOR})
    except GqlError as exc:
        if not exc.connector_unchanged:
            raise
    workflow("seed-lora", True)


# ---------------------------------------------------------------- drive

def step(name, fn):
    """Each driver is isolated in time so a sampler boundary falls between them."""
    try:
        fn()
    except (GqlError, OSError, KeyError, TypeError, ValueError) as exc:
        workflow(name, False, f"{type(exc).__name__}: {exc}")
    time.sleep(5)


def command_pull(host=None):
    path = f"/{INSTANCE}/{TENANT}/devices/tc-pull/commands?wait=0"
    target = f"http://{host}:8081{path}" if host else url("event-sources", path, 8081)
    status, _ = get(target, {"Authorization": f"Bearer {credential('tc-pull')}"})
    workflow("es-command-pull", status in (200, 204), f"HTTP {status}")


def drive(suffix, threshold):
    def claims_readiness():
        try:
            data = gql("user-management", admin(),
                       "query($t:String!){tenantControlAdmissionReadiness(tenant:$t){tenant effectiveMode}}",
                       {"t": TENANT}, "/admin/graphql")
        except GqlError as exc:
            if exc.claims_readiness_unsupported:
                say("SKIP tenant-claims-readiness: the baseline identity predates the query")
                return
            raise
        evidence = data["tenantControlAdmissionReadiness"]
        workflow("tenant-claims-readiness", evidence == {"tenant": TENANT, "effectiveMode": "SHADOW"})
    step("tenant-claims-readiness", claims_readiness)

    # device-management {device:read} + {tenant:read}: publish a changed rule (the validator and
    # the rules / calculated-metric ceilings). A new threshold per leg makes the draft differ.
    def publish():
        # The draft must differ from the published version. A leg's threshold comes from the
        # clock, so an unlucky repeat of the last one is moved by half a degree and tried again.
        for value in (threshold, threshold + 0.5):
            dm("mutation($t:String!,$r:DetectionRuleUpdateRequest!){updateDetectionRule(token:$t,request:$r){token}}",
               {"t": RULE, "r": {"definition": rule_definition(value)}})
            try:
                version = dm("mutation($t:String!,$l:String){publishDeviceProfile(token:$t,label:$l){version}}",
                             {"t": PROFILE, "l": suffix})
            except GqlError as exc:
                last = exc
                continue
            workflow("dm-publish-rule", True, f"version {version['publishDeviceProfile']['version']} at {value}")
            return
        raise last
    step("dm-publish-rule", publish)

    # event-sources {device:read}, {tenant:read}; event-processing {command:write}, {tenant:read};
    # outbound-connectors {tenant:read}; notification-management {tenant:read} then {alarm:read}.
    sensor = f"tc-s-{suffix}"

    def measurement():
        make_device(sensor, SENSOR_TYPE)
        time.sleep(3)
        status = post_measurement(sensor, threshold + 20)
        workflow("es-events-post", 200 <= status < 300, f"HTTP {status}")
    step("es-events-post", measurement)

    # event-sources {command:claim,device:read}: the HTTP command pull, as a device.
    step("es-command-pull", command_pull)

    # event-sources {command:wake}: a broker-asserted CONNECT.
    step("es-mqtt-connect", lambda: workflow("es-mqtt-connect", mqtt_connect_hold("tc-wake") == "accepted"))

    # command-delivery {device:read} (enqueue gate), {tenant:read} (held ceiling, lifecycle gate),
    # {state:read} (presence read on dispatch).
    def command():
        result = gql("command-delivery", tenant(),
                     "mutation($r:CommandCreateRequest!){createCommand(request:$r){command{token status} rejection{code reason}}}",
                     {"r": {"token": f"tc-cmd-{suffix}", "deviceToken": "tc-cmd", "name": "ping", "payload": "{}"}})
        made = result["createCommand"]
        workflow("cd-create-command", made["command"] is not None, made["rejection"] or made["command"]["status"])
    step("cd-create-command", command)

    # command-delivery {device:read,location:installed:read}: per-device SOLAR planning.
    def campaign():
        result = gql("command-delivery", tenant(),
                     "mutation($r:CampaignCreateRequest!){createCampaign(request:$r){campaign{token} rejection{code reason}}}",
                     {"r": {"token": f"tc-camp-{suffix}", "groupToken": GROUP,
                            "trigger": json.dumps({"kind": "SOLAR", "zone": "Europe/Berlin", "event": "SUNSET",
                                                   "offsetMinutes": 0}),
                            "steps": [{"type": "COMMAND", "name": "ping"}]}})
        made = result["createCampaign"]
        workflow("cd-solar-campaign", made["campaign"] is not None, made["rejection"] or "")
    step("cd-solar-campaign", campaign)

    # outbound-connectors {device:read}, {command:claim}: a LoRaWAN downlink.
    def downlink():
        result = gql("command-delivery", tenant(),
                     "mutation($r:CommandCreateRequest!){createCommand(request:$r){command{token status} rejection{code reason}}}",
                     {"r": {"token": f"tc-dl-{suffix}", "deviceToken": "tc-lora", "name": "dl",
                            "payload": json.dumps({"fPort": 10, "hex": "01"})}})
        made = result["createCommand"]
        workflow("oc-lora-downlink", made["command"] is not None, made["rejection"] or made["command"]["status"])
    step("oc-lora-downlink", downlink)

    # dashboard-management {tenant:read} (write gate) and {device:read} (share checker).
    def dashboard():
        board = f"tc-dash-{suffix}"
        gql("dashboard-management", tenant(),
            "mutation($r:DashboardCreateRequest!){createDashboard(request:$r){token}}",
            {"r": {"token": board, "definition": "{}"}})
        shared = gql("dashboard-management", tenant(),
                     "mutation($t:String!,$c:String!){shareDashboard(token:$t,anchors:[{kind:CUSTOMER,token:$c}]){token}}",
                     {"t": board, "c": CUSTOMER})
        workflow("dash-create-share", shared["shareDashboard"]["token"] == board)
    step("dash-create-share", dashboard)

    # dashboard-management {member:verify} and {share-link:read}: the public share-link path,
    # wired only when the instance names the rig tenant in shareLinks.tenants (the rig's values
    # do). Issuing a link asks user-management for the member's standing ({member:verify}) and
    # device-management whether the customer owns the board's device ({share-link:read}); reading
    # it through the public endpoint asks device-management again. A credential that names no
    # link is refused before any peer call, so it shows the endpoint tells the two apart; it
    # mints nothing. The credential is never printed.
    def shared_board():
        board = f"tc-link-{suffix}"
        gql("dashboard-management", tenant(),
            "mutation($r:DashboardCreateRequest!){createDashboard(request:$r){token}}",
            {"r": {"token": board, "definition": share_board()}})
        version = gql("dashboard-management", tenant(),
                      "mutation($t:String!){publishDashboard(token:$t){version{version}}}",
                      {"t": board})["publishDashboard"]["version"]["version"]
        gql("dashboard-management", tenant(),
            "mutation($t:String!,$c:String!){shareDashboard(token:$t,anchors:[{kind:CUSTOMER,token:$c}]){token}}",
            {"t": board, "c": CUSTOMER})
        return board, version

    def issue_link(board, version):
        return gql("dashboard-management", tenant(),
                   "mutation($i:DashboardShareLinkInput!){createDashboardShareLink(input:$i){link{id} credential}}",
                   {"i": {"dashboardToken": board, "customerToken": CUSTOMER, "version": version,
                          "expiresInSeconds": 3600}})["createDashboardShareLink"]

    def share_link():
        issued = issue_link(*shared_board())
        cred = issued["credential"]
        workflow("dash-share-link-issue", cred.startswith("dcsl1_") and bool(issued["link"]["id"]))
        status, raw = post(url("dashboard-management", "/public/graphql"), b'{"id":"sharedDashboard"}',
                           {"Authorization": f"Bearer {cred}"})
        series = 0
        if status == 200:
            series = len(json.loads(raw)["data"]["sharedDashboard"]["series"])
        workflow("dash-share-link-read", status == 200 and series == 1, f"HTTP {status}, {series} series")
        unknown = "dcsl1_" + base64.urlsafe_b64encode(os.urandom(32)).decode().rstrip("=")
        status, _ = post(url("dashboard-management", "/public/graphql"), b'{"id":"sharedDashboard"}',
                         {"Authorization": f"Bearer {unknown}"})
        workflow("dash-share-link-refused", status == 404, f"HTTP {status} for a credential that names no link")
    # Skew K2: the baseline identity has no share issuer, so issuing must be refused. That the
    # refusal wrote no row is checked by share_rows once the identity runs HEAD again (listing
    # asks the same issuer). The credential, if one is wrongly returned, is never printed.
    def share_link_refused():
        board, version = shared_board()
        try:
            issued = issue_link(board, version)
            detail = f"issued link {issued['link']['id']}"
        except GqlError as exc:
            issued, detail = None, f"refused: {exc}"
        workflow("dash-share-link-identity-refused", issued is None, detail)

    if SHARE_LINKS == "0":
        say("SKIP dash-share-link: this leg's dashboard-management runs a baseline without share links")
    elif SHARE_LINKS == "refused":
        step("dash-share-link-identity-refused", share_link_refused)
    else:
        step("dash-share-link", share_link)

    # update-management {tenant:read} (write gate) and {device:read} (profile checker).
    def artifact():
        made = gql("update-management", tenant(),
                   "mutation($r:ArtifactCreateRequest!){createArtifact(request:$r){token state}}",
                   {"r": {"token": f"tc-art-{suffix}", "kind": "FIRMWARE", "name": "tokceil", "version": suffix,
                          "component": "firmware", "sizeBytes": "1",
                          "digest": "sha256:" + hashlib.sha256(suffix.encode()).hexdigest(),
                          "compatibleProfiles": [PROFILE]}})
        workflow("um-create-artifact", made["createArtifact"]["token"] == f"tc-art-{suffix}",
                 made["createArtifact"]["state"])
    step("um-create-artifact", artifact)

    # event-processing {device:read}: previewRule with a formula that reads a device constant.
    def preview():
        end = time.time() - 60
        result = gql("event-processing", tenant(),
                     "query($i:PreviewRuleInput!){previewRule(input:$i){__typename}}",
                     {"i": {"profileToken": PROFILE, "ruleDefinition": rule_definition(threshold),
                            "start": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(end - 3600)),
                            "end": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(end)),
                            "draftMetrics": [{"metricKey": "temperature", "dataType": "DOUBLE"},
                                             {"metricKey": "adjusted", "dataType": "DOUBLE",
                                              "expression": "temperature * device.factor"}]}})
        workflow("ep-preview-constants", bool(result["previewRule"]))
    step("ep-preview-constants", preview)

    # ai-inference {tenant:read} and event-processing {ai:infer}. Correlate each refusal
    # with a POST received by the sink, including when the API hides the provider error.
    def infer():
        refused = 0
        for area, query, variables in (
                ("ai-inference", "mutation($p:String!){inferRuleCandidate(request:{prompt:$p}){candidate}}",
                 {"p": "alarm when temperature exceeds 80"}),
                ("event-processing",
                 "mutation($i:DraftRuleFromTextInput!){draftDetectionRuleFromText(input:$i){ok}}",
                 {"i": {"text": "alarm when temperature exceeds 80", "profileToken": PROFILE}})):
            receipt = uuid.uuid4().hex
            marker = f" [tokceil-receipt:{receipt}]"
            if area == "ai-inference":
                variables["p"] += marker
            else:
                variables["i"]["text"] += marker
            try:
                data = gql(area, tenant(), query, variables)
                rejected = data.get("draftDetectionRuleFromText", {}).get("ok") is False
            except GqlError:
                rejected = True
            status, _ = get(f"{SINK}/ai-receipt/{receipt}")
            refused += rejected and status == 200
        workflow("ai-infer-refused", refused == 2, f"{refused}/2 provider refusals")
    step("ai-infer-refused", infer)

    # event-management {tenant:read}: a live measurement subscription. Its admission reads the
    # tenant tier's subscription allowance. A reading below the rule's threshold raises nothing.
    def stream():
        listener = f"tc-sub-{suffix}"
        make_device(listener, SENSOR_TYPE)
        time.sleep(3)
        outcome = measurement_stream(listener, threshold - 20)
        workflow("em-measurement-stream", outcome == "received", outcome)
    step("em-measurement-stream", stream)

    # event-management {usage:read}: an operator reads the tenant's daily usage. Asking for the two figures
    # other services seal pulls them from device-management and command-delivery on each read.
    def usage():
        day = time.strftime("%Y-%m-%d", time.gmtime(time.time() - 86400))
        rows = gql("event-management", admin(),
                   "query($t:String!,$d:String!){tenantEventUsage(tenant:$t,from:$d,to:$d)"
                   "{tenant day registeredDevices commandsAccepted}}",
                   {"t": TENANT, "d": day}, "/admin/graphql")["tenantEventUsage"]
        workflow("em-tenant-usage", [(row["tenant"], row["day"]) for row in rows] == [(TENANT, day)], f"{len(rows)} day(s)")
    step("em-tenant-usage", usage)

    # event-management {device:read}: a deleted device feeds the anchor sweep's holder repair.
    def delete():
        victim = f"tc-x-{suffix}"
        make_device(victim, PLAIN_TYPE)
        deleted = dm("mutation($t:String!){deleteDevice(token:$t)}", {"t": victim})
        workflow("em-delete-device", deleted["deleteDevice"] is True)
    step("em-delete-device", delete)


def share_rows(suffix):
    """No share-link row exists for the board a refused leg tried to issue a link to."""
    board = f"tc-link-{suffix}"
    links = gql("dashboard-management", tenant(),
                "query($t:String!){dashboardShareLinks(token:$t){id}}", {"t": board})["dashboardShareLinks"]
    workflow("dash-share-link-no-row", links == [], f"{len(links)} share-link row(s) on {board}")


def main():
    phase = sys.argv[1]
    if phase == "seed":
        seed()
    elif phase == "drive":
        # A per-leg threshold from the clock: legs at least a minute apart publish different drafts.
        drive(sys.argv[2], 60 + int(time.time() // 60) % 30)
    elif phase == "overlap":
        step("es-command-pull", lambda: command_pull(sys.argv[2]))
    elif phase == "share-rows":
        step("dash-share-link-no-row", lambda: share_rows(sys.argv[2]))
    else:
        raise SystemExit("usage: drivers.py seed | drive SUFFIX | overlap POD_IP | share-rows SUFFIX")
    say(f"DRIVERS {phase} {'FAIL ' + ','.join(failures) if failures else 'OK'}")
    return 1 if failures else 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except GqlError as exc:
        say(f"DRIVERS ERROR {exc}")
        raise SystemExit(1)
