// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Startup exclusion against a real PostgreSQL: the bootstrap job as the schema owner, an `on` pod
// as the verify-only runtime login, and late v1.12 / `off` pods as the instance login.
package affinity_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/affinity"
	"github.com/devicechain-io/dc-device-state/affinity/affinitytest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// bootstrapped is an affinity instance after its bootstrap job, with an `on` pod's runtime
// database already verified by the verify-only manager.
func bootstrapped(t *testing.T) (*affinitytest.Fixture, *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	f := affinitytest.New(t)
	require.NoError(t, f.Bootstrap(ctx), "the bootstrap job")
	m, err := f.Serve(ctx)
	require.NoError(t, err, "the runtime login passes its own verify-only checks")
	return f, m.Database.WithContext(ctx)
}

func requirePermissionDenied(t *testing.T, err error, what string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.Error(t, err, what)
	require.True(t, errors.As(err, &pgErr), "%s: want a PostgreSQL refusal, got %v", what, err)
	require.Equal(t, "42501", pgErr.Code, "%s: want insufficient_privilege, got %v", what, err)
}

// A bootstrapped instance starts `on`: the marker binds it, the legacy login has no write path, and
// a fence that requires the exclusion can claim. The bootstrap job is idempotent.
func TestBootstrappedInstanceStartsOn(t *testing.T) {
	ctx := context.Background()
	f, db := bootstrapped(t)
	require.NoError(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy))
	require.NoError(t, f.Bootstrap(ctx), "a second run of the job over its own work")

	fence, err := affinity.NewFence(f.Instance)
	require.NoError(t, err)
	require.NoError(t, fence.RequireExclusion(f.Legacy))
	_, err = fence.Claim(ctx, db, "pod-a", affinity.RoutingVersion, 3, time.Minute)
	require.NoError(t, err, "a claim while the legacy login is excluded")
}

// The bar on late pods: once the instance is bootstrapped, the instance login — what a v1.12 pod
// and an `off` pod sign in as — cannot start device-state's owner-mode manager and cannot run the
// legacy projection SQL against any projection table, nor become a role that can.
func TestLatePodsOnTheInstanceLoginAreBarred(t *testing.T) {
	ctx := context.Background()
	f, _ := bootstrapped(t)

	off := f.Manager(f.Legacy, affinitytest.LegacyPassword, rdb.ModeOwner)
	// It cannot see the schema (information_schema lists only what a login holds a privilege on),
	// so it tries to create it and is refused; device-state's explainOffRefusal names both codes.
	var pgErr *pgconn.PgError
	err := off.ExecuteInitialize(ctx)
	require.True(t, errors.As(err, &pgErr), "an owner-mode start as the instance login: %v", err)
	require.Contains(t, []string{"42501", "42P06"}, pgErr.Code, "an owner-mode start as the instance login: %v", err)

	legacy := f.AsLegacy()
	for _, stmt := range []string{
		`INSERT INTO "device-state".device_states (tenant_id, device_token, created_at, updated_at) VALUES ('t', 'd', now(), now())`,
		`UPDATE "device-state".device_states SET updated_at = now()`,
		`DELETE FROM "device-state".device_states`,
		`TRUNCATE "device-state".device_states`,
		`UPDATE "device-state".latest_measurements SET updated_at = now()`,
		`DELETE FROM "device-state".latest_locations`,
		`DELETE FROM "device-state".latest_measurement_texts`,
		`DELETE FROM "device-state".dropped_measurements`,
		`UPDATE "device-state".projection_affinity_bucket_leases SET owner_id = NULL`,
		`DELETE FROM "device-state".projection_affinity_bootstrap`,
		`SET ROLE ` + rdb.QuoteIdentifier(f.Owner),
		`SET ROLE ` + rdb.QuoteIdentifier(f.Runtime),
	} {
		requirePermissionDenied(t, legacy.Exec(stmt).Error, stmt)
	}
}

// grantCase is one write path the legacy login may be given, and how to take it away again.
type grantCase struct {
	name  string
	grant []string
	undo  []string
	want  string // a fragment of the named path
}

func grantCases(f *affinitytest.Fixture) []grantCase {
	q := rdb.QuoteIdentifier
	legacy, owner := q(f.Legacy), q(f.Owner)
	writer := q(f.Instance + "_writer")
	return []grantCase{
		{"table INSERT", []string{`GRANT INSERT ON "device-state".device_states TO ` + legacy},
			[]string{`REVOKE INSERT ON "device-state".device_states FROM ` + legacy},
			`can INSERT "device-state".device_states`},
		{"inert without USAGE", []string{`GRANT DELETE ON "device-state".latest_measurements TO ` + legacy},
			[]string{`REVOKE DELETE ON "device-state".latest_measurements FROM ` + legacy},
			`can DELETE "device-state".latest_measurements`},
		{"column UPDATE", []string{`GRANT USAGE ON SCHEMA "device-state" TO ` + legacy,
			`GRANT UPDATE (updated_at) ON "device-state".device_states TO ` + legacy},
			[]string{`REVOKE UPDATE (updated_at) ON "device-state".device_states FROM ` + legacy,
				`REVOKE USAGE ON SCHEMA "device-state" FROM ` + legacy},
			`can UPDATE a column of "device-state".device_states`},
		{"PUBLIC", []string{`GRANT UPDATE ON "device-state".latest_locations TO PUBLIC`},
			[]string{`REVOKE UPDATE ON "device-state".latest_locations FROM PUBLIC`},
			`can UPDATE "device-state".latest_locations`},
		{"TRUNCATE", []string{`GRANT TRUNCATE ON "device-state".dropped_measurements TO ` + legacy},
			[]string{`REVOKE TRUNCATE ON "device-state".dropped_measurements FROM ` + legacy},
			`can TRUNCATE "device-state".dropped_measurements`},
		{"TRIGGER", []string{`GRANT TRIGGER ON "device-state".device_states TO ` + legacy},
			[]string{`REVOKE TRIGGER ON "device-state".device_states FROM ` + legacy},
			`can TRIGGER "device-state".device_states`},
		{"setval", []string{`GRANT UPDATE ON SEQUENCE "device-state".device_states_id_seq TO ` + legacy},
			[]string{`REVOKE UPDATE ON SEQUENCE "device-state".device_states_id_seq FROM ` + legacy},
			`can UPDATE (setval) sequence "device-state".device_states_id_seq`},
		{"schema CREATE", []string{`GRANT CREATE ON SCHEMA "device-state" TO ` + legacy},
			[]string{`REVOKE CREATE ON SCHEMA "device-state" FROM ` + legacy},
			`can CREATE in schema "device-state"`},
		{"inherited role", []string{`CREATE ROLE ` + writer + ` NOLOGIN`, `ALTER ROLE ` + legacy + ` INHERIT`,
			`GRANT INSERT ON "device-state".device_states TO ` + writer, `GRANT ` + writer + ` TO ` + legacy},
			[]string{`DROP OWNED BY ` + writer, `DROP ROLE ` + writer, `ALTER ROLE ` + legacy + ` NOINHERIT`},
			`can INSERT "device-state".device_states through role ` + writer},
		{"SET ROLE without INHERIT", []string{`CREATE ROLE ` + writer + ` NOLOGIN`,
			`GRANT INSERT ON "device-state".device_states TO ` + writer, `GRANT ` + writer + ` TO ` + legacy},
			[]string{`DROP OWNED BY ` + writer, `DROP ROLE ` + writer},
			`can INSERT "device-state".device_states through role ` + writer},
		{"pg_write_all_data", []string{`GRANT pg_write_all_data TO ` + legacy},
			[]string{`REVOKE pg_write_all_data FROM ` + legacy},
			`through role pg_write_all_data`},
		{"member of the schema owner", []string{`GRANT ` + owner + ` TO ` + legacy},
			[]string{`REVOKE ` + owner + ` FROM ` + legacy},
			`owns schema "device-state" through role ` + owner},
		{"owns a table", []string{`CREATE TABLE "device-state".legacy_side (id int)`,
			`ALTER TABLE "device-state".legacy_side OWNER TO ` + legacy},
			[]string{`DROP TABLE "device-state".legacy_side`},
			`owns "device-state".legacy_side`},
		{"owns a trigger's routine", []string{
			`CREATE FUNCTION public.legacy_hook() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$`,
			`ALTER FUNCTION public.legacy_hook() OWNER TO ` + legacy,
			`CREATE TRIGGER legacy_hook BEFORE INSERT ON "device-state".device_states FOR EACH ROW EXECUTE FUNCTION public.legacy_hook()`},
			[]string{`DROP TRIGGER legacy_hook ON "device-state".device_states`, `DROP FUNCTION public.legacy_hook()`},
			`which trigger legacy_hook on "device-state".device_states calls`},
		{"writes through a view", []string{
			`CREATE VIEW public.legacy_view AS SELECT * FROM "device-state".device_states`,
			`ALTER VIEW public.legacy_view OWNER TO ` + owner,
			`GRANT INSERT ON public.legacy_view TO ` + legacy},
			[]string{`DROP VIEW public.legacy_view`},
			`can INSERT view public.legacy_view, which reads "device-state".device_states`},
		{"superuser", []string{`ALTER ROLE ` + legacy + ` SUPERUSER`},
			[]string{`ALTER ROLE ` + legacy + ` NOSUPERUSER`}, `is a superuser`},
		{"CREATEROLE", []string{`ALTER ROLE ` + legacy + ` CREATEROLE`},
			[]string{`ALTER ROLE ` + legacy + ` NOCREATEROLE`}, `has CREATEROLE`},
	}
}

// The negative control the slice is judged by: keep a write path for the legacy login and `on`
// must refuse, naming it. Every path is given, checked, taken away and checked again on ONE
// instance, so each refusal is shown to come from that path alone — the instance passes before
// and after each one — and a claim through a fence requiring the exclusion is refused too: the
// check repeats wherever ownership is taken.
func TestOnRefusesWhileTheLegacyLoginCanWrite(t *testing.T) {
	ctx := context.Background()
	f, db := bootstrapped(t)
	admin := f.Super(f.Instance)
	fence, err := affinity.NewFence(f.Instance)
	require.NoError(t, err)
	require.NoError(t, fence.RequireExclusion(f.Legacy))
	require.NoError(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy), "the instance passes before any path is given")
	for i, c := range grantCases(f) {
		t.Run(c.name, func(t *testing.T) {
			f.Exec(admin, c.grant...)
			err := affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy)
			require.ErrorIs(t, err, affinity.ErrLegacyCanWrite)
			require.ErrorContains(t, err, fmt.Sprintf("projection.deviceAffinity=on refused: legacy database role %q", f.Legacy))
			var ex *affinity.ExclusionError
			require.True(t, errors.As(err, &ex))
			require.True(t, containsFragment(ex.Paths, c.want), "want a path containing %q, got %q", c.want, ex.Paths)

			_, err = fence.Claim(ctx, db, "pod-a", affinity.RoutingVersion, i%affinity.BucketCount, time.Minute)
			require.ErrorIs(t, err, affinity.ErrLegacyCanWrite, "a claim while the path is open")

			f.Exec(admin, c.undo...)
			require.NoError(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy), "the path taken away again")
		})
	}
}

func containsFragment(paths []string, fragment string) bool {
	for _, p := range paths {
		if strings.Contains(p, fragment) {
			return true
		}
	}
	return false
}

func TestOnRefusesLegacyWritesThroughStackedViews(t *testing.T) {
	ctx := context.Background()
	f, db := bootstrapped(t)
	admin := f.Super(f.Instance)
	legacy := rdb.QuoteIdentifier(f.Legacy)
	f.Exec(admin,
		`CREATE VIEW public.inner_state AS SELECT * FROM "device-state".device_states`,
		`CREATE VIEW public.outer_state AS SELECT * FROM public.inner_state`,
		`GRANT INSERT ON public.outer_state TO `+legacy)
	// PostgreSQL accepts the write even though the login has no write grant on the inner view.
	require.NoError(t, f.AsLegacy().Exec(`INSERT INTO public.outer_state
		(id, tenant_id, device_token, created_at, updated_at) VALUES (1, 't', 'd', now(), now())`).Error)
	err := affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy)
	require.ErrorIs(t, err, affinity.ErrLegacyCanWrite)
	require.ErrorContains(t, err, `can INSERT view public.outer_state, which reads "device-state".device_states`)
	fence, err := affinity.NewFence(f.Instance)
	require.NoError(t, err)
	require.NoError(t, fence.RequireExclusion(f.Legacy))
	_, err = fence.Claim(ctx, db, "pod-a", affinity.RoutingVersion, 3, time.Minute)
	require.ErrorIs(t, err, affinity.ErrLegacyCanWrite)
	f.Exec(admin, `REVOKE INSERT ON public.outer_state FROM `+legacy)
	require.NoError(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy))
}

func TestPurgeRoutineExecuteIsLimitedToTheInstanceLogin(t *testing.T) {
	ctx := context.Background()
	f, db := bootstrapped(t)
	admin := f.Super(f.Instance)
	const routine = `"device-state".lift_tenant_fence(text)`
	for _, role := range []string{rdb.QuoteIdentifier(f.Runtime), "pg_read_all_data"} {
		t.Run(role, func(t *testing.T) {
			f.Exec(admin, `GRANT EXECUTE ON FUNCTION `+routine+` TO `+role)
			_, err := f.Serve(ctx)
			require.ErrorContains(t, err, routine)
			require.ErrorContains(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy), routine)
			f.Exec(admin, `REVOKE EXECUTE ON FUNCTION `+routine+` FROM `+role)
			require.NoError(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy))
		})
	}
}

// The legacy role must be named and must exist, and the schema must exist: what cannot be
// verified refuses.
func TestUnverifiableExclusionRefuses(t *testing.T) {
	ctx := context.Background()
	f, db := bootstrapped(t)
	for _, legacy := range []string{"", f.Instance + "_nobody"} {
		require.ErrorIs(t, affinity.VerifyExclusion(ctx, db, legacy), affinity.ErrExclusionUnverifiable, "legacy %q", legacy)
	}
	other := affinitytest.New(t)
	db2 := other.Super(other.Instance)
	require.ErrorIs(t, affinity.VerifyExclusion(ctx, db2, other.Legacy), affinity.ErrExclusionUnverifiable, "no schema")
	require.ErrorIs(t, affinity.VerifyExclusion(ctx, db, f.Runtime), affinity.ErrLegacyCanWrite,
		"the runtime login named as the legacy role is its own login, and can write")
	// A pod signed in as the legacy login itself: it holds no write path into the schema, so only
	// the self check can refuse it — and it must, since that pod is a legacy pod.
	err := affinity.VerifyExclusion(ctx, f.AsLegacy(), f.Legacy)
	require.ErrorIs(t, err, affinity.ErrLegacyCanWrite)
	require.ErrorContains(t, err, "is this pod's own login")
}

// The marker: a migrated instance with no marker refuses `on`; the runtime login cannot write the
// marker, and a grant that lets it is refused; a marker of another instance refuses; and the job
// does not rewrite a marker that binds something else.
func TestMarker(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	require.NoError(t, f.Migrate(ctx))
	m, err := f.Serve(ctx)
	require.NoError(t, err)
	db := m.Database.WithContext(ctx)
	require.ErrorIs(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy), affinity.ErrNotBootstrapped)

	requirePermissionDenied(t, f.AsRuntime().Exec(`INSERT INTO projection_affinity_bootstrap (instance_id, protocol_version, `+
		`routing_version, bucket_count, topology, source_positions) VALUES (?, 1, 1, 16, '{}', '{}')`, f.Instance).Error,
		"the runtime login writing the marker")

	owner, done, err := f.OpenOwner(ctx)
	require.NoError(t, err)
	defer done()
	require.NoError(t, affinity.WriteMarker(ctx, owner, f.Marker()))
	require.NoError(t, affinity.VerifyStartup(ctx, db, f.Instance, f.Legacy))
	other := f.Marker()
	other.SourcePositions = []byte(`{"resolved-events":7}`)
	require.ErrorIs(t, affinity.WriteMarker(ctx, owner, other), affinity.ErrMarkerMismatch)
	require.ErrorIs(t, affinity.VerifyMarker(ctx, db, f.Instance+"x"), affinity.ErrMarkerMismatch)

	f.Exec(owner, `GRANT UPDATE ON projection_affinity_bootstrap TO `+rdb.QuoteIdentifier(f.Runtime))
	require.ErrorContains(t, affinity.VerifyMarker(ctx, db, f.Instance), "this pod's own login can [UPDATE] the bootstrap marker")
	f.Exec(owner, `REVOKE UPDATE ON projection_affinity_bootstrap FROM `+rdb.QuoteIdentifier(f.Runtime))
	require.NoError(t, affinity.VerifyMarker(ctx, db, f.Instance))
	f.Exec(owner, `GRANT UPDATE (source_positions) ON projection_affinity_bootstrap TO `+rdb.QuoteIdentifier(f.Runtime))
	require.ErrorContains(t, affinity.VerifyMarker(ctx, db, f.Instance), "this pod's own login can [UPDATE] the bootstrap marker")
	f.Exec(owner, `REVOKE UPDATE (source_positions) ON projection_affinity_bootstrap FROM `+rdb.QuoteIdentifier(f.Runtime))
	require.NoError(t, affinity.VerifyMarker(ctx, db, f.Instance))

	f.Exec(f.Super(f.Instance), `UPDATE "device-state".projection_affinity_bootstrap SET protocol_version = 2`)
	require.ErrorContains(t, affinity.VerifyMarker(ctx, db, f.Instance), "protocol version 2")
}

// The bootstrap job refuses to run as the legacy login BEFORE it migrates anything, so the schema
// is never created owned by the login every v1.12 pod holds. The control runs it as the owner.
func TestBootstrapRefusesTheLegacyLoginBeforeMigrating(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	asLegacy := func(ctx context.Context) error {
		return f.Manager(f.Legacy, affinitytest.LegacyPassword, rdb.ModeOwner).RunMigrate(ctx)
	}
	err := affinity.Bootstrap(ctx, asLegacy, f.OpenOwner, f.Marker(), f.Legacy, f.Legacy)
	require.ErrorContains(t, err, "refusing to run as the legacy instance login")
	var schemas int64
	require.NoError(t, f.Super(f.Instance).Raw(`SELECT count(*) FROM pg_namespace WHERE nspname = ?`, affinity.Schema).Scan(&schemas).Error)
	require.Zero(t, schemas, "nothing was migrated")
	require.NoError(t, f.Bootstrap(ctx))
}

// A schema the job's login can migrate but does not own — here owned by a role the owner login
// inherits, which the legacy login has no part in — is refused by name: the marker would otherwise
// be written into a schema whose owner is someone else.
func TestBootstrapRefusesASchemaItDoesNotOwn(t *testing.T) {
	ctx := context.Background()
	f := affinitytest.New(t)
	admin := f.Super(f.Instance)
	q := rdb.QuoteIdentifier
	holder := q(f.Instance + "_holder")
	// INHERIT before the GRANT: from PostgreSQL 16 a membership's inheritance is fixed when granted.
	f.Exec(admin, `CREATE ROLE `+holder+` NOLOGIN`, `ALTER ROLE `+q(f.Owner)+` INHERIT`,
		`GRANT `+holder+` TO `+q(f.Owner), `CREATE SCHEMA "device-state" AUTHORIZATION `+holder)
	t.Cleanup(func() {
		_ = admin.Exec(`DROP SCHEMA IF EXISTS "device-state" CASCADE`).Error
		_ = admin.Exec(`DROP OWNED BY ` + holder).Error
		_ = admin.Exec(`DROP ROLE IF EXISTS ` + holder).Error
	})
	require.ErrorContains(t, f.Bootstrap(ctx), `schema "device-state" is owned by "`+f.Instance+`_holder"`)
}
