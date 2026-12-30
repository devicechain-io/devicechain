// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The chain is built up to this migration, given a connection as an earlier release wrote it,
// and then upgraded: the row stays an OpenID Connect one, with everything it had, and the
// migration can run again over it.
func TestTheSamlMigrationKeepsEveryExistingConnectionOidc(t *testing.T) {
	db := newFKMigratedDBBefore(t, NewSamlMigration().ID)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connections
		(token, name, kind, enabled, jit_enabled, issuer, client_id, discovery_snapshot, discovery_approved_at, created_at, updated_at)
		VALUES ('c1', 'C1', 'instance', true, true, 'https://idp.example', 'cid', '{}', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connection_tenants (connection_id, tenant_id) VALUES (1, 'acme')`).Error)
	for range 2 {
		require.NoError(t, NewSamlMigration().Migrate(db))
		var protocol string
		var enabled bool
		require.NoError(t, db.Raw(`SELECT protocol, enabled FROM iam_idp_connections WHERE token = 'c1'`).Row().Scan(&protocol, &enabled))
		require.Equal(t, "oidc", protocol)
		require.True(t, enabled)
	}
	var served int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM iam_idp_connection_tenants`).Scan(&served).Error)
	require.EqualValues(t, 1, served, "the upgrade lost what the connection serves")
	for _, stray := range []string{"saml_protocol_snapshots", "saml_served_tenants", "saml_connections", "saml_certificates"} {
		require.Falsef(t, db.Migrator().HasTable(stray), "stray table %q: a TableName is missing", stray)
	}
}

// The database itself refuses an active certificate nobody confirmed.
func TestTheDatabaseRefusesAnUnconfirmedActiveCertificate(t *testing.T) {
	db := newFKMigratedDB(t)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connections (id, token, name, kind, protocol, issuer, client_id) VALUES (1, 'c', 'C', 'tenant', 'saml', 'e', '')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connection_tenants (connection_id, tenant_id) VALUES (1, 'acme')`).Error)
	require.Error(t, db.Exec(`INSERT INTO iam_saml_connections (connection_id, tenant_id, tenant_incarnation) VALUES (1, 'other', 1)`).Error,
		"settings for a tenant the connection does not serve")
	require.NoError(t, db.Exec(`INSERT INTO iam_saml_connections (connection_id, tenant_id, tenant_incarnation) VALUES (1, 'acme', 1)`).Error)
	insert := func(state, confirmed, by string) error {
		return db.Exec(`INSERT INTO iam_saml_certificates (connection_id, tenant_id, fingerprint, key_digest, certificate, state, staged_at, staged_by, confirmed_at, confirmed_by)
			VALUES (1, 'acme', ?, 'k', 'pem', ?, CURRENT_TIMESTAMP, 'op', `+confirmed+`, ?)`, state+confirmed+by, state, by).Error
	}
	require.NoError(t, insert("staged", "NULL", ""))
	require.Error(t, insert("active", "NULL", ""))
	require.Error(t, insert("active", "CURRENT_TIMESTAMP", ""))
	require.NoError(t, insert("active", "CURRENT_TIMESTAMP", "op"))
	require.Error(t, insert("retired", "NULL", ""))
}
