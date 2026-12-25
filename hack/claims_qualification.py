# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Pure judges shared by the live run, the offline recordings and RC publication."""

import hashlib
import json
import re

DM, CD, UM = "device-management", "command-delivery", "user-management"
EAST, WEST = "claims-east", "claims-west"
DEVICE = "apiprobe-device"
PHASE = "claims-qualification"
STEPS = ("install", "paths", "activation", "hold", "return", "cleanup")
SHA = r"sha256:[0-9a-f]{64}"
SESSION = r"[1-9]\d*\.[1-9]\d* v2\.0\.0-rc\.(?:0|[1-9]\d*) [a-f0-9]{40}"
IMAGES = {DM, CD, UM, "update-management", "event-sources", "operator", "frontend", "lwm2m-ingest",
          "sparkplug-ingest", "dc-nats-server", "dc-broker-admin", "charts/devicechain", "charts/devicechain-fleet"}
# The observed paths a tenant needs before activation: owner, stage, kind and what the effect came to.
PATHS = [[CD, "campaign_firing", "BULK", "DISPATCHED"],
         [CD, "command_dispatch", "DIRECT", "COMMITTED"],
         [CD, "command_enqueue", "DIRECT", "COMMITTED"],
         [DM, "attribute_observation", "BULK", "COMMITTED"],
         [DM, "attribute_observation", "DIRECT", "COMMITTED"]]
# Only the request for enforcement closes these, so they are all that may stand in its way.
ROUTES = sorted([[CD, "MARK_COMMAND_SENT"], [CD, "CONFIRM_COMMAND_DISPATCH"], [CD, "HTTP_PULL"], [CD, "LORAWAN"],
                 [CD, "LWM2M"], [CD, "SPARKPLUG"], [DM, "DESIRED_CONFIGURATION"], ["event-sources", "MQTT5"],
                 ["update-management", "OTA"]])
HELD = {"batch": None, "rejection": {"code": "CONTROL_HOLD"}}


def check(ok, reason):
    if not ok:
        raise ValueError(reason)


def positive(n):
    return type(n) is int and n > 0


def digest(raw):
    return "sha256:" + hashlib.sha256(raw).hexdigest()


def unique(pairs):
    obj = dict(pairs)
    check(len(obj) == len(pairs) and "skipped" not in obj, "duplicate or skipped evidence")
    return obj


def policies(row, mode, epoch):
    """Both owners apply this mode, stamped with this activation (None: never activated)."""
    return row == {DM: [mode, epoch], CD: [mode, epoch]}


def stored(row, mode, result):
    """The accepted batch is one command on the device, committed once under this mode and decision."""
    token, batch = row["token"], row["api"]["batch"]
    (command,), (journal,) = row["commands"], row["journal"]
    return (row["api"]["rejection"] is None and batch == {"token": token, "accepted": 1}
            and row["batches"] == [token] and command["device"] == DEVICE and command["batch"] == token
            and journal == [command["token"], "BULK", mode, result, "CONTINUE", "COMMITTED"])


def artifacts(doc):
    _, tag, commit = doc["session"].split()
    release = doc["artifacts"]
    return (release["tag"] == tag and release["commit"] == commit and IMAGES <= release["refs"].keys()
            and all(re.fullmatch(SHA, d) for d in (release["manifest"], release["archive"],
                                                   *release["refs"].values())))


def paths(doc):
    """Every effect readiness asks for was really made, and observed in SHADOW."""
    return doc["paths"] == PATHS


def readiness(doc):
    """Nothing but the routes that the request itself closes is left to prove."""
    row = doc["readiness"]
    return (row == dict(tenant=EAST, effectiveMode="SHADOW", ready=False, prepared=False, active=False,
                        blockers=row["blockers"])
            and sorted([b["area"], b["code"]] for b in row["blockers"])
            == [[area, route + "_EXCLUSION_UNPROVEN"] for area, route in ROUTES])


def activation(doc):
    row = doc["activation"]
    status = row["status"]
    return (status == dict(tenant=EAST, phase="COMPLETE", requestedMode="ENFORCE", effectiveMode="ENFORCE",
                           epoch=status["epoch"], active=True, fenced=False, deviceAcknowledged=True,
                           commandAcknowledged=True, blockers=[])
            and positive(int(status["epoch"])) and policies(row["owners"], "ENFORCE", int(status["epoch"])))


def isolation(doc):
    """The peer never left SHADOW: beside the active tenant, and after its return."""
    return all(policies(doc[step]["peer"], "SHADOW", None) for step in ("activation", "returned"))


def refusal(doc):
    """The held effect is refused in the enforcing tenant and leaves nothing behind."""
    row = doc["refused"]
    return (row["tenant"] == EAST and row["api"] == HELD
            and row["commands"] == row["batches"] == row["journal"] == [])


def peer(doc):
    """The peer has the same hold and accepts the same effect: only the mode differs."""
    row = doc["peer"]
    return row["tenant"] == WEST and row["hold"] == doc["refused"]["hold"] and stored(row, "SHADOW", "WOULD_REFUSE")


def retry(doc):
    """After the release the refused request itself succeeds, under enforcement."""
    row = doc["retried"]
    return (row["tenant"] == EAST and row["token"] == doc["refused"]["token"] and row["released"] is True
            and stored(row, "ENFORCE", "ADMITTED"))


def delivery(doc):
    """Each device got each command once: what waited through the activation or a hold, and what was sent live."""
    live, retried = dict(live=[1, "SUCCESSFUL"]), doc["delivered"]["enforcing"]["retried"]
    return (retried[0] in ("HELD", "QUEUED") and doc["delivered"] == dict(
        enforcing=dict(live, waiting=["HELD", 1, "SUCCESSFUL"], retried=[retried[0], 1, "SUCCESSFUL"]),
        peer=live, returned=live))


def returned(doc):
    row = doc["returned"]
    status = row["status"]
    return (status["tenant"] == EAST and status["phase"] == "COMPLETE" and status["requestedMode"] == "SHADOW"
            and status["effectiveMode"] == "SHADOW" and status["active"] is False and status["blockers"] == []
            and all(row["owners"][area][0] == "SHADOW" for area in (DM, CD)))


def complete(doc):
    return (doc["status"] == "passed" and doc["cleanup"] is True and doc["pg"] in (16, 17)
            and set(doc["seconds"]) == set(STEPS) and all(positive(n) for n in doc["seconds"].values()))


JUDGES = {f.__name__: f for f in (complete, artifacts, paths, readiness, activation, isolation, refusal, peer,
                                  retry, delivery, returned)}


def judge(name, doc):
    try:
        return JUDGES[name](doc)
    except (KeyError, TypeError, ValueError, AttributeError):
        return False


def validate(doc, session):
    check(re.fullmatch(SESSION, session) and doc["session"] == session, "stale session")
    red = [name for name in JUDGES if not judge(name, doc)]
    check(not red, "red: " + ", ".join(red))


def verify(directory, session):
    files = []
    for suffix in (".receipt", ".json"):
        matches = list(directory.rglob(PHASE + suffix))
        check(len(matches) == 1 and matches[0].is_file() and not matches[0].is_symlink(),
              "missing or duplicate " + PHASE + suffix)
        files.append(matches[0].read_bytes())
    receipt, raw = files
    check(receipt == f"{session} {PHASE} passed {digest(raw)}\n".encode(), "receipt stamp or hash")
    validate(json.loads(raw, object_pairs_hook=unique), session)
    return receipt, raw
