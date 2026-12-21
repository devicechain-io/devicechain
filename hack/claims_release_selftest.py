# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline recordings in the format of the allowlisted probe outputs.

These are test vectors, never claims about a VM run. Do not use the live
judges or token derivation to generate expected API or database results.
"""

from copy import deepcopy
import json
from pathlib import Path
import tempfile

import claims_qualification as q

SESSION = "1234.2 v2.0.0-rc.1 " + "a" * 40
OLD = dict(pod="bridge", uid="old-4", ip="10.0.0.2", index="sha256:" + "1"*64,
           amd64="sha256:" + "2"*64, running="sha256:" + "2"*64, ready=True)
RC = dict(pod="candidate", uid="rc-9", ip="10.0.0.3", index="sha256:" + "3"*64,
          amd64="sha256:" + "4"*64, running="sha256:" + "3"*64, ready=True)
PODS = dict(old=OLD, rc=RC, endpoint=OLD, peer=RC)
PROJECTED = {a: dict(requested="SHADOW", effective="SHADOW", activation_epoch=None,
                     revision=7, synced_at="2026-12-18T13:17:22Z") for a in ("device-management", "command-delivery")}
REFUSED = dict(step="PREPARE", tenant="claims-east", writerUID="late", attemptUID="late",
               index=OLD["index"], prepared=True, census=["rc-9", "dm-8"], stages=[[], []],
               request=["PREPARE", 3, 8],
               outcome="REFUSED", refresh="REFUSED", writes=0, before=PROJECTED, after=PROJECTED,
               sqlstate="DCA01", observed=PROJECTED["command-delivery"])
RETRY = {"error": "the command could not be stored because of a concurrent change, retry it"}


def stored(token, status, batch=None):
    cmd = dict(id=31 if batch else 19, token=token, device="qualification-pull", name="reboot",
               delivery=None, status=status, batch=42 if batch else None, batchToken=batch, attempts=0)
    return dict(commands=[cmd], batches=[dict(id=42, token=batch, accepted=1, resolved=1)] if batch else [],
                journal=[[cmd["id"], token, "BULK" if batch else "DIRECT", "SHADOW", "CONTINUE", "COMMITTED"]],
                dispatch=[])


def direct(token):
    return dict(command=dict(token=token, deviceToken="qualification-pull", batchToken=None,
                             status="QUEUED"), rejection=None)


def batch(token):
    return dict(batch=dict(token=token, accepted=1), rejection=None)


def lifecycle(action):
    token = "probe-" + action + "-after"
    batched = action == "batch"
    member = "dcb42-000000" if batched else token
    status = {"cancel": "CANCELLED", "expiry": "EXPIRED"}.get(action, "SUCCESSFUL")
    db = stored(member, status, token if batched else None)
    cmd, = db["commands"]
    peer = action == "peer"
    row = dict(tenant="claims-west" if peer else "claims-east", uid="rc-9" if peer else "old-4",
               round="after", api=batch(token) if batched else direct(token), db=db,
               queued=[cmd["id"], "QUEUED", 0])
    if action == "cancel":
        row["cancel"] = dict(status="CANCELLED", token=token)
    elif action == "expiry":
        row["sweeps"] = [["10.0.0.2", True]]
    else:
        db["dispatch"] = [[member, "PULL_CLAIM", "COMMITTED"]]
        cmd.update(attempts=1, delivery="DEVICE_RESPONSE")
        row.update(pull=[dict(token=member, attempt=1, name="reboot")], again=[],
                   claimed=[cmd["id"], "SENT", 1], answer="RECORDED")
    return row


def race(order):
    first = order == "direct"
    token = "dcb41-000000" if first else "dcb42-000000"
    batch_token = "collision-" + order
    initial = stored(token, "QUEUED", None if first else batch_token)
    final = deepcopy(initial)
    if first:
        extra = stored("dcb42-000000", "QUEUED", batch_token)
        for k in extra:
            final[k].extend(extra[k])
    return dict(order=order, uid="rc-9", tenant="race-" + order, direct=token, batch=batch_token,
                member=token, ordinal=0, batchID=41 if first else 42, driverPID=115, ownerWait=True,
                pids=dict(direct=110, batch=111, activation=115, barrier=109),
                blocking=dict(direct=[109] if first else [111], batch=[110] if first else [109],
                              activation=[110] if first else [111]),
                winner=direct(token) if first else batch(batch_token), loser=RETRY, initial=initial,
                retry=batch(batch_token) if first else dict(command=None, rejection={"code": "TOKEN_IN_USE"}),
                final=final)


def recordings():
    life = {action: lifecycle(action) for action in ("direct", "batch", "cancel", "expiry", "peer")}
    races = {"direct": race("direct"), "batch": race("batch")}
    r = races["batch"]
    controls = {}

    def record(name, good, **damage):
        controls[name] = dict(before=good, planted={**good, **damage}, after=good)

    record("identity", PODS, endpoint=RC)
    for name, action, state, missing in (
            ("settlement", "direct", "SENT", dict(answer=None)),
            ("cancel", "cancel", "QUEUED", dict(cancel=None)),
            ("expiry", "expiry", "QUEUED", dict(sweeps=[["10.0.0.2", False]]))):
        db = deepcopy(life[action]["db"])
        db["commands"][0].update(status=state, delivery=None)
        record(name, life[action], db=db, **missing)
    record("receipt", life["batch"], db={**life["batch"]["db"], "journal": []})
    record("token", r, direct="wrong-member")
    record("overlap", r, blocking={**r["blocking"], "activation": []}, ownerWait=False)
    record("classification", r, loser={"error": "23505"})
    record("atomicity", r, initial={**r["initial"], "commands": []})
    record("admission", REFUSED, outcome="ADMITTED", sqlstate="APPLIED")
    changed = {**PROJECTED["command-delivery"], "synced_at": "2026-12-18T13:17:23Z"}
    record("projection", REFUSED, observed=changed, sqlstate="APPLIED")
    record("dm-stage-bypass", {"stagedLegacyWrites": 0}, stagedLegacyWrites=1)
    record("cd-old-guard", {"validDispatches": 1}, validDispatches=0)
    artifacts, guards = {}, {}
    for name, tag, pod in (("old", "v1.18.0", OLD), ("rc", "v2.0.0-rc.1", RC)):
        sha = pod["index"]
        refs = {k: sha for k in ("device-management", "command-delivery", "user-management",
                                 "update-management", "event-sources", "operator", "frontend", "dc-nats-server",
                                 "lwm2m-ingest", "sparkplug-ingest", "dc-broker-admin",
                                 "charts/devicechain", "charts/devicechain-fleet")}
        artifacts[name] = dict(tag=tag, commit=("a" if name == "rc" else "b")*40,
                               archive=sha, manifest=sha, refs=refs)
        guards[name] = {g: sha for g in ("dc_enforce_control_write", "dc_enforce_dispatch_control",
                                         "dc_enforce_dispatch_control_v2", "dc_lock_dispatch_coverage")}
    shadow = {t: {a: ["SHADOW", None, 0, 0] for a in PROJECTED} for t in ("claims-east", "claims-west")}
    return dict(status="passed", session=SESSION, pg=16, cleanup=True, controls=controls, artifacts=artifacts,
                guards=guards, seconds=dict(upgrade=900, lifecycle=135, race=44, admission=87, cleanup=30),
                shadow=shadow, pods=PODS, lifecycle=life, races=races, retired="old-4", remaining=["rc-9"],
                admission=dict(PREPARE=REFUSED, STAGE={**REFUSED, "step": "STAGE", "writerUID": "late2",
                               "attemptUID": "late2", "request": ["DRAIN", 3, 8], "stages": [[[3, 8]], [[3, 8]]]}))


def red(name, fn):
    try:
        fn()
    except (ValueError, KeyError):
        return
    raise AssertionError("surviving defect: " + name)


def run():
    good = recordings()
    q.validate(good, SESSION)
    both = race("direct")
    both.update(loser=batch("collision-direct"), retry=None, initial=both["final"])
    q.check(q.classification(both) and q.atomic(both), "two distinct successful effects")
    both["initial"] = stored("dcb41-000000", "QUEUED")
    q.check(not q.atomic(both), "unbacked batch success")
    for name, samples in good["controls"].items():
        for phase in ("before", "planted", "after"):
            wrong = {**samples, phase: samples["before" if phase == "planted" else "planted"]}
            red(name + "/" + phase, lambda: q.control(name, wrong, PODS))
        print("green -> red -> green", name)
    defects = {
        "pg": 15, "cleanup": False, "status": "skipped", "session": SESSION.replace(".2 ", ".1 "),
        "seconds.race": 0, "remaining": ["old-4", "rc-9"], "retired": "", "pods.old.ready": False,
        "pods.old.running": RC["running"], "guards.rc": {}, "artifacts.old.tag": "v1.18.2",
        "artifacts.rc.commit": "b"*40, "artifacts.rc.refs": {}, "shadow.claims-east.command-delivery.1": 3,
        "lifecycle.peer.tenant": "claims-east", "lifecycle.direct.again": [{"token": "duplicate"}],
        "lifecycle.batch.db.batches.0.accepted": 0, "lifecycle.direct.db.journal.0.0": 99,
        "lifecycle.expiry.sweeps": [["10.0.0.3", True]], "lifecycle.cancel.queued.1": "SENT",
        "races.batch.member": "dcb42-000001", "races.batch.blocking.activation": [109],
        "races.direct.driverPID": 110, "races.direct.retry": RETRY, "races.direct.final.journal": [],
        "races.batch.loser": direct("dcb42-000000"), "races.batch.loser.error": "TOKEN_IN_USE",
        "races.batch.retry": direct("dcb42-000000"), "races.direct.initial.batches": [{"id": 41}],
        "races.direct.initial.commands": [], "admission.PREPARE.prepared": False,
        "admission.PREPARE.refresh": "APPLIED", "admission.STAGE.stages": [[], []],
        "admission.PREPARE.request.0": "QUEUED", "admission.STAGE.request.1": 7,
        "admission.PREPARE.sqlstate": "42501", "admission.STAGE.observed.synced_at": "changed",
        "admission.STAGE.writerUID": "rc-9", "admission.STAGE.after.device-management.revision": 99,
        "controls": {}, "controls.token.after": {}, "controls.receipt.planted.db.journal": None,
    }
    for path, replacement in defects.items():
        # Break shared references so each defect changes exactly one observation.
        doc = json.loads(json.dumps(good))
        target = doc
        *parts, last = path.split(".")
        for key in parts:
            target = target[int(key) if key.isdigit() else key]
        target[int(last) if last.isdigit() else last] = replacement
        red(path, lambda: q.validate(doc, SESSION))
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        companion = directory / "claims-qualification.json"
        receipt = directory / "claims-qualification.receipt"
        bundle = dict(approved="v1.18.0", session=SESSION, runs=[good])
        raw = json.dumps(bundle).encode()

        def write(data):
            companion.write_bytes(data)
            receipt.write_bytes(f"{SESSION} claims-qualification passed {q.digest(data)}\n".encode())

        def verify():
            q.verify(directory, SESSION)

        write(raw)
        verify()
        for path in (receipt, companion):
            duplicate = directory / "duplicate" / path.name
            duplicate.parent.mkdir(exist_ok=True)
            duplicate.write_bytes(path.read_bytes())
            red("duplicate " + path.name, verify)
            duplicate.unlink()
            path.unlink()
            red("missing " + path.name, verify)
            write(raw)
        companion.write_bytes(raw + b" ")
        red("hash mismatch", verify)
        for data in (b'{"session":"stale",' + raw[1:], json.dumps({**bundle, "runs": []}).encode(),
                     raw.replace(b'"cleanup": true', b'"cleanup": false'),
                     raw.replace(b'"approved": "v1.18.0"', b'"approved": "v1.18.2"'),
                     raw.replace(b'"pg": 16', b'"pg": 16, "skipped": true')):
            write(data)
            red("rehash invalid evidence", verify)
        write(raw)
        red("stale receipt", lambda: q.verify(directory, SESSION.replace("1234.2", "1234.3")))
        verify()
    print(f"PASS: {len(good['controls'])} controls, {len(defects)} single-field defects, receipt replay")
