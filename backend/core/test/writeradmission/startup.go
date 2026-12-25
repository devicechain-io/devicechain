// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package writeradmission

import (
	"context"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// StartupLogins are the logins dcctl gives an area. Old is the instance's own login, which every pod
// of a release before v2.0 shares.
type StartupLogins struct {
	Owner, Serve, Purge, Old string
	Super                    *gorm.DB
	Open                     func(login string) *gorm.DB
}

const StartupPassword = "startup-login-pw"

// NewStartupLogins makes them in the existing database id, with the rights dcctl grants.
func NewStartupLogins(t *testing.T, conf map[string]any, id, area string) *StartupLogins {
	t.Helper()
	serveKey := config.SchemaOwnerLoginKey(area)
	require.NotEmpty(t, serveKey)
	l := &StartupLogins{Owner: id + "_owner", Serve: config.LoginRoleName(id, serveKey),
		Purge: config.LoginRoleName(id, config.TenantPurgeLoginKey), Old: id}
	host, port := conf["hostname"], conf["port"]
	open := func(user, password string) *gorm.DB {
		t.Helper()
		db, err := gorm.Open(postgres.Open(fmt.Sprintf("host=%v port=%v user=%s password='%s' dbname=%s sslmode=disable",
			host, port, user, password, id)), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = pool.Close() })
		return db
	}
	l.Super = open(fmt.Sprint(conf["username"]), fmt.Sprint(conf["password"]))
	l.Open = func(login string) *gorm.DB { t.Helper(); return open(login, StartupPassword) }
	t.Cleanup(func() {
		db := l.Super.WithContext(context.Background())
		for _, role := range []string{l.Purge, l.Serve, l.Old, l.Owner} {
			db.Exec("DROP OWNED BY " + rdb.QuoteIdentifier(role) + " CASCADE")
			db.Exec("DROP ROLE " + rdb.QuoteIdentifier(role))
		}
	})
	q := rdb.QuoteIdentifier
	l.exec(t, "CREATE ROLE "+q(l.Owner)+" NOLOGIN")
	for _, login := range []string{l.Serve, l.Old} {
		l.exec(t, "CREATE ROLE "+q(login)+" LOGIN NOINHERIT PASSWORD '"+StartupPassword+"'",
			"GRANT "+q(l.Owner)+" TO "+q(login)+" WITH SET TRUE, INHERIT FALSE",
			"ALTER ROLE "+q(login)+" SET role = "+q(l.Owner))
	}
	l.exec(t, "REVOKE ALL ON DATABASE "+q(id)+" FROM PUBLIC",
		"GRANT CONNECT ON DATABASE "+q(id)+" TO "+q(l.Serve)+", "+q(l.Old),
		"GRANT TEMPORARY ON DATABASE "+q(id)+" TO "+q(l.Owner),
		"CREATE SCHEMA "+q(area)+" AUTHORIZATION "+q(l.Owner))
	return l
}

// CreatePurge makes the tenant deletion login.
func (l *StartupLogins) CreatePurge(t *testing.T) {
	t.Helper()
	q := rdb.QuoteIdentifier
	l.exec(t, "CREATE ROLE "+q(l.Purge)+" LOGIN NOINHERIT PASSWORD '"+StartupPassword+"'",
		"GRANT CONNECT ON DATABASE "+q(l.Old)+" TO "+q(l.Purge))
}

func (l *StartupLogins) exec(t *testing.T, stmts ...string) {
	t.Helper()
	for _, stmt := range stmts {
		require.NoError(t, l.Super.Exec(stmt).Error, stmt)
	}
}

// Startup drives the raise that every start of the service makes. start runs one whole start of a pod
// that signs in as login, with floor.AfterMigrations in its manager.
func Startup(t *testing.T, l *StartupLogins, floor controljournal.WriterFloor, start func(login string) error) {
	ctx := t.Context()
	q := `"` + floor.Schema + `".`
	raised := func() bool {
		t.Helper()
		var e controljournal.ReadinessEvidence
		require.NoError(t, e.ProveComponents(l.Super, floor.Schema))
		return e.WriterFloorRaised
	}
	unchanged := func(when string) {
		t.Helper()
		var writers int64
		require.NoError(t, l.Super.Raw(`SELECT count(*) FROM `+q+`control_writer_generations`).Scan(&writers).Error)
		require.Zero(t, writers, when)
		require.False(t, raised(), when)
	}
	write := func(db *gorm.DB) string {
		t.Helper()
		return rdb.SQLState(db.WithContext(ctx).Exec(`DELETE FROM ` + q + `control_admission_policies WHERE tenant_id = 'none'`).Error)
	}
	planted := func(when string, stmts ...string) {
		t.Helper()
		require.ErrorIs(t, l.Super.Transaction(func(tx *gorm.DB) error {
			for _, stmt := range stmts {
				require.NoError(t, tx.Exec(stmt).Error, stmt)
			}
			require.Error(t, floor.Check(tx), when)
			return gorm.ErrInvalidTransaction
		}), gorm.ErrInvalidTransaction)
		require.NoError(t, floor.Check(l.Super), "control: %s", when)
	}
	purge, old := rdb.QuoteIdentifier(l.Purge), rdb.QuoteIdentifier(l.Old)

	require.NoError(t, start(l.Serve), "a refused raise must not stop the service")
	unchanged("no tenant deletion login")
	require.ErrorIs(t, floor.Ensure(ctx, l.Open(l.Serve), l.Old), controljournal.ErrWriterNotQualified)

	l.CreatePurge(t)
	require.NoError(t, start(l.Old), "a refused raise must not stop the service")
	unchanged("a pod with the instance's login")
	require.ErrorIs(t, floor.Ensure(ctx, l.Open(l.Old), l.Old), controljournal.ErrNotOwnLogin)
	unchanged("a raise by the instance's login")
	planted("tenant deletion reads the floor before it is raised", `GRANT SELECT ON `+q+`control_writer_admission TO `+purge)
	require.Empty(t, write(l.Open(l.Old)), "control: below the floor every login of the owner writes")

	// Three pods at once.
	results := make(chan error, 3)
	for range cap(results) {
		go func() { results <- start(l.Serve) }()
	}
	for range cap(results) {
		require.NoError(t, <-results)
	}
	require.True(t, raised())
	require.NoError(t, floor.Check(l.Super))
	generation, err := floor.Generation(ctx, l.Super)
	require.NoError(t, err)
	require.NoError(t, start(l.Serve))
	again, err := floor.Generation(ctx, l.Super)
	require.NoError(t, err)
	require.Equal(t, generation, again, "a later start changes nothing")

	require.Empty(t, write(l.Open(l.Serve)))
	require.Empty(t, write(l.Open(l.Purge)))
	require.Equal(t, "DCA01", write(l.Open(l.Old)), "a pod of an older release")
	for _, table := range []string{"control_writer_admission", "control_writer_generations"} {
		planted("a second login reads "+table, `GRANT SELECT ON `+q+table+` TO `+old)
		planted("everyone reads "+table, `GRANT SELECT ON `+q+table+` TO PUBLIC`)
		planted("tenant deletion writes "+table, `GRANT UPDATE ON `+q+table+` TO `+purge)
		planted("tenant deletion grants "+table, `GRANT SELECT ON `+q+table+` TO `+purge+` WITH GRANT OPTION`)
	}

	// Raised, but without the grant: a deletion fails at once, and the next start repairs it.
	l.exec(t, `REVOKE SELECT ON `+q+`control_writer_admission, `+q+`control_writer_generations FROM `+purge)
	require.Equal(t, "42501", write(l.Open(l.Purge)), "tenant deletion must fail loudly without the grant")
	require.NoError(t, start(l.Serve))
	require.Empty(t, write(l.Open(l.Purge)))

	// A login that was made again has another oid, so its registration no longer counts.
	l.exec(t, `DROP OWNED BY `+purge, `DROP ROLE `+purge)
	l.CreatePurge(t)
	require.NoError(t, start(l.Serve))
	require.Empty(t, write(l.Open(l.Purge)))
}
