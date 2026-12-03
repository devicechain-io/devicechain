// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/core"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func newCaptureIncarnationRig(t *testing.T) *resolveRig {
	t.Helper()
	tables := append(append([]any(nil), resolveRigTables...),
		&model.DeviceReplacement{}, &model.DeviceAlias{}, &model.IntegrationUnregisteredDevice{},
		&model.FleetOperationLine{}, &model.FleetOperationEvent{}, &model.DeviceConfigurationRevision{},
		&model.DeviceConfigurationReport{}, &model.DeviceConfigurationState{},
		&model.PendingOwnershipFact{}, &model.PendingEntityDeletion{}, &model.PendingAlarmEvent{},
		&model.EntityAttribute{}, &model.AttributeGeneration{}, &model.Alarm{}, &model.DeviceTombstone{},
	)
	return buildResolveRig(t, putest.NewSQLiteDB(t, tables...), false, 0, nil)
}

func TestCaptureCannotResolveToSuccessor(t *testing.T) {
	rig := newCaptureIncarnationRig(t)
	predecessors, err := rig.api.DevicesByToken(rig.ctx, []string{"dev"})
	require.NoError(t, err)
	require.Len(t, predecessors, 1)
	before := time.Now().UTC()
	deleted, err := rig.api.DeleteDevice(rig.ctx, "dev")
	require.NoError(t, err)
	require.True(t, deleted)
	successor, err := rig.api.CreateDevice(rig.ctx, &model.DeviceCreateRequest{Token: "dev", DeviceTypeToken: "dt"})
	require.NoError(t, err)
	require.NotEqual(t, predecessors[0].ID, successor.ID)
	var tombstone model.DeviceTombstone
	require.NoError(t, rig.db.WithContext(rig.ctx).First(&tombstone).Error)
	require.Equal(t, predecessors[0].ID, tombstone.DeviceId)

	for _, tc := range []struct {
		name        string
		at          time.Time
		wantFailure bool
	}{
		{"before deletion", before, true},
		{"exact skew boundary", tombstone.DeletedAt.Add(rig.rez.captureClockSkew), true},
		{"after recreation", time.Now().Add(time.Minute), false},
		{"old producer", time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := tempEvent("21")
			event.BrokerAsserted = true
			body, err := esproto.MarshalUnresolvedEvent(event)
			require.NoError(t, err)
			if !tc.at.IsZero() {
				body = protowire.AppendTag(body, 23, protowire.Fixed64Type)
				body = protowire.AppendFixed64(body, uint64(tc.at.UnixNano()))
			}
			captured, err := esproto.UnmarshalUnresolvedEvent(body)
			require.NoError(t, err)
			results, reason, err := rig.rez.ResolveEvent(rig.ctx, captured)
			if tc.wantFailure {
				require.Error(t, err, "a predecessor capture must produce no resolved output")
				require.Equal(t, uint(resolvedevent.FailureReason_PredecessorIncarnation), reason)
				require.Empty(t, results)
				resolved, failed, acked := processOne(rig, captured, 1)
				require.Zero(t, resolved)
				require.Len(t, failed, 1)
				require.Equal(t, reason, failed[0].reason)
				require.Equal(t, 1, acked)
				return
			}
			require.NoError(t, err)
			require.Len(t, results, 1)
			require.Equal(t, uint64(successor.ID), results[0].Resolved.DeviceIncarnation)
		})
	}
}

func TestCaptureWithoutTenantTombstoneResolvesNormally(t *testing.T) {
	rig := newCaptureIncarnationRig(t)
	event := tempEvent("21")
	event.BrokerAsserted = true
	event.CapturedAt = time.Now().UTC().Add(-time.Minute)
	for _, test := range []struct {
		name           string
		addOtherTenant bool
	}{
		{"no tombstone", false},
		{"another tenant deleted the same token", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.addOtherTenant {
				other := core.WithTenant(context.Background(), "another-tenant")
				require.NoError(t, rig.db.WithContext(other).Create(&model.DeviceTombstone{
					DeviceId: 100, DeviceToken: event.Device, DeletedAt: event.CapturedAt.Add(time.Second),
				}).Error)
			}
			results, _, err := rig.rez.ResolveEvent(rig.ctx, event)
			require.NoError(t, err)
			require.Len(t, results, 1)
			require.Equal(t, event.Device, results[0].Resolved.SourceDeviceToken)
		})
	}
}
