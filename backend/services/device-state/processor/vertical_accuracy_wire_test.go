// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	dmprocessor "github.com/devicechain-io/dc-device-management/processor"
	esprocessor "github.com/devicechain-io/dc-event-sources/processor"
	esproto "github.com/devicechain-io/dc-event-sources/proto"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtime"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

// From the device's own JSON, through the decoder and the resolver, to the stored row: a
// verticalAccuracy that is no error in metres is missing from the fix and never costs it.
func TestInvalidVerticalAccuracyKeepsTheStoredFix(t *testing.T) {
	sp := newLocationProcessor(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	resolver := dmprocessor.NewEventResolver(1, nil, "", dmprocessor.EventTimePolicy{}, nil, nil, nil, nil, nil, nil)
	at := time.Now().UTC().Truncate(time.Second)
	for i, tc := range []struct {
		value string
		known bool
	}{{`"0.25"`, true}, {`-1`, false}, {`"-1"`, false}, {`"unknown"`, false}, {`"1e30"`, false}, {`1e30`, false}} {
		occurred := at.Add(time.Duration(i) * time.Second)
		event, payload, err := esprocessor.NewJsonDecoder(nil).Decode([]byte(`{"device":"phone","eventType":"Location","payload":{"entries":[
			{"latitude":"47","longitude":"8","elevation":"3","accuracy":"0.5","verticalAccuracy":`+tc.value+`}]}}`), occurred)
		require.NoError(t, err, tc.value)
		event.Payload = payload
		wire, err := esproto.MarshalUnresolvedEventAs(event, eventtime.WireCompact)
		require.NoError(t, err)
		event, err = esproto.UnmarshalUnresolvedEvent(wire)
		require.NoError(t, err)
		resolved, err := resolver.ResolveLocationsEventPayload(ctx, nil, nil, event)
		require.NoError(t, err)
		sp.mergeOne(context.Background(), locationMessage(t, "phone", occurred, resolved.(*resolvedevent.ResolvedLocationsPayload).Entries))

		row := loadProjectedLocation(t, sp, ctx, "phone")
		require.True(t, row.OccurredTime.Equal(occurred), "%s cost the device its fix", tc.value)
		require.Equal(t, 3.0, row.Elevation.Float64)
		require.Equal(t, tc.known, row.ReportedVerticalAccuracy().Valid, tc.value)
	}
}
