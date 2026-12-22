// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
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
	return signedFloorContextFor(t, ctx, table, 0, new(bool))
}

// signedFloorContextFor signs for the given erasure epoch. Setting replaced withdraws the
// verification key, as an owner does once it answers for another boot.
func signedFloorContextFor(t *testing.T, ctx context.Context, table *partition.Table, erasure int64, replaced *bool) context.Context {
	t.Helper()
	proof := ownerFixture(ctx, 17, 3, control.ModeEnforce).ActivationProof
	proof.ErasureEpoch = nil
	proof.PlacementEpoch = 4
	now := controlNow()
	statement := controljournal.Continuity{
		ActivationProof: proof, Instance: "i", FirstEpoch: 1, Generation: table.Generation,
		VPartition: table.VPartition("i", proof.TenantId), Floors: &controljournal.ErasureFloors{Device: erasure},
		IssuedAt: now, Deadline: now.Add(controljournal.ContinuityLifetime),
	}
	raw, err := statement.Encode()
	require.NoError(t, err)
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	signed, err := controljournal.SignActivationEvidence(controljournal.PurposeContinuity, key, raw)
	require.NoError(t, err)
	return controljournal.WithContinuity(ctx, "i", func() partition.Table { return *table },
		func(string) (ed25519.PublicKey, error) {
			if *replaced {
				return nil, controljournal.ErrOwnerProof
			}
			return key.Public().(ed25519.PublicKey), nil
		}, signed)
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
		{"boot", controljournal.ErrOwnerProof},
		{"expiry", controljournal.ErrOwnerProof},
		{"purge", rdb.ErrTenantPurged},
		{"incarnation", nil},
	} {
		t.Run(tc.change, func(t *testing.T) {
			api, ctx, advance := controlFixture(t)
			table := enableLogicalFloors(t)
			replaced := false
			ctx = signedFloorContextFor(t, ctx, table, 0, &replaced)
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
				case "boot":
					replaced = true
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

// onFloorUpdate runs change after the acknowledgement's UPDATE and before its commit.
func onFloorUpdate(t *testing.T, db *gorm.DB, change func()) *int {
	t.Helper()
	updates := new(int)
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:floor_update", func(tx *gorm.DB) {
		if schema := tx.Statement.Schema; schema != nil && schema.Table == (ControlClaimHead{}).TableName() {
			*updates++
			change()
		}
	}))
	return updates
}

// The head's lock holds neither the routing table, the endorsement nor the clock.
func TestControlFloorAcknowledgementRollsBackAMovedRoute(t *testing.T) {
	for _, tc := range []struct {
		change string
		want   error
	}{
		{"mirror", controljournal.ErrOwnerProof},
		{"boot", controljournal.ErrOwnerProof},
		{"expiry", controljournal.ErrOwnerProof},
		{"physical", nil},
	} {
		t.Run(tc.change, func(t *testing.T) {
			api, ctx, advance := controlFixture(t)
			table, replaced := enableLogicalFloors(t), false
			ctx = signedFloorContextFor(t, ctx, table, 0, &replaced)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.Create(&ControlClaimHead{Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2}).Error)
			updates := onFloorUpdate(t, api.RDB.Database, func() {
				switch tc.change {
				case "mirror":
					table.Generation++
				case "boot":
					replaced = true
				case "expiry":
					advance(controljournal.ContinuityLifetime)
				case "physical":
					router := partition.NewRouter("i")
					require.NoError(t, router.Update(*table))
					require.NoError(t, api.RDB.EnableSharding(router, map[int]*gorm.DB{1: sqlitetest.OpenMemory(t, nil)}))
				}
			})
			err := api.RelayControlFloors(ctx, func(context.Context, control.ClaimFloor) error { return nil })
			require.ErrorIs(t, err, tc.want)
			require.Equal(t, 1, *updates, "the route must change under the update")
			var head ControlClaimHead
			require.NoError(t, db.First(&head).Error)
			require.Zero(t, head.PublishedGeneration)
			require.Zero(t, head.PublishedCoverageEpoch)
		})
	}
}

// Tenants that stay pending cannot keep the one behind their page from its turn.
func TestControlFloorRelayPassesAPendingPage(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	table := enableLogicalFloors(t)
	for i := range controlFloorRelayPage + 1 {
		tenant := core.WithTenant(ctx, fmt.Sprintf("tenant-%02d", i))
		require.NoError(t, api.RDB.DB(tenant).Create(&ControlClaimHead{
			Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2,
		}).Error)
	}
	// A statement covers one tenant, so every other tenant of a pass is refused.
	relay := func(tenant string) []string {
		t.Helper()
		var sent []string
		err := api.RelayControlFloors(signedFloorContext(t, core.WithTenant(ctx, tenant), table),
			func(_ context.Context, floor control.ClaimFloor) error {
				sent = append(sent, floor.Tenant)
				return nil
			})
		require.ErrorIs(t, err, controljournal.ErrOwnerProof)
		return sent
	}
	require.Empty(t, relay("tenant-64"))
	require.Equal(t, []string{"tenant-64"}, relay("tenant-64"))
	var pending int64
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).Model(&ControlClaimHead{}).
		Where("published_generation = 0").Count(&pending).Error)
	require.EqualValues(t, controlFloorRelayPage, pending, "the first page is still pending")
	// The next round begins again at the front.
	require.Equal(t, []string{"tenant-00"}, relay("tenant-00"))
}

// pendingFloors gives each tenant an unpublished head.
func pendingFloors(t *testing.T, api *Api, ctx context.Context, tenants ...string) {
	t.Helper()
	for _, tenant := range tenants {
		require.NoError(t, api.RDB.DB(core.WithTenant(ctx, tenant)).Create(&ControlClaimHead{
			Generation: 3, RequiredProtocol: 1, CoverageEpoch: 2,
		}).Error)
	}
}

// A slow failure in front of a healthy tenant leaves it too little of every pass. It must
// get a pass of its own instead of the same short remainder each time.
func TestControlFloorRelayKeepsAnInterruptedTurn(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	brokerDown := errors.New("broker is unavailable")
	pendingFloors(t, api, ctx, "a")
	require.ErrorIs(t, api.RelayControlFloors(ctx, func(context.Context, control.ClaimFloor) error {
		return brokerDown
	}), brokerDown)
	pendingFloors(t, api, ctx, "b")
	var order, sent []string
	publish := func(ctx context.Context, floor control.ClaimFloor) error {
		order = append(order, floor.Tenant)
		deadline, _ := ctx.Deadline()
		work, err := 200*time.Millisecond, error(nil)
		if floor.Tenant == "b" {
			work, err = time.Until(deadline)-50*time.Millisecond, brokerDown
		}
		select {
		case <-time.After(work):
		case <-ctx.Done():
			return ctx.Err()
		}
		if err == nil {
			sent = append(sent, floor.Tenant)
		}
		return err
	}
	require.ErrorIs(t, api.RelayControlFloors(ctx, publish), brokerDown)
	require.Equal(t, "b", order[0], "the pass must begin behind the tenant that failed before")
	require.Empty(t, sent)
	require.Error(t, api.RelayControlFloors(ctx, publish))
	require.Equal(t, []string{"a"}, sent)
}

// The first tenant of a pass gives up its turn even if it used the whole deadline.
func TestControlFloorRelayPassesASlowFirstTenant(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	pendingFloors(t, api, ctx, "a", "b")
	var sent []string
	publish := func(ctx context.Context, floor control.ClaimFloor) error {
		if floor.Tenant == "a" {
			<-ctx.Done()
			return ctx.Err()
		}
		sent = append(sent, floor.Tenant)
		return nil
	}
	require.ErrorIs(t, api.RelayControlFloors(ctx, publish), context.DeadlineExceeded)
	require.Empty(t, sent)
	require.ErrorIs(t, api.RelayControlFloors(ctx, publish), context.DeadlineExceeded)
	require.Equal(t, []string{"b"}, sent)
}

func TestControlFloorRelayUsesItsPageWhenTheWrapFails(t *testing.T) {
	api, ctx, _ := controlFixture(t)
	pendingFloors(t, api, ctx, "a", "c")
	api.controlFloorRelayCursor.advance(0, "b")
	unavailable := errors.New("wrap query failed")
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:floor_wrap", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "tenant_id <= ") {
			_ = tx.AddError(unavailable)
		}
	}))
	var sent []string
	require.ErrorIs(t, api.RelayControlFloors(ctx, func(_ context.Context, floor control.ClaimFloor) error {
		sent = append(sent, floor.Tenant)
		return nil
	}), unavailable)
	require.Equal(t, []string{"c"}, sent)
	require.Equal(t, "c", api.controlFloorRelayCursor.at(0))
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
