// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"crypto/x509"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// A holder of the leaked runtime password must neither block the rotation
// nor survive it, and a password the holder changed must stop the rotation
// with the database administrator's step named.
func TestFleetPGRotateRuntimePasswordAgainstAHolder(t *testing.T) {
	const candidate = "candidate-password-0123456789"
	setup := func(t *testing.T) (installFixture, *x509.CertPool, string) {
		f := newInstallFixture(t)
		f.prepare(t)
		role := rdb.QuoteIdentifier(rdb.AreaRoleName(f.Fleet.Database, "fleet"))
		for _, q := range []string{"ALTER ROLE " + role + " SET log_parameter_max_length = 0", "ALTER ROLE " + role + " SET log_parameter_max_length_on_error = 0"} {
			require.NoError(t, f.fleet.Gorm.Exec(q).Error)
		}
		roots := x509.NewCertPool()
		require.True(t, roots.AppendCertsFromPEM(f.CA))
		return f, roots, rdb.AreaRoleName(f.Fleet.Database, "fleet")
	}
	holder := func(t *testing.T, f installFixture, roots *x509.CertPool, user, password string) *pgx.Conn {
		c, err := f.Fleet.connect(t.Context(), roots, user, password)
		require.NoError(t, err)
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	alive := func(c *pgx.Conn) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var one int
		return c.QueryRow(ctx, "SELECT 1").Scan(&one) == nil
	}
	plain := func(p string) (string, error) { return p, nil }
	offline := func(context.Context) error { return nil }

	t.Run("an open session neither blocks nor survives the cutover", func(t *testing.T) {
		f, roots, user := setup(t)
		h := holder(t, f, roots, user, f.Fleet.RuntimePassword)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, alive(h), "the holder's session survived the rotation")
		_, err = f.Fleet.connect(t.Context(), roots, user, f.Fleet.RuntimePassword)
		require.Error(t, err, "the old password still logs in")
	})

	t.Run("a password the holder changed names the administrator's step", func(t *testing.T) {
		f, roots, user := setup(t)
		h := holder(t, f, roots, user, f.Fleet.RuntimePassword)
		_, err := h.Exec(t.Context(), "ALTER ROLE CURRENT_USER PASSWORD 'attacker-chosen-0123456789'")
		require.NoError(t, err)
		_, err = f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, plain, offline)
		require.ErrorIs(t, err, ErrRuntimePasswordUnknown)
	})

	t.Run("a candidate the administrator already set is accepted and ends other sessions", func(t *testing.T) {
		f, roots, user := setup(t)
		h := holder(t, f, roots, user, f.Fleet.RuntimePassword)
		role := rdb.QuoteIdentifier(user)
		require.NoError(t, f.fleet.Gorm.Exec("ALTER ROLE "+role+" PASSWORD '"+candidate+"'").Error)
		changed, err := f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, nil, offline)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, alive(h), "a session opened before the administrator's change survived")
		// A probe without the offline fence only reports the state.
		changed, err = f.Fleet.RotateRuntimePassword(t.Context(), f.CA, "fleet", candidate, nil, nil)
		require.NoError(t, err)
		require.True(t, changed)
	})
}
