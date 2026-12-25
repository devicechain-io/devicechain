# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Offline recordings in the format of the live observations, with a planted defect for each judge.

These are test vectors, never claims about a VM run. They are written out by hand, not built with the judges.
"""

import json
from pathlib import Path
import tempfile

import claims_qualification as q

SESSION = "1234.2 v2.0.0-rc.1 " + "a" * 40
SHA = "sha256:" + "1" * 64
HOLD = dict(scope=dict(kind="DEVICE", token="apiprobe-device"), points=[dict(kind="ALL")], reason="claims release check")


def owners(mode, epoch):
    return {"device-management": [mode, epoch], "command-delivery": [mode, epoch]}


def status(mode, epoch, phase="COMPLETE", **over):
    active = mode == "ENFORCE"
    return dict(tenant="claims-east", phase=phase, requestedMode=mode, effectiveMode=mode, epoch=epoch, active=active,
                fenced=False, deviceAcknowledged=True, commandAcknowledged=True, blockers=[], **over)


def accepted(tenant, member, mode, result, **row):
    return dict(row, tenant=tenant, token="held-1", api=dict(batch=dict(token="held-1", accepted=1), rejection=None),
                commands=[dict(token=member, device="apiprobe-device", batch="held-1")], batches=["held-1"],
                journal=[[member, "BULK", mode, result, "CONTINUE", "COMMITTED"]])


def recording():
    return dict(
        status="passed", session=SESSION, pg=16, cleanup=True,
        seconds=dict(install=900, paths=200, activation=60, hold=20, cleanup=30, **{"return": 40}),
        artifacts=dict(tag="v2.0.0-rc.1", commit="a" * 40, archive=SHA, manifest=SHA, refs=dict.fromkeys((
            "device-management", "command-delivery", "user-management", "update-management", "event-sources", "operator",
            "frontend", "dc-nats-server", "lwm2m-ingest", "sparkplug-ingest", "dc-broker-admin", "charts/devicechain",
            "charts/devicechain-fleet"), SHA)),
        paths=[["command-delivery", "campaign_firing", "BULK", "DISPATCHED"],
               ["command-delivery", "command_dispatch", "DIRECT", "COMMITTED"],
               ["command-delivery", "command_enqueue", "DIRECT", "COMMITTED"],
               ["device-management", "attribute_observation", "BULK", "COMMITTED"],
               ["device-management", "attribute_observation", "DIRECT", "COMMITTED"]],
        readiness=dict(tenant="claims-east", effectiveMode="SHADOW", ready=False, prepared=False, active=False, blockers=[
            dict(area=area, code=route + "_EXCLUSION_UNPROVEN", subject="setting") for area, route in (
                ("command-delivery", "MARK_COMMAND_SENT"), ("command-delivery", "CONFIRM_COMMAND_DISPATCH"),
                ("command-delivery", "HTTP_PULL"), ("command-delivery", "LORAWAN"), ("command-delivery", "LWM2M"),
                ("command-delivery", "SPARKPLUG"), ("update-management", "OTA"), ("event-sources", "MQTT5"),
                ("device-management", "DESIRED_CONFIGURATION"))]),
        activation=dict(status=status("ENFORCE", "3"), owners=owners("ENFORCE", 3), peer=owners("SHADOW", None)),
        refused=dict(tenant="claims-east", token="held-1", hold=HOLD, commands=[], batches=[], journal=[],
                     api=dict(batch=None, rejection=dict(code="CONTROL_HOLD"))),
        peer=accepted("claims-west", "dcb7-000000", "SHADOW", "WOULD_REFUSE", hold=HOLD),
        retried=accepted("claims-east", "dcb9-000000", "ENFORCE", "ADMITTED", released=True),
        delivered=dict(enforcing=dict(waiting=["HELD", 1, "SUCCESSFUL"], retried=["HELD", 1, "SUCCESSFUL"],
                                      live=[1, "SUCCESSFUL"]),
                       peer=dict(live=[1, "SUCCESSFUL"]), returned=dict(live=[1, "SUCCESSFUL"])),
        returned=dict(status=status("SHADOW", "4"), owners=owners("SHADOW", 4), peer=owners("SHADOW", None)))


# Every defect changes one observation, and must turn its own judge red and leave the others green.
DEFECTS = {
    "complete": {"pg": 15, "cleanup": False, "status": "skipped", "seconds.hold": 0, "seconds": {}},
    "artifacts": {"artifacts.tag": "v2.0.0-rc.2", "artifacts.commit": "b" * 40, "artifacts.refs": {},
                  "artifacts.manifest": "none", "artifacts.refs.operator": "v2.0.0-rc.1"},
    "paths": {"paths": recording()["paths"][1:], "paths.3.2": "DIRECT", "paths.1.3": "REFUSED"},
    "readiness": {"readiness.active": True, "readiness.tenant": "claims-west", "readiness.effectiveMode": "ENFORCE",
                  "readiness.blockers": [], "readiness.blockers.0.code": "PATH_OBSERVATION_MISSING"},
    "activation": {"activation.status.active": False, "activation.status.fenced": True, "activation.status.epoch": None,
                   "activation.status.phase": "RELEASE", "activation.status.commandAcknowledged": False,
                   "activation.owners.command-delivery": ["SHADOW", None], "activation.owners.device-management.1": 2},
    "isolation": {"activation.peer.command-delivery": ["ENFORCE", 3], "returned.peer.device-management.1": 3},
    "refusal": {"refused.api": dict(batch=dict(token="held-1", accepted=1), rejection=None),
                "refused.api.rejection.code": "HELD_BY_OTHER", "refused.tenant": "claims-west",
                "refused.commands": [dict(token="dcb7-000000", device="apiprobe-device", batch="held-1")],
                "refused.batches": ["held-1"], "refused.journal": [["dcb7-000000"]]},
    "peer": {"peer.api": dict(batch=None, rejection=dict(code="CONTROL_HOLD")), "peer.hold.points.0.kind": "KEY",
             "peer.journal.0.3": "ADMITTED", "peer.journal.0.2": "ENFORCE", "peer.tenant": "claims-east", "peer.commands": []},
    "retry": {"retried.api": dict(batch=None, rejection=dict(code="CONTROL_HOLD")), "retried.token": "another",
              "retried.released": False, "retried.journal.0.2": "SHADOW", "retried.commands.0.device": "another",
              "retried.batches": [], "retried.journal": []},
    "delivery": {"delivered.enforcing.waiting.1": 0, "delivered.enforcing.retried.1": 2, "delivered.enforcing.live.0": 0,
                 "delivered.enforcing.waiting.0": "SENT", "delivered.enforcing.retried.0": "SENT",
                 "delivered.peer.live.0": 0, "delivered.returned.live.1": "SENT"},
    "returned": {"returned.status.active": True, "returned.status.phase": "QUEUED", "returned.status.requestedMode": "ENFORCE",
                 "returned.owners.command-delivery.0": "ENFORCE", "returned.status.effectiveMode": "ENFORCE"},
}
def planted(doc, path, value):
    # A round trip breaks shared references, so each defect changes exactly one observation.
    doc = target = json.loads(json.dumps(doc))
    *parts, last = [int(k) if k.isdigit() else k for k in path.split(".")]
    for key in parts:
        target = target[key]
    target[last] = value
    return doc


def red(name, fn):
    try:
        fn()
    except (ValueError, KeyError):
        return
    raise AssertionError("surviving defect: " + name)


def receipts(good):
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        companion, receipt = (directory / ("claims-qualification" + s) for s in (".json", ".receipt"))

        def write(data):
            companion.write_bytes(data)
            receipt.write_bytes(f"{SESSION} claims-qualification passed {q.digest(data)}\n".encode())

        def verify():
            q.verify(directory, SESSION)

        raw = json.dumps(good).encode()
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
        for old, new in ((b"{", b'{"session":"stale",'), (b'"cleanup": true', b'"cleanup": false'),
                         (b'"pg": 16', b'"pg": 16, "skipped": true')):
            q.check(old in raw, "stale replay anchor")
            write(raw.replace(old, new, 1))
            red("rehash invalid evidence", verify)
        write(raw)
        red("stale receipt", lambda: q.verify(directory, SESSION.replace("1234.2", "1234.3")))
        verify()


def run():
    good = recording()
    q.validate(good, SESSION)
    red("session", lambda: q.validate({**good, "session": SESSION.replace(".2 ", ".1 ")}, SESSION))
    if DEFECTS.keys() != q.JUDGES.keys():
        raise AssertionError("a judge has no planted defect")
    for name, defects in DEFECTS.items():
        for path, value in defects.items():
            doc = planted(good, path, value)
            failed = [judge for judge in q.JUDGES if not q.judge(judge, doc)]
            if failed != [name]:
                raise AssertionError(f"{path}: expected only {name} to turn red, got {failed}")
            red(path, lambda: q.validate(doc, SESSION))
        print("green -> red", name)
    receipts(good)
    print(f"PASS: {len(q.JUDGES)} judges, {sum(map(len, DEFECTS.values()))} single-field defects, receipt replay")
