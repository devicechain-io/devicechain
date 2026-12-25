# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Run against disposable PostgreSQL with DC_IT_PGHOST set, from any directory.

Each go test uses a private overlay. No tracked file or shared test DB schema
is patched. Require a green baseline and a failure of the named test itself.
"""
import json
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SCHEMA = "schema/migration_device_esim.go"
WRITER = "model/api_esim.go"
DELETE = "TestESIMOldDeleteAndRecreatePostgres"
PURGE = "TestESIMTenantIsolationAndPurgePostgres"
REPLAY = "TestESIMMigrationReplayPostgres"
MUTANTS = [
    ("warm read", SCHEMA, "return tx.Exec(installESIMReplacementTrigger)",
     'if err := tx.Exec(`ALTER TABLE devices ADD COLUMN broken text`).Error; err != nil { return err }; return tx.Exec(installESIMReplacementTrigger)',
     "TestTokenQuarantinePreservesAWarmPostgresSelectStar"),
    ("stale claim", WRITER, 'Where("NOT EXISTS (?)", live)', 'Where("false AND NOT EXISTS (?)", live)', DELETE),
    ("recreated device", WRITER, 'Select("device_esim.*").\n\t\t\tJoins("JOIN device_esim ON device_esim.tenant_id = devices.tenant_id AND device_esim.device_id = devices.id")',
     'Select("device_esim.tenant_id, devices.id AS device_id, device_esim.eid").Joins("JOIN device_esim ON device_esim.tenant_id = devices.tenant_id")', DELETE),
    ("first insert lock", WRITER, "SELECT pg_advisory_xact_lock(?)", "SELECT ?::bigint", "TestESIMConcurrentDuplicateIsRefusedPostgres"),
    ("conflict code", WRITER, "return false, ErrESIMIdentifierInUse", "return false, errESIMWrite", "TestESIMConcurrentDuplicateIsRefusedPostgres"),
    ("filter", "model/api_devices.go", "e.device_id = devices.id", "e.device_id <> devices.id", DELETE),
    ("import", "model/api_device_import.go", "existing, err := api.DevicesByToken(ctx, tokens)",
     "existing, err := api.DevicesByToken(ctx, tokens); for _, d := range existing { _ = clearESIMOnTx(api.RDB.DB(ctx), d.ID) }", "TestESIMImportPreservesObservation"),
    ("count", "model/api_devices.go", "pag = page", "pag = page; pag.TotalRecords++", DELETE),
    ("tenant key", SCHEMA, ";uniqueIndex:uix_device_esim_eid;uniqueIndex:uix_device_esim_iccid",
     ";uniqueIndex:uix_device_esim_iccid", PURGE),
    ("purge", SCHEMA, "return tx.Exec(installESIMReplacementTrigger)",
     'if err := tx.Exec(`CREATE OR REPLACE RULE keep_inventory AS ON DELETE TO device_esim DO INSTEAD NOTHING`).Error; err != nil { return err }; return tx.Exec(installESIMReplacementTrigger)', PURGE),
    ("replay", SCHEMA, "tx.AutoMigrate(", "tx.Migrator().CreateTable(", REPLAY),
    ("legacy replacement", SCHEMA, "WHERE tenant_id = NEW.tenant_id", "WHERE false AND tenant_id = NEW.tenant_id", REPLAY),
    ("device delete", "model/api_delete.go", "clearESIMOnTx(tx, id)", "clearESIMOnTx(tx, 0)", DELETE),
    ("replacement", "model/api_device_replacement.go", "clearESIMOnTx(tx, device.ID)", "clearESIMOnTx(tx, 0)",
     "TestReplaceDeviceForgetsTheOutgoingUnitsESIM"),
    ("cached replica", "model/api_cached.go", "loadESIM(capi.RDB.DB(ctx), found...)", "loadESIM(capi.RDB.DB(ctx))",
     "TestESIMWarmReplicaReadsCurrentObservation"),
    ("batch bound", WRITER, "Where(\"devices.id IN ?\", batch)", "Where(\"devices.id IN ?\", ids)", "TestESIMBatchBoundAndLiveJoin"),
]


def run(pattern, *flags):
    return subprocess.run(["go", "test", "-p", "2", "-tags", "integration", "-count=1",
                           "-timeout", "5m", "-v", "-run", f"^({pattern})$", *flags, "./model"],
                          cwd=ROOT, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)


def main():
    tests = sorted({entry[-1] for entry in MUTANTS})
    baseline = run("|".join(tests))
    if baseline.returncode or any(f"--- PASS: {test} " not in baseline.stdout for test in tests):
        raise SystemExit("Baseline failed or missing tests\n" + baseline.stdout[-3000:])
    failures = []
    with tempfile.TemporaryDirectory() as tmp:
        overlay = Path(tmp) / "overlay.json"
        for name, filename, old, new, test in MUTANTS:
            path = ROOT / filename
            original = path.read_text(encoding="utf-8")
            if original.count(old) != 1:
                raise SystemExit("Edit no longer matches exactly once: " + name)
            replacement = Path(tmp) / path.name
            replacement.write_text(original.replace(old, new), encoding="utf-8")
            overlay.write_text(json.dumps({"Replace": {str(path): str(replacement)}}), encoding="utf-8")
            result = run(test, "-overlay", str(overlay))
            if result.returncode and f"--- FAIL: {test} " in result.stdout:
                lines = result.stdout.splitlines()
                at = next(i for i, line in enumerate(lines) if f"--- FAIL: {test} " in line)
                reason = " | ".join(line.strip() for line in lines[max(0, at - 3):at] if line.strip())
                print("killed", name, "-", reason[:300])
            else:
                failures.append(name)
                print("not killed by these tests", name, result.stdout[-500:])
    raise SystemExit(bool(failures))


if __name__ == "__main__":
    main()
