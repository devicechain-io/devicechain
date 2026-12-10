#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Run and verify F6-S controls on one of the pinned migration-diff servers."""

import argparse
import copy
import json
import re
import subprocess
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent
MODULE = ROOT / "backend/services/device-management"
PREFIX = "TestFleetPGBulkChange"

# Each replacement is scoped to one source file and must match exactly once. Overlays
# leave the checkout intact even if a control fails or the runner is interrupted.
GROUP = "api_group_targets.go"
ORPHAN = "api_attribute_orphans.go"
DRIVE = "api_fleet_operation_drive.go"
CONTROL = "api_fleet_operation_control.go"
REVERSAL = "api_fleet_reversal.go"
SETTLE = "api_fleet_settlement.go"
PLANTS = {
    "group-source": ("GroupPage", GROUP, 'Where("entity_relationships.source_id = ?", group.ID)',
                     'Where("entity_relationships.source_id >= ?", group.ID)'),
    "group-device-lookup": ("GroupPage", GROUP, 'Where("devices.id IN ?", ids)',
                            'Where("devices.id NOT IN ?", ids)'),
    "group-row-lock": ("GroupLock", "api_fleet_target_snapshots.go",
                       'read = tx.Clauses(clause.Locking{Strength: "KEY SHARE"})', "read = tx"),
    "orphan-owner-tenant": ("OrphanOwners", ORPHAN, "devices.tenant_id = entity_attributes.tenant_id AND ", ""),
    "orphan-tombstones": ("OrphanOwners", ORPHAN, 'Where("deleted_at IS NOT NULL").Where(clause.Expr{SQL: attributeOwnerMissing})',
                          'Where("deleted_at IS NULL").Where(clause.Expr{SQL: attributeOwnerMissing})'),
    "orphan-head-owner-tenant": ("OrphanHeads", ORPHAN, "devices.tenant_id = entity_attribute_generations.tenant_id AND ", ""),
    "orphan-head-discovery": ("OrphanHeads", ORPHAN, "[]any{&EntityAttribute{}, &AttributeGeneration{}}",
                             "[]any{&EntityAttribute{}}"),
    "posting-due-clock": ("PostingSelection", DRIVE, 'Where("next_attempt_at IS NOT NULL AND next_attempt_at <= ?",',
                          'Where("next_attempt_at IS NOT NULL AND next_attempt_at >= ?",'),
    "posting-due-order": ("PostingSelection", DRIVE, 'Select("id", "ordinal").Order("ordinal").Limit(limit).Find(&due)',
                          'Select("id", "ordinal").Order("ordinal DESC").Limit(limit).Find(&due)'),
    "posting-dependencies": ("PostingSelection", DRIVE, " AND attempts > 0 AND last_error_code IN ?",
                             " AND attempts > 1 AND last_error_code IN ?"),
    "posting-unposted-count": ("PostingSelection", "api_fleet_operation.go",
                               'fleetPlannedPredicate + " AND next_attempt_at IS NOT NULL"',
                               'fleetPlannedPredicate + " AND next_attempt_at IS NULL"'),
    "posting-admission-count": ("PostingSelection", CONTROL,
                                'Where("operation_id = ? AND "+fleetPlannedPredicate, op.ID).Count(&planned)',
                                'Where("operation_id <> ? AND "+fleetPlannedPredicate, op.ID).Count(&planned)'),
    "posting-planned-probe": ("PostingSelection", DRIVE,
                              'Where("operation_id = ? AND "+fleetPlannedPredicate, opID).\n\t\tLimit(1).Pluck',
                              'Where("operation_id <> ? AND "+fleetPlannedPredicate, opID).\n\t\tLimit(1).Pluck'),
    "posting-fence": ("PostingFence", "api_fleet_operation_post.go",
                      '// 1-2. The fence, shared, and the state under it.\n\t\tif err := fleetFence(tx, fleetOpKey(tenant, opID), true, "POST");',
                      '// 1-2. The fence, shared, and the state under it.\n\t\tif err := fleetFence(tx, fleetOpKey(tenant, opID+1), true, "POST");'),
    "posting-line-lock": ("PlannedLineLock", CONTROL,
                          'Scopes(fleetLineLockOrder).Pluck("id", &ids)', 'Order("id").Pluck("id", &ids)'),
    "posting-reversal-batch": ("PostingReversals", REVERSAL, " AND reverses_line_id IN ?", " AND reverses_line_id NOT IN ?"),
    "posting-reversed-by": ("PostingReversals", REVERSAL,
                            'Where("reverses_line_id = ? AND "+fleetPostedPredicate, lineID).First(&contra)',
                            'Where("reverses_line_id <> ? AND "+fleetPostedPredicate, lineID).First(&contra)'),
    "posting-competing-reversal": ("PostingReversals", REVERSAL, '+" AND id <> ?", origID, lineID)',
                                   '+" AND id = ?", origID, lineID)'),
    "settlement-page-redaction": ("SettlementPage", SETTLE,
                                  "AND l.posting='POSTED' AND l.evidence_revision IS NULL AND l.redacted_at IS NULL\n ORDER BY l.id LIMIT ?) l JOIN",
                                  "AND l.posting='POSTED' AND l.evidence_revision IS NULL\n ORDER BY l.id LIMIT ?) l JOIN"),
    "settlement-page-protocol": ("SettlementPage", SETTLE, "driver_protocol >= 1 AND driver_protocol <= ?",
                                 "driver_protocol >= 1 AND driver_protocol <= (? + 1)"),
    "settlement-first-report": ("SettlementReport", SETTLE, "ORDER BY first.revision ASC, first.id ASC",
                                "ORDER BY first.revision ASC, first.id DESC"),
    "settlement-first-revision": ("SettlementReport", SETTLE, "ORDER BY first.revision ASC, first.id ASC",
                                  "ORDER BY first.revision DESC, first.id ASC"),
    "settlement-deadline": ("SettlementDeadline", SETTLE, " AND l.settle_by <= ?", " AND l.settle_by >= ?"),
    "settlement-due-tenant": ("SettlementDeadline", SETTLE, " AND d.settle_by <= ?", " AND d.settle_by >= ?"),
    "settlement-overdue-probe": ("SettlementDeadline", "fleet_metrics.go", " AND settle_by < ? AND operation_id IN (?)",
                                 " AND settle_by > ? AND operation_id IN (?)"),
    "settlement-ambiguous-blocker": ("EvidenceClose", SETTLE, "(l.settlement='AMBIGUOUS' AND l.code<>'TARGET_ERASED')",
                                     "(l.settlement='AMBIGUOUS' AND l.code='TARGET_ERASED')"),
    "settlement-unsettled-blocker": ("EvidenceClose", SETTLE, "(l.settlement IS NULL OR (l.settlement='AMBIGUOUS'",
                                     "(l.settlement IS NOT NULL AND (l.settlement='AMBIGUOUS'"),
}


def run_tests(output, log, pattern, overlay=None):
    cmd = ["go", "test", "-tags", "fleetpg", "-count=1", "-timeout=15m", "-json", "-run", pattern]
    if overlay:
        cmd += ["-overlay", str(overlay)]
    with (output / log).open("w", encoding="utf-8") as stream:
        code = subprocess.run(cmd + ["./model"], cwd=MODULE, stdout=stream, stderr=subprocess.STDOUT).returncode
    return code, (output / log).read_text(encoding="utf-8").splitlines()


def observation(result, test, log):
    code, lines = result
    events = [json.loads(line) for line in lines]
    selected = [event for event in events if event.get("Test") == test]
    actions = [event["Action"] for event in selected if event["Action"] in ("pass", "fail", "skip")]
    outputs = [event["Output"].strip() for event in selected if event["Action"] == "output"]
    evidence = [json.loads(line.split("F6S evidence ", 1)[1]) for line in outputs if "F6S evidence " in line]
    versions = [int(line.rsplit("=", 1)[1]) for line in outputs if "F6S server_version_num=" in line]
    assertion_failure = len(evidence) == 1 and any(
        line.endswith("F6S assertion " + evidence[0]["assertion"]) for line in outputs)
    return {
        "result": actions[0] if len(actions) == 1 else "missing",
        "exit_code": code,
        "evidence": evidence[0] if len(evidence) == 1 else {},
        "server_version_num": versions[0] if len(versions) == 1 else 0,
        "assertion_failure": assertion_failure,
        "unexpected_failure": any(
            "Error Trace:" in line or line.startswith(("panic:", "fatal error:")) for line in outputs),
        "log": log,
    }


def validate_report(report, major, image_id, commit, plants):
    if (
        report["version"] != 1
        or report["commit"] != commit
        or not re.fullmatch(r"[0-9a-f]{40}", commit)
        or report["image_id"] != image_id
        or not re.fullmatch(r"sha256:[0-9a-f]{64}", image_id)
        or report["postgres_major"] != major
        or major not in (16, 17)
    ):
        raise ValueError("incorrect version, commit, pinned image or PostgreSQL major")
    names = [pair["plant"] for pair in report["pairs"]]
    if len(names) != len(plants) or set(names) != set(plants):
        raise ValueError("missing, duplicate or unexpected query/control pairs")
    for pair in report["pairs"]:
        name = pair["plant"]
        clean, planted = pair["clean"], pair["planted"]
        if (
            pair["test"] != PREFIX + plants[name][0]
            or clean["result"] != "pass"
            or clean["exit_code"] != 0
            or clean["assertion_failure"]
            or planted["result"] != "fail"
            or planted["exit_code"] != 1
            or not planted["assertion_failure"]
            or any(run["server_version_num"] // 10000 != major or run["unexpected_failure"] or not run["log"]
                   for run in (clean, planted))
        ):
            raise ValueError(f"{name}: missing clean PASS or planted assertion failure on PG{major}")
        good, bad = clean["evidence"], planted["evidence"]
        if (
            not good.get("assertion")
            or good["assertion"] != bad.get("assertion")
            or good["expected"] != good["observed"]
            or good["expected"] != bad["expected"]
            or bad["expected"] == bad["observed"]
        ):
            raise ValueError(f"{name}: the plant did not violate the clean run's assertion")


def run_controls(output, major, image_id):
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    output.mkdir(parents=True, exist_ok=True)
    report = {"version": 1, "commit": commit, "postgres_major": major, "image_id": image_id, "pairs": []}
    try:
        clean = run_tests(output, "clean.jsonl", "^" + PREFIX)
        if clean[0] != 0:
            raise ValueError("clean F6-S suite failed; see clean.jsonl")
        with tempfile.TemporaryDirectory() as directory:
            scratch = Path(directory)
            for name, (test, file, old, new) in PLANTS.items():
                source = MODULE / "model" / file
                original = source.read_text(encoding="utf-8")
                if original.count(old) != 1:
                    raise ValueError(f"{name}: source replacement must match exactly once in {file}")
                patched = scratch / file
                patched.write_text(original.replace(old, new, 1), encoding="utf-8")
                overlay = scratch / "overlay.json"
                overlay.write_text(json.dumps({"Replace": {str(source): str(patched)}}), encoding="utf-8")
                full_test = PREFIX + test
                log = name + ".jsonl"
                plant = run_tests(output, log, "^" + full_test + "$", overlay)
                report["pairs"].append({
                    "plant": name,
                    "test": full_test,
                    "clean": observation(clean, full_test, "clean.jsonl"),
                    "planted": observation(plant, full_test, log),
                })
    finally:
        (output / "report.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    validate_report(report, major, image_id, commit, PLANTS)
    for name in PLANTS:
        print(f"KILLED {name}")


def self_test():
    commit, image = "a" * 40, "sha256:" + "b" * 64
    test = PREFIX + "GroupLock"

    def sample(outcome, observed):
        evidence = {"assertion": "lock", "expected": "55P03", "observed": observed}
        lines = ["F6S server_version_num=160007", "F6S evidence " + json.dumps(evidence)]
        if outcome == "fail":
            lines.append("F6S assertion lock")
        events = [{"Action": "output", "Test": test, "Output": line} for line in lines]
        events.append({"Action": outcome, "Test": test})
        return observation((int(outcome == "fail"), list(map(json.dumps, events))), test, outcome + ".jsonl")

    pair = {"plant": "group-row-lock", "test": test, "clean": sample("pass", "55P03"), "planted": sample("fail", "")}
    plants = {"group-row-lock": PLANTS["group-row-lock"]}
    good = {"version": 1, "commit": commit, "postgres_major": 16, "image_id": image, "pairs": [pair]}
    validate_report(good, 16, image, commit, plants)
    for label, change in {
        "missing pair": lambda r: r["pairs"].clear(),
        "duplicate pair": lambda r: r["pairs"].append(pair),
        "wrong major": lambda r: r["pairs"][0]["clean"].update(server_version_num=170001),
        "wrong image": lambda r: r.update(image_id="unverified"),
        "skipped plant": lambda r: r["pairs"][0]["planted"].update(result="skip"),
        "failed baseline": lambda r: r["pairs"][0]["clean"].update(result="fail"),
        "surviving plant": lambda r: r["pairs"][0]["planted"].update(result="pass"),
        "unrelated failure": lambda r: r["pairs"][0]["planted"].update(assertion_failure=False),
        "setup failure": lambda r: r["pairs"][0]["planted"].update(unexpected_failure=True),
        "unchanged observation": lambda r: r["pairs"][0]["planted"]["evidence"].update(observed="55P03"),
    }.items():
        bad = copy.deepcopy(good)
        change(bad)
        try:
            validate_report(bad, 16, image, commit, plants)
        except ValueError:
            continue
        raise ValueError(f"accepted report with {label}")
    print("F6-S report self-test PASS")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--self-test", action="store_true")
    parser.add_argument("--pg-major", type=int, choices=(16, 17))
    parser.add_argument("--image-id", help="Docker image ID observed on the pinned server container")
    parser.add_argument("--output", type=Path, help="destination for report.json and per-run JSON logs")
    args = parser.parse_args()
    if args.self_test:
        self_test()
    elif args.pg_major and args.image_id and args.output:
        run_controls(args.output, args.pg_major, args.image_id)
    else:
        parser.error("supply --self-test or --pg-major, --image-id and --output")


if __name__ == "__main__":
    main()
