#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""The building part of hack/dr-rig.sh: two published versions, each with its own floor picture.

  seed      publish the building through the API and record what it serves
  judge     read it again and compare; --expect-red names the judgements that must fail, no others
  selftest  the judge and the reader against planted defects, with no cluster

Every judgement has an id:
  b1  the live version and the publication history
  b2  the plan of the live version          b3  the plan of the older version
  b4  the picture of the live version       b5  the picture of the older version
  b6  the lab on the live floor in buildingView
"""

import argparse
import copy
import hashlib
import http.client
import http.server
import json
import ssl
import struct
import sys
import threading
import time
import urllib.error
import urllib.request
import zlib

BUILDING = "drdrill-hq"
IDS = {"b1": "live version and history", "b2": "live plan", "b3": "older plan",
       "b4": "live picture", "b5": "older picture", "b6": "lab on the live floor"}


class Refused(Exception):
    """The API answered, and the answer was no."""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def png(shade, side=4):
    """A grey square. Two shades give two pictures with different digests."""
    def chunk(kind, data):
        body = kind + data
        return struct.pack(">I", len(data)) + body + struct.pack(">I", zlib.crc32(body))
    rows = b"".join(b"\0" + bytes([shade]) * side for _ in range(side))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", side, side, 8, 0, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


class Client:
    """A signed-in member of the drill's tenant. The rig's certificate is self-signed."""

    def __init__(self, server, scheme, receipt):
        self.base = f"{scheme}://{server}/api"
        self.tls = ssl._create_unverified_context() if scheme == "https" else None
        self.token = ""
        who = self.gql("user-management", "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
                       e=receipt["identity"], p=receipt["password"])["login"]["identityToken"]
        self.token = self.gql(
            "user-management", "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}",
            i=who, t=receipt["tenant"])["selectTenant"]["accessToken"]

    def call(self, method, path, body=None, kind="application/json"):
        """The status and the whole body. A transfer the service cut short is status 0."""
        req = urllib.request.Request(self.base + path, data=body, method=method, headers={"Content-Type": kind})
        if self.token:
            req.add_header("Authorization", "Bearer " + self.token)
        try:
            with urllib.request.urlopen(req, timeout=60, context=self.tls) as answer:
                return answer.status, answer.read()
        except urllib.error.HTTPError as err:
            return err.code, err.read()
        except (OSError, http.client.HTTPException) as err:
            return 0, type(err).__name__.encode()

    def gql(self, area, query, **variables):
        status, body = self.call("POST", f"/{area}/graphql", json.dumps({"query": query, "variables": variables}).encode())
        try:
            answer = json.loads(body)
        except ValueError:
            raise Refused(f"{area}: HTTP {status}, no GraphQL answer") from None
        if answer.get("errors"):
            raise Refused(f"{area}: " + "; ".join(str(e.get("message"))[:200] for e in answer["errors"]))
        return answer["data"]

    def dm(self, query, **variables):
        return self.gql("device-management", query, **variables)


def read(client, tokens):
    """What the instance serves now. tokens maps each version to its picture."""
    got = {"live": None, "history": [], "plans": {}, "pictures": {}, "lab": False}
    found = client.dm("query($t:[String!]!){buildingsByToken(tokens:$t){publishedVersion}}", t=[BUILDING])["buildingsByToken"]
    if found:
        got["live"] = found[0]["publishedVersion"]
        got["history"] = client.dm("query($t:String!){buildingVersions(token:$t){version publishedAt publishedBy}}",
                                   t=BUILDING)["buildingVersions"]
        view = client.dm("query($t:String!){buildingView(token:$t){floors{number rooms{key}}}}", t=BUILDING)["buildingView"]
        if view:
            got["lab"] = any(room["key"] == "lab" for floor in view["floors"] if floor["number"] == 1
                             for room in floor["rooms"])
    for version, token in tokens.items():
        plan = None
        if found:
            plan = client.dm("query($t:String!,$v:Int!){buildingVersion(token:$t,version:$v)}",
                             t=BUILDING, v=int(version))["buildingVersion"]
        got["plans"][version] = json.loads(plan) if plan else None
        status, body = client.call("GET", f"/device-management/buildings/{BUILDING}/pictures/{token}")
        got["pictures"][version] = {"status": status, "bytes": len(body), "sha256": sha(body) if status == 200 else None}
    return got


def sound(want):
    """Refuse a record that could not tell a good restore from a bad one."""
    pictures, plans = want["pictures"], want["plans"]
    if want["live"] != 2 or [v["version"] for v in want["history"]] != [2, 1]:
        raise Refused(f"the seed is not two publications with version 2 live: {want['live']}, {want['history']}")
    if want.get("lab") is not True:
        raise Refused("buildingView does not show the seeded lab on floor 1")
    if any(p["status"] != 200 or not p["bytes"] for p in pictures.values()):
        raise Refused(f"the seeded pictures do not read back: {pictures}")
    if pictures["1"]["sha256"] == pictures["2"]["sha256"]:
        raise Refused("both versions have the same picture")
    for version, token in want["tokens"].items():
        if not plans[version] or plans[version]["floors"][0]["backdrop"]["pictureToken"] != token:
            raise Refused(f"version {version} does not name its own picture")


def judge(want, got):
    """The ids that are red."""
    pairs = {"b1": [(want[k], got[k]) for k in ("live", "history")],
             "b2": [(want["plans"]["2"], got["plans"]["2"])], "b3": [(want["plans"]["1"], got["plans"]["1"])],
             "b4": [(want["pictures"]["2"], got["pictures"]["2"])], "b5": [(want["pictures"]["1"], got["pictures"]["1"])],
             "b6": [(want["lab"], got["lab"])]}
    return [name for name, sides in pairs.items() if any(w != g for w, g in sides)]


def verdict(want, got, expected):
    red = judge(want, got)
    for name, what in IDS.items():
        print(f"    {'RED ' if name in red else 'PASS'} {name} {what}")
    for version, picture in got["pictures"].items():
        print(f"    picture of version {version}: HTTP {picture['status']}, {picture['bytes']} bytes, SHA-256 {picture['sha256']}")
    if red != expected:
        print(f"building judge: red on {red or 'nothing'}, expected {expected or 'nothing'}", file=sys.stderr)
        return 1
    return 0


def seed(client, pause=time.sleep):
    frame = None
    for left in range(36, -1, -1):  # writes wait for the pod census to confirm one release
        try:
            if frame is None:
                frame = client.dm(
                    "mutation($r:LocalFrameCreateRequest!){createLocalFrame(request:$r)"
                    "{id token revision latitude longitude elevationMeters yawDegrees}}",
                    r={"token": "drdrill-site", "latitude": 47, "longitude": 8, "elevationMeters": 0})["createLocalFrame"]
            plan = {"schemaVersion": 1, "frame": frame, "floors": [{
                "key": "g", "name": "Ground", "short": "G", "order": 0, "z": 0, "height": 3,
                "backdrop": {"pictureToken": "pending", "widthPx": 4, "heightPx": 4, "origin": [0, 4], "metresPerPixel": 1, "turnDegrees": 0},
                "rooms": [{"key": "lab", "name": "Lab", "kind": "ROOM", "polygon": [[0, 0], [4, 0], [4, 4], [0, 4]]}]}]}
            building = client.dm("mutation($r:BuildingCreateRequest!){createBuilding(request:$r){updatedAt}}",
                                 r={"token": BUILDING, "name": "Drill building", "document": json.dumps(plan)})["createBuilding"]
            break
        except Refused as err:
            if not left:
                raise
            print(f"    not accepted yet: {err}")
            pause(5)
    tokens = {}
    for version, shade in (("1", 0), ("2", 200)):
        data = png(shade)
        status, body = client.call("PUT", f"/device-management/buildings/{BUILDING}/pictures/{sha(data)}", data, "image/png")
        if status != 200:
            raise Refused(f"picture of version {version}: HTTP {status} {body[:200]!r}")
        picture = json.loads(body)
        tokens[version] = picture["token"]
        plan["floors"][0]["backdrop"].update(pictureToken=picture["token"], widthPx=picture["widthPx"], heightPx=picture["heightPx"])
        plan["floors"][0]["name"] = f"Ground {version}"
        draft = client.dm("mutation($t:String!,$u:String!,$d:String!){saveBuildingDraft(token:$t,expectedUpdatedAt:$u,document:$d)"
                          "{updatedAt placementEpoch}}", t=BUILDING, u=building["updatedAt"], d=json.dumps(plan))["saveBuildingDraft"]
        client.dm("mutation($t:String!,$u:String!,$e:ID!){publishBuilding(token:$t,expectedUpdatedAt:$u,expectedEpoch:$e){version}}",
                  t=BUILDING, u=draft["updatedAt"], e=draft["placementEpoch"])
        building = client.dm("query($t:[String!]!){buildingsByToken(tokens:$t){updatedAt}}", t=[BUILDING])["buildingsByToken"][0]
    want = {**read(client, tokens), "tokens": tokens}
    sound(want)
    return want


class Recorded(http.server.BaseHTTPRequestHandler):
    """A stand-in instance that serves one recorded state, for the selftest."""
    state = {}

    def log_message(self, *_):
        pass

    def answer(self, status, body, length=None):
        self.send_response(status)
        self.send_header("Content-Length", str(len(body) if length is None else length))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):  # noqa: N802
        picture = self.state["bytes"].get(self.path.rsplit("/", 1)[1])
        if self.headers.get("Authorization") != "Bearer access" or picture is None:
            return self.answer(401 if picture else 503, b"picture unavailable")
        cut = self.state.get("cut", 0)
        return self.answer(200, picture[:len(picture) - cut], len(picture))

    def do_POST(self):  # noqa: N802
        asked = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        query, state = asked["query"], self.state
        if "{login(" in query:
            data = {"login": {"identityToken": "identity"}}
        elif "{selectTenant(" in query:
            data = {"selectTenant": {"accessToken": "access"}}
        elif "{buildingsByToken(" in query:
            data = {"buildingsByToken": [{"publishedVersion": state["live"]}] if state["live"] else []}
        elif "{buildingVersions(" in query:
            data = {"buildingVersions": state["history"]}
        elif "{buildingView(" in query:
            data = {"buildingView": state["view"]}
        else:
            plan = state["plans"].get(str(asked["variables"]["v"]))
            data = {"buildingVersion": json.dumps(plan) if plan else None}
        self.answer(200, json.dumps({"data": data}).encode())


def selftest():
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Recorded)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    tokens = {"1": "first", "2": "second"}
    stamp = {"publishedAt": "2027-01-01T00:00:00Z", "publishedBy": "a@b.c"}
    good = {"live": 2, "history": [{"version": 2, **stamp}, {"version": 1, **stamp}],
            "view": {"floors": [{"number": 1, "rooms": [{"key": "lab"}]}]},
            "plans": {v: {"floors": [{"backdrop": {"pictureToken": t}}]} for v, t in tokens.items()},
            "bytes": {"first": png(0), "second": png(200)}}

    def state(**changes):
        Recorded.state = {**copy.deepcopy(good), **changes}
        client = Client(f"127.0.0.1:{server.server_address[1]}", "http", {"identity": "a", "password": "b", "tenant": "t"})
        return read(client, tokens)

    want = {**state(), "tokens": tokens}
    sound(want)
    first, second = good["bytes"]["first"], good["bytes"]["second"]
    cases = {
        "a complete restore": ({}, []),
        "a backup without the older version's picture": ({"bytes": {"second": second}}, ["b5"]),
        "a database without its object store": ({"bytes": {}}, ["b4", "b5"]),
        "the older picture with one byte changed": ({"bytes": {"first": first[:-1] + b"\0", "second": second}}, ["b5"]),
        "pictures swapped between versions": ({"bytes": {"first": second, "second": first}}, ["b4", "b5"]),
        "transfers cut short": ({"cut": 1}, ["b4", "b5"]),
        "the older version lost": ({"history": good["history"][:1], "plans": {"2": good["plans"]["2"]}}, ["b1", "b3"]),
        "a live plan from another version": ({"plans": {v: good["plans"]["1"] for v in tokens}}, ["b2"]),
        "missing building_spaces row": ({"view": None}, ["b6"]),
        "no building at all": ({"live": None, "history": [], "plans": {}, "bytes": {}}, list(IDS)),
    }
    bad = []
    for name, (changes, expected) in cases.items():
        red = judge(want, state(**changes))
        print(f"    {'ok ' if red == expected else 'BAD'} {name}: red on {red or 'nothing'}")
        if red != expected:
            bad.append(name)
    hollow = {
        "one version": {"history": want["history"][:1]},
        "one picture twice": {"pictures": {v: want["pictures"]["1"] for v in tokens}},
        "a picture that was never there": {"pictures": {**want["pictures"], "1": {"status": 503, "bytes": 9, "sha256": None}}},
        "a plan that names another picture": {"plans": {v: want["plans"]["2"] for v in tokens}},
    }
    for name, changes in hollow.items():
        try:
            sound({**want, **changes})
            bad.append(f"a hollow seed was accepted: {name}")
        except Refused:
            pass
    server.shutdown()
    if bad:
        print("building selftest FAILED: " + "; ".join(bad), file=sys.stderr)
        return 1
    print(f"    building selftest: {len(cases)} restores and {len(hollow)} hollow seeds judged as expected")
    return 0


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("command", choices=["seed", "judge", "selftest"])
    for name in ("--server", "--scheme", "--receipt", "--record"):
        parser.add_argument(name)
    parser.add_argument("--expect-red", default="", help="judgement ids, separated by spaces")
    args = parser.parse_args()
    if args.command == "selftest":
        return selftest()
    with open(args.receipt, encoding="utf-8") as file:
        client = Client(args.server, args.scheme, json.load(file))
    if args.command == "seed":
        want = seed(client)
        with open(args.record, "w", encoding="utf-8", newline="\n") as file:
            json.dump(want, file, indent=1)
        print(f"    versions 1 and 2 of {BUILDING} published; pictures {want['pictures']['1']['sha256']}, {want['pictures']['2']['sha256']}")
        return 0
    expected = args.expect_red.split()
    if set(expected) - set(IDS):
        raise Refused(f"unknown judgement in {expected}")
    with open(args.record, encoding="utf-8") as file:
        want = json.load(file)
    sound(want)
    return verdict(want, read(client, want["tokens"]), expected)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except Refused as err:
        print(f"building drill: {err}", file=sys.stderr)
        sys.exit(2)
