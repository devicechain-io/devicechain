// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestFencePostgresCIRequiresTheLiveSuite(t *testing.T) {
	script, err := os.ReadFile("../../../hack/migration-diff.sh")
	require.NoError(t, err)
	for _, required := range []string{
		`-run Postgres ./rolloutfence`,
		`names="$(read_witnesses rollout-fence)"`,
		`require_witness_passes "$fence_pg_out" "$names"`,
		`grep -q -- '--- SKIP' <<<"$fence_pg_out"`,
	} {
		require.True(t, strings.Contains(string(script), required), "real-server gate lacks %q", required)
	}
	// The names the gate requires live in one list file.
	witnesses, err := os.ReadFile("../../../hack/witnesses/rollout-fence.txt")
	require.NoError(t, err)
	for _, required := range []string{
		"\nTestFencePostgresOwnershipAndWriterExclusion\n",
		"\nTestFencePostgresOwnershipAndWriterExclusion/pending_operation_and_guard_acknowledgements\n",
	} {
		require.Contains(t, "\n"+string(witnesses), required, "the real-server gate's witness list lacks a test")
	}
	allowlist, err := os.ReadFile("../../../hack/silent-skip-allowlist.txt")
	require.NoError(t, err)
	require.Contains(t, string(allowlist), "github.com/devicechain-io/dc-microservice/rolloutfence TestFencePostgresOwnershipAndWriterExclusion # ")
}

func TestFenceRaiseRetriesOnlyLockTimeout(t *testing.T) {
	timeout := &pgconn.PgError{Code: "55P03"}
	attempts := 0
	err := retryRaise(t.Context(), func(ctx context.Context) error {
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		attempts++
		return timeout
	})
	require.ErrorIs(t, err, ErrWritersBusy)
	require.ErrorContains(t, err, "writers busy, retry")
	require.Equal(t, 3, attempts)

	attempts = 0
	require.NoError(t, retryRaise(t.Context(), func(context.Context) error {
		attempts++
		if attempts == 1 {
			return timeout
		}
		return nil
	}))
	require.Equal(t, 2, attempts)

	attempts = 0
	require.ErrorIs(t, retryRaise(t.Context(), func(context.Context) error {
		attempts++
		return ErrLowerFloor
	}), ErrLowerFloor)
	require.Equal(t, 1, attempts)
}

func TestFenceServingGrantsAreExecuteOnly(t *testing.T) {
	const serving = "fence-serving"
	const operator = "fence-operator"
	grants := append(fenceSchemaGrants(serving, operator, "fence-registrar"), fenceRoutineGrants(serving, operator, "fence-registrar")...)
	for _, statement := range grants {
		if !strings.HasPrefix(statement, "GRANT ") || !strings.Contains(statement, `"fence-serving"`) {
			continue
		}
		require.Contains(t, []string{
			`GRANT USAGE ON SCHEMA dc_rollout_fence TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floor_state(text) TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(text) TO "fence-serving"`,
		}, statement)
	}
}

// Every definer routine is installed with the routines, each approved by name
// and owner in core/rdb; the tables and their trigger functions are not definers.
func TestFenceLedgerSchemaHasNoDefinerRoutine(t *testing.T) {
	for _, statement := range fenceLedgerSchema {
		require.NotContains(t, strings.ToUpper(statement), "SECURITY DEFINER", statement)
	}
	definers := 0
	for _, statement := range fenceRoutines {
		if strings.Contains(statement, "SECURITY DEFINER") {
			definers++
		}
	}
	require.Equal(t, 16, definers, "every definer routine is installed with the routines, and approved by rdb")
}

func TestFenceCheckRequiresAnExistingTransaction(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.ErrorIs(t, CheckWriter(t.Context(), db, eventArea), ErrWriterTransaction)
}

func TestFenceWriterSQLUsesAuthenticatedGenerationAndLocksFloor(t *testing.T) {
	require.Contains(t, checkWriterSQL, "r.oid = w.principal AND r.rolname = w.role_name")
	require.Contains(t, checkWriterSQL, "r.rolname = session_user")
	require.Contains(t, checkWriterSQL, "FOR SHARE")
	require.Contains(t, checkWriterSQL, "v_level IS NULL OR v_level < v_floor")
}

func TestFenceDefinerRoutinesPinSearchPath(t *testing.T) {
	for _, statement := range []string{
		readFloorsSQL, readFloorStateSQL, checkWriterSQL, enforceWriterSQL, advertiseSQL, readEvidenceSQL,
		inventoryBlockersSQL, recordInventorySQL, prepareRaiseSQL, commitRaiseSQL, abortRaiseSQL,
		legacyEvaluateInventorySQL, registerGuardSQL, acknowledgeGuardSQL, guardGapsSQL,
	} {
		require.Contains(t, statement, "SECURITY DEFINER")
		require.Contains(t, statement, "SET search_path = pg_catalog, dc_rollout_fence, pg_temp")
	}
	require.Contains(t, commitRaiseSQL, "WHERE f.level < EXCLUDED.level")
	require.Contains(t, commitRaiseSQL, "IF v_blockers = '[]'::jsonb")
	require.Contains(t, preserveFloorSQL, "NEW.level < OLD.level")
	require.Contains(t, advertiseSQL, "clock_timestamp()")
	require.Contains(t, advertiseSQL, "a.incarnation = p_incarnation AND a.trusted")
	require.Contains(t, advertiseSQL, "AND a.image_digest = p_digest AND a.level = p_level")
}

func TestFenceInventoryUsesOneClockAfterTheRaiseLocks(t *testing.T) {
	locked := strings.Index(recordInventorySQL, "ORDER BY s.area FOR UPDATE")
	stamp := strings.Index(recordInventorySQL, "v_now := floor(extract(epoch FROM clock_timestamp())")
	require.GreaterOrEqual(t, locked, 0)
	require.Greater(t, stamp, locked, "a heartbeat committed while the raise waited must not look future-dated")
	require.Contains(t, recordInventorySQL, "p_inventory, p_lifetime, v_now)", "drain and freshness must share the locked timestamp")
}

func TestFenceStatusAssessesHeartbeatsAsOfTheSnapshot(t *testing.T) {
	require.Contains(t, statusQuery, "inventory_blockers_at(?, ?::jsonb, ?::jsonb, ?, ?)")
	require.Contains(t, inventoryBlockersSQL, "v_cutoff := p_now - p_lifetime")
	require.Contains(t, inventoryBlockersSQL, "a.last_seen > p_now")
}

func TestFenceDatabaseDistinguishesPodDepartureFromContainerExit(t *testing.T) {
	require.Contains(t, inventoryBlockersSQL, "p.state = 4 OR coalesce(live.incarnation, '') IN ('', p.incarnation)")
	require.Contains(t, recordInventorySQL, `p."State" = 4 OR coalesce(live."Incarnation", '') IN ('', a.incarnation)`)
}

// The fast release gate checks the database entry points. Migration-diff
// requires the matching real-server controls to pass on every supported major.
func TestFenceReleaseRequiresEpochAndGuardAcknowledgementsBeforeFloorConsumers(t *testing.T) {
	require.Contains(t, prepareRaiseSQL, "IF v_targets <> p_required THEN")
	require.Contains(t, prepareRaiseSQL, "SELECT o.epoch, o.targets INTO epoch, v_targets")
	require.Contains(t, prepareRaiseSQL, "VALUES (p_required, 'pending') RETURNING o.epoch INTO epoch")
	require.Contains(t, prepareRaiseSQL, "UPDATE dc_rollout_fence.fence_state SET revision = revision + 1")
	require.NotContains(t, prepareRaiseSQL, "INSERT INTO dc_rollout_fence.rollout_protocol_floors")
	require.NotContains(t, recordInventorySQL, "INSERT INTO dc_rollout_fence.rollout_protocol_floors")
	require.NotContains(t, legacyEvaluateInventorySQL, "INSERT INTO dc_rollout_fence.rollout_protocol_floors")
	require.Contains(t, checkWriterSQL, "WHERE state = 'pending' AND targets ? p_area")
	require.Contains(t, readFloorStateSQL, "WHERE o.state = 'pending'")
	require.Contains(t, acknowledgeGuardSQL, "AND dc_rollout_fence.guard_installed(area, protected_table)")
	require.Contains(t, guardGapsSQL, "g.ack_epoch IS DISTINCT FROM p_epoch")
	gaps := strings.Index(commitRaiseSQL, "IF EXISTS (SELECT FROM dc_rollout_fence.guard_gaps(p_epoch)) THEN")
	publish := strings.Index(commitRaiseSQL, "INSERT INTO dc_rollout_fence.rollout_protocol_floors")
	require.GreaterOrEqual(t, gaps, 0)
	require.Greater(t, publish, gaps)

	// Feature wiring adds an explicit allowance with its own guard controls.
	root := filepath.Join("..", "..", "..", "backend")
	allowed := map[string]bool{
		"cli/bootstrap/areadbrole.go":             true,
		"cli/bootstrap/rolloutfence.go":           true,
		"cli/bootstrap/rolloutfence_inventory.go": true,
		"cli/bootstrap/rolloutfencedb.go":         true,
		// The replay preflight reads process evidence and judges it (AssessEvidence); it reads
		// no floor and gates no write. Its controls are the envtest matrix in
		// replay_preflight_apiserver_test.go.
		"cli/bootstrap/replay_preflight.go": true,
		// Its production caller reads the ledger only through Activated and Inspect (a read-only
		// snapshot) and judges what it returns; it writes no floor and gates no write. Its
		// controls are the refusal matrix in replay_preflight_run_test.go.
		"cli/bootstrap/replay_preflight_run.go": true,
		"cli/cmd/rollout_fence.go":              true,
		// The replay manifest verifier parses the manifest document (ParseReplayManifest); it
		// opens no ledger, reads no floor and gates no write. Its controls are the refusal
		// matrix in cli/replaymanifest/verify_test.go.
		"cli/replaymanifest/verify.go": true,
		// dcctl's release entry point reads the manifest size bound and nothing else of the
		// fence. Its controls are cli/replaymanifest/release_test.go.
		"cli/replaymanifest/release.go": true,
		// The release pipeline's manifest generator and its command read the area list, the
		// protocol levels and the manifest encoding; they open no ledger, read no floor and
		// gate no write. Their controls are cli/replaymanifest/generate_test.go and
		// cmd/replaymanifest/main_test.go.
		"cli/replaymanifest/generate.go":                true,
		"cli/replaymanifest/cmd/replaymanifest/main.go": true,
		// The snapshot bulk-change writer gate. It is NOT an enabled floor consumer: nothing
		// outside tests constructs it, so no participant registers, no coordinator raises its
		// floor and every snapshot gate reads closed. TestSnapshotActivationHasNoProductionCaller
		// in device-management/model fails the moment a production caller appears, and wiring
		// one must bring the feature guard coverage this test asks for. Its refusal controls
		// are TestSnapshotWriterConvergence and TestSnapshotInterruptedUpgrade.
		"services/device-management/model/fleet_snapshot_activation.go": true,
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if rel == "core/rolloutfence" || entry.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || allowed[rel] {
			return nil
		}
		source, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		if importsRolloutFence(source) {
			t.Errorf("%s imports the rollout fence: add verified feature guard coverage before enabling this floor consumer", rel)
		}
		return nil
	})
	require.NoError(t, err)
}

func importsRolloutFence(source *ast.File) bool {
	for _, imp := range source.Imports {
		const path = "github.com/devicechain-io/dc-microservice/rolloutfence"
		if strings.Trim(imp.Path.Value, "\"`") == path {
			return true
		}
	}
	return false
}

func TestFenceReleaseDetectsAliasedFloorConsumers(t *testing.T) {
	parse := func(src string) *ast.File {
		file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", src, parser.ImportsOnly)
		require.NoError(t, err)
		return file
	}
	require.False(t, importsRolloutFence(parse("package service; import \"net/http\"")))
	require.True(t, importsRolloutFence(parse("package service; import fence \"github.com/devicechain-io/dc-microservice/rolloutfence\"")))
}
