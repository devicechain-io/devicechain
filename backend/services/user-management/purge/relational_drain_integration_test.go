// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package purge

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
)

// The relational sweep ends command delivery before its fence, where claims
// enforcement is compiled in, and never looks otherwise.
func TestRelationalPurgeWaitsForOpenSendsBeforeItsFence(t *testing.T) {
	require.Equal(t, control.Enforced, NewRelational(StoreRelational, nil, StillPurging).drainSends)

	for _, drain := range []bool{true, false} {
		h := twoSlotPurge(t)
		db := h.coord.db.Database
		for _, stmt := range []string{
			`CREATE SCHEMA "command-delivery"`,
			`CREATE TABLE "command-delivery".command_delivery_migrations (id text)`,
			`CREATE TABLE "command-delivery".purged_tenants (token varchar, epoch timestamptz,
				planted_at timestamptz, completed_at timestamptz, PRIMARY KEY (token, epoch))`,
			`CREATE TABLE "command-delivery".control_delivery_holds (tenant_id varchar PRIMARY KEY,
				incarnation bigint, epoch bigint, binding_hash bytea, returned_epoch bigint)`,
			`CREATE TABLE "command-delivery".command_dispatch_reservations (tenant_id varchar, command_id bigint, state text,
				attempt text DEFAULT '{}', start_before timestamptz DEFAULT now())`,
			`INSERT INTO "command-delivery".command_dispatch_reservations VALUES ('acme', 4, 'UNKNOWN')`,
		} {
			require.NoError(t, db.Exec(stmt).Error)
		}
		relational := NewRelational(StoreRelational, h.coord.db, StillPurging)
		relational.drainSends = drain
		h.coord.stores = []Store{relational}
		epoch := h.clock
		count := func(table string) (n int) {
			require.NoError(t, db.Raw(`SELECT count(*) FROM "command-delivery".`+table).Scan(&n).Error)
			return n
		}

		if drain {
			// A store that fails is recorded on its line, not returned.
			require.NoError(t, h.coord.RunOnce(t.Context()))
			line := h.ledger("acme", epoch)[StoreRelational]
			require.False(t, line.Complete)
			require.Contains(t, line.Failure, "DISPATCH_ATTEMPT_UNRESOLVED")
			require.Contains(t, line.Failure, "command 4 UNKNOWN")
			require.Zero(t, count("purged_tenants"), "fenced over an open send")
			require.Equal(t, 1, count("command_dispatch_reservations"), "swept an open send")
			require.Equal(t, 1, count("control_delivery_holds"))
			require.NoError(t, db.Exec(`UPDATE "command-delivery".command_dispatch_reservations SET state = 'HANDED_OFF'`).Error)
		}
		require.NoError(t, h.coord.RunOnce(t.Context()))
		require.True(t, h.ledger("acme", epoch)[StoreRelational].Complete)
		require.Equal(t, 1, count("purged_tenants"))
		require.Zero(t, count("command_dispatch_reservations"))
		require.Zero(t, count("control_delivery_holds"))

		// A later pass finds its fence standing and writes no hold under it.
		h.clock = epoch.Add(time.Minute)
		require.NoError(t, h.coord.RunOnce(t.Context()))
		require.Zero(t, count("control_delivery_holds"))
	}
}
