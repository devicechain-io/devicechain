// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	dmodel "github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	re "github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/transport"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func collected(t *testing.T, target Target, e *re.ResolvedEvent) []Observation {
	t.Helper()
	var out []Observation
	require.True(t, collect(t.Context(), "one", map[string]Target{e.SourceDeviceToken: target}, Position{Sequence: 1}, 0, e, &out))
	return out
}

func TestWhoseReadingsCount(t *testing.T) {
	direct, broker := re.PrincipalKind_DEVICE_DIRECT, re.PrincipalKind_BROKER_TOPIC_ASSERTED
	unit := func(n uint64) *uint64 { return &n }
	for _, c := range []struct {
		name        string
		kind        *re.PrincipalKind
		id, source  string
		unit        *uint64
		replacement uint64
		counts      bool
	}{
		{"credential in the message", &direct, "thermostat", "http1", nil, 0, true},
		{"credential, original unit", &direct, "thermostat", "mqtt1", unit(0), 0, true},
		{"credential, current unit", &direct, "thermostat", "mqtt1", unit(9), 9, true},
		{"credential, old unit", &direct, "thermostat", "mqtt1", unit(0), 9, false},
		{"credential, unmarked after a replacement", &direct, "thermostat", "mqtt1", nil, 9, false},
		{"credential, unit of a later replacement", &direct, "thermostat", "mqtt1", unit(9), 0, false},
		{"another device's credential", &direct, "other", "mqtt1", nil, 0, false},
		{"MQTT login", &broker, "", "mqtt1", nil, 0, true},
		{"MQTT login, renamed source", &broker, "", "sparkplug-test", nil, 0, true},
		{"MQTT login after a replacement", &broker, "", "mqtt1", nil, 1, false},
		{"MQTT login with a named sender", &broker, "thermostat", "mqtt1", nil, 0, false},
		{"MQTT login with no source", &broker, "", "", nil, 0, false},
		{"Sparkplug", &broker, "", transport.Qualify(transport.Sparkplug, "plant-a"), nil, 0, false},
		{"LwM2M", &broker, "", string(transport.LwM2M), nil, 0, false},
		{"gateway child", new(re.PrincipalKind_GATEWAY_DELEGATED), "gw", "mqtt1", nil, 0, false},
		{"integration", new(re.PrincipalKind_INTEGRATION_DELEGATED), "lns", transport.Qualify(transport.Integration, "lns"), nil, 0, false},
		{"platform", new(re.PrincipalKind_PLATFORM), "", "mqtt1", nil, 0, false},
		{"unknown", new(re.PrincipalKind_UNKNOWN), "", "mqtt1", nil, 0, false},
		{"not recorded", nil, "", "mqtt1", nil, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := sample()
			e.SenderPrincipalKind, e.SenderPrincipalId, e.Source, e.UnitGeneration = c.kind, c.id, c.source, c.unit
			got := collected(t, Target{7, c.replacement, "room@1", []Metric{{"temp", 11}, {"setting", 12}}}, e)
			if !c.counts {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, 2)
			require.Equal(t, c.replacement, got[0].UnitGeneration)
		})
	}
}

// A default instance: device replacement is off and the device publishes over its own
// MQTT connection, so nothing but the topic names it. The marks must come from the real
// resolver, since a test that writes them by hand passes over values nothing emits.
func TestResolvedMQTTReadingCounts(t *testing.T) {
	resolve := func(mark func(*esmodel.UnresolvedEvent)) *re.ResolvedEvent {
		api := new(dmtest.MockApi)
		device := &dmodel.Device{Model: gorm.Model{ID: 7}, TokenReference: rdb.TokenReference{Token: "thermostat"}, DeviceTypeId: 3}
		api.Mock.On("DevicesByToken").Return([]*dmodel.Device{device}, nil)
		api.Mock.On("TrackedRelationshipsForDevice").Return(&dmodel.EntityRelationshipSearchResults{}, nil)
		api.ProfileScopeResult = &dmodel.ProfileScope{DeviceTypeToken: "room", ProfileVersionToken: "room@1"}
		metric := &dmodel.MetricDefinition{MetricKey: "temp", DataType: string(dmodel.MetricDouble)}
		metric.ID = 11
		api.MetricDefsResult = []*dmodel.MetricDefinition{metric}
		now := time.Now().UTC()
		in := &esmodel.UnresolvedEvent{
			Source: "mqtt1", Device: "thermostat", EventType: eventtype.Measurement, OccurredTime: now, ProcessedTime: now,
			Payload: &esmodel.UnresolvedMeasurementsPayload{Entries: []esmodel.UnresolvedMeasurementsEntry{
				{Measurements: map[string]string{"temp": "21.5"}},
			}},
		}
		mark(in)
		mode := config.NewDeviceManagementConfiguration().DeviceAuthMode
		rez := processor.NewEventResolver(1, api, mode, processor.EventTimePolicy{}, nil, nil, nil, nil, nil, nil)
		out, _, err := rez.ResolveEvent(core.WithTenant(t.Context(), "one"), in)
		require.NoError(t, err)
		require.Len(t, out, 1)
		// Read it back as the reader does, from the stored bytes.
		data, err := re.MarshalResolvedEvent(out[0].Resolved)
		require.NoError(t, err)
		e, err := re.UnmarshalResolvedEvent(data)
		require.NoError(t, err)
		require.Nil(t, e.UnitGeneration)
		return e
	}
	target := Target{7, 0, "room@1", []Metric{{"temp", 11}}}

	mqtt := resolve(func(e *esmodel.UnresolvedEvent) { e.BrokerAsserted = true })
	got := collected(t, target, mqtt)
	require.Len(t, got, 1)
	require.Equal(t, "21.5", got[0].Value)
	target.UnitGeneration = 1
	require.Empty(t, collected(t, target, mqtt))
	target.UnitGeneration = 0

	for _, source := range []string{transport.Qualify(transport.Sparkplug, "plant-a"), string(transport.LwM2M)} {
		e := resolve(func(e *esmodel.UnresolvedEvent) { e.Source, e.AuthenticatedTransport = source, true })
		require.Equal(t, re.PrincipalKind_BROKER_TOPIC_ASSERTED, *e.SenderPrincipalKind)
		require.Empty(t, collected(t, target, e), source)
	}
}
