// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

func TestEventAnchorsRetainResolvedShareIncarnations(t *testing.T) {
	event := resolvedevent.ResolvedEvent{SourceDeviceToken: "pump", DeviceIncarnation: 21,
		Anchors: []resolvedevent.ResolvedAnchor{
			{AnchorType: "customer", AnchorToken: "works", EntityId: 11},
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
	event.DeviceIncarnation = 21
	clearReplayCustomerEvidence(event.Anchors)
	replayed := anchorRows([]byte{1}, event)
	require.Nil(t, replayed[0].ShareCustomerID)
	require.Equal(t, "works", replayed[0].AnchorToken)
}
