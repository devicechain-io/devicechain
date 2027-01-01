// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/industrial"
	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

func TestReadingEvents(t *testing.T) {
	first := time.Date(2026, 12, 30, 10, 0, 0, 5e6, time.FixedZone("site", 3600))
	second := first.Add(40 * time.Millisecond)
	got, err := json.Marshal(readingEvents([]industrial.Reading{
		{Child: "motor", Metric: "t", Value: 12.5, At: second}, {Child: "pump", Metric: "t", Value: 1e11, At: first},
		{Child: "motor", Metric: "p", Value: -3, At: first}, {Child: "motor", Metric: "q", Value: 0, At: second},
	}))
	require.NoError(t, err)
	require.JSONEq(t, `[
		{"device":"motor","eventType":"Measurement","occurredTime":"2026-12-30T09:00:00.045Z","payload":{"entries":[
			{"measurements":{"t":"12.5","q":"0"},"occurredTime":"2026-12-30T09:00:00.045Z"},
			{"measurements":{"p":"-3"},"occurredTime":"2026-12-30T09:00:00.005Z"}]}},
		{"device":"pump","eventType":"Measurement","occurredTime":"2026-12-30T09:00:00.005Z","payload":{"entries":[
			{"measurements":{"t":"100000000000"},"occurredTime":"2026-12-30T09:00:00.005Z"}]}}]`, string(got))
}

// Readings taken while the site is offline are in the spool of every local device, in the shed
// class of their child, and reach the platform after a restart with the time they were read.
func TestReadingsUseTheSpoolOfEveryDevice(t *testing.T) {
	dir := dctest.JetStreamStoreDir(t)
	cfg := cmdConfigNoListener("127.0.0.1:1", dir)
	cfg.Commands.Enabled, cfg.Status.Disabled = false, true
	a := newAgent(t, cfg, nil)
	stop := runReady(t, a)
	at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	kept, err := a.captureReadings(t.Context(), []industrial.Reading{
		{Child: "press7-motor", Metric: "t", Value: 12.5, At: at}, {Child: "press7-pump", Metric: "t", Value: 2, At: at},
	})
	require.NoError(t, err)
	require.Equal(t, 2, kept)
	info, err := a.js.StreamInfo(captureStream)
	require.NoError(t, err)
	require.Equal(t, uint64(2), info.State.Msgs)
	raw, err := a.js.GetMsg(captureStream, 1)
	require.NoError(t, err)
	require.Equal(t, messaging.DeviceEventsSubject(cfg.InstanceId, cfg.Uplink.Tenant, "press7-motor"), raw.Subject)
	stop()

	addr := fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))
	cloud := mqttConnect(t, addr, "platform")
	cfg.Uplink.BrokerURL = "tcp://" + addr
	a = newAgent(t, cfg, nil)
	topic, err := a.uplink.EventTopic("press7-motor")
	require.NoError(t, err)
	got := make(chan mqtt.Message, 4)
	require.NoError(t, messaging.SubscribeMqttConfirmed(cloud, topic, 1, func(_ mqtt.Client, m mqtt.Message) { got <- m }, testMQTTConnect))
	defer runReady(t, a)()
	var event struct {
		AltID string `json:"altId"`
		readingEvent
	}
	select {
	case m := <-got:
		require.NoError(t, json.Unmarshal(m.Payload(), &event))
	case <-time.After(testMQTTConnect):
		t.Fatal("no reading reached the platform")
	}
	require.NotEmpty(t, event.AltID)
	require.Equal(t, at, event.OccurredTime)
	require.Equal(t, "12.5", event.Payload.Entries[0].Measurements["t"])
}

// A spool that does not answer costs a round of readings, not a hung worker: ending a plan waits
// for this. Without its own limit it would be the JetStream client's, which is another error.
func TestCaptureGivesUp(t *testing.T) {
	cfg := cmdConfigNoListener("127.0.0.1:1", dctest.JetStreamStoreDir(t))
	cfg.Commands.Enabled, cfg.Status.Disabled = false, true
	a := newAgent(t, cfg, nil)
	defer runReady(t, a)()
	a2 := &Agent{cfg: a.cfg, js: a.js}
	a2.cfg.Uplink.Tenant = "nobody" // no stream takes this subject, and the listener does not answer
	_, err := messaging.SubscribeSynced(a.nc, messaging.DeviceEventsSubject(cfg.InstanceId, "nobody", "*"), func(*nats.Msg) {})
	require.NoError(t, err)
	_, err = a2.captureReadings(context.Background(), []industrial.Reading{{Child: "motor", Metric: "t", At: time.Now()}})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

// What was stored for one child counts, although the next child's readings were not.
func TestCaptureSaysWhatItKept(t *testing.T) {
	cfg := cmdConfigNoListener("127.0.0.1:1", dctest.JetStreamStoreDir(t))
	cfg.Commands.Enabled, cfg.Status.Disabled = false, true
	a := newAgent(t, cfg, nil)
	defer runReady(t, a)()
	at := time.Now()
	kept, err := a.captureReadings(t.Context(), []industrial.Reading{
		{Child: "motor", Metric: "t", At: at}, {Child: "no.stream", Metric: "t", At: at}, {Child: "motor", Metric: "p", At: at},
	})
	require.Error(t, err)
	require.Equal(t, 2, kept)
}
