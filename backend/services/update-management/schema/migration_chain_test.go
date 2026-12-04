// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"os"
	"slices"
	"testing"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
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

// chainIndex is where the migration with the given ID sits in the chain the service runs, located
// by ID: a migration's position is asserted relative to the migrations it depends on, never
// counted back from the end of the chain, which every later migration would move.
func chainIndex(t *testing.T, id string) int {
	t.Helper()
	at := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == id })
	require.GreaterOrEqualf(t, at, 0, "migration %s is in the chain", id)
	return at
}
