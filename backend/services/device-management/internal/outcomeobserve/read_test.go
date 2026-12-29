// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventenvelope"
	"github.com/devicechain-io/dc-microservice/eventidentity/eventid"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	re "github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	ctx     context.Context
	manager *messaging.NatsManager
	js      jetstream.JetStream
	stream  jetstream.Stream
	targets map[string]Target
	start   Position
}

func setup(t *testing.T) *fixture {
	b := permtest.Start(t, "lab", permtest.WithoutReconcile(), permtest.WithOpenUser())
	t.Cleanup(func() { b.RequireNoViolations(t) })
	ms := &core.Microservice{InstanceId: "lab", FunctionalArea: "device-management", Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats = b.NatsConfiguration(ms.FunctionalArea)
	m := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), nil)
	require.NoError(t, m.ExecuteInitialize(t.Context()))
	t.Cleanup(m.Close)
	js, err := jetstream.New(b.ConnectOpen(t))
	require.NoError(t, err)
	ctx := core.WithTenant(t.Context(), "one")
	stream, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name: messaging.StreamName("lab", streams.ResolvedEvents), AllowDirect: true,
		Subjects: messaging.StreamSubjects("lab", streams.ResolvedEvents),
	})
	require.NoError(t, err)
	f := &fixture{ctx: ctx, manager: m, js: js, stream: stream, targets: map[string]Target{
		"thermostat": {7, 0, "room@1", Metric{"temp", 11}, Metric{"setting", 12}},
	}}
	_, f.start, err = f.read()
	require.NoError(t, err)
	return f
}

func (f *fixture) read() ([]Observation, Position, error) {
	return Read(f.ctx, f.manager, rdb.TenantIncarnation{Known: true}, f.targets, f.start)
}

func sample() *re.ResolvedEvent {
	at := time.Unix(1750000000, 123).UTC()
	return &re.ResolvedEvent{
		SourceDeviceToken: "thermostat", DeviceIncarnation: 7, UnitGeneration: new(uint64(0)),
		SenderPrincipalKind: new(re.PrincipalKind_DEVICE_DIRECT), SenderPrincipalId: "thermostat",
		Source: "mqtt", ProfileVersionToken: "room@1", EventType: eventtype.Measurement,
		OccurredTime: at, ProcessedTime: at.Add(time.Second),
		Payload: &re.ResolvedMeasurementsPayload{Entries: []re.ResolvedMeasurementsEntry{
			{OccurredTime: at.Add(-time.Second), Entries: []re.ResolvedMeasurementEntry{
				{Name: "temp", Value: "90071992547.40993", Classifier: new(uint64(11)), Unit: new("C"), DataType: new("DOUBLE")},
				{Name: "other", Value: "3"},
			}},
			{OccurredTime: at, Entries: []re.ResolvedMeasurementEntry{
				{Name: "setting", Value: "21", Classifier: new(uint64(12)), Unit: new("C"), DataType: new("INT")},
			}},
		}},
	}
}

func message(t *testing.T, tenant string, events ...*re.ResolvedEvent) *nats.Msg {
	m := nats.NewMsg(messaging.ScopedSubject("lab", tenant, streams.ResolvedEvents))
	var members []eventenvelope.Event
	for i, e := range events {
		data, err := re.MarshalResolvedEvent(e)
		require.NoError(t, err)
		members = append(members, eventenvelope.Event{Index: uint32(i + 3), Bytes: data})
	}
	m.Data = members[0].Bytes
	if len(events) > 1 {
		data, err := eventenvelope.Encode(eventenvelope.Header{Kind: eventenvelope.KindResolved, Tenant: tenant}, members)
		require.NoError(t, err)
		m.Data = data
		m.Header.Set(eventenvelope.HeaderName, eventenvelope.HeaderValue)
	}
	return m
}

func (f *fixture) publish(t *testing.T, msg *nats.Msg) {
	_, err := f.js.PublishMsg(f.ctx, msg)
	require.NoError(t, err)
}

func TestObserveCurrentUnit(t *testing.T) {
	f := setup(t)
	for _, change := range []func(*re.ResolvedEvent){
		func(e *re.ResolvedEvent) { e.UnitGeneration = new(uint64(1)) },
		func(e *re.ResolvedEvent) { e.UnitGeneration = nil },
		func(e *re.ResolvedEvent) { e.DeviceIncarnation++ },
		func(e *re.ResolvedEvent) { e.ProfileVersionToken = "room@2" },
		func(e *re.ResolvedEvent) { e.SenderPrincipalId = "other" },
		func(e *re.ResolvedEvent) { e.SenderPrincipalKind = new(re.PrincipalKind_GATEWAY_DELEGATED) },
	} {
		e := sample()
		change(e)
		f.publish(t, message(t, "one", e))
	}
	e := sample()
	f.publish(t, message(t, "one", e, e))
	got, head, err := f.read()
	require.NoError(t, err)
	require.Len(t, got, 4)
	id, err := eventid.OfResolved("one", e)
	require.NoError(t, err)
	require.Equal(t, id, got[0].EventID)
	require.Equal(t, "90071992547.40993", got[0].Value)
	require.Equal(t, "C", *got[0].Unit)
	require.Equal(t, uint64(11), *got[0].Classifier)
	require.True(t, got[0].At.Equal(e.OccurredTime.Add(-time.Second)))
	require.True(t, got[0].Received.Equal(e.ProcessedTime))
	require.Equal(t, "21", got[1].Value)
	require.Equal(t, 1, got[1].Entry)
	require.Equal(t, uint32(4), got[2].Member)
	require.Equal(t, head, got[3].Position)
}

func TestObserveTenantOnly(t *testing.T) {
	f := setup(t)
	for _, tenant := range []string{"two", "one", "two"} {
		f.publish(t, message(t, tenant, sample()))
	}
	got, head, err := f.read()
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, uint64(2), got[0].Sequence)
	require.Equal(t, uint64(3), head.Sequence)
	f.start = head
	msg := message(t, "two", sample(), sample())
	msg.Subject = messaging.ScopedSubject("lab", "one", streams.ResolvedEvents)
	f.publish(t, msg)
	f.refuses(t, ErrIncomplete)
}

func (f *fixture) refuses(t *testing.T, reason error) {
	t.Helper()
	got, next, err := f.read()
	require.ErrorIs(t, err, reason)
	require.Equal(t, f.start, next)
	require.Nil(t, got)
}

func TestObserveIncompleteKeepsPosition(t *testing.T) {
	f := setup(t)
	msg := message(t, "one", sample())
	f.publish(t, msg)
	msg.Data = []byte{0xff}
	f.publish(t, msg)
	f.refuses(t, ErrIncomplete)
}

func TestObserveEvictedStart(t *testing.T) {
	f := setup(t)
	f.publish(t, message(t, "one", sample()))
	require.NoError(t, f.stream.Purge(f.ctx))
	f.refuses(t, ErrEvicted)
}

func TestObserveByteLimitAndCancellation(t *testing.T) {
	f := setup(t)
	e := sample()
	e.Source = strings.Repeat("s", 768<<10)
	msg := message(t, "one", e)
	for range 11 {
		f.publish(t, msg)
	}
	f.refuses(t, ErrIncomplete)
	f.start = Position{}
	got, next, err := f.read()
	require.NoError(t, err)
	require.Empty(t, got)
	require.Equal(t, uint64(11), next.Sequence)
	f.start = next
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	f.ctx = ctx
	f.refuses(t, ErrIncomplete)
}

func TestObserveRouteAndRecreation(t *testing.T) {
	f := setup(t)
	f.ctx = core.WithTenant(f.ctx, "two")
	f.refuses(t, ErrRouting)
	f.ctx = core.WithTenant(f.ctx, "one")
	cfg := f.stream.CachedInfo().Config
	require.NoError(t, f.js.DeleteStream(f.ctx, cfg.Name))
	_, err := f.js.CreateStream(f.ctx, cfg)
	require.NoError(t, err)
	f.refuses(t, ErrRecreated)
}

func TestObserveThroughput(t *testing.T) {
	f := setup(t)
	const count = 3000
	msg := message(t, "one", sample())
	for range count {
		f.publish(t, msg)
	}
	start := time.Now()
	got, head, err := f.read()
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Len(t, got, 2*count)
	require.Equal(t, uint64(count), head.Sequence)
	t.Logf("%d messages of %d bytes in %s, %.0f msg/s", count, len(msg.Data), elapsed, count/elapsed.Seconds())
}
