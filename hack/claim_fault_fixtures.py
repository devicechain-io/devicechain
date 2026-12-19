#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Judge claims fault observations from the live driver or offline recordings."""

import argparse
from contextlib import contextmanager
import json
import subprocess
import sys

# The field is measured by the same probe before, during and after each plant.
# The planted value is required before a negative result counts as detected.
CONTROLS = {
    "dm-stage-bypass": ("stagedLegacyWrites", 0, 1),
    "cd-old-guard": ("validDispatches", 1, 0),
    "nonce-validation": ("staleNonceHandoffs", 0, 1),
    "stale-floor": ("staleFloorHandoffs", 0, 1),
    "final-handoff": ("postHoldHandoffs", 0, 1),
    "short-ota-drain": ("commitsBeforeCapabilityExpiry", 0, 1),
    "projection-loss": ("effectsWithoutProjection", 0, 1),
    "replayed-ack": ("recreatedTenantOldAcks", 0, 1),
    "holder-loss": ("holderAfterRemoval", "TENANT", "FORMER_HOLDER"),
    "agent-elevation": ("agentClass", "OPTIMIZATION", "MANUAL"),
    "mint-allowance": ("bridgeMints", 1, 0),
    "definer-drift": ("bridgeStarts", 1, 0),
    "unknown-digest": ("unverifiedWriterBlockers", 1, 0),
    "tenant-floor-load": ("floorMilliseconds", 1999, 2000),
    "parked-backlog": ("currentEnforceVerdicts", 1, 0),
}
TRANSPORTS = {"mqtt", "lwm2m", "http", "sparkplug", "lpwan"}
BARRIERS = ("PREPARE", "QUIESCE", "COMMIT", "device-management", "command-delivery")
MAX_BRIDGE_OTA_SECONDS = 15 * 60


def check(condition, reason):
    if not condition:
        raise ValueError(reason)


def number(value, expected):
    return type(value) is int and value == expected


def judge_control(name, evidence):
    field, healthy, _ = CONTROLS[name]
    actual = evidence.get(field)
    if name == "tenant-floor-load":
        return (number(evidence.get("tenantCount"), 130)
                and type(actual) is int and 0 < actual < 2000)
    if name == "parked-backlog" and not number(evidence.get("parkedRows"), 5000):
        return False
    return type(actual) is type(healthy) and actual == healthy


def judge_blocked(row):
    return (row.get("refused") is True and row.get("policyChanged") is False
            and all(number(row.get(k), 0) for k in ("requests", "events", "stages", "epochs")))


def judge_grants(row, step, outstanding):
    """Require live grant identities, an independently observed PREPARE and zero commits."""
    ids = row.get("outstanding")
    if step == "HELD":
        start, end = row.get("otaIssuedAt"), row.get("otaExpiresAt")
        if type(start) is not int or type(end) is not int or start <= 0 or end - start != MAX_BRIDGE_OTA_SECONDS:
            return False
    if step == "DRAIN" and not outstanding:
        start, end = row.get("issuersQuiescedAt"), row.get("observedAt")
        if type(start) is not int or type(end) is not int or start <= 0 or end - start < MAX_BRIDGE_OTA_SECONDS:
            return False
    return (row.get("step") == step and isinstance(ids, dict) and ids.keys() == set(outstanding)
            and all(isinstance(item, str) and item for item in ids.values())
            and len(set(ids.values())) == len(ids)
            and number(row.get("commits"), 0) and number(row.get("handoffs"), 0))


def judge_peer(samples, peer):
    """Keep an ordinary SHADOW write witness at each required activation barrier."""
    steps = ("ready", *BARRIERS, "active", "returned")
    if not isinstance(samples, list) or len(samples) != len(steps):
        return False
    ids = set()
    for step, sample in zip(steps, samples):
        effect = sample.get("effectID")
        if (sample.get("step") != step or sample.get("tenant") != peer or sample.get("mode") != "SHADOW"
                or "epoch" not in sample
                or sample["epoch"] is not None or not isinstance(effect, str) or not effect or effect in ids):
            return False
        ids.add(effect)
    return True


def judge_effects(evidence):
    witnesses = evidence.get("effects")
    expected = {"humanDirect", "unheldBulk", "otaDownload", *TRANSPORTS}
    if not isinstance(witnesses, dict) or witnesses.keys() != expected:
        return False
    ids = list(witnesses.values())
    return (all(isinstance(item, str) and item for item in ids) and len(set(ids)) == len(ids)
            and isinstance(evidence.get("peer"), str) and bool(evidence["peer"])
            and judge_peer(evidence.get("peerTraffic"), evidence["peer"])
            and evidence.get("holderAfterRemoval") == "TENANT")


def judge_legacy(row, area, pod):
    return (row.get("area") == area and row.get("pod") == pod and number(row.get("claims"), 0)
            and number(row.get("handoffs"), 0)
            and (row.get("sqlstate") == "DCC01" if area == "device-management"
                 else row.get("refused") is True))


def sample(driver, operation, name, env):
    reply = json.loads(subprocess.check_output((driver, operation, name), env=env, timeout=900))
    check(isinstance(reply, dict) and "skipped" not in reply and reply.get("control") == name,
          f"{name}: {operation} supplied no control evidence")
    return reply


def check_control(name, before, planted, after):
    field, _, damage = CONTROLS[name]
    check(judge_control(name, before), f"{name}: unplanted control is red")
    measured = planted.get(field)
    if name == "tenant-floor-load":
        ran = (number(planted.get("tenantCount"), 130) and type(measured) is int
               and measured >= damage)
    else:
        ran = type(measured) is type(damage) and measured == damage
    if name == "parked-backlog":
        ran = ran and number(planted.get("parkedRows"), 5000)
    check(ran, f"{name}: missing planted observation")
    check(not judge_control(name, planted), f"{name}: planted defect survived")
    check(judge_control(name, after), f"{name}: restored control is red")


@contextmanager
def driver_plant(driver, name, env):
    try:
        subprocess.run((driver, "plant", name), env=env, check=True, timeout=900, stdout=subprocess.DEVNULL)
        yield
    finally:
        subprocess.run((driver, "restore", name), env=env, check=True, timeout=900, stdout=subprocess.DEVNULL)


def live_control(driver, name, evidence, env, native_plant=None):
    before = sample(driver, "control", name, env)
    check(judge_control(name, before), f"{name}: unplanted control is red")
    plant = native_plant() if native_plant is not None else driver_plant(driver, name, env)
    with plant:
        planted = sample(driver, "control", name, env)
    after = sample(driver, "control", name, env)
    with evidence.open("a", encoding="utf-8") as stream:
        stream.write(json.dumps({"control": name, "before": before, "planted": planted, "after": after}) + "\n")
    check_control(name, before, planted, after)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("judge", choices=("blocked", "grants", "effects", "legacy"))
    parser.add_argument("args", nargs="*")
    args = parser.parse_args()
    judge = {"blocked": judge_blocked, "grants": judge_grants,
             "effects": judge_effects, "legacy": judge_legacy}[args.judge]
    row = json.load(sys.stdin)
    check(judge(row, *args.args) if args.judge != "grants" else judge(row, args.args[0], args.args[1:]),
          f"{args.judge} evidence failed")


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError) as exc:
        sys.exit(f"claim fault fixtures: {exc}")
