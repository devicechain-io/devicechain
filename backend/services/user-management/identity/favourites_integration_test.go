// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import (
	"context"
	"strconv"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/internal/concurrencytest"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// With nine pins, hold the first worker after its list read. A second writer
// must wait on the membership even when the two new targets are distinct.
func TestFavouriteConcurrentLastSlotPg(t *testing.T) {
	db := newIdentityPgDB(t)
	x := newAgentEnvOn(t, db)
	ctx := context.Background()
	require.NoError(t, schema.NewFavouritesMigration().Migrate(db.Database.WithContext(core.WithSystemContext(ctx))))
	id, err := x.store.IdentityByEmail(ctx, agentPerson)
	require.NoError(t, err)
	mem := findMembership(id.Memberships, agentTenant)
	require.NotNil(t, mem)
	pin := func(ctx context.Context, i int) error {
		_, err := x.store.Favourites(ctx, mem, &iam.Favourite{Kind: "PAGE", PageKey: "p" + strconv.Itoa(i)}, true)
		return err
	}
	for i := 1; i < iam.MaxFavourites; i++ {
		require.NoError(t, pin(ctx, i))
	}
	release := concurrencytest.Park(t, db.Database, false, func(tx *gorm.DB) bool {
		return tx.Statement.Table == "iam_favourites"
	})
	done := make(chan error, 2)
	for i := range 2 {
		go func() { done <- pin(concurrencytest.Context(ctx, false), 100+i) }()
	}
	release(2)
	a, b := <-done, <-done
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	var full *limit.Error
	require.ErrorAs(t, b, &full)
	got, err := x.store.Favourites(ctx, mem, nil, false)
	require.NoError(t, err)
	require.Len(t, got, iam.MaxFavourites)
}
