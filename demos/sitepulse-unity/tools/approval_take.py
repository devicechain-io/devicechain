#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""
The approval half of a Sitepulse take for Act 2 of the v2 film: Truck 3's move to the yard is PROPOSED by an agent and APPROVED by a person,
instead of being sent straight by an operator (video_take.py). It runs beside the player (-sitepulse-video-run), which drives the fleet,
the low-fuel cycle on SP-HL-0006 and the puncture on SP-HL-0003, and then waits for a goto-area sp-zone-yard to SP-HL-0003. Whoever sends
that command is not the player's business; here it is the platform, once a supervisor has approved the agent's proposal.

    approval_take.py setup    --runner http://127.0.0.1:8090 --secrets <file>     once per instance, after `dcctl sim create`
    approval_take.py operator --runner http://127.0.0.1:8090 --secrets <file> --log <player log> --out <take out> [--approve-after 8]
    approval_take.py finalize --out <take out> --recording <run dir>             writes <run dir>/proposals.ndjson

setup (needs agent actions on for the instance: user-management agentActuation.enabled) creates, in the sim's tenant:
  - a person, the shift supervisor, a tenant-admin member with an authenticator enrolled (the TOTP secret is kept in --secrets only);
  - a role `dispatch-agent` (device:read, command:read, command:write) and an AGENT service account holding it, so its tokens carry
    command:propose and never command:write;
  - the tenant's agent policy: actuation on, that account's client id allowed, goto-area proposable, tenant-admin the approver role,
    one approval. Publishing it is a loosening, so the supervisor's fresh second factor is what publishes it.

operator, when the player's log says it is time, and (unless --no-hold) once Truck 3 has dumped its load at the crusher, so it never drives
to the yard loaded: the agent asks for goto-area sp-zone-yard on SP-HL-0003 (proposeCommand), the proposal
waits, the supervisor signs in with password and authenticator code and approves the digest the platform shows (approveAgentProposal),
the platform queues the command, and the truck drives to the yard. Every state change of the proposal is read back from the platform's own
agentProposal record and appended to <out>/proposals.raw.ndjson with the time it was seen; finalize puts those lines on the recording's
clock (the offset is read from observed.ndjson) so a shot file can tie a caption to them ({"kind":"proposal",...}).

Secrets: the supervisor's password and authenticator secret and the agent's client secret live in --secrets (a file outside the repository)
and in this process; they are never printed (redact() and the explicit scrub below).

--console-approve: the supervisor approves in the console instead (console_approve.py, run with the recorder's venv python given by
--console-python), and the click is recorded for the film; if the console fails before the click, the API approval below is the fallback.
"""

import argparse
import base64
import datetime
import hashlib
import hmac
import json
import os
import secrets as rnd
import struct
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

import phase_a_check as c
import video_take as v

TENANT = "sim-sitepulse"
SUPERVISOR = "shift.supervisor@sitepulse.example"
AGENT_ACCOUNT = "site-dispatch"
AGENT_ROLE = "dispatch-agent"
APPROVER_ROLE = "tenant-admin"
NAMESPACE = "dci-sitepulse"
SUPERUSER = "superuser@devicechain.local"
RATIONALE = "Truck 3 has a rear tyre below 600 kPa. Moving it to the equipment yard for a tyre change."


# ---------------------------------------------------------------------------------------------- pure helpers

LOADED_T = 5.0  # a hauler carrying more than this many tonnes is loaded
JUST_DUMPED_S = 45.0  # a dump this recent still counts: the truck is on its way back from the crusher


def dumped(samples, now_ms):
    """True when the newest payload_t sample is empty AND the truck emptied (a loaded sample, then an empty one) within JUST_DUMPED_S of
    now_ms: it has just dumped at the crusher. samples: (occurred ms, tonnes), any order."""
    rows = sorted(samples)
    if not rows or rows[-1][1] > LOADED_T:
        return False
    for i in range(len(rows) - 1, 0, -1):
        if rows[i - 1][1] > LOADED_T >= rows[i][1]:
            return now_ms - rows[i][0] <= JUST_DUMPED_S * 1000
    return False


def totp(secret_b32, at=None, step=30, digits=6):
    """RFC 6238 TOTP (SHA-1), the code an authenticator app shows for <secret_b32> at time <at>."""
    key = base64.b32decode(secret_b32.upper() + "=" * (-len(secret_b32) % 8))
    counter = int((time.time() if at is None else at) // step)
    mac = hmac.new(key, struct.pack(">Q", counter), hashlib.sha1).digest()
    o = mac[-1] & 0x0F
    return str((struct.unpack(">I", mac[o:o + 4])[0] & 0x7FFFFFFF) % 10 ** digits).zfill(digits)


def policy_document(client_id):
    return {
        "version": "v1alpha1",
        "actuation": "enabled",
        "clients": [client_id],
        "approvers": {"roles": [APPROVER_ROLE], "stepUpMaxAge": "15m"},
        "tools": {"commands": {"commands": [v.COMMAND]}},
    }


def proposal_line(p, seen_utc, device_token):
    """One proposals.raw.ndjson line from the platform's agentProposal record, seen at <seen_utc>."""
    approvals = p.get("approvals") or []
    if p["state"] == "PROPOSED":
        at = p["createdAt"]
    elif approvals:
        at = max(a["approvedAt"] for a in approvals)
    else:
        at = p.get("decidedAt") or p["createdAt"]
    return {"utc": seen_utc, "k": "proposal", "dev": device_token, "n": p["command"], "state": p["state"], "token": p["token"],
            "approvals": len(approvals), "at": at, "command": p.get("resultRef")}


def parse_utc(s):
    s = s.strip().replace("Z", "+00:00")
    if "." in s:
        head, rest = s.split(".", 1)
        frac, tz = (rest[:-6], rest[-6:]) if rest[-6] in "+-" else (rest, "")
        s = head + "." + (frac + "000000")[:6] + tz
    return datetime.datetime.fromisoformat(s)


def clock_offset(observed_path):
    """Median of (utc - t) over observed.ndjson: the recording's own t for any UTC instant is utc - offset."""
    diffs = []
    with open(observed_path, encoding="utf-8") as f:
        for i, line in enumerate(f):
            if i > 4000:
                break
            try:
                d = json.loads(line)
            except ValueError:
                continue
            diffs.append(parse_utc(d["utc"]).timestamp() - d["t"])
    if not diffs:
        raise SystemExit("observed.ndjson holds no line to read the clock from")
    diffs.sort()
    return diffs[len(diffs) // 2]


# ---------------------------------------------------------------------------------------------- HTTP

class Api:
    def __init__(self, origin, scrub=()):
        self.origin = origin.rstrip("/")
        self.scrub = [s for s in scrub if s]

    def clean(self, text):
        text = c.redact(str(text))
        for s in self.scrub:
            text = text.replace(s, "<secret>")
        return text

    def gql(self, path, query, variables=None, bearer=None, allow_errors=False):
        headers = {"Content-Type": "application/json"}
        if bearer:
            headers["Authorization"] = "Bearer " + bearer
        req = urllib.request.Request(self.origin + path, json.dumps({"query": query, "variables": variables or {}}).encode(), headers)
        try:
            r = json.load(urllib.request.urlopen(req, timeout=60))
        except urllib.error.HTTPError as e:
            raise c.PlatformError(f"{path}: HTTP {e.code} " + self.clean(e.read()[:300]))
        if r.get("errors") and not allow_errors:
            raise c.PlatformError(f"{path}: " + self.clean(json.dumps(r["errors"])[:500]))
        return r if allow_errors else r["data"]

    def token(self, client_id, client_secret, scope):
        body = urllib.parse.urlencode({"grant_type": "client_credentials", "client_id": client_id, "client_secret": client_secret,
                                       "scope": scope}).encode()
        req = urllib.request.Request(self.origin + "/api/user-management/oauth/token", body,
                                     {"Content-Type": "application/x-www-form-urlencoded"})
        try:
            return json.load(urllib.request.urlopen(req, timeout=30))["access_token"]
        except urllib.error.HTTPError as e:
            raise c.PlatformError("token endpoint: HTTP %d %s" % (e.code, self.clean(e.read()[:300])))


UM = "/api/user-management/graphql"
UM_ADMIN = "/api/user-management/admin/graphql"
CD = "/api/command-delivery/graphql"

PROPOSAL_FIELDS = "token state digest command deviceToken createdAt decidedAt decidedBy resultRef requiredApprovals reasons approvals{principal approvedAt}"


def sign_in(api, email, password, secret_b32):
    """A person's tenant session: password, then the authenticator code when the account asks for one. Returns the AuthToken fields."""
    r = api.gql(UM, "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}", {"e": email, "p": password}, allow_errors=True)
    if r.get("errors"):
        ext = (r["errors"][0].get("extensions") or {})
        if ext.get("code") != "MFA_CHALLENGE":
            raise c.PlatformError("login: " + api.clean(json.dumps(r["errors"])[:300]))
        ident = api.gql(UM, "mutation($c:String!,$k:String!){verifyMfa(challenge:$c,code:$k){identityToken}}",
                        {"c": ext["challenge"], "k": totp(secret_b32)})["verifyMfa"]["identityToken"]
    else:
        ident = r["data"]["login"]["identityToken"]
    return api.gql(UM, "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken refreshToken}}",
                   {"i": ident, "t": TENANT})["selectTenant"]


def superuser_password():
    out = subprocess.run(["kubectl", "--context", "kind-sitepulse", "-n", NAMESPACE, "get", "secret", f"{NAMESPACE}-superuser",
                          "-o", "jsonpath={.data.password}"], capture_output=True, text=True, check=True).stdout
    return base64.b64decode(out).decode()


# ---------------------------------------------------------------------------------------------- setup

def setup(args):
    origin = c.Platform(args.runner)._origin
    if os.path.exists(args.secrets):
        s = json.load(open(args.secrets, encoding="utf-8"))
    else:
        s = {"supervisorPassword": "Sp-" + rnd.token_urlsafe(18)}
    api = Api(origin, [s.get("supervisorPassword"), s.get("totpSecret"), s.get("agentSecret")])

    def save():
        with open(args.secrets, "w", encoding="utf-8") as f:
            json.dump(s, f, indent=1)

    save()
    # 1. the supervisor: an identity, a tenant-admin membership, an authenticator
    if not s.get("totpSecret"):
        su = superuser_password()
        api.scrub.append(su)
        ident = api.gql(UM, "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}", {"e": SUPERUSER, "p": su})["login"]["identityToken"]
        r = api.gql(UM_ADMIN, "mutation($r:AdminIdentityCreateRequest!){createIdentity(request:$r){email}}",
                    {"r": {"email": SUPERVISOR, "password": s["supervisorPassword"], "firstName": "Shift", "lastName": "Supervisor",
                           "enabled": True, "systemRoles": []}}, bearer=ident, allow_errors=True)
        if r.get("errors") and "CONFLICT" not in json.dumps(r["errors"]) and "exist" not in json.dumps(r["errors"]):
            raise c.PlatformError("createIdentity: " + api.clean(json.dumps(r["errors"])[:300]))
        r = api.gql(UM_ADMIN, "mutation($e:String!,$t:String!,$r:[String!]!){addMembership(email:$e,tenant:$t,roleTokens:$r){email}}",
                    {"e": SUPERVISOR, "t": TENANT, "r": [APPROVER_ROLE]}, bearer=ident, allow_errors=True)
        if r.get("errors") and "CONFLICT" not in json.dumps(r["errors"]):
            raise c.PlatformError("addMembership: " + api.clean(json.dumps(r["errors"])[:300]))
        c.say("supervisor: identity and tenant-admin membership in " + TENANT)
        ident = api.gql(UM, "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
                        {"e": SUPERVISOR, "p": s["supervisorPassword"]})["login"]["identityToken"]
        en = api.gql(UM, "mutation($i:String!,$p:String!){beginTotpEnrollment(identityToken:$i,password:$p){secret}}",
                     {"i": ident, "p": s["supervisorPassword"]})["beginTotpEnrollment"]
        s["totpSecret"] = en["secret"]
        api.scrub.append(en["secret"])
        save()
        api.gql(UM, "mutation($i:String!,$p:String!,$k:String!){confirmTotpEnrollment(identityToken:$i,password:$p,code:$k){codes}}",
                {"i": ident, "p": s["supervisorPassword"], "k": totp(s["totpSecret"])})
        c.say("supervisor: authenticator enrolled")
        time.sleep(31)  # the next sign-in needs the next code: a code is accepted once
    # 2. a session with a fresh second factor, which publishing a loosening needs
    sess = sign_in(api, SUPERVISOR, s["supervisorPassword"], s["totpSecret"])
    tok = sess["accessToken"]
    # 3. the agent's role and account
    r = api.gql(UM, "mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}",
                {"r": {"token": AGENT_ROLE, "name": "Dispatch agent", "description": "Reads the fleet and asks for commands; a person approves them.",
                       "authorities": ["device:read", "command:read", "command:write"]}}, bearer=tok, allow_errors=True)
    if r.get("errors") and "CONFLICT" not in json.dumps(r["errors"]):
        raise c.PlatformError("createTenantRole: " + api.clean(json.dumps(r["errors"])[:300]))
    if not s.get("agentSecret"):
        cr = api.gql(UM, "mutation($r:ServiceAccountCreateRequest!){createServiceAccount(request:$r){clientId clientSecret tokenEndpoint}}",
                     {"r": {"token": AGENT_ACCOUNT, "name": "Site dispatch assistant", "description": "An AI assistant that proposes moves for people to approve.",
                            "roleTokens": [AGENT_ROLE], "agent": True}}, bearer=tok)["createServiceAccount"]
        s["agentClientId"], s["agentSecret"] = cr["clientId"], cr["clientSecret"]
        api.scrub.append(cr["clientSecret"])
        save()
        c.say(f"agent account {AGENT_ACCOUNT}: client {cr['clientId']}, token endpoint {cr['tokenEndpoint']}")
    # 4. the policy
    doc = json.dumps(policy_document(s["agentClientId"]))
    api.gql(UM, "mutation($d:String!){saveAgentPolicyDraft(document:$d){__typename}}", {"d": doc}, bearer=tok)
    r = api.gql(UM, "mutation{publishAgentPolicy{__typename}}", bearer=tok, allow_errors=True)
    if r.get("errors"):
        if "STEP_UP_REQUIRED" not in json.dumps(r["errors"]):
            raise c.PlatformError("publishAgentPolicy: " + api.clean(json.dumps(r["errors"])[:300]))
        time.sleep(31)
        sess = api.gql(UM, "mutation($r:String!,$k:String!){stepUp(refreshToken:$r,code:$k){accessToken refreshToken}}",
                       {"r": sess["refreshToken"], "k": totp(s["totpSecret"])}, bearer=tok)["stepUp"]
        tok = sess["accessToken"]
        api.gql(UM, "mutation{publishAgentPolicy{__typename}}", bearer=tok)
    c.say("agent policy published: actuation on, goto-area proposable, one tenant-admin approval")
    # 5. the agent can mint a proposal token, and a dry run passes
    atok = api.token(s["agentClientId"], s["agentSecret"], "read-only act:commands")
    dev = c.Platform(args.runner).device_tokens([v.DEVICE])[v.DEVICE]
    out = api.gql(CD, "mutation($i:AgentCommandProposalInput!){proposeCommand(input:$i){status verdict requiredApprovals reasons}}",
                  {"i": {"deviceToken": dev, "name": v.COMMAND, "payload": json.dumps(v.operator_payload()), "requestId": "setup-dry-" + rnd.token_hex(4),
                         "rationale": RATIONALE, "dryRun": True}}, bearer=atok)["proposeCommand"]
    c.say("dry run: " + json.dumps(out))
    return 0


# ---------------------------------------------------------------------------------------------- operator

def operator(args):
    s = json.load(open(args.secrets, encoding="utf-8"))
    platform = c.Platform(args.runner)
    api = Api(platform._origin, [s["supervisorPassword"], s["totpSecret"], s["agentSecret"]])
    raw = os.path.join(args.out, "proposals.raw.ndjson")
    if not args.now:
        c.say("waiting for the player's log to say it is time for the move to the yard")
        if not v.wait_for_operator_step(args.log, args.wait_timeout):
            c.say("the player never said it was time: nothing was proposed")
            return 1
    dev = platform.device_tokens([v.DEVICE])[v.DEVICE]
    def payload_rows():
        now = datetime.datetime.now(datetime.timezone.utc)
        since = (now - datetime.timedelta(minutes=6)).isoformat().replace("+00:00", "Z")
        return now, sorted((c.to_ms(c.parse_time(e["occurredTime"])), float(e["value"])) for e in platform.events("measurement", dev, since)
                           if e["name"] == "payload_t")

    if not args.no_hold:
        c.say("waiting for Truck 3 to dump its load at the crusher")
        end = time.time() + args.hold_timeout
        while True:
            now, rows = payload_rows()
            if dumped(rows, c.to_ms(now)):
                c.say("Truck 3 has dumped: proposing the move")
                break
            if time.time() > end:
                c.say("Truck 3 did not dump in time: proposing anyway")
                break
            time.sleep(3)
    seen = {}

    def record(p):
        key = (p["state"], len(p.get("approvals") or []), p.get("resultRef"))
        if key in seen:
            return
        seen[key] = True
        line = proposal_line(p, datetime.datetime.now(datetime.timezone.utc).isoformat(), dev)
        with open(raw, "a", encoding="utf-8") as f:
            f.write(json.dumps(line) + "\n")
        c.say(f"proposal {p['token']}: {p['state']} ({len(p.get('approvals') or [])} approval(s))" + (f", command {p['resultRef']}" if p.get("resultRef") else ""))

    atok = api.token(s["agentClientId"], s["agentSecret"], "read-only act:commands")
    out = api.gql(CD, "mutation($i:AgentCommandProposalInput!){proposeCommand(input:$i){status verdict requiredApprovals reasons digest proposal{%s}}}" % PROPOSAL_FIELDS,
                  {"i": {"deviceToken": dev, "name": v.COMMAND, "payload": json.dumps(v.operator_payload()), "requestId": "take-" + rnd.token_hex(6),
                         "rationale": RATIONALE}}, bearer=atok)["proposeCommand"]
    if not out.get("proposal") or out["proposal"]["state"] != "PROPOSED":
        print("FAIL the platform did not store a waiting proposal: " + json.dumps({k: out.get(k) for k in ("status", "verdict", "reasons")}))
        return 1
    p = out["proposal"]
    record(p)
    state = {"tok": None}

    def read():
        sess_tok = state["tok"] or atok
        return api.gql(CD, "query($t:String!){agentProposal(token:$t){%s}}" % PROPOSAL_FIELDS, {"t": p["token"]}, bearer=sess_tok)["agentProposal"]

    # the proposal waits: nothing moves until a person says yes
    end = time.time() + args.approve_after
    while time.time() < end:
        time.sleep(2)
        record(read())
    # the supervisor signs in (password + authenticator code) and approves the digest the platform shows
    if args.console_approve:
        # the console signs the supervisor in itself; an API sign-in first would spend this step's code and the console's would be refused
        rc = subprocess.run([args.console_python, os.path.join(os.path.dirname(os.path.abspath(__file__)), "console_approve.py"),
                             "--secrets", args.secrets, "--token", p["token"], "--out", args.out], capture_output=True, text=True)
        c.say("console: " + api.clean((rc.stdout + rc.stderr).strip().splitlines()[-1] if (rc.stdout + rc.stderr).strip() else f"exit {rc.returncode}"))
        if rc.returncode == 4:
            print("FAIL the console clicked Approve but did not show it approved")
    cur = read()
    if cur["state"] != "PROPOSED":
        record(cur)  # the console approved it
    else:
        if args.console_approve:
            # the console may have just spent this step's code: sign in on the next one
            time.sleep(30 - time.time() % 30 + 0.5)
        sess = sign_in(api, SUPERVISOR, s["supervisorPassword"], s["totpSecret"])
        state["tok"] = sess["accessToken"]
        approve = "mutation($t:String!,$d:String!){approveAgentProposal(token:$t,digest:$d){%s}}" % PROPOSAL_FIELDS
        r = api.gql(CD, approve, {"t": cur["token"], "d": cur["digest"]}, bearer=state["tok"], allow_errors=True)
        if r.get("errors"):
            if "STEP_UP_REQUIRED" not in json.dumps(r["errors"]):
                print("FAIL approve: " + api.clean(json.dumps(r["errors"])[:400]))
                return 1
            time.sleep(31)
            sess = api.gql(UM, "mutation($r:String!,$k:String!){stepUp(refreshToken:$r,code:$k){accessToken refreshToken}}",
                           {"r": sess["refreshToken"], "k": totp(s["totpSecret"])}, bearer=state["tok"])["stepUp"]
            state["tok"] = sess["accessToken"]
            r = {"data": api.gql(CD, approve, {"t": cur["token"], "d": cur["digest"]}, bearer=state["tok"])}
        record(r["data"]["approveAgentProposal"])
    # the point of the hold: Truck 3 is still empty when the move is approved, so it never drives to the yard loaded
    _, rows = payload_rows()
    empty_at_approval = bool(rows) and rows[-1][1] <= LOADED_T
    c.say(f"Truck 3 carries {rows[-1][1]:.1f} t as the move is approved" if rows else "no payload reading for Truck 3 at the approval")
    if not args.no_hold and not empty_at_approval:
        print("FAIL Truck 3 was loaded again before the move was approved")
    # follow it to the end: the queued command and the device's answer
    end = time.time() + args.finish_timeout
    cmd_status = None
    while time.time() < end:
        cur = read()
        record(cur)
        if cur["state"] not in ("PROPOSED", "EXECUTED"):
            print(f"FAIL the proposal ended {cur['state']}: {cur.get('reasons')}")
            return 1
        if cur.get("resultRef"):
            cmd_status = (platform.commands_by_token([cur["resultRef"]]).get(cur["resultRef"]) or {}).get("status", cmd_status)
            if cmd_status in v.TERMINAL:
                break
        time.sleep(2)
    verdict = "PASS" if cmd_status == "SUCCESSFUL" else "FAIL"
    print(f"{verdict} the approved command ended {cmd_status}")
    return 0 if verdict == "PASS" and (args.no_hold or empty_at_approval) else 1


# ---------------------------------------------------------------------------------------------- finalize

def finalize(args):
    raw = os.path.join(args.out, "proposals.raw.ndjson")
    off = clock_offset(os.path.join(args.recording, "observed.ndjson"))
    lines = []
    for line in open(raw, encoding="utf-8"):
        d = json.loads(line)
        d["t"] = round(parse_utc(d["utc"]).timestamp() - off, 3)
        lines.append(d)
    lines.sort(key=lambda d: d["t"])
    with open(os.path.join(args.recording, "proposals.ndjson"), "w", encoding="utf-8", newline="\n") as f:
        for d in lines:
            f.write(json.dumps({"t": d["t"], "utc": d["utc"], "k": "proposal", "dev": d["dev"], "n": d["n"], "state": d["state"], "token": d["token"],
                                "approvals": d["approvals"], "at": d["at"], "command": d["command"]}) + "\n")
    print(f"wrote {len(lines)} line(s) to proposals.ndjson (recording clock offset {off:.3f} s)")
    return 0


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("mode", choices=["setup", "operator", "finalize"])
    p.add_argument("--runner", default="http://127.0.0.1:8090")
    p.add_argument("--secrets", help="the take's secrets file (outside the repository)")
    p.add_argument("--log", help="the player's log file, which says when it is time")
    p.add_argument("--now", action="store_true")
    p.add_argument("--out", help="the take's out directory")
    p.add_argument("--recording", help="finalize: the run directory")
    p.add_argument("--wait-timeout", type=float, default=2700)
    p.add_argument("--approve-after", type=float, default=8, help="seconds the proposal waits before the supervisor approves it")
    p.add_argument("--finish-timeout", type=float, default=600)
    p.add_argument("--no-hold", action="store_true", help="propose at once, loaded or not")
    p.add_argument("--hold-timeout", type=float, default=330, help="the longest the proposal waits for Truck 3 to dump")
    p.add_argument("--console-approve", action="store_true", help="approve in the console and record the click")
    p.add_argument("--console-python", default=sys.executable, help="the python that has Playwright (the recorder's venv)")
    a = p.parse_args(argv)
    try:
        return {"setup": setup, "operator": operator, "finalize": finalize}[a.mode](a)
    except c.PlatformError as e:
        print("FAIL the platform did not answer as expected: " + str(e))
        return 1


if __name__ == "__main__":
    sys.exit(main())
