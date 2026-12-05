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
		`--- PASS: TestFencePostgresOwnershipAndWriterExclusion (`,
		`grep -q -- '--- SKIP' <<<"$fence_pg_out"`,
	} {
		require.True(t, strings.Contains(string(script), required), "real-server gate lacks %q", required)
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
	for _, statement := range fenceGrants(serving, operator, "fence-registrar") {
		if !strings.HasPrefix(statement, "GRANT ") || !strings.Contains(statement, `"fence-serving"`) {
			continue
		}
		require.Contains(t, []string{
			`GRANT USAGE ON SCHEMA dc_rollout_fence TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO "fence-serving"`,
			`GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(text) TO "fence-serving"`,
		}, statement)
	}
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
	for _, statement := range []string{readFloorsSQL, checkWriterSQL, enforceWriterSQL, advertiseSQL, readEvidenceSQL, inventoryBlockersSQL, evaluateInventorySQL} {
		require.Contains(t, statement, "SECURITY DEFINER")
		require.Contains(t, statement, "SET search_path = pg_catalog, dc_rollout_fence, pg_temp")
	}
	require.Contains(t, evaluateInventorySQL, "WHERE f.level < EXCLUDED.level")
	require.Contains(t, evaluateInventorySQL, "IF v_blockers = '[]'::jsonb")
	require.Contains(t, preserveFloorSQL, "NEW.level < OLD.level")
	require.Contains(t, advertiseSQL, "clock_timestamp()")
	require.Contains(t, advertiseSQL, "a.incarnation = p_incarnation AND a.trusted")
	require.Contains(t, advertiseSQL, "AND a.image_digest = p_digest AND a.level = p_level")
}

// A release that wires a floor consumer must first account for every writer:
// epoch acknowledgement and database guard acknowledgement are required before
// the raise can safely drive a feature.
func TestFenceReleaseRequiresEpochAndGuardAcknowledgementsBeforeFloorConsumers(t *testing.T) {
	root := filepath.Join("..", "..", "..", "backend")
	allowed := map[string]bool{
		"cli/bootstrap/areadbrole.go":             true,
		"cli/bootstrap/rolloutfence.go":           true,
		"cli/bootstrap/rolloutfence_inventory.go": true,
		"cli/bootstrap/rolloutfencedb.go":         true,
		"cli/cmd/rollout_fence.go":                true,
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
			t.Errorf("%s imports the rollout fence: epoch and database guard acknowledgements are required before enabling floor consumers", rel)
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
