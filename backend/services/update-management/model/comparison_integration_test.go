// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestComparisonOneDrawAcrossReplicasPostgres(t *testing.T) {
	e := newPGRollouts(t, 40)
	a, b, ctx := e.replica(), e.replica(), e.ctx()
	id, input := comparisonFixture(t, ctx, a, e.devices)
	start, results := make(chan struct{}), make(chan error, 2)
	for _, api := range []*Api{a, b} {
		go func() {
			<-start
			_, err := api.planComparison(ctx, id, input)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, errComparison)
	plan, err := b.planComparison(ctx, id, nil)
	require.NoError(t, err)
	db := a.RDB.DB(ctx)
	for _, parent := range []any{&UpdateRollout{}, &Artifact{}} {
		var n int64
		require.NoError(t, db.Model(&ComparisonMember{}).Where("rollout_id = ?", id).Count(&n).Error)
		require.EqualValues(t, 40, n)
		require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
			key := id
			if _, ok := parent.(*Artifact); ok {
				key = plan.ArtifactId
			}
			require.NoError(t, tx.Unscoped().Where("id = ?", key).Delete(parent).Error)
			for _, row := range []any{&ComparisonMember{}, &RolloutComparison{}} {
				require.NoError(t, tx.Model(row).Where("rollout_id = ?", id).Count(&n).Error)
				require.Zero(t, n)
			}
			return errComparison // restore the parents for the other cascade
		}), errComparison)
	}
}

func TestComparisonRefusesUnitGenerationChangePostgres(t *testing.T) {
	e := newPGRollouts(t, 40)
	a, ctx := e.replica(), e.ctx()
	id, input := comparisonFixture(t, ctx, a, e.devices)
	units := &rolloutUnitLookup{syncDevices: e.devices}
	a.Devices, a.PhysicalUnits = units, true
	for i := range input.Devices {
		pin := &input.Devices[i].Before.Pin
		pin.TrackingDisabled, pin.GenerationKnown = false, true
	}
	_, err := a.planComparison(ctx, id, input)
	require.NoError(t, err)
	units.generation.Store(1)
	_, err = a.planComparison(ctx, id, nil)
	require.Error(t, err)
}
