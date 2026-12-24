// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	umschema "github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// v1.18's writers, with the token named in the UPDATE as a whole-row save does.
const (
	v118CreateTenant = `INSERT INTO iam_tenants (token,name,enabled,tier_id) VALUES (?,'v118',true,(SELECT min(id) FROM iam_tenant_tiers))`
	v118SaveTenant   = `UPDATE iam_tenants SET token=?, name='renamed', updated_at=now() WHERE token=?`
	v118Cut          = `UPDATE iam_tenants SET purge_state='purging', purge_epoch=?, enabled=false WHERE token=? AND purge_state='active'`
	v118Record       = `INSERT INTO iam_tenant_purges (token,epoch) VALUES (?,?) ON CONFLICT DO NOTHING`
	v118Complete     = `UPDATE iam_tenant_purges SET completed_at=now() WHERE token=? AND epoch=?`
	v118Remove       = `DELETE FROM iam_tenants WHERE token=? AND purge_state='purging'`
)

// A v1.18 database can hold tokens that were reused, tokens that differ only in
// capitalization, and a deletion in progress. The upgrade must leave every live
// tenant usable, whatever happened at its token before.
func TestUpgradeTenantTokenRetirement(t *testing.T) {
	// The last user-management migration of v1.18.0.
	const v118Head = "20261127230000"
	db, apply := newUpgradeDatabase(t, "user-management")
	head := -1
	for i, m := range umschema.Migrations {
		if m.ID == v118Head {
			head = i
		}
	}
	require.GreaterOrEqual(t, head, 0)
	require.NoError(t, apply(t.Context(), umschema.Migrations[:head+1]))

	exec := func(sql string, args ...any) {
		t.Helper()
		done := db.Exec(sql, args...)
		require.NoError(t, done.Error)
		require.EqualValues(t, 1, done.RowsAffected, sql)
	}
	remove := func(token string, epoch time.Time) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(v118Complete, token, epoch).Error; err != nil {
				return err
			}
			done := tx.Exec(v118Remove, token)
			require.EqualValues(t, 1, done.RowsAffected, token)
			return done.Error
		}))
	}
	past := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Microsecond)
	cut := func(token string, epoch time.Time) {
		t.Helper()
		exec(v118Cut, epoch, token)
		exec(v118Record, token, epoch)
	}
	for _, token := range []string{"gone", "reused", "reborn"} {
		exec(v118CreateTenant, token)
		cut(token, past)
		remove(token, past)
	}
	live := []string{"plain", "alias", "ALIAS", "reused", "Reborn", "Sibling"}
	for _, token := range append(live, "going", "sibling") {
		exec(v118CreateTenant, token)
	}
	cut("going", past)
	cut("sibling", past)

	require.NoError(t, apply(t.Context(), umschema.Migrations))

	refused := func(tokens ...string) {
		t.Helper()
		for _, token := range tokens {
			require.Equal(t, umschema.TenantTokenRetiredState, rdb.SQLState(db.Exec(v118CreateTenant, token).Error), token)
		}
	}
	refused("gone", "GONE", "going", "Going", "REBORN")
	exec(v118CreateTenant, "fresh")
	remove("going", past)
	remove("sibling", past)
	refused("going", "sibling")

	for _, token := range append(live, "fresh") {
		var name string
		require.NoError(t, db.Raw(`SELECT name FROM iam_tenants WHERE token=?`, token).Row().Scan(&name), token)
		require.True(t, rdb.IsUniqueViolation(db.Exec(v118CreateTenant, token).Error), "%s: a retry against a live tenant must stay a duplicate", token)
		exec(v118SaveTenant, token, token)
		require.Error(t, db.Exec(`DELETE FROM iam_tenants WHERE token=?`, token).Error, "%s: only a finished deletion removes a tenant", token)
	}
	// Delete them all, aliases and reused tokens included, and none comes back.
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, token := range append(live, "fresh") {
		cut(token, now)
		remove(token, now)
	}
	refused(append(live, "fresh")...)
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM iam_tenants`).Scan(&rows).Error)
	require.Zero(t, rows)
}
