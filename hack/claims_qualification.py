# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Pure judges shared by the drill, the offline recordings and RC publication."""

import hashlib
import json
import re

DM, CD = "device-management", "command-delivery"
EAST, WEST = "claims-east", "claims-west"
DEVICE = "qualification-pull"
PHASE = "claims-qualification"
SHA = r"sha256:[0-9a-f]{64}"
SESSION = r"[1-9]\d*\.[1-9]\d* v2\.0\.0-rc\.(?:0|[1-9]\d*) [a-f0-9]{40}"
RETRY = "the command could not be stored because of a concurrent change, retry it"
ORDERS = ("direct", "batch")
BOUNDARIES = ("PREPARE", "STAGE")
ACTIONS = ("direct", "batch", "cancel", "expiry", "peer")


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


def derived(batch_id):
    return f"dcb{batch_id}-000000"


def identity(row):
    old, rc = row["old"], row["rc"]
    return (old["uid"] != rc["uid"] and old["ip"] != rc["ip"]
            and old["index"] != rc["index"]
            and all(p["ready"] is True and p["uid"] and p["ip"] and p["pod"]
                    and p["running"] in (p["index"], p["amd64"])
                    and all(re.fullmatch(SHA, p[k]) for k in ("running", "amd64", "index"))
                    for p in (old, rc))
            and row["endpoint"] == old and row["peer"] == rc)


def winning(row):
    return row["journal"] == [[c["id"], c["token"], "DIRECT" if c["batch"] is None else "BULK",
                               "SHADOW", "CONTINUE", "COMMITTED"] for c in row["commands"]]


def effects(row, direct, batch):
    """Compare the entire scoped write set, including receipts with no matching command."""
    commands, batches = row["commands"], row["batches"]
    if len(batches) != int(bool(batch)) or len(commands) != int(bool(batch)) + int(bool(direct)):
        return False
    if batch:
        b, = batches
        if not positive(b["id"]) or b != dict(id=b["id"], token=batch, accepted=1, resolved=1):
            return False
    if len({c["id"] for c in commands}) != len(commands):
        return False
    return (all(positive(c["id"]) and c["device"] == DEVICE and c["name"] == "reboot" for c in commands)
            and [(c["token"], c["batch"], c["batchToken"]) for c in commands if c["batch"] is None]
            == ([(direct, None, None)] if direct else [])
            and [(c["token"], c["batch"], c["batchToken"]) for c in commands if c["batch"] is not None]
            == ([(derived(b["id"]), b["id"], batch)] if batch else []))


def success(kind, token):
    if kind == "direct":
        return {"command": {"token": token, "deviceToken": DEVICE, "batchToken": None, "status": "QUEUED"},
                "rejection": None}
    return {"batch": {"token": token, "accepted": 1}, "rejection": None}


def lifecycle(action, row, pods):
    batch = action == "batch"
    check(row["round"] in ("before", "planted", "after"), "round")
    token = "probe-" + action + "-" + row["round"]
    pod = pods["rc" if action == "peer" else "old"]
    check(row["uid"] == pod["uid"] and row["tenant"] == (WEST if action == "peer" else EAST)
          and row["api"] == success("batch" if batch else "direct", token), action + " enqueue")
    db = row["db"]
    check(effects(db, None if batch else token, token if batch else None), action + " commit")
    check(winning(db), "receipt")
    c, = db["commands"]
    check(row["queued"] == [c["id"], "QUEUED", 0], "queue")
    if action in ("direct", "batch", "peer"):
        check(row["pull"] == [{"token": c["token"], "attempt": 1, "name": "reboot"}]
              and row["claimed"] == [c["id"], "SENT", 1] and row["again"] == []
              and c["attempts"] == 1 and db["dispatch"] == [[c["token"], "PULL_CLAIM", "COMMITTED"]],
              "handoff")
        check(row["answer"] == "RECORDED" and c["status"] == "SUCCESSFUL"
              and c["delivery"] == "DEVICE_RESPONSE", "settlement")
    else:
        check(c["attempts"] == 0 and db["dispatch"] == [], "handoff")
        if action == "cancel":
            check(row["cancel"] == {"token": token, "status": "CANCELLED"}
                  and c["status"] == "CANCELLED", "cancel")
        else:
            check(c["status"] == "EXPIRED" and row["sweeps"] == [[pod["ip"], True]], "expiry")


def overlap(row):
    first = row["order"]
    other = "batch" if first == "direct" else "direct"
    pids = row["pids"]
    return (set(pids) == {"barrier", "direct", "batch", "activation"}
            and all(positive(p) for p in pids.values()) and len(set(pids.values())) == 4
            and pids["barrier"] in row["blocking"][first]
            and pids[first] in row["blocking"][other]
            and pids[first] in row["blocking"]["activation"]
            and row["ownerWait"] is True and row["driverPID"] == pids["activation"])


def classification(row):
    other = "batch" if row["order"] == "direct" else "direct"
    return (row["winner"] == success(row["order"], row[row["order"]])
            and row["loser"] in ({"error": RETRY}, success(other, row[other])))


def atomic(row):
    direct = row["order"] == "direct"
    db = row["initial"]
    if row["loser"] != {"error": RETRY}:
        # Both calls can only own distinct effects if the batch retried
        # internally with a fresh row ID. A replay of its member is not a win.
        return (effects(db, row["direct"], row["batch"]) and winning(db)
                and db["batches"][0]["id"] != row["batchID"]
                and row["retry"] is None and row["final"] == db)
    if not (effects(db, row["direct"] if direct else None, None if direct else row["batch"])
            and winning(db)):
        return False
    if not direct and db["batches"][0]["id"] != row["batchID"]:
        return False
    # A retry after a batch won must now see a token owned by the batch.
    # TOKEN_IN_USE on the *original* concurrent call never qualifies.
    if not direct:
        return (row["retry"] == {"command": None, "rejection": {"code": "TOKEN_IN_USE"}}
                and row["final"] == db)
    final = row["final"]
    return (row["retry"] == success("batch", row["batch"])
            and effects(final, row["direct"], row["batch"]) and winning(final)
            and final["batches"][0]["id"] != row["batchID"]
            and db["commands"][0] in final["commands"])


def token_equal(row):
    return (positive(row["batchID"]) and row["ordinal"] == 0 and row["direct"]
            == row["member"] == derived(row["batchID"]))


def admission(row):
    return (row["outcome"] == "REFUSED" and row["refresh"] == "REFUSED"
            and row["sqlstate"] == "DCA01"
            and row["writerUID"] == row["attemptUID"] and bool(row["attemptUID"])
            and row["attemptUID"] not in row["census"] and type(row["writes"]) is int and row["writes"] == 0)


def stable(row):
    return (row["before"] == row["after"] and row["before"][CD] == row["observed"]
            and set(row["before"]) == {DM, CD}
            and all(p["requested"] in ("INHERIT", "SHADOW") and p["effective"] == "SHADOW"
                    and p["activation_epoch"] is None
                    and positive(p["revision"]) and p["synced_at"] for p in row["before"].values()))


def judge(name, value, pods):
    if name in ("settlement", "cancel", "expiry", "receipt"):
        try:
            lifecycle({"settlement": "direct", "receipt": "batch"}.get(name, name), value, pods)
        except ValueError as exc:
            if str(exc) == name:
                return False
            raise
        return True
    return {
        "identity": identity, "token": token_equal, "overlap": overlap, "classification": classification,
        "atomicity": atomic, "admission": admission, "projection": stable,
        "dm-stage-bypass": lambda v: v == {"stagedLegacyWrites": 0},
        "cd-old-guard": lambda v: v == {"validDispatches": 1},
    }[name](value)


CONTROLS = ("identity", "settlement", "cancel", "expiry", "receipt", "token", "overlap",
            "classification", "atomicity", "admission", "projection", "dm-stage-bypass", "cd-old-guard")


def control(name, samples, pods):
    check(set(samples) == {"before", "planted", "after"}, name + " samples")
    bad = samples["planted"]
    # Missing measurements and arbitrary failures cannot earn a negative control.
    if name in ("dm-stage-bypass", "cd-old-guard"):
        field, damage = ("stagedLegacyWrites", 1) if name == "dm-stage-bypass" else ("validDispatches", 0)
        check(type(bad[field]) is int and bad[field] == damage, name + " plant")
    if name == "settlement":
        check(bad["answer"] is None and bad["db"]["commands"][0]["status"] == "SENT", "missing response")
    if name == "cancel":
        check(bad["cancel"] is None and bad["db"]["commands"][0]["status"] == "QUEUED", "missing cancel")
    if name == "expiry":
        check(bad["db"]["commands"][0]["status"] == "QUEUED"
              and [pods["old"]["ip"], False] in bad["sweeps"], "suppressed bridge sweep")
    if name == "overlap":
        check(bad["ownerWait"] is False and bad["blocking"]["activation"] == [], "omitted wait")
    if name == "token":
        check(bad["direct"] == "wrong-member" and bad["member"] == derived(bad["batchID"]), "different token")
    if name == "admission":
        check(bad["outcome"] == "ADMITTED" and bad["writerUID"] == bad["attemptUID"]
              and bad["sqlstate"] == "APPLIED", "admission plant")
    if name == "projection":
        check(bad["sqlstate"] == "APPLIED" and bad["observed"]["synced_at"] != bad["before"][CD]["synced_at"],
              "delayed refresh plant")
    if name == "identity":
        check(bad["endpoint"] == pods["rc"], "substituted endpoint")
    if name == "classification":
        check(bad["loser"] == {"error": "23505"}, "plain error")
    if name == "atomicity":
        check(bad["initial"]["batches"] and not bad["initial"]["commands"], "orphan batch")
    if name == "receipt":
        check(bad["db"]["journal"] == [], "missing winner")
    check([judge(name, samples[k], pods) for k in ("before", "planted", "after")]
          == [True, False, True], name + " did not go green/red/green")


def validate(doc, session, bridge="v1.18.0"):
    check(re.fullmatch(SESSION, session) and doc["session"] == session, "stale session")
    _, tag, commit = session.split()
    check(doc["status"] == "passed" and doc["cleanup"] is True and doc["pg"] in (16, 17),
          "run incomplete")
    check(set(doc["seconds"]) == {"upgrade", "lifecycle", "race", "admission", "cleanup"}
          and all(positive(n) for n in doc["seconds"].values()), "timings")
    pods = doc["pods"]
    check(identity(pods), "identity")
    check(set(doc["artifacts"]) == {"old", "rc"}, "release pair")
    for key, release in doc["artifacts"].items():
        check(release["tag"] == (bridge if key == "old" else tag)
              and re.fullmatch("[0-9a-f]{40}", release["commit"])
              and (key == "old" or release["commit"] == commit)
              and release["refs"][CD] == pods[key]["index"]
              and {DM, CD, "user-management", "update-management", "event-sources", "operator", "frontend",
                   "lwm2m-ingest", "sparkplug-ingest", "dc-nats-server", "dc-broker-admin",
                   "charts/devicechain", "charts/devicechain-fleet"}
              <= release["refs"].keys()
              and all(re.fullmatch(SHA, d) for d in (release["manifest"], release["archive"],
                                                     *release["refs"].values())), "artifacts")
        guards = doc["guards"][key]
        check(set(guards) == {"dc_enforce_control_write", "dc_enforce_dispatch_control",
                              "dc_enforce_dispatch_control_v2", "dc_lock_dispatch_coverage"}
              and all(re.fullmatch(SHA, d) for d in guards.values()), "guards")
    check(doc["guards"]["old"]["dc_enforce_dispatch_control_v2"]
          != doc["guards"]["rc"]["dc_enforce_dispatch_control_v2"], "unchanged guard")
    check(doc["retired"] == pods["old"]["uid"] and doc["remaining"] == [pods["rc"]["uid"]], "retirement")
    check(set(doc["lifecycle"]) == set(ACTIONS), "lifecycle")
    for action, row in doc["lifecycle"].items():
        lifecycle(action, row, pods)
    check(set(doc["shadow"]) == {EAST, WEST}, "tenants")
    for policies in doc["shadow"].values():
        check(set(policies) == {DM, CD} and all(p == ["SHADOW", None, 0, 0] for p in policies.values()), "epoch")
    check(set(doc["races"]) == set(ORDERS), "orders")
    for order, row in doc["races"].items():
        check(row["order"] == order and row["tenant"] == "race-" + order
              and row["uid"] == pods["rc"]["uid"] and row["batch"] == "collision-" + order, "race")
        for name in ("token", "overlap", "classification", "atomicity"):
            check(judge(name, row, pods), name)
    check(set(doc["admission"]) == set(BOUNDARIES), "boundaries")
    for step, row in doc["admission"].items():
        check(row["step"] == step and row["prepared"] is True and pods["rc"]["uid"] in row["census"]
              and row["index"] == pods["old"]["index"] and row["tenant"] == EAST, "census")
        phase, epoch, revision = row["request"]
        check(positive(epoch) and positive(revision)
              and [epoch, revision] == doc["admission"]["PREPARE"]["request"][1:], "operation changed")
        if step == "PREPARE":
            check(phase == "PREPARE" and row["stages"] == [[], []], "boundary")
        else:
            check(phase in ("PREPARE", "DRAIN") and row["stages"] == [[[epoch, revision]]]*2
                  and row["writerUID"] != doc["admission"]["PREPARE"]["writerUID"], "boundary")
        check(admission(row), "admission")
        check(stable(row), "projection")
    check(set(doc["controls"]) == set(CONTROLS), "missing controls")
    for name, samples in doc["controls"].items():
        control(name, samples, pods)


def verify(directory, session):
    files = []
    for suffix in (".receipt", ".json"):
        matches = list(directory.rglob(PHASE + suffix))
        check(len(matches) == 1 and matches[0].is_file() and not matches[0].is_symlink(),
              "missing or duplicate " + PHASE + suffix)
        files.append(matches[0].read_bytes())
    receipt, raw = files
    check(receipt == f"{session} {PHASE} passed {digest(raw)}\n".encode(), "receipt stamp or hash")
    bundle = json.loads(raw, object_pairs_hook=unique)
    check(bundle["session"] == session and re.fullmatch(r"v1\.18\.(0|[1-9]\d*)", bundle["approved"]),
          "wrong session or bridge")
    tags = list(dict.fromkeys(("v1.18.0", bundle["approved"])))
    check(len(bundle["runs"]) == len(tags), "missing or duplicate bridge run")
    for doc, tag in zip(bundle["runs"], tags):
        validate(doc, session, tag)
    return receipt, raw
