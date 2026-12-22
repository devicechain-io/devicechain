// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The serving provider sends the adoption key as a bind parameter. It must
// never do so in a session whose successful statements the server logs with
// their parameters, and it suppresses parameters on error itself.
func TestFleetPGAdoptionKeyBindRefusesLoggedParameters(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	const key = "adoption-key-that-must-not-reach-a-log"
	s := NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": key})
	bind := func(settings ...string) (bound, onError string, err error) {
		err = db.Transaction(func(tx *gorm.DB) error {
			for _, q := range settings {
				require.NoError(t, tx.Exec(q).Error)
			}
			e := s.bindAdoptionProject(tx, "project-a")
			require.NoError(t, tx.Raw("SELECT coalesce(current_setting('devicechain.adoption_key', true), ''), current_setting('log_parameter_max_length_on_error')").Row().Scan(&bound, &onError))
			return e
		})
		return bound, onError, err
	}

	for _, logging := range [][]string{
		{"SET LOCAL log_statement = 'all'"},
		{"SET LOCAL log_statement = 'mod'"},
		{"SET LOCAL log_min_duration_statement = 0"},
		{"SET LOCAL log_min_duration_sample = 0"},
		{"SET LOCAL log_transaction_sample_rate = 0.5"},
	} {
		settings := append([]string{"SET LOCAL log_parameter_max_length = -1"}, logging...)
		bound, _, err := bind(settings...)
		require.ErrorIs(t, err, ErrAdoptionKeyLogging, "%v", logging)
		require.Zero(t, len(bound), "the key was sent although %v logs it", logging)
	}

	// auto_explain logs plans independently of core parameter logging.
	// A verbose plan can expose constants even without a parameter list.
	for _, limit := range []string{"-1", "0"} {
		bound, _, err := bind("LOAD 'auto_explain'", "SET LOCAL log_parameter_max_length = 0",
			"SET LOCAL auto_explain.log_min_duration = 0", "SET LOCAL auto_explain.log_parameter_max_length = "+limit,
			"SET LOCAL auto_explain.log_verbose = on")
		require.ErrorIs(t, err, ErrAdoptionKeyLogging)
		require.Zero(t, len(bound))
	}

	// Successful statements are logged, but without parameters.
	bound, onError, err := bind("SET LOCAL log_statement = 'all'", "SET LOCAL log_parameter_max_length = 0", "SET LOCAL log_parameter_max_length_on_error = -1")
	require.NoError(t, err)
	require.True(t, key == bound, "the canary was not bound")
	require.Equal(t, "0", onError, "parameters on error must be suppressed for the transaction")

	// No statement logging at all, PostgreSQL's default.
	bound, onError, err = bind("SET LOCAL log_parameter_max_length = -1", "SET LOCAL log_parameter_max_length_on_error = -1",
		"SET LOCAL log_statement = 'ddl'", "SET LOCAL log_min_duration_statement = -1", "SET LOCAL log_min_duration_sample = -1", "SET LOCAL log_transaction_sample_rate = 0")
	require.NoError(t, err)
	require.True(t, key == bound, "the canary was not bound")
	require.Equal(t, "0", onError)

	// Each setting must be off when the key is bound, even on a session
	// configured to force custom plans.
	for _, setting := range []string{"debug_print_parse", "debug_print_rewritten", "debug_print_plan"} {
		t.Run(setting, func(t *testing.T) {
			err := db.Transaction(func(tx *gorm.DB) error {
				require.NoError(t, tx.Exec("SET LOCAL "+setting+" = on").Error)
				require.NoError(t, tx.Exec("SET LOCAL plan_cache_mode = force_custom_plan").Error)
				require.NoError(t, s.bindAdoptionProject(tx, "project-a"))
				var got string
				require.NoError(t, tx.Raw("SHOW "+setting).Row().Scan(&got))
				require.Equal(t, "off", got, "the serving transaction left debug logging enabled")
				return nil
			})
			require.NoError(t, err)
		})
	}

	// Use a real restricted login for both a successful bind and a server
	// error on that same statement. migration-diff checks the server output
	// for both statements and for the absence of the canary.
	f := newInstallFixture(t)
	ctx := t.Context()
	admin := f.fleet.Gorm
	role := f.Fleet.Database + "_fleet"
	require.NoError(t, admin.Exec("ALTER ROLE "+role+" SET log_statement = 'all'").Error)
	require.NoError(t, admin.Exec("ALTER ROLE "+role+" SET log_parameter_max_length_on_error = -1").Error)
	for _, setting := range []string{"debug_print_parse", "debug_print_rewritten", "debug_print_plan"} {
		require.NoError(t, admin.Exec("ALTER ROLE "+role+" SET "+setting+" = on").Error)
	}
	require.NoError(t, admin.Exec("ALTER ROLE "+role+" SET plan_cache_mode = force_custom_plan").Error)
	login := f.login(t, true)
	pool := stdlib.OpenDB(*login.Config())
	defer pool.Close()
	runtime, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	serve := func(tx *gorm.DB) error {
		return s.bindAdoptionProject(tx, "project-a")
	}
	require.NoError(t, runtime.WithContext(ctx).Transaction(serve))
	// This function ACL is local to the disposable database.
	require.NoError(t, admin.Exec("REVOKE EXECUTE ON FUNCTION pg_catalog.set_config(text,text,boolean) FROM PUBLIC").Error)
	err = runtime.WithContext(ctx).Transaction(serve)
	if err != errBindAdoptionScope {
		t.Fatal("rejected bind did not return the fixed error")
	}
	require.NoError(t, login.Close(ctx))
}

// Check the actual dcctl adoption proof on a restricted runtime connection.
// The plan logger can render text constants as decimal bytes.
func TestFleetPGInstallProofSuppressesDebugLogging(t *testing.T) {
	ctx := t.Context()
	f := newInstallFixture(t)
	f.prepare(t)
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)

	const key = "dc710000" + "0123456789abcdef" + "0123456789abcdef" + "0123456789abcdef" + "01234567"
	f.addProject(t, "logging", key)
	role := f.Fleet.Database + "_fleet"
	require.NoError(t, f.fleet.Gorm.Exec("ALTER ROLE "+role+" SET log_statement = 'all'").Error)
	owner, initial := f.login(t, false), f.login(t, true)
	cfg := initial.Config()
	require.NoError(t, initial.Close(ctx))
	for _, setting := range []string{"debug_print_parse", "debug_print_rewritten", "debug_print_plan"} {
		cfg.RuntimeParams[setting] = "on"
	}
	cfg.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	cfg.RuntimeParams["client_min_messages"] = "log"
	var encoded strings.Builder
	for _, b := range []byte(key) {
		encoded.WriteString(" " + strconv.Itoa(int(b)))
	}
	var loggedPlan, leaked bool
	cfg.OnNotice = func(_ *pgconn.PgConn, notice *pgconn.Notice) {
		loggedPlan = loggedPlan || strings.HasPrefix(notice.Message, "plan:")
		leaked = leaked || strings.Contains(notice.Message, key) || strings.Contains(notice.Message, encoded.String())
	}
	runtime, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer runtime.Close(context.Background())

	var one int
	require.NoError(t, runtime.QueryRow(ctx, "SELECT 1").Scan(&one))
	require.True(t, loggedPlan, "the runtime login did not emit a plan before the probe")
	loggedPlan = false
	var report DatabaseReport
	adoptionCheck{project: "logging", key: key}.prove(ctx, owner, runtime, &report)
	require.Empty(t, report.Problems)
	require.False(t, loggedPlan, "PostgreSQL emitted a plan during the proof")
	require.False(t, leaked, "PostgreSQL logged the adoption proof's canary")
	loggedPlan = false
	require.NoError(t, runtime.QueryRow(ctx, "SELECT 2").Scan(&one))
	require.True(t, loggedPlan, "the debug settings should be restored after the proof")
}
