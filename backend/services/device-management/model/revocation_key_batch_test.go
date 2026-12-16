// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// bulkFleetSize is one device more than one statement can bind, so a single IN over the fleet's
// device ids is refused by every database the tests run on: PostgreSQL's driver at
// rdb.MaxBindParameters, SQLite well before it.
const bulkFleetSize = rdb.MaxBindParameters + 1

// cloneRows copies the row of table with id template n times, in one statement, with the given
// columns set to SQL expressions over the sequence number `seq.n` (1..n). Every other column is
// copied, except id, which is the table's highest id plus seq.n: the copy of sequence number n is
// that id, which cloneRows returns as the base to add n to. It writes past the API on purpose:
// making a fleet this size through it would take minutes, and what is under test is the
// revocation, not the writes.
func cloneRows(t *testing.T, db *gorm.DB, table string, template uint, n int, set map[string]string) (base uint) {
	t.Helper()
	cols, err := db.WithContext(core.WithSystemContext(context.Background())).Migrator().ColumnTypes(table)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.QueryRow(fmt.Sprintf(`SELECT COALESCE(MAX(id), 0) FROM "%s"`, table)).Scan(&base))
	names, values := []string{`"id"`}, []string{fmt.Sprintf("%d + seq.n", base)}
	for _, c := range cols {
		name := c.Name()
		if name == "id" {
			continue
		}
		names = append(names, `"`+name+`"`)
		if expr, ok := set[name]; ok {
			values = append(values, expr)
		} else {
			values = append(values, `t."`+name+`"`)
		}
	}
	for name := range set {
		require.True(t, slices.Contains(names, `"`+name+`"`), "%s has no column %s", table, name)
	}
	var seq string
	switch db.Dialector.Name() {
	case "postgres":
		seq = fmt.Sprintf("(SELECT generate_series(1, %d) AS n) seq", n)
	default:
		seq = fmt.Sprintf("(WITH RECURSIVE s(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM s WHERE n < %d) SELECT n FROM s) seq", n)
	}
	_, err = sqlDB.Exec(fmt.Sprintf(`INSERT INTO "%s" (%s) SELECT %s FROM "%s" t, %s WHERE t.id = %d`,
		table, strings.Join(names, ", "), strings.Join(values, ", "), table, seq, template))
	require.NoError(t, err)
	if db.Dialector.Name() == "postgres" {
		_, err = sqlDB.Exec(fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('"%s"', 'id'), (SELECT MAX(id) FROM "%s"))`, table, table))
		require.NoError(t, err)
	}
	return base
}

// bulkFleet gives each of n new devices a copy of the template device and of its one credential,
// and returns the tokens of the template device and the copies.
func bulkFleet(t *testing.T, db *gorm.DB, templateDevice string, n int) []string {
	t.Helper()
	var dev Device
	require.NoError(t, db.Unscoped().Where("token = ?", templateDevice).Take(&dev).Error)
	var cred DeviceCredential
	require.NoError(t, db.Where("device_id = ?", dev.ID).Take(&cred).Error)
	prefix := "bulk-"
	devices := cloneRows(t, db, "devices", dev.ID, n, map[string]string{
		"token":       fmt.Sprintf("'%s' || seq.n", prefix),
		"external_id": fmt.Sprintf("'%sext-' || seq.n", prefix),
	})
	cloneRows(t, db, "device_credentials", cred.ID, n, map[string]string{
		"token":         fmt.Sprintf("'%scred-' || seq.n", prefix),
		"credential_id": fmt.Sprintf("'%sid-' || seq.n", prefix),
		"device_id":     fmt.Sprintf("%d + seq.n", devices),
	})
	tokens := []string{templateDevice}
	for i := 1; i <= n; i++ {
		tokens = append(tokens, fmt.Sprintf("%s%d", prefix, i))
	}
	return tokens
}

// failNthTokenRead fails the nth read of device tokens by id in the revocation's transaction, as
// a database that errors on the second key batch would.
func failNthTokenRead(t *testing.T, db *gorm.DB, nth int) error {
	t.Helper()
	boom := errors.New("token read failed")
	reads := 0
	name := "test:fail-token-read-" + t.Name()
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "devices" && strings.Contains(tx.Statement.SQL.String(), "id IN (") {
			reads++
			if reads == nth {
				_ = tx.AddError(boom)
			}
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(name) })
	return boom
}

func (f *provFixture) enabledCredentials() int64 {
	f.t.Helper()
	var n int64
	require.NoError(f.t, f.api.RDB.DB(f.ctx).Model(&DeviceCredential{}).Where("enabled").Count(&n).Error)
	return n
}

func kickedTokens(k *togglingKicker) map[string]bool {
	got := map[string]bool{}
	for _, c := range k.calls {
		for _, tok := range c.tokens {
			got[tok] = true
		}
	}
	return got
}

// TestRevokingAProfileReachesAFleetLargerThanOneStatementCanBind: the revoke reads the tokens of
// every device it disabled, in the transaction that disables them. One IN over all their ids was
// refused past the driver's limit, and the whole revoke rolled back.
//
// SQLite's own limit is lower than the one the kick queue's inserts are sized for, so here no
// kicker is wired and the queue is not written; the PostgreSQL test of the same name in
// revocation_key_batch_integration_test.go checks the kicks too.
func TestRevokingAProfileReachesAFleetLargerThanOneStatementCanBind(t *testing.T) {
	f := newProvFixture(t)
	f.profile("pp-1", ProvisionAllowNew)
	_, err := f.register("pp-1", "SN-0", material(0))
	require.NoError(t, err)
	f.api.SessionKicker = nil
	bulkFleet(t, f.api.RDB.DB(f.ctx), core.DeriveDeviceToken("SN-0", "pv-"), bulkFleetSize-1)

	n, err := f.api.RevokeProvisionedDevices(f.ctx, "pp-1")
	require.NoError(t, err)
	require.Equal(t, bulkFleetSize, n)
	require.Zero(t, f.enabledCredentials())
}

// TestARevokeWhoseSecondTokenBatchFailsChangesNothing: the batches read in the revoke's own
// transaction, so a failure after the first leaves every credential enabled and nothing owed.
func TestARevokeWhoseSecondTokenBatchFailsChangesNothing(t *testing.T) {
	f := newProvFixture(t)
	f.profile("pp-1", ProvisionAllowNew)
	_, err := f.register("pp-1", "SN-0", material(0))
	require.NoError(t, err)
	f.api.SessionKicker = &togglingKicker{up: true}
	bulkFleet(t, f.api.RDB.DB(f.ctx), core.DeriveDeviceToken("SN-0", "pv-"), 2*rdb.KeyBatchSize)
	boom := failNthTokenRead(t, f.api.RDB.Database, 2)

	_, err = f.api.RevokeProvisionedDevices(f.ctx, "pp-1")
	require.ErrorIs(t, err, boom)
	require.EqualValues(t, 2*rdb.KeyBatchSize+1, f.enabledCredentials(), "the disable is rolled back")
	require.Empty(t, f.pendingKicks())
}

// TestWithdrawingAnAnchorReachesAFleetLargerThanOneStatementCanBind is the same for a trust
// anchor's withdrawal, which reads the devices of every enabled credential chaining to it.
func TestWithdrawingAnAnchorReachesAFleetLargerThanOneStatementCanBind(t *testing.T) {
	f := newProvFixture(t)
	fleet := f.x509Fleet("a", 1)
	f.api.SessionKicker = nil // see TestRevokingAProfileReachesAFleetLargerThanOneStatementCanBind
	db := f.api.RDB.DB(f.ctx)
	bulkFleet(t, db, fleet.devices[0], bulkFleetSize-1)
	var want []uint
	require.NoError(t, db.Model(&Device{}).Order("id").Pluck("id", &want).Error)
	require.Len(t, want, bulkFleetSize)
	ev := &captureEvictor{}
	f.api.CacheEvictor = ev

	got, err := f.api.UpdateDeviceTrustAnchor(f.ctx, "a", setEnabled(false))
	require.NoError(t, err)
	require.False(t, got.Enabled)
	require.Len(t, ev.credentialEvicts, 1)
	require.Equal(t, fleet.anchor.TenantId, ev.credentialEvicts[0].tenant)
	require.Equal(t, want, ev.credentialEvicts[0].deviceIds)
}

// The withdrawal query selects DISTINCT device ids, so exercise repeated and zero ids directly.
func TestEvictDeviceCredentialsSkipsZeroAndFoldsDuplicates(t *testing.T) {
	ev := &captureEvictor{}
	api := &Api{CacheEvictor: ev}
	api.evictDeviceCredentials(t.Context(), "acme", 3, 0, 1, 3, 2, 0, 1)
	api.evictDeviceCredentials(t.Context(), "acme", 0, 0)
	require.Equal(t, []credentialEvict{{"acme", []uint{1, 2, 3}}}, ev.credentialEvicts)
}

func TestAWithdrawalWhoseSecondTokenBatchFailsChangesNothing(t *testing.T) {
	f := newProvFixture(t)
	fleet := f.x509Fleet("a", 1)
	f.api.SessionKicker = &togglingKicker{up: true}
	bulkFleet(t, f.api.RDB.DB(f.ctx), fleet.devices[0], 2*rdb.KeyBatchSize)
	boom := failNthTokenRead(t, f.api.RDB.Database, 2)

	_, err := f.api.UpdateDeviceTrustAnchor(f.ctx, "a", setEnabled(false))
	require.ErrorIs(t, err, boom)
	var anchor DeviceTrustAnchor
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("token = ?", "a").Take(&anchor).Error)
	require.True(t, anchor.Enabled, "the withdrawal is rolled back")
	require.Empty(t, f.pendingKicks())
}
