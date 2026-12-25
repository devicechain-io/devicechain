#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Run and verify F6-S controls on one of the pinned migration-diff servers."""

import argparse
import copy
import json
import re
import subprocess
import sys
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
    "posting-dependencies": ("PostingSelection", DRIVE, 'Where("attempts > 0 AND last_error_code IN ?",',
                             'Where("attempts > 1 AND last_error_code IN ?",'),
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
    "settlement-page-protocol": ("SettlementPage", SETTLE, "AND (SELECT ` + fleetConfigSettlementSQL + ` FROM ` + o + ` p",
                                 "AND (SELECT ` + fleetConfigSettlementSQL + ` OR driver_protocol <= 2 FROM ` + o + ` p"),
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
    "group-device-membership-dropped": ("GroupPage", GROUP, 'Where("devices.id IN ?", ids)',
                                        'Where("devices.id > ?", 0)'),
    "orphan-probe-tombstones": ("OrphanOwners", ORPHAN, "(bool, error) {\n\tfor _, rows := range orphanAttributeHalves(tx) {",
                                "(bool, error) {\n\tfor _, rows := range []*gorm.DB{orphanAttributeHalves(tx)[0]} {"),
    "posting-reversal-batch-unposted": ("PostingReversals", REVERSAL,
                                        'Where(fleetPostedPredicate+" AND reverses_line_id IN ?", chunk)',
                                        'Where("reverses_line_id IN ?", chunk)'),
    "posting-reversed-by-unposted": ("PostingReversals", REVERSAL,
                                     'Where("reverses_line_id = ? AND "+fleetPostedPredicate, lineID).First(&contra)',
                                     'Where("reverses_line_id = ?", lineID).First(&contra)'),
    "settlement-close-guard": ("EvidenceClose", SETTLE, "Where(fleetEvidenceCompleteSQL(db)).\n\t\t\tUpdateColumns",
                               "UpdateColumns"),
    "settlement-unsettled-blocker": ("EvidenceClose", SETTLE, "(l.settlement IS NULL OR (l.settlement='AMBIGUOUS'",
                                     "(l.settlement IS NOT NULL AND (l.settlement='AMBIGUOUS'"),
    "hold-fence": ("HoldAfterATransition", DRIVE, 'fleetFence(tx, fleetOpKey(op.TenantId, op.ID), true, "HOLD")',
                   'fleetFence(tx, fleetOpKey(op.TenantId, op.ID+1), true, "HOLD")'),
    "hold-runtime-lock": ("HoldAfterARecovery", DRIVE,
                          'row := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("operation_id").',
                          'row := tx.Select("operation_id").'),
}


# Where one assertion compares several fields, the plant must break the field it names, not any of
# them: a failure elsewhere in the combined struct (or a fixture that drifted) is not a kill.
FIELDS = {
    "group-source": ("Pairs", "Triple"),
    "group-device-lookup": ("Pairs", "Triple"),
    "group-device-membership-dropped": ("Triple",),
    "orphan-probe-tombstones": ("TombstoneOnly",),
    "posting-due-clock": ("Due",),
    "posting-due-order": ("Due",),
    "posting-dependencies": ("Dependencies",),
    "posting-unposted-count": ("Unposted",),
    "posting-admission-count": ("Admission",),
    "posting-planned-probe": ("Remaining",),
    "posting-reversal-batch": ("Reversed",),
    "posting-reversal-batch-unposted": ("PlannedOnlyDone",),
    "posting-reversed-by": ("ReversingID",),
    "posting-reversed-by-unposted": ("PlannedOnlyContra",),
    "posting-competing-reversal": ("WinnerID", "SelfCount"),
    "settlement-deadline": ("Settlements", "StillDue"),
    "settlement-due-tenant": ("DueTenants", "StillDue"),
    "settlement-overdue-probe": ("Overdue",),
}


def run_tests(output, log, pattern, overlay=None):
    cmd = ["go", "test", "-tags", "fleetpg", "-count=1", "-timeout=15m", "-json", "-run", pattern]
    if overlay:
        cmd += ["-overlay", str(overlay)]
    with (output / log).open("w", encoding="utf-8") as stream:
        code = subprocess.run(cmd + ["./model"], cwd=MODULE, stdout=stream, stderr=subprocess.STDOUT).returncode
    return code, (output / log).read_text(encoding="utf-8").splitlines()


def failure_summary(lines, tests=10, per_test=40, tail=40):
    """Say which tests failed in a `go test -json` log, with their captured output.

    The log lives in a temp dir that dies with the runner, so a red clean run must name its
    failures on stderr. A timeout panic may be tagged with a test name even though Go
    only emits a package-level fail event. Keep its running-tests list ahead of the dump.
    """
    outputs, failed, other = {}, [], []
    timeout, running = None, []
    in_running_tests = False
    for line in lines:
        try:
            event = json.loads(line)
        except ValueError:
            other.append(line)
            continue
        if not isinstance(event, dict):
            other.append(line)
            continue
        name = event.get("Test")
        action = event.get("Action")
        if action in ("output", "build-output"):
            text = event.get("Output", "").rstrip("\n")
            if text.startswith("panic: test timed out after "):
                timeout = text
            elif timeout and text == "\trunning tests:":
                in_running_tests = True
            elif in_running_tests:
                if text.startswith("\t\t"):
                    running.append(text.strip())
                else:
                    in_running_tests = False
            if name:
                outputs.setdefault(name, []).append(text)
            else:
                other.append(text)
        elif action == "fail" and name and name not in failed:
            failed.append(name)
    out = [timeout] if timeout else []
    if running:
        out.append("Running tests at timeout:")
        out.extend("    " + name for name in running[:tests])
        if len(running) > tests:
            out.append(f"... and {len(running) - tests} more running tests")
    for name in failed[:tests]:
        out.append("FAILED " + name)
        body = outputs.get(name, [])
        out.extend("    " + text for text in body[-per_test:])
    if len(failed) > tests:
        out.append(f"... and {len(failed) - tests} more failed tests")
    if not failed and not timeout:
        out.append("No individual test reported a failure. Last lines of the log:")
        out.extend("    " + text for text in other[-tail:])
    return "\n".join(out)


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
        # Anything a test printed with a file position that is not one of its own F6S lines is a
        # failure or a log from somewhere else (a cleanup's Errorf has no "Error Trace").
        "unexpected_failure": any(
            "Error Trace:" in line or line.startswith(("panic:", "fatal error:"))
            or (re.match(r"^\S+\.go:\d+: ", line) and not re.match(r"^\S+\.go:\d+: F6S ", line))
            for line in outputs),
        "log": log,
    }


def validate_report(report, major, image_id, commit, plants, fields=None, prefix=PREFIX):
    fields = FIELDS if fields is None else fields
    if (
        report["version"] != 1
        or report.get("commit") != commit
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
            pair["test"] != prefix + plants[name][0]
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
        if name in fields and not any(
            isinstance(bad["expected"], dict) and bad["expected"].get(k) != bad["observed"].get(k)
            for k in fields[name]
        ):
            raise ValueError(f"{name}: the plant broke a field other than {fields[name]}")


def run_controls(output, major, image_id, *, prefix=PREFIX, plants=PLANTS, fields=None):
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    # The report names a commit, so the tree that is built and mutated must be that commit.
    dirty = subprocess.check_output(
        ["git", "status", "--porcelain", "--", "backend", "go.work", "go.work.sum"], cwd=ROOT, text=True).strip()
    if dirty:
        raise ValueError("the working tree differs from HEAD, so the report would name the wrong commit: " + dirty)
    output.mkdir(parents=True, exist_ok=True)
    report = {"version": 1, "commit": commit, "postgres_major": major, "image_id": image_id, "pairs": []}
    try:
        clean = run_tests(output, "clean.jsonl", "^" + prefix)
        if clean[0] != 0:
            print(failure_summary(clean[1]), file=sys.stderr)
            raise ValueError(f"clean {prefix} suite failed; see clean.jsonl")
        with tempfile.TemporaryDirectory() as directory:
            scratch = Path(directory)
            for name, (test, file, old, new) in plants.items():
                source = MODULE / "model" / file
                original = source.read_text(encoding="utf-8")
                if original.count(old) != 1:
                    raise ValueError(f"{name}: source replacement must match exactly once in {file}")
                patched = scratch / file
                patched.write_text(original.replace(old, new, 1), encoding="utf-8")
                overlay = scratch / "overlay.json"
                overlay.write_text(json.dumps({"Replace": {str(source): str(patched)}}), encoding="utf-8")
                full_test = prefix + test
                log = name + ".jsonl"
                plant = run_tests(output, log, "^" + full_test + "$", overlay)
                planted = observation(plant, full_test, log)
                if plant[0] != 0 and planted["result"] == "missing":
                    print(f"{name}: {failure_summary(plant[1])}", file=sys.stderr)
                report["pairs"].append({
                    "plant": name,
                    "test": full_test,
                    "clean": observation(clean, full_test, "clean.jsonl"),
                    "planted": planted,
                })
    finally:
        (output / "report.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    validate_report(report, major, image_id, commit, plants, fields, prefix)
    elapsed = next(event["Elapsed"] for event in map(json.loads, reversed(clean[1]))
                   if event.get("Action") == "pass" and not event.get("Test"))
    print(f"{prefix} clean PASS at {commit} on PG{major} ({image_id}) in {elapsed:.3f}s")
    for name in plants:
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
    # A plant that breaks a different field of a combined assertion is not a kill of its own.
    ptest = PREFIX + "PostingSelection"
    ev = lambda due, adm: {"assertion": "a", "expected": {"Due": [1], "Admission": 3}, "observed": {"Due": due, "Admission": adm}}

    def struct_sample(outcome, evidence):
        lines = ["x_test.go:1: F6S server_version_num=160007", "x_test.go:2: F6S evidence " + json.dumps(evidence)]
        if outcome == "fail":
            lines.append("x_test.go:3: F6S assertion a")
        events = [{"Action": "output", "Test": ptest, "Output": line} for line in lines]
        events.append({"Action": outcome, "Test": ptest})
        return observation((int(outcome == "fail"), list(map(json.dumps, events))), ptest, outcome + ".jsonl")

    pplant = {"posting-due-clock": PLANTS["posting-due-clock"]}
    spair = {"plant": "posting-due-clock", "test": ptest, "clean": struct_sample("pass", ev([1], 3)),
             "planted": struct_sample("fail", ev([2], 3))}
    sgood = {"version": 1, "commit": commit, "postgres_major": 16, "image_id": image, "pairs": [spair]}
    validate_report(sgood, 16, image, commit, pplant)
    wrong = copy.deepcopy(sgood)
    wrong["pairs"][0]["planted"] = struct_sample("fail", ev([1], 4))
    try:
        validate_report(wrong, 16, image, commit, pplant)
    except ValueError:
        pass
    else:
        raise ValueError("accepted a plant that broke only another field")
    noisy = observation((1, [json.dumps({"Action": "output", "Test": ptest, "Output": "x_test.go:9: deadline error"}),
                             json.dumps({"Action": "fail", "Test": ptest})]), ptest, "noisy.jsonl")
    if not noisy["unexpected_failure"]:
        raise ValueError("a plain Errorf from a cleanup went unnoticed")
    # A red clean run must name the failed test and its output, and stay bounded.
    flaked = PREFIX + "Flaky"
    log = [json.dumps({"Action": "output", "Test": flaked, "Output": "x_test.go:7: deadline exceeded\n"}),
           json.dumps({"Action": "fail", "Test": flaked}),
           json.dumps({"Action": "output", "Test": PREFIX + "Fine", "Output": "quiet\n"}),
           json.dumps({"Action": "pass", "Test": PREFIX + "Fine"})]
    said = failure_summary(log)
    if "FAILED " + flaked not in said or "deadline exceeded" not in said or "quiet" in said:
        raise ValueError("the failure summary did not name the failed test and its output")
    many = [json.dumps({"Action": "fail", "Test": f"T{i}"}) for i in range(50)]
    if len(failure_summary(many).splitlines()) > 12:
        raise ValueError("the failure summary is not bounded")
    build = failure_summary(["# pkg", "build failed: undefined: x"])
    if "undefined: x" not in build:
        raise ValueError("a build failure with no failed test printed nothing")
    blocked = PREFIX + "PlantedBlock/waiting"
    log = [json.dumps({"Action": "output", "Test": blocked, "Output": line}) for line in (
        "panic: test timed out after 1s\n", "\trunning tests:\n", f"\t\t{blocked} (1s)\n",
        "\n", "goroutine 9 [chan receive]:\n",
    )]
    log.append(json.dumps({"Action": "fail", "Elapsed": 1.025}))
    if failure_summary(log) != f"panic: test timed out after 1s\nRunning tests at timeout:\n    {blocked} (1s)":
        raise ValueError("the timeout summary lost the running test or its duration")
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
