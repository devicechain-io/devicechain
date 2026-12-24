// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestInstanceDatabaseWriterCutover(t *testing.T) {
	ctx := t.Context()
	const inst = "writer-cutover"
	areas := []string{deviceWriterArea, "command-delivery"}
	keys := []string{"dm-serve", "cd-serve", "dm-migrate", "cd-migrate"}
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{inst: keys})
	st := mintState(t)
	st.Instance = inst
	client := fake.NewClientset()
	want := []areaLimit{{Area: keys[0]}, {Area: keys[1]}, {Area: keys[2]}, {Area: keys[3]}}
	staged, err := ensureAreaDatabaseSecrets(ctx, client, st, want)
	require.NoError(t, err)
	settleStringDataLikeAnAPIServer(t, client)
	oldPassword, err := mintPassword()
	require.NoError(t, err)
	q := pgxSession{p}
	require.NoError(t, ensureInstanceDatabaseAndAreaLogins(ctx, q, inst, oldPassword, testAdmission, staged))
	connect := func(user, pass string) *pgx.Conn {
		t.Helper()
		c, err := connectAs(t, base, user, pass, inst)
		if err != nil {
			t.Fatal("could not authenticate as " + user)
		}
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	old := connect(inst, oldPassword)
	admin := p.Config()
	admin.Database = inst
	_, err = old.Exec(ctx, "GRANT CONNECT ON DATABASE "+rdb.QuoteIdentifier(inst)+" TO "+rdb.QuoteIdentifier(testProvisioner))
	require.NoError(t, err)
	pool := stdlib.OpenDB(*admin)
	t.Cleanup(func() { pool.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	manifests := map[string][]rdb.Grant{}
	for _, area := range areas {
		schema := rdb.QuoteIdentifier(area)
		ledger := rdb.MigrationTableName(area)
		manifests[area] = []rdb.Grant{
			{Table: ledger, Privs: []rdb.Priv{rdb.PrivSelect}},
			{Table: "audit_events", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, Sequences: true},
			{Table: rdb.FenceTable, Privs: []rdb.Priv{rdb.PrivSelect}},
			{Table: "work", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete}, Sequences: true},
		}
		_, err := old.Exec(ctx, fmt.Sprintf(`
			CREATE SCHEMA %[1]s;
			CREATE TABLE %[1]s.%[2]s (id text);
			CREATE TABLE %[1]s.audit_events (id bigserial PRIMARY KEY);
			CREATE TABLE %[1]s.%[3]s (id int);
			CREATE TABLE %[1]s.work (id bigserial PRIMARY KEY, payload int);
			CREATE FUNCTION %[1]s.keep_payload() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
			CREATE TRIGGER keep_payload BEFORE INSERT ON %[1]s.work
				FOR EACH ROW EXECUTE FUNCTION %[1]s.keep_payload();
			INSERT INTO %[1]s.work(payload) VALUES (1)`, schema, rdb.QuoteIdentifier(ledger), rdb.QuoteIdentifier(rdb.FenceTable)))
		require.NoError(t, err)
	}

	probe := func(ctx context.Context, user, pass string) error {
		c, err := connectAs(t, base, user, pass, inst)
		if err != nil {
			return errors.New("staged login did not connect")
		}
		return c.Close(ctx)
	}
	cutover := func(area string, confirm func(context.Context) error, interrupt func(bool) error) error {
		return cutoverWriterDatabase(ctx, db, inst, area, 2, manifests[area], confirm, func(ctx context.Context, key string) error {
			if err := interrupt(false); err != nil {
				return err
			}
			if err := publishWriterServingSecret(ctx, client, st, area, key, probe); err != nil {
				return err
			}
			settleStringDataLikeAnAPIServer(t, client)
			return interrupt(true)
		})
	}
	ok := func(context.Context) error { return nil }
	keepGoing := func(bool) error { return nil }
	stopped := errors.New("interrupted")
	dm := rdb.QuoteIdentifier(areas[0])
	secret := func(area string) bool {
		_, err := client.CoreV1().Secrets(InstanceNamespace(inst)).Get(ctx, areaDatabaseSecretName(inst, area), metav1.GetOptions{})
		return err == nil
	}
	writeOld := func() error {
		_, err := old.Exec(ctx, "INSERT INTO "+dm+".work(payload) VALUES (2)")
		return err
	}
	t.Run("RefusesGrantOnHypertableChunk", func(t *testing.T) {
		var timescale int
		require.NoError(t, old.QueryRow(ctx, "SELECT count(*) FROM pg_extension WHERE extname = 'timescaledb'").Scan(&timescale))
		if timescale == 0 {
			t.Skip("the database has no TimescaleDB extension")
		}
		_, err := old.Exec(ctx, `CREATE SCHEMA chunk_probe;
			CREATE TABLE chunk_probe.readings (at timestamptz NOT NULL, v int);
			SELECT create_hypertable('chunk_probe.readings', 'at');
			INSERT INTO chunk_probe.readings VALUES (now(), 1)`)
		require.NoError(t, err)
		var chunk string
		require.NoError(t, old.QueryRow(ctx, `SELECT format('%I.%I', chunk_schema, chunk_name)
			FROM timescaledb_information.chunks WHERE hypertable_schema = 'chunk_probe'`).Scan(&chunk))
		// The catalog tables of the extension are readable by PUBLIC and do not refuse the
		// cutover; a grant on a chunk, which holds real rows, does, for a read as for a write.
		for _, grant := range []string{"SELECT", "INSERT"} {
			_, err = old.Exec(ctx, "GRANT "+grant+" ON "+chunk+" TO PUBLIC")
			require.NoError(t, err)
			require.ErrorContains(t, cutover(areas[0], ok, keepGoing), "expected a dcctl-owned database", grant)
			_, err = old.Exec(ctx, "REVOKE "+grant+" ON "+chunk+" FROM PUBLIC")
			require.NoError(t, err)
		}
		_, err = old.Exec(ctx, "DROP SCHEMA chunk_probe CASCADE")
		require.NoError(t, err)
	})
	t.Run("ResumeAfterEachEffect", func(t *testing.T) {
		require.ErrorIs(t, cutover(areas[0], func(context.Context) error { return stopped }, keepGoing), stopped)
		require.False(t, canLogin(t, q, areaRoleName(inst, keys[0])))
		require.ErrorIs(t, cutover(areas[0], ok, func(bool) error { return stopped }), stopped)
		require.True(t, canLogin(t, q, areaRoleName(inst, keys[0])))
		require.False(t, secret(areas[0]))
		require.NoError(t, writeOld())
		require.ErrorIs(t, cutover(areas[0], ok, func(published bool) error {
			if published {
				return stopped
			}
			return nil
		}), stopped)
		require.True(t, secret(areas[0]))
		require.NoError(t, writeOld())
		confirmations := 0
		require.ErrorIs(t, cutover(areas[0], func(context.Context) error {
			confirmations++
			if confirmations == 2 {
				return stopped
			}
			return nil
		}, keepGoing), stopped)
		require.NoError(t, writeOld())
		require.NoError(t, cutover(areas[0], ok, keepGoing))
		require.NoError(t, cutover(areas[0], ok, keepGoing))
	})
	require.NoError(t, cutover(areas[0], ok, keepGoing))
	require.NoError(t, cutoverWriterLogin(ctx, db, client, st, areas[1], 2, manifests[areas[1]], probe))
	settleStringDataLikeAnAPIServer(t, client)

	t.Run("LegacyCannotWrite", func(t *testing.T) {
		require.Equal(t, "42501", rdb.SQLState(writeOld()))
		_, err := old.Exec(ctx, "ALTER TABLE "+dm+".work ADD COLUMN old_writer int")
		require.Equal(t, "42501", rdb.SQLState(err))
	})
	for i, area := range areas {
		name := areaDatabaseSecretName(inst, area)
		s, err := client.CoreV1().Secrets(InstanceNamespace(inst)).Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		user, pass := string(s.Data[secretKeyUsername]), string(s.Data[secretKeyPassword])
		require.Equal(t, areaRoleName(inst, keys[i]), user)
		if pass != staged[i].Password {
			t.Fatal("published Secret no longer matches the staged credential")
		}
		serving := connect(user, pass)
		schema := rdb.QuoteIdentifier(area)
		t.Run("ServingCannotMigrate/"+area, func(t *testing.T) {
			_, err := serving.Exec(ctx, "INSERT INTO "+schema+".work(payload) VALUES (3)")
			require.NoError(t, err)
			for _, sql := range []string{
				"INSERT INTO " + schema + "." + rdb.QuoteIdentifier(rdb.MigrationTableName(area)) + " VALUES ('new')",
				"ALTER TABLE " + schema + ".work ADD COLUMN serving_writer int",
				"CREATE TABLE " + schema + ".new_migration (id int)",
				"SET ROLE " + rdb.QuoteIdentifier(areaRoleName(inst, keys[i+2])),
			} {
				_, err := serving.Exec(ctx, sql)
				require.Equal(t, "42501", rdb.SQLState(err), sql)
			}
		})
		t.Run("ServingCannotReadAnotherArea/"+area, func(t *testing.T) {
			var count int
			require.NoError(t, serving.QueryRow(ctx, "SELECT count(*) FROM "+schema+".work WHERE payload = 1").Scan(&count))
			require.Positive(t, count)
			_, err := serving.Exec(ctx, "SELECT * FROM "+rdb.QuoteIdentifier(areas[1-i])+".work")
			require.Equal(t, "42501", rdb.SQLState(err))
		})
	}
}
