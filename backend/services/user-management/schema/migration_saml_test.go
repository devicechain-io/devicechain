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
		return db.Exec(`INSERT INTO iam_saml_certificates (connection_id, tenant_id, fingerprint, key_digest, certificate, not_before, not_after, state, staged_at, staged_by, confirmed_at, confirmed_by)
			VALUES (1, 'acme', ?, 'k', 'pem', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, ?, CURRENT_TIMESTAMP, 'op', `+confirmed+`, ?)`, state+confirmed+by, state, by).Error
	}
	require.NoError(t, insert("staged", "NULL", ""))
	require.Error(t, insert("active", "NULL", ""))
	require.Error(t, insert("active", "CURRENT_TIMESTAMP", ""))
	require.NoError(t, insert("active", "CURRENT_TIMESTAMP", "op"))
	require.Error(t, insert("retired", "NULL", ""))
	for _, column := range []string{"not_before", "not_after"} {
		require.Error(t, db.Exec(`UPDATE iam_saml_certificates SET `+column+` = NULL`).Error, column)
	}
}

// A SAML connection has a switch of its own, off at first. It needs an approved sign-in address,
// and turning it on leaves the switch an earlier pod reads where it was.
func TestTheSamlSwitchIsItsOwnAndStartsOff(t *testing.T) {
	db := newFKMigratedDB(t)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connections (id, token, name, kind, protocol, issuer, client_id, enabled) VALUES (1, 'c', 'C', 'tenant', 'saml', 'e', '', false)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connection_tenants (connection_id, tenant_id) VALUES (1, 'acme')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_saml_connections (connection_id, tenant_id, tenant_incarnation) VALUES (1, 'acme', 1)`).Error)
	var own, base bool
	read := func() {
		require.NoError(t, db.Raw(`SELECT s.enabled, c.enabled FROM iam_saml_connections s JOIN iam_idp_connections c ON c.id = s.connection_id`).Row().Scan(&own, &base))
	}
	read()
	require.False(t, own)
	require.Error(t, db.Exec(`UPDATE iam_saml_connections SET enabled = true`).Error, "on without an address")
	// An address in use names who approved it, and when, whether the switch is on or not.
	const address = `UPDATE iam_saml_connections SET sso_url = 'https://idp.example/sso'`
	for _, unapproved := range []string{"", ", sso_url_approved_at = CURRENT_TIMESTAMP", ", sso_url_approved_by = 'op'"} {
		require.Error(t, db.Exec(address+unapproved).Error, unapproved)
	}
	require.NoError(t, db.Exec(address+`, enabled = true, sso_url_approved_at = CURRENT_TIMESTAMP, sso_url_approved_by = 'op'`).Error)
	read()
	require.True(t, own)
	require.False(t, base)
	require.Error(t, db.Exec(`UPDATE iam_idp_connections SET enabled = true`).Error, "an earlier pod could take the connection for its own")
}

// A connection made before this migration accepts nobody until somebody says how people have to
// authenticate, and an assertion is stored once and goes with its connection's trust.
func TestTheSamlAssertionsMigrationKeepsWhatIsThere(t *testing.T) {
	db := newFKMigratedDBBefore(t, NewSamlAssertionsMigration().ID)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connections (id, token, name, kind, protocol, issuer, client_id) VALUES (1, 'c', 'C', 'tenant', 'saml', 'e', '')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_idp_connection_tenants (connection_id, tenant_id) VALUES (1, 'acme')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO iam_saml_connections (connection_id, tenant_id, tenant_incarnation, trust_revision) VALUES (1, 'acme', 1, 7)`).Error)
	for range 2 {
		require.NoError(t, NewSamlAssertionsMigration().Migrate(db))
		var allowed string
		var revision int
		require.NoError(t, db.Raw(`SELECT allowed_authn_contexts, trust_revision FROM iam_saml_connections`).Row().Scan(&allowed, &revision))
		require.Equal(t, "[]", allowed)
		require.Equal(t, 7, revision)
	}
	insert := func(connection int, tenant string) error {
		return db.Exec(`INSERT INTO iam_saml_assertions (connection_id, tenant_id, assertion_id, expires_at) VALUES (?, ?, 'a', CURRENT_TIMESTAMP)`, connection, tenant).Error
	}
	require.NoError(t, insert(1, "acme"))
	require.Error(t, insert(1, "acme"), "the same assertion twice")
	require.Error(t, insert(2, "acme"), "a connection that is not there")
	require.NoError(t, db.Exec(`DELETE FROM iam_idp_connection_tenants`).Error)
	var left int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM iam_saml_assertions`).Scan(&left).Error)
	require.Zero(t, left)
	for _, stray := range []string{"saml_connection_answers", "saml_assertions"} {
		require.False(t, db.Migrator().HasTable(stray), stray)
	}
}
