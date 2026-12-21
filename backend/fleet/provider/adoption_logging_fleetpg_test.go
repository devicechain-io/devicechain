// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"testing"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
		require.Empty(t, bound, "the key was sent although %v logs it", logging)
	}

	// Successful statements are logged, but without parameters.
	bound, onError, err := bind("SET LOCAL log_statement = 'all'", "SET LOCAL log_parameter_max_length = 0", "SET LOCAL log_parameter_max_length_on_error = -1")
	require.NoError(t, err)
	require.Equal(t, key, bound)
	require.Equal(t, "0", onError, "parameters on error must be suppressed for the transaction")

	// No statement logging at all, PostgreSQL's default.
	bound, onError, err = bind("SET LOCAL log_parameter_max_length = -1", "SET LOCAL log_parameter_max_length_on_error = -1",
		"SET LOCAL log_statement = 'ddl'", "SET LOCAL log_min_duration_statement = -1", "SET LOCAL log_min_duration_sample = -1", "SET LOCAL log_transaction_sample_rate = 0")
	require.NoError(t, err)
	require.Equal(t, key, bound)
	require.Equal(t, "0", onError)
}
