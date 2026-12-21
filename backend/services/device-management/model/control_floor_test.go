// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func enableLogicalFloors(t *testing.T) *partition.Table {
	t.Helper()
	old := attributeClaimsEnabled
	attributeClaimsEnabled = true
	t.Cleanup(func() { attributeClaimsEnabled = old })
	table := partition.NewTable(1)
	table.Generation = 7
	return &table
}

func signedFloorContext(t *testing.T, ctx context.Context, table *partition.Table) context.Context {
	t.Helper()
	proof := ownerFixture(ctx, 17, 3, control.ModeEnforce).ActivationProof
	proof.ErasureEpoch = nil
	proof.PlacementEpoch = 4
	now := controlNow()
	statement := controljournal.Continuity{
		ActivationProof: proof, Instance: "i", FirstEpoch: 1, Generation: table.Generation,
		VPartition: table.VPartition("i", proof.TenantId), Floors: &controljournal.ErasureFloors{},
		IssuedAt: now, Deadline: now.Add(controljournal.ContinuityLifetime),
	}
	raw, err := statement.Encode()
	require.NoError(t, err)
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	signed, err := controljournal.SignActivationEvidence(controljournal.PurposeContinuity, key, raw)
	require.NoError(t, err)
	return controljournal.WithContinuity(ctx, "i", func() partition.Table { return *table },
		func(string) (ed25519.PublicKey, error) { return key.Public().(ed25519.PublicKey), nil }, signed)
}

func TestControlFloorAcknowledgesLogicalGeneration(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	ctx = signedFloorContext(t, ctx, enableLogicalFloors(t))
	require.Zero(t, api.RDB.EvidencePlacementOf(ctx).Generation)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(&ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}).Error)
	var published []control.ClaimFloor
	require.NoError(t, api.RelayControlFloors(ctx, func(_ context.Context, floor control.ClaimFloor) error {
		published = append(published, floor)
		return nil
	}))
	require.Len(t, published, 1)
	require.EqualValues(t, 7, published[0].Placement)
	var head ControlClaimHead
	require.NoError(t, db.First(&head).Error)
	if head.PublishedGeneration != 3 || head.PublishedCoverageEpoch != 2 {
		t.Fatalf("published logical placement 7 on physical 0, got published generation/coverage %d/%d, want 3/2",
			head.PublishedGeneration, head.PublishedCoverageEpoch)
	}
}

func TestControlFloorRejectsStalePublication(t *testing.T) {
	for _, tc := range []struct {
		change string
		want   error
	}{
		{"generation", nil},
		{"coverage", nil},
		{"mirror", controljournal.ErrOwnerProof},
		{"physical", nil},
		{"expiry", controljournal.ErrOwnerProof},
		{"purge", rdb.ErrTenantPurged},
		{"incarnation", nil},
	} {
		t.Run(tc.change, func(t *testing.T) {
			api, ctx, advance := controlFixture(t)
			table := enableLogicalFloors(t)
			ctx = signedFloorContext(t, ctx, table)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
			head := ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}
			require.NoError(t, db.Create(&head).Error)
			published := false
			err := api.RelayControlFloors(ctx, func(_ context.Context, floor control.ClaimFloor) error {
				require.EqualValues(t, 7, floor.Placement)
				published = true
				switch tc.change {
				case "generation":
					require.NoError(t, db.Model(&head).UpdateColumn("generation", 4).Error)
				case "coverage":
					require.NoError(t, db.Model(&head).UpdateColumn("coverage_epoch", 3).Error)
				case "mirror":
					table.Generation++
				case "physical":
					// Even the same logical generation cannot stand in for the
					// original physical resolver snapshot.
					router := partition.NewRouter("i")
					require.NoError(t, router.Update(*table))
					require.NoError(t, api.RDB.EnableSharding(router, map[int]*gorm.DB{1: sqlitetest.OpenMemory(t, nil)}))
				case "expiry":
					advance(controljournal.ContinuityLifetime)
				case "purge", "incarnation":
					at := floor.ObservedAt.Add(time.Second)
					if tc.change == "incarnation" {
						// A newly visible earlier completion passes the time
						// check but belongs to a different erasure epoch.
						at = floor.ObservedAt.Add(-time.Second)
					}
					require.NoError(t, db.Create(&rdb.PurgedTenant{
						Token: floor.Tenant, Epoch: at, PlantedAt: at, CompletedAt: &at,
					}).Error)
				}
				return nil
			})
			require.True(t, published)
			require.ErrorIs(t, err, tc.want)
			var current ControlClaimHead
			require.NoError(t, db.First(&current).Error)
			require.Zero(t, current.PublishedGeneration)
			require.Zero(t, current.PublishedCoverageEpoch)
		})
	}
}

func TestControlFloorLogicalAcknowledgementFreesRelayPage(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	table := enableLogicalFloors(t)
	for i := range 65 {
		tenant := core.WithTenant(ctx, fmt.Sprintf("tenant-%02d", i))
		require.NoError(t, api.RDB.DB(tenant).Create(&ControlClaimHead{
			Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2,
		}).Error)
	}

	// A statement covers one tenant. Each pass must refuse the other
	// tenants on the page and publish only the one with matching proof.
	relay := func(tenant string) []string {
		t.Helper()
		signed := signedFloorContext(t, core.WithTenant(ctx, tenant), table)
		var sent []string
		err := api.RelayControlFloors(signed, func(_ context.Context, floor control.ClaimFloor) error {
			require.EqualValues(t, 7, floor.Placement)
			sent = append(sent, floor.Tenant)
			return nil
		})
		require.ErrorIs(t, err, controljournal.ErrOwnerProof)
		return sent
	}
	require.Empty(t, relay("tenant-64"))
	require.Equal(t, []string{"tenant-00"}, relay("tenant-00"))
	require.Equal(t, []string{"tenant-64"}, relay("tenant-64"))
	require.Empty(t, relay("tenant-64"))
}

func TestControlFloorOutboxCoalescesAndRepairsHeldCoverage(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	checkControlFloorOutbox(t, api, ctx, groupHold("arid", 1))
}

func checkControlFloorOutbox(t *testing.T, api *Api, ctx context.Context, request *ControlHoldPlaceRequest) {
	t.Helper()
	absent, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.True(t, absent.Valid())
	require.Equal(t, control.FloorAbsent, absent.Presence)
	require.Zero(t, absent.Generation)

	claim, err := api.PlaceControlHold(ctx, request)
	require.NoError(t, err)
	first, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.Equal(t, control.FloorPresent, first.Presence)
	require.Positive(t, first.CoverageEpoch)

	publishOwnFloor := func(publish func(control.ClaimFloor) error) func(context.Context, control.ClaimFloor) error {
		return func(_ context.Context, fact control.ClaimFloor) error {
			if fact.Tenant != first.Tenant {
				return nil
			}
			return publish(fact)
		}
	}
	brokerDown := errors.New("broker is unavailable")
	require.ErrorIs(t, api.RelayControlFloors(ctx, publishOwnFloor(func(control.ClaimFloor) error {
		return brokerDown
	})), brokerDown)
	// The relay also sees another tenant when it retries the fixture's floor.
	other := core.WithTenant(ctx, "other-"+first.Tenant)
	require.NoError(t, api.RDB.DB(other).Create(&ControlClaimHead{
		Generation: 1, RequiredProtocol: 1, CoverageEpoch: 1,
	}).Error)
	var published []control.ClaimFloor
	require.NoError(t, api.RelayControlFloors(ctx, publishOwnFloor(func(fact control.ClaimFloor) error {
		published = append(published, fact)
		// A publication racing the next commit can clear only the version it sent.
		_, err := api.RenewControlHold(ctx, claim.Token, request.ExpiresAt.Add(time.Minute))
		return err
	})))
	require.Len(t, published, 1)
	require.Equal(t, first.Generation, published[0].Generation)

	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "arid", 1))
	_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.False(t, enrolled)
	marked, err := api.SweepExpiredControlClaims(ctx)
	require.NoError(t, err)
	require.Zero(t, marked)
	repaired, err := api.ReadControlFloor(ctx)
	require.NoError(t, err)
	require.Greater(t, repaired.Generation, first.Generation)
	require.Greater(t, repaired.CoverageEpoch, first.CoverageEpoch)
	_, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled)

	record := publishOwnFloor(func(fact control.ClaimFloor) error {
		published = append(published, fact)
		return nil
	})
	require.NoError(t, api.RelayControlFloors(ctx, record))
	require.NoError(t, api.RelayControlFloors(ctx, record))
	require.Len(t, published, 2)
	require.Equal(t, repaired.Generation, published[1].Generation)
	require.Equal(t, repaired.CoverageEpoch, published[1].CoverageEpoch)
}
