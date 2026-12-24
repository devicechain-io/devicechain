// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func desiredObligationFixture(t *testing.T) (*gorm.DB, desiredPublishObligation) {
	t.Helper()
	db := newPostgresRdbManager(t).Database
	return db, desiredPublishObligation{
		TenantId:  fmt.Sprintf("desired-obligation-%d", time.Now().UnixNano()),
		AttemptID: "first", BootID: "boot", DeviceToken: "unit", Revision: 1,
		Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("{}"))),
	}
}

func recordTestDesiredObligation(db *gorm.DB, row desiredPublishObligation) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockRoute(tx, row.TenantId, RouteDesiredConfiguration, false); err != nil {
			return err
		}
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		return recordDesiredPublishObligation(tx, row)
	})
}

func TestDesiredPublishObligationStorage(t *testing.T) {
	db, first := desiredObligationFixture(t)
	second, other := first, first
	second.AttemptID = "second"
	other.TenantId += "-other"
	for _, row := range []desiredPublishObligation{first, second, other} {
		require.NoError(t, recordTestDesiredObligation(db, row))
	}
	require.True(t, rdb.IsUniqueViolation(recordTestDesiredObligation(db, first)), "the attempt can only be admitted once")

	found, err := listPendingDesiredPublishObligations(db, first.TenantId, "", 2)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{first, second}, found)
	found, err = listPendingDesiredPublishObligations(db, first.TenantId, first.AttemptID, 1)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{second}, found)
	removed, err := clearDesiredPublishObligation(db, first, DesiredPublishUnknown)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, removed)

	stale := first
	stale.ErasureEpoch++
	removed, err = clearDesiredPublishObligation(db, stale, DesiredNotSent)
	require.NoError(t, err)
	require.False(t, removed, "a proof from another erasure epoch cannot clear the attempt")
	removed, err = clearDesiredPublishObligation(db, second, DesiredSentAndFlushed)
	require.NoError(t, err)
	require.True(t, removed)
	removed, err = clearDesiredPublishObligation(db, second, DesiredSentAndFlushed)
	require.NoError(t, err)
	require.False(t, removed, "repeating the same acknowledgement changes nothing")
	found, err = listPendingDesiredPublishObligations(db, first.TenantId, "", 2)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{first}, found, "a later success leaves the first unknown attempt pending")
	found, err = listPendingDesiredPublishObligations(db, other.TenantId, "", 2)
	require.NoError(t, err)
	require.Equal(t, []desiredPublishObligation{other}, found)
	for _, row := range []desiredPublishObligation{first, other} {
		removed, err = clearDesiredPublishObligation(db, row, DesiredNotSent)
		require.NoError(t, err)
		require.True(t, removed)
	}
}

func TestDesiredPublishObligationPurge(t *testing.T) {
	db, row := desiredObligationFixture(t)
	ctx := context.Background()
	require.NoError(t, db.Exec(`INSERT INTO "device-management".control_route_exclusions
 (tenant_id, route, state, generation, placement_group, placement_epoch, erasure_epoch, closing_at, actor, reason)
 VALUES (?, ?, 'CLOSING', 1, 0, 0, 0, now(), 'ops', 'retire configuration delivery')`,
		row.TenantId, RouteDesiredConfiguration).Error)
	require.NoError(t, recordTestDesiredObligation(db, row))
	require.NoError(t, schema.NewDesiredPublishObligationsSchema().Migrate(db), "replay with a pending row")

	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
		Table: tenantpurge.Table{Schema: "device-management", Name: "desired_publish_obligations"},
		Class: tenantpurge.ClassDirect, Column: "tenant_id",
	})
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(ctx, db, plan, row.TenantId, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, row.TenantId, epoch, nil)
	require.ErrorContains(t, err, "pending configuration publish obligation blocks tenant erasure")
	newAttempt := row
	newAttempt.AttemptID = "late"
	require.ErrorIs(t, recordTestDesiredObligation(db, newAttempt), rdb.ErrTenantPurged, "the veto leaves the fence standing")
	var count int64
	require.NoError(t, db.WithContext(attributeTestTenant(row.TenantId)).Model(&DeviceRouteExclusion{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "the veto rolls back deletes earlier in the same sweep")

	missingProof := func(context.Context, desiredPublishObligation) (bool, error) { return false, nil }
	removed, err := cleanupDesiredPublishObligation(db, row, missingProof)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, removed)
	proofUnavailable := errors.New("proof unavailable")
	removed, err = cleanupDesiredPublishObligation(db, row, func(context.Context, desiredPublishObligation) (bool, error) {
		return false, proofUnavailable
	})
	require.ErrorIs(t, err, proofUnavailable)
	require.False(t, removed)
	removed, err = cleanupDesiredPublishObligation(db, row, func(_ context.Context, pinned desiredPublishObligation) (bool, error) {
		return pinned == row, nil
	})
	require.NoError(t, err)
	require.True(t, removed, "positive proof clears the row with the erasure fence still standing")

	erased, err := tenantpurge.Sweep(ctx, db, plan, row.TenantId, epoch, nil)
	require.NoError(t, err)
	require.True(t, erased.Complete())
	require.EqualValues(t, 1, erased.Rows)
	require.NoError(t, tenantpurge.LiftFence(ctx, db, plan, row.TenantId, epoch, nil))
	again, err := tenantpurge.Sweep(ctx, db, plan, row.TenantId, epoch, nil)
	require.NoError(t, err)
	require.True(t, again.Complete())
	require.Zero(t, again.Rows, "a second purge pass changes nothing")
	require.Empty(t, again.Redacted)
}
