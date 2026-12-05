// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLegacyResolvedAnchorCannotProveShareOwnership(t *testing.T) {
	event := resolvedevent.ResolvedEvent{SourceDeviceToken: "pump", DeviceIncarnation: 21,
		Anchors: []resolvedevent.ResolvedAnchor{{
			AnchorType: "customer", AnchorToken: "reassigned", EntityId: 12, RelationshipId: 30,
		}}}
	row := anchorRows([]byte{1}, event)[0]
	require.Nil(t, row.ShareCustomerID)
	require.Nil(t, row.ShareDeviceID)
	require.Equal(t, "reassigned", row.AnchorToken)
}

func TestEventAnchorsRetainResolvedShareIncarnations(t *testing.T) {
	event := resolvedevent.ResolvedEvent{SourceDeviceToken: "pump", DeviceIncarnation: 21,
		Anchors: []resolvedevent.ResolvedAnchor{
			{AnchorType: "customer", AnchorToken: "works", EntityId: 11, ShareOwnershipVerified: true},
			{AnchorType: "customer", AnchorToken: "legacy"},
			{AnchorType: "group", AnchorToken: "north", EntityId: 12},
		}}
	rows := anchorRows([]byte{1}, event)
	require.Len(t, rows, 3)
	require.NotNil(t, rows[0].ShareDeviceID)
	require.NotNil(t, rows[0].ShareCustomerID)
	require.EqualValues(t, 21, *rows[0].ShareDeviceID)
	require.EqualValues(t, 11, *rows[0].ShareCustomerID)
	require.Nil(t, rows[1].ShareDeviceID)
	require.Nil(t, rows[2].ShareCustomerID)
	event.DeviceIncarnation = 0
	require.Nil(t, anchorRows([]byte{1}, event)[0].ShareCustomerID)
}

func TestReplayStoresAnchorWithoutShareOwnership(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	ctx := core.WithTenant(context.Background(), "acme")
	event := batchEvent(1, false, batchT0)
	event.DeviceIncarnation = 21
	event.Anchors = []resolvedevent.ResolvedAnchor{{
		AnchorType: "customer", AnchorToken: "works", EntityId: 11, ShareOwnershipVerified: true,
	}}
	require.NoError(t, db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		outcome, err := worker.replayWrite(ctx, tx, event)
		require.Equal(t, model.ReplayReplayed, outcome)
		return err
	}))
	var anchor model.EventAnchor
	require.NoError(t, db.WithContext(ctx).Take(&anchor).Error)
	require.Equal(t, "works", anchor.AnchorToken)
	require.Nil(t, anchor.ShareCustomerID)
	require.Nil(t, anchor.ShareDeviceID)
}
