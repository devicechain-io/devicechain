// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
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

func TestControlMigrationsFollowLandedChain(t *testing.T) {
	// Device token quarantine enforcement was the latest landed migration when
	// these control migrations were allocated.
	const landedID = "20270115000017"
	ids := strings.Split(migrationreg.IDs(Migrations), "\n")
	controlIDs := []string{
		NewControlJournalSchema().ID,
		NewControlJournalRetentionSchema().ID,
		NewControlFloorSchema().ID,
		NewControlGuardSchema().ID,
	}
	previous := slices.Index(ids, landedID)
	for _, id := range controlIDs {
		require.Greater(t, id, landedID)
		index := slices.Index(ids, id)
		require.Greater(t, index, previous, "migration %s must be registered in control migration order", id)
		previous = index
	}
}
