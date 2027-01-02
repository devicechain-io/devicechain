// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-edge-agent/industrial"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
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

// The agent as it ships reads equipment when the site's file and the platform's plan both say so,
// and does not even connect when one of them is missing.
func TestEquipmentNeedsTheSiteAndThePlatform(t *testing.T) {
	for _, c := range []struct{ site, plan bool }{{true, true}, {true, false}, {false, true}} {
		t.Run(fmt.Sprintf("site=%t,plan=%t", c.site, c.plan), func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer l.Close()
			var connections atomic.Int32
			go func() {
				for {
					conn, err := l.Accept()
					if err != nil {
						return
					}
					connections.Add(1)
					go func() {
						defer conn.Close()
						request := make([]byte, 12)
						for {
							if _, err := io.ReadFull(conn, request); err != nil {
								return
							}
							_, _ = conn.Write(append(append([]byte{}, request[:4]...), 0, 5, request[6], request[7], 2, 0, 25))
						}
					}()
				}
			}()

			addr := fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))
			r := &configRig{T: t, cloud: mqttConnect(t, addr, "platform"), reports: make(chan mqtt.Message, 32), got: make(chan mqtt.Message, 32)}
			cfg := cmdConfigNoListener(addr, dctest.JetStreamStoreDir(t))
			cfg.Commands.Enabled, cfg.Status.Disabled = false, true
			if c.site {
				require.NoError(t, json.Unmarshal([]byte(`{"industrialReads":{"enabled":true,"endpoints":[{"name":"press7","driver":"modbus-tcp",
					"address":"`+l.Addr().String()+`","children":["press7-motor"],"registers":[{"unit":1,"table":"input","first":12,"last":12}]},
					{"name":"ahu","driver":"bacnet-ip","address":"10.20.0.17:47808","children":["fan"],
					"bacnet":{"interface":"missing-plant","subnet":"10.20.0.0/24","deviceInstance":0,
					"objects":[{"child":"fan","object":{"type":"binary-input","instance":0}}]}}]}}`), &cfg))
			}
			a := newAgent(t, cfg, nil)
			topic, err := a.uplink.EventTopic("press7-motor")
			require.NoError(t, err)
			for topic, to := range map[string]chan mqtt.Message{a.uplink.reportsTopic(): r.reports, topic: r.got} {
				require.NoError(t, messaging.SubscribeMqttConfirmed(r.cloud, topic, 1, func(_ mqtt.Client, m mqtt.Message) { to <- m }, testMQTTConnect))
			}
			defer runReady(t, a)()
			if c.site {
				r.next(r.reports) // the agent asks for its configuration
			}
			if c.plan {
				r.send(r.cloud, a.uplink.desiredTopic(), gatewayRevision(t, 3, `{"industrialReadsV1":{"enabled":true,"sources":[{"endpoint":"press7","driver":"modbus-tcp",
					"intervalSeconds":1,"points":[{"child":"press7-motor","metric":"t","unit":1,"table":"input","address":12,"type":"uint16","scale":0.5}]}]}}`))
			}
			if !c.site || !c.plan {
				time.Sleep(250 * time.Millisecond) // sleep-ok: nothing may connect in this window
				require.Zero(t, connections.Load())
				require.Empty(t, r.got)
				return
			}
			for {
				report, err := ota.DecodeDeviceReport(r.next(r.reports).Payload())
				require.NoError(t, err)
				if report.ConfigStatus != nil && report.ConfigStatus.Status != ota.ConfigReceived {
					require.Equal(t, ota.ConfigApplied, report.ConfigStatus.Status, report.ConfigStatus.Errors)
					break
				}
			}
			var event readingEvent
			require.NoError(t, json.Unmarshal(r.next(r.got).Payload(), &event))
			require.Equal(t, "press7-motor", event.Device)
			require.Equal(t, map[string]string{"t": "12.5"}, event.Payload.Entries[0].Measurements)

			// A write error closes the spool. Once it is open again the same plan is read on.
			// Not while an ack is on its way: closing would wait for its timeout.
			waitUntil(t, 5*time.Second, func() bool { return a.ackedCount.Load() > 0 && a.inflight.Load() == 0 })
			gateway, before := a.uplink.config, time.Now()
			fault := errors.New("no space left on device")
			a.writeFault.Store(&fault)
			a.stopBroker()
			for !event.OccurredTime.After(before) || a.writeFault.Load() != nil {
				require.NoError(t, json.Unmarshal(r.next(r.got).Payload(), &event))
			}
			require.Same(t, gateway, a.uplink.config)
			require.Eventually(t, a.reads.Active, 5*time.Second, 10*time.Millisecond)
		})
	}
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

// Equipment stops being read well before the spool would drop what local devices sent, and is read
// again only once there is clearly room.
func TestReadingLeavesTheSpoolToLocalDevices(t *testing.T) {
	cfg := cmdConfigNoListener("127.0.0.1:1", dctest.JetStreamStoreDir(t))
	cfg.Commands.Enabled, cfg.Status.Disabled = false, true
	cfg.Local.SpoolMaxBytes = 1 << 20
	require.NoError(t, json.Unmarshal([]byte(`{"industrialReads":{"enabled":true}}`), &cfg))
	a := newAgent(t, cfg, nil)
	var running atomic.Int32
	a.industrialDrivers = map[string]industrial.Driver{industrial.ModbusTCP: func(ctx context.Context, _ industrial.Source, _ industrial.Dial, _ industrial.Emit) error {
		running.Add(1)
		defer running.Add(-1)
		<-ctx.Done()
		return nil
	}}
	require.NoError(t, json.Unmarshal([]byte(`[{"name":"press7","driver":"modbus-tcp","address":"127.0.0.1:1","children":["press7-motor"],
		"registers":[{"unit":1,"table":"input","first":0,"last":9}]}]`), &a.cfg.IndustrialReads.Endpoints))
	defer runReady(t, a)()
	var document struct{ IndustrialReadsV1 json.RawMessage }
	require.NoError(t, json.Unmarshal([]byte(readingPlan), &document))
	plan, err := a.reads.Judge(document.IndustrialReadsV1)
	require.NoError(t, err)
	a.reads.Set(plan, time.Hour)
	body := make([]byte, 10<<10) // about one percent
	var stored []uint64
	fill := func(percent int) {
		for {
			info, err := a.js.StreamInfo(captureStream)
			require.NoError(t, err)
			used := int(info.State.Bytes * 100 >> 20)
			switch {
			case used < percent:
				var ack *nats.PubAck
				ack, err = a.js.Publish(messaging.DeviceEventsSubject(cfg.InstanceId, cfg.Uplink.Tenant, "local"), body)
				require.NoError(t, err)
				stored = append(stored, ack.Sequence)
			case used > percent:
				err = a.js.DeleteMsg(captureStream, stored[len(stored)-1])
				stored = stored[:len(stored)-1]
			default:
				return
			}
			require.NoError(t, err)
		}
	}
	reads := func(want bool, reason string) {
		t.Helper()
		require.Equal(t, !want, a.spoolCrowded())
		waitUntil(t, 10*time.Second, func() bool { return a.reads.Halted() == reason && (running.Load() == 1) == want })
	}
	reads(true, "")
	fill(75)
	reads(true, "")
	fill(81)
	reads(false, industrial.HaltedSpool)
	fill(75)
	reads(false, industrial.HaltedSpool)
	fill(65)
	reads(true, "")
	// Where priority classes delete events earlier, reading pauses before they do.
	early := &Agent{cfg: a.cfg, js: a.js, reads: a.reads}
	early.cfg.Local.Priority = config.PriorityConfiguration{Rules: []config.PriorityRule{{Match: "x", Class: config.ClassBulk}}, ShedAtFraction: 0.7, ShedToFraction: 0.6}
	require.True(t, early.spoolCrowded())
}
