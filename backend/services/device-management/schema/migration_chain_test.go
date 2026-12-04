// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// The chain this area runs starts with its frozen legacy prefix, byte-for-byte: the same IDs in
// the same order as testdata/frozen-migration-ids.txt, which was captured from the hand-written
// list the prefix replaced. That is what lets an existing database see exactly the pending
// sequence it saw before migrations registered themselves; anything registered since can only
// follow it. The file is never edited: a new migration registers itself instead.
func TestMigrationChainStartsWithItsFrozenPrefix(t *testing.T) {
	frozen, err := os.ReadFile("testdata/frozen-migration-ids.txt")
	require.NoError(t, err)
	require.NoError(t, MigrationChain.CheckFrozen(frozen, Migrations))
}

func TestBoundedProbeIndexesAreInTheMigrationChain(t *testing.T) {
	id := NewBoundedProbeIndexesSchema().ID
	require.Condition(t, func() bool {
		for _, migration := range Migrations {
			if migration.ID == id {
				return true
			}
		}
		return false
	}, "the device-management chain must build the probe indexes on upgrade")
}
