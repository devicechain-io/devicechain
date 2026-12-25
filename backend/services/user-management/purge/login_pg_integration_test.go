// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package purge

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// The sweep runs as the purge's own login and erases the tenant, with the membership dcctl gives
// it: the instance login's rights inherited, and no SET ROLE. The control is the same login
// without the membership, which must erase nothing, so a sweep on any other pool is caught.
func TestPurgeSweepsAsItsOwnLogin(t *testing.T) {
	for _, granted := range []bool{true, false} {
		t.Run(fmt.Sprintf("granted=%t", granted), func(t *testing.T) {
			h := twoSlotPurge(t)
			shared := h.coord.db
			db, id := shared.Database, shared.Microservice.InstanceId
			q, login := rdb.QuoteIdentifier, id+"_"+LoginKey
			t.Cleanup(func() {
				ctx := context.Background()
				_ = db.WithContext(ctx).Exec("REASSIGN OWNED BY " + q(id) + " TO postgres").Error
				_ = db.WithContext(ctx).Exec("DROP OWNED BY " + q(id) + ", " + q(login)).Error
				_ = db.WithContext(ctx).Exec("DROP ROLE IF EXISTS " + q(login) + ", " + q(id)).Error
			})
			stmts := []string{
				"CREATE ROLE " + q(id) + " NOLOGIN NOSUPERUSER",
				"CREATE ROLE " + q(login) + " LOGIN NOSUPERUSER NOINHERIT CONNECTION LIMIT 4 PASSWORD 'pw'",
				"GRANT ALL ON SCHEMA \"user-management\" TO " + q(id),
				"GRANT ALL ON ALL TABLES IN SCHEMA \"user-management\" TO " + q(id),
				"GRANT ALL ON ALL SEQUENCES IN SCHEMA \"user-management\" TO " + q(id),
				`CREATE TABLE "user-management".purge_witness (who text, acting text, tenant_id varchar)`,
				`GRANT ALL ON "user-management".purge_witness TO PUBLIC`,
				`INSERT INTO "user-management".purge_witness VALUES ('none', 'none', NULL)`,
				`CREATE FUNCTION "user-management".witness() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN UPDATE "user-management".purge_witness SET who = session_user, acting = current_user; RETURN OLD; END $$`,
				`CREATE TRIGGER witness AFTER DELETE ON "user-management".purge_probe FOR EACH ROW EXECUTE FUNCTION "user-management".witness()`,
			}
			if granted {
				stmts = append(stmts, "GRANT "+q(id)+" TO "+q(login)+" WITH INHERIT TRUE, SET FALSE")
			}
			for _, s := range stmts {
				require.NoError(t, db.Exec(s).Error, s)
			}
			own, err := OpenLogin(shared, func(k string) string {
				return map[string]string{EnvLoginUser: login, EnvLoginPassword: "pw"}[k]
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = own.ExecuteTerminate(context.Background()) })
			h.coord = NewCoordinator(&core.Microservice{FunctionalArea: "user-management"}, h.iam, own,
				[]Store{NewRelational(StoreRelational, own, StillPurging)}, time.Minute, settleWindow, tokenHoldWindow, core.NewNoOpLifecycleCallbacks())
			h.coord.now = func() time.Time { return h.clock }

			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			err = h.coord.RunOnce(ctx)
			var rows int
			require.NoError(t, db.Raw(`SELECT count(*) FROM "user-management".purge_probe WHERE tenant_id = 'acme'`).Scan(&rows).Error)
			if !granted {
				require.Equal(t, 1, rows, "a login without the membership erased the tenant (pass: %v)", err)
				return
			}
			require.NoError(t, err)
			require.Zero(t, rows)
			line := h.ledger("acme", h.clock)[StoreRelational]
			require.True(t, line.Complete, "%+v", line)
			var who, acting string
			require.NoError(t, db.Raw(`SELECT who, acting FROM "user-management".purge_witness`).Row().Scan(&who, &acting))
			require.Equal(t, []string{login, login}, []string{who, acting})
			require.Error(t, own.Database.Exec("SET ROLE "+q(id)).Error, "the login can act as the instance's")
			require.NoError(t, db.Raw("SELECT session_user").Scan(&who).Error)
			require.Equal(t, "postgres", who, "the service's own pool changed login")
			pool, err := own.Database.DB()
			require.NoError(t, err)
			require.Zero(t, pool.Stats().OpenConnections)
		})
	}
}
