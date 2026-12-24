// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A tenant purge locks the devices, then deletes the definitions, and reaches types and profiles
// last. A write admitted before the fence can overlap it. A writer that holds a type or a profile
// is stopped there, a real sweep runs until it waits for that writer, and the writer goes on to
// the rows the sweep already has. It must yield: the sweep finishes, and nobody deadlocks.
func TestParentHeldWritersYieldToPurgePostgres(t *testing.T) {
	for _, c := range []struct {
		name, holds string
		seed        func(t *testing.T, f *pgFixture)
		write       func(f *pgFixture, ctx context.Context) error
		busy        error
	}{
		{"device profile delete, command", "device_profiles", func(t *testing.T, f *pgFixture) {
			_, err := f.api.CreateCommandDefinition(f.ctx, &CommandDefinitionCreateRequest{Token: "cmd", DeviceProfileToken: "gone", CommandKey: "drive"})
			require.NoError(t, err)
		}, deleteGoneProfile, errProfileRowsBusy},
		{"device profile delete, rule", "device_profiles", func(t *testing.T, f *pgFixture) {
			_, err := f.api.CreateDetectionRule(f.ctx, &DetectionRuleCreateRequest{Token: "rule", DeviceProfileToken: "gone", Definition: `{}`})
			require.NoError(t, err)
		}, deleteGoneProfile, errProfileRowsBusy},
		{"device profile delete, version", "device_profiles", func(t *testing.T, f *pgFixture) {
			// No definition is left to refuse NOWAIT, so only the bound ends the wait on the version.
			_, err := f.api.PublishDeviceProfile(f.ctx, "gone", nil, nil, "someone")
			require.NoError(t, err)
		}, deleteGoneProfile, errProfileRowsBusy},
		{"device type re-point", "device_types", func(t *testing.T, f *pgFixture) { f.device("member") },
			func(f *pgFixture, ctx context.Context) error {
				_, err := f.api.UpdateDeviceType(ctx, "dt-a", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("gone")})
				return err
			}, errDeviceOfTypeBusy},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newPgFixture(t)
			_, err := f.api.CreateDeviceProfile(f.ctx, &DeviceProfileCreateRequest{Token: "gone"})
			require.NoError(t, err)
			c.seed(t, f)
			ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
			defer cancel()
			system := core.WithSystemContext(ctx)
			sys := f.mgr.DB(system)
			plan, err := tenantpurge.Classify(system, sys)
			require.NoError(t, err)
			attrprotocol.RegisterPurge(plan)
			deadlocks := watchDeadlocks(t, f.api)

			held, release := parkDeleteRace(t, f.api, ctx, "query", "holder", func(tx *gorm.DB) bool {
				_, locking := tx.Statement.Clauses["FOR"]
				return locking && tx.Statement.Table == c.holds
			})
			defer release()
			written := make(chan error, 1)
			go func() { written <- c.write(f, context.WithValue(ctx, deleteRaceRole{}, "holder")) }()
			writer := deleteRacePID(t, ctx, held)
			swept := make(chan error, 1)
			go func() {
				_, err := tenantpurge.Sweep(system, sys, plan, f.tenant, time.Now().UTC().Add(-time.Second), nil)
				swept <- err
			}()
			require.True(t, blockedOrDone(t, f.mgr.Database, writer, swept), "the sweep must reach the writer's parent")
			release()

			require.NoError(t, awaitResult(t, ctx, swept, "the sweep"))
			err = awaitResult(t, ctx, written, "the write")
			// A retry that starts after the sweep committed finds its parent gone.
			// A re-point whose three attempts run out while the sweep still holds the profile is
			// refused as stale: it writes nothing and asks the caller to reload. That is the
			// retry-exhaustion answer, not a committed delete.
			repointRefused := c.name == "device type re-point" && errors.Is(err, ErrDeviceTypeProfileMoved)
			require.True(t, errors.Is(err, c.busy) || errors.Is(err, gorm.ErrRecordNotFound) || repointRefused, "got %v", err)
			require.Zero(t, deadlocks.Load(), "the writer waited for a row the sweep held")
			for _, table := range []string{"devices", "device_types", "device_profiles", "device_profile_versions", "command_definitions", "detection_rules"} {
				var left int64
				require.NoError(t, sys.Table(`"device-management".`+table).Where("tenant_id = ?", f.tenant).Count(&left).Error)
				require.Zero(t, left, table)
			}
		})
	}
}

func deleteGoneProfile(f *pgFixture, ctx context.Context) error {
	_, err := f.api.DeleteDeviceProfile(ctx, "gone")
	return err
}

// A type re-point whose profile stays held past all of its attempts is refused with the stale
// answer and writes nothing: the type keeps its profile and the caller reloads and retries.
func TestTypeRepointRefusedAndUnchangedWhileTheProfileStaysHeld(t *testing.T) {
	f := newPgFixture(t)
	_, err := f.api.CreateDeviceProfile(f.ctx, &DeviceProfileCreateRequest{Token: "gone"})
	require.NoError(t, err)
	f.device("member")
	before, err := f.api.DeviceTypesByToken(f.ctx, []string{"dt-a"})
	require.NoError(t, err)
	require.Len(t, before, 1)

	ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
	defer cancel()
	holder := f.mgr.DB(core.WithSystemContext(ctx)).Begin()
	defer holder.Rollback()
	var held []DeviceProfile
	require.NoError(t, holder.Clauses(clause.Locking{Strength: "UPDATE"}).Find(&held).Error)
	require.NotEmpty(t, held, "the holder locked no profile")

	_, err = f.api.UpdateDeviceType(ctx, "dt-a", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("gone")})
	require.ErrorIs(t, err, ErrDeviceTypeProfileMoved)
	require.NoError(t, holder.Rollback().Error)

	after, err := f.api.DeviceTypesByToken(f.ctx, []string{"dt-a"})
	require.NoError(t, err)
	require.Len(t, after, 1)
	require.Equal(t, before[0].ProfileId, after[0].ProfileId, "a refused re-point wrote nothing")
	require.Equal(t, before[0].UpdatedAt, after[0].UpdatedAt)
}
