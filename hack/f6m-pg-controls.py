#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Run independent snapshot-planner controls on a pinned migration-diff server."""

import argparse
import runpy
from pathlib import Path


PREFIX = "TestFleetPGSnapshotPlan"
PLANNER = "api_fleet_snapshot_planning.go"
OPERATION = "api_fleet_operation.go"
POST = "api_fleet_operation_post.go"
POST_FENCE = """		if !api.fleetCanPost(&op) || op.Dispatch != FleetDispatchRunning || op.ExecutionEpoch != lease.Epoch || op.Grantee != lease.Grantee {
			return abandon(FleetPostFenceRefused)
		}"""
PLANTS = {
    "replay": ("Replay", PLANNER, "if op.RequestDigest != digest || op.ContractVersion != input.contractVersion() {", 'if op.RequestDigest == "" {'),
    "checkpoint": ("AfterCommit", PLANNER, '"planning_cursor": after + count', '"planning_cursor": after'),
    "double-charge": ("AfterCommit", OPERATION, 'Where("operation_id NOT IN (?)", excluded)',
                      'Where("operation_id NOT IN (?) OR true", excluded)'),
    "missing-reservation": ("AfterCommit", OPERATION, "dispatch = ? OR plan_digest <> ''",
                            "dispatch <> ? AND plan_digest <> ''"),
    "rollback": ("Rollback", PLANNER, "if err := beforeCommit(tx); err != nil {\n\t\t\t\t\treturn err",
                 "if err := beforeCommit(tx); err != nil {\n\t\t\t\t\treturn nil"),
    "duplicate-ordinal": ("Duplicate", PLANNER, "tx.Create(&lines).Error",
                          "tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&lines).Error"),
    "incomplete": ("Incomplete", PLANNER, "if !snap.Complete() {", "if snap.DeviceCount < 0 {"),
    "source-verification": ("SourceVerification", PLANNER, "if sourceDigest != durableDigest || (after+n == op.TargetCount && sourceDigest != op.PlanningDigest.String) {",
                            "if durableDigest != op.PlanningDigest.String {"),
    "durable-verification": ("DurableVerification", PLANNER, "if sourceDigest != durableDigest || (after+n == op.TargetCount && sourceDigest != op.PlanningDigest.String) {",
                             'if durableDigest == "" || (after+n == op.TargetCount && sourceDigest != op.PlanningDigest.String) {'),
    "verified-erasure": ("VerifiedErasure", PLANNER, "if counter.PlanGeneration != 1 {", "if counter.PlanGeneration < 1 {"),
    "expiry-prefix": ("ExpiryRace", PLANNER, "if len(ids) > 0 {", "if len(ids) > fleetSnapshotPlanCap {"),
    "concurrent-reservation": ("ConcurrentReservation", PLANNER, 'err := tx.Where("token = ?", token).First(&op).Error',
                               'err := tx.Where("token <> ?", token).Where("token = ?", token).First(&op).Error'),
    "pre-start": ("PreStart", POST, POST_FENCE, POST_FENCE.replace("op.Dispatch != FleetDispatchRunning || ", "")),
    "direct-post": ("DirectPost", POST, POST_FENCE,
                    POST_FENCE.replace("!api.fleetCanPost(&op) || ", "")),
    "rolling-upgrade-range": ("RollingUpgrade", "api_fleet_selection.go", "return fleetDueLinesInRange(db, op, limit, &bounds)",
                              "return fleetDueLinesInRange(db, op, limit, nil)"),
    "driver-skip": ("DriverSkip", "api_fleet_operation_drive.go", "err := api.RDB.DB(ctx).Scopes(api.fleetDriverScope).",
                    "err := api.RDB.DB(ctx).Where(\"dispatch = ?\", FleetDispatchRunning)."),
    "background-recovery": ("AbandonedRecovery", "api_fleet_operation_control.go",
                            "dropped, err := api.expireFleetSnapshotPlans(ctx, seen, 100)",
                            "dropped, err := 0, error(nil); _ = seen"),
    "recovery-discovery": ("SealedRecovery", "api_fleet_expiry_sweep.go",
                           "{fleetExpiryCandidates, fleetSnapshotPlanExpiryCandidates, ", "{fleetExpiryCandidates, "),
    "tombstone-retention": ("AbandonedRecovery", "api_fleet_retention.go",
                            "err := fleetRetentionProtocol(db).Select", "err := fleetDrivableScope(db).Select"),
    "foreground-erasure": ("ForegroundErasure", "api_fleet_erasure.go",
                            "return redactFleetDeviceLinesOnTx(tx, deviceID, false, nil)",
                            "return redactFleetDeviceLinesOnTx(tx, deviceID, true, nil)"),
}

FIELDS = {
    "replay": ("SourceConflict", "IntentConflict"),
    "checkpoint": ("Cursor", "Resumed"),
    "double-charge": ("Pending",),
    "missing-reservation": ("Pending",),
    "rollback": ("RolledBack", "Lines"),
    "duplicate-ordinal": ("SameCheckpoint",),
    "incomplete": ("NoHeader",),
    "expiry-prefix": ("Prefix", "Usage"),
    "concurrent-reservation": ("SameReady",),
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check-plants", action="store_true")
    parser.add_argument("--pg-major", type=int, choices=(16, 17))
    parser.add_argument("--image-id")
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    harness = runpy.run_path(str(Path(__file__).with_name("f6s-pg-controls.py")))
    if args.check_plants:
        model = harness["MODULE"] / "model"
        for name, (_, file, old, new) in PLANTS.items():
            if old == new or (model / file).read_text(encoding="utf-8").count(old) != 1:
                raise ValueError(f"{name}: replacement must change exactly one anchor in {file}")
        print(f"{len(PLANTS)} independent snapshot-planner replacements match")
    elif args.pg_major and args.image_id and args.output:
        harness["run_controls"](args.output, args.pg_major, args.image_id, prefix=PREFIX, plants=PLANTS, fields=FIELDS)
    else:
        parser.error("supply --check-plants or --pg-major, --image-id and --output")


if __name__ == "__main__":
    main()
