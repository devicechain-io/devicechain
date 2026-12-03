// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestX509RenewalMigrationEndsChain(t *testing.T) {
	last := Migrations[len(Migrations)-1]
	previous := Migrations[len(Migrations)-2]
	require.Equal(t, NewX509RenewalSchema().ID, last.ID)
	require.Equal(t, NewControlClaimsSchema().ID, previous.ID)
	require.Less(t, previous.ID, last.ID)
	for _, migration := range Migrations[:len(Migrations)-1] {
		require.NotEqual(t, last.ID, migration.ID)
	}
}
