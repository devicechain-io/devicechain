// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"devicechain.io/examples/ota-device/slotupdate"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

func gatewayRevision(t *testing.T, n int64, doc string) []byte {
	t.Helper()
	wire, err := ota.EncodeConfigRevision(n, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(doc))), doc)
	require.NoError(t, err)
	return wire
}

func TestGatewayReconnect(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("upgrade=%t", upgrade), func(t *testing.T) {
			addr := fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))
			r := &configRig{T: t, cloud: mqttConnect(t, addr, "platform"), reports: make(chan mqtt.Message, 32)}
			cfg := cmdConfigNoListener(addr, dctest.JetStreamStoreDir(t))
			cfg.Commands.Enabled, cfg.Status.Disabled = false, true
			require.NoError(t, json.Unmarshal([]byte(`{"industrialReads":{"enabled":true}}`), &cfg))
			if upgrade {
				pub, _, err := ed25519.GenerateKey(nil)
				require.NoError(t, err)
				der, err := x509.MarshalPKIXPublicKey(pub)
				require.NoError(t, err)
				keys := filepath.Join(t.TempDir(), "keys")
				require.NoError(t, os.WriteFile(keys, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))
				cfg.Update.Enabled, cfg.Update.TrustedKeysFile, cfg.Update.DownloadOrigin = true, keys, "https://updates.example.org"
				t.Setenv(slotupdate.RootEnv, t.TempDir())
				t.Setenv(slotupdate.SlotEnv, "")
			}
			a := newAgent(t, cfg, nil)
			a.Version = "2.1.1"
			up := a.uplink
			require.NoError(t, messaging.SubscribeMqttConfirmed(r.cloud, up.reportsTopic(), 1,
				func(_ mqtt.Client, m mqtt.Message) { r.reports <- m }, testMQTTConnect))
			defer runReady(t, a)()
			next := func() ota.DeviceReport {
				for {
					report, err := ota.DecodeDeviceReport(r.next(r.reports).Payload())
					require.NoError(t, err)
					if report.Kind != ota.KindInventory {
						return report
					}
				}
			}
			require.NotNil(t, next().Sync)
			r.send(r.cloud, up.desiredTopic(), gatewayRevision(t, 3, "{}"))
			received := next()
			require.NotNil(t, received.ConfigStatus, "unexpected %s", received.Kind)
			require.Equal(t, ota.ConfigReceived, received.ConfigStatus.Status)
			require.Equal(t, ota.ConfigApplied, next().ConfigStatus.Status)
			up.disconnect()
			// The durable outcome is replayed on the next connection even if the
			// first status was lost. Only the first delivery earns a receipt.
			for sync, replay := false, false; !sync || !replay; {
				report := next()
				if report.Sync != nil {
					require.False(t, sync)
					require.Equal(t, int64(3), report.Sync.Config.HaveRevision)
					sync = true
				} else {
					require.Equal(t, ota.ConfigApplied, report.ConfigStatus.Status)
					replay = true
				}
			}
			r.send(r.cloud, up.desiredTopic(), gatewayRevision(t, 3, "{}"))
			require.Equal(t, ota.ConfigApplied, next().ConfigStatus.Status)
			select {
			case m := <-r.reports:
				t.Fatalf("extra report %s", m.Payload())
			case <-time.After(250 * time.Millisecond):
			}
		})
	}
}

// Re-open the file at the first publication, before any PUBACK could arrive.
func TestGatewayCommitBeforeReport(t *testing.T) {
	dir := t.TempDir()
	c := gatewayConfig{dir: dir, owner: "test/tenant/gw"}
	called := false
	c.send = func(body []byte) error {
		called = true
		recovered := gatewayConfig{dir: dir, owner: c.owner}
		require.NoError(t, recovered.load())
		require.Equal(t, int64(3), recovered.state.Last.Revision)
		require.Equal(t, "{}", recovered.state.Accepted.Document)
		require.Equal(t, ota.ConfigApplied, recovered.state.Last.Status)
		return os.ErrClosed
	}
	c.receive(gatewayRevision(t, 3, "{}"))
	require.True(t, called)
	restart := gatewayConfig{dir: dir, owner: c.owner}
	require.NoError(t, restart.load())
	var reports [][]byte
	restart.send = func(body []byte) error {
		reports = append(reports, body)
		return nil
	}
	restart.replay()
	require.Len(t, reports, 1)
	r, err := ota.DecodeDeviceReport(reports[0])
	require.NoError(t, err)
	require.Equal(t, restart.state.Last, *r.ConfigStatus)
}

func TestGatewayHighWater(t *testing.T) {
	dir := t.TempDir()
	var reports []ota.ConfigStatusReport
	open := func(owner string) *gatewayConfig {
		c := &gatewayConfig{dir: dir, owner: owner, send: func(body []byte) error {
			r, err := ota.DecodeDeviceReport(body)
			require.NoError(t, err)
			reports = append(reports, *r.ConfigStatus)
			return nil
		}}
		require.NoError(t, c.load())
		return c
	}
	c := open("gw")
	check := func(wire []byte, want string) {
		reports = nil
		c.receive(wire)
		require.NotEmpty(t, reports)
		require.Equal(t, want, reports[len(reports)-1].Status)
	}
	empty := gatewayRevision(t, 3, "{}")
	check(empty, ota.ConfigApplied)
	c = open("gw")
	check(gatewayRevision(t, 2, "{}"), ota.ConfigRejected)
	check(gatewayRevision(t, 3, `{"other":1}`), ota.ConfigRejected)
	check(empty, ota.ConfigApplied)
	require.Len(t, reports, 1)
	plan := gatewayRevision(t, 4, `{"industrialReadsV1":{"secret":"private"}}`)
	check(plan, ota.ConfigRejected)
	require.Equal(t, []string{"this agent cannot run industrial reads"}, reports[0].Errors)
	c = open("gw")
	require.Equal(t, "{}", c.state.Accepted.Document)
	check(plan, ota.ConfigRejected)
	require.Equal(t, c.state.Last, reports[0])
	check(empty, ota.ConfigRejected)
	check(gatewayRevision(t, 5, `{"industrialReadsV1":{"x":1},"industrialReadsV1":{}}`), ota.ConfigRejected)
	check(gatewayRevision(t, 6, `{"industrialReadsV1":{}}`), ota.ConfigApplied)
	for i, value := range []string{"null", "[]", "1", `{"x":"` + strings.Repeat("x", 16384) + `"}`} {
		check(gatewayRevision(t, int64(7+i), `{"industrialReadsV1":`+value+`}`), ota.ConfigRejected)
	}
}

func TestGatewayDigest(t *testing.T) {
	dir := t.TempDir()
	c := gatewayConfig{dir: dir, owner: "gw"}
	called := false
	c.send = func(body []byte) error {
		called = true
		r, err := ota.DecodeDeviceReport(body)
		require.NoError(t, err)
		require.Equal(t, ota.ConfigRejected, r.ConfigStatus.Status)
		return nil
	}
	c.receive(bytes.ReplaceAll(gatewayRevision(t, 1, "{}"), []byte("{}"), []byte("{ }")))
	require.True(t, called)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestGatewayForeignOrDamaged(t *testing.T) {
	dir := t.TempDir()
	c := gatewayConfig{dir: dir, owner: "gw", send: func([]byte) error { return nil }}
	c.receive(gatewayRevision(t, 1, "{}"))
	path := filepath.Join(dir, gatewayFile)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, owner := range []string{"other", "gw"} {
		if owner == "gw" {
			before = bytes.ReplaceAll(before, []byte("APPLIED"), []byte("RECEIVED"))
			require.NoError(t, os.WriteFile(path, before, 0o600))
		}
		restart := gatewayConfig{dir: dir, owner: owner, send: c.send}
		require.Error(t, restart.load())
		restart.receive(gatewayRevision(t, 2, "{}"))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, before, got)
	}
}

type desiredMessage struct {
	fakeMessage
	body []byte
}

func (m desiredMessage) Payload() []byte { return m.body }

func TestDesiredIsolation(t *testing.T) {
	up := testUplink(t)
	up.desired = make(chan []byte, 1)
	up.config = &gatewayConfig{inbox: make(chan []byte, 1)}
	config := gatewayRevision(t, 1, "{}")
	update := []byte(`{"v":1,"kind":"update.cancel","attemptId":"a","assignmentId":"b"}`)
	for _, body := range [][]byte{config, config, update} {
		up.handleDesired(nil, desiredMessage{body: body})
	}
	require.Len(t, up.desired, 1)
	require.Len(t, up.config.inbox, 1)
	require.Equal(t, update, <-up.desired)
	require.Equal(t, config, <-up.config.inbox)
	for _, body := range [][]byte{update, update, config} {
		up.handleDesired(nil, desiredMessage{body: body})
	}
	require.Len(t, up.config.inbox, 1)
	require.Equal(t, config, <-up.config.inbox)
}

// A refused subscription is asked for again on the connection that is up, and those who wait for it
// hear of it then.
func TestGatewayDesiredRetriesOnSameConnection(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, ln.SetDeadline(time.Now().Add(5*time.Second)))
	up := testUplink(t)
	up.broker = "tcp://" + ln.Addr().String()
	up.desired, up.listening = make(chan []byte, 1), make(chan struct{}, 1)
	up.config = &gatewayConfig{connected: make(chan struct{}, 1)}
	go up.Run(t.Context())
	conn, err := ln.Accept()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(8*time.Second)))
	_, err = packets.ReadPacket(conn)
	require.NoError(t, err)
	require.NoError(t, packets.NewControlPacket(packets.Connack).Write(conn))
	for i, code := range []byte{0, 0x80, 1} {
		p, err := packets.ReadPacket(conn)
		require.NoError(t, err, "expected subscription %d on the original connection", i)
		sub := p.(*packets.SubscribePacket)
		if i > 0 {
			require.Equal(t, []string{up.desiredTopic()}, sub.Topics)
			require.Empty(t, up.listening)
			require.Empty(t, up.config.connected)
		}
		ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
		ack.MessageID, ack.ReturnCodes = sub.MessageID, []byte{code}
		require.NoError(t, ack.Write(conn))
	}
	waitUntil(t, 5*time.Second, func() bool {
		up.mu.RLock()
		defer up.mu.RUnlock()
		return up.subscribed && len(up.listening) == 1 && len(up.config.connected) == 1
	})
}
