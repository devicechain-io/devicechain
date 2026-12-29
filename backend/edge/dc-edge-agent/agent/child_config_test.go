// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
)

const (
	childCloud = "test/tenant1/gateways/gw1/devices/"
	childSync  = `{"v":1,"kind":"sync","config":{"haveRevision":0}}`
	docHash    = "sha256:9e39b20b9def308341baa751db8c2570bfc5b562e1d5420f9e6506510e0328da"
	applied    = `{"v":1,"kind":"config.status","revision":3,"digest":"` + docHash + `","status":"APPLIED"}`
)

type configRig struct {
	*testing.T
	cloud, local   mqtt.Client
	reports, got   chan mqtt.Message
	route          ota.GatewayConfigRoute
	inner, desired []byte
	reboot         func()
	bridge         *configBridge
}

func bridgeRig(t *testing.T) *configRig {
	addr := fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))
	r := &configRig{T: t, cloud: mqttConnect(t, addr, "platform"), reports: make(chan mqtt.Message, 128), got: make(chan mqtt.Message, 8)}
	require.NoError(t, messaging.SubscribeMqttConfirmed(r.cloud, childCloud+"+/reports", 1, func(_ mqtt.Client, m mqtt.Message) { r.reports <- m }, testMQTTConnect))
	cfg := cmdConfigNoListener(addr, dctest.JetStreamStoreDir(t))
	cfg.Commands.Enabled = false
	require.NoError(t, json.Unmarshal([]byte(`{"childConfiguration":true}`), &cfg))
	var stop func()
	r.reboot = func() {
		if stop != nil {
			r.local.Disconnect(100)
			stop()
		}
		a := newAgent(t, cfg, nil)
		stop = runReady(t, a)
		r.bridge = a.uplink.bridge
		r.local = mqttConnect(t, a.mqttAddr(t), "child")
		require.NoError(t, messaging.SubscribeMqttConfirmed(r.local, "test/tenant1/device-desired/+", 1, func(_ mqtt.Client, m mqtt.Message) { r.got <- m }, testMQTTConnect))
		waitUntil(t, testMQTTConnect, a.uplink.Connected)
	}
	t.Cleanup(func() {
		if stop != nil {
			stop()
		}
	})
	r.reboot()
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(childSync))
	r.bind()
	return r
}

func (r *configRig) bind() {
	t := r.T
	route, sync, err := ota.DecodeGatewayReport(r.next(r.reports).Payload())
	require.NotEqual(t, r.route.SessionID, route.SessionID)
	require.NoError(t, err)
	require.Equal(t, childSync, string(sync))
	require.Empty(t, route.AssignmentID)
	route = r.challenge("dev1", route)
	echo := r.next(r.reports).Payload()
	want, err := ota.EncodeGatewayReport(route, sync)
	require.NoError(t, err)
	require.Equal(t, want, echo)
	r.send(r.cloud, childCloud+"dev1/desired", echo)
	waitUntil(t, testMQTTConnect, func() bool {
		r.bridge.mu.Lock()
		defer r.bridge.mu.Unlock()
		c := r.bridge.children["dev1"]
		return c.Sync == nil && c.route == route
	})
	r.route = route
	route.AttemptID = "attempt"
	rev, err := ota.EncodeConfigRevision(3, docHash, `{"sampleIntervalSeconds":30}`)
	require.NoError(t, err)
	r.inner = append(rev, '\n')
	r.desired, err = ota.EncodeGatewayDesired(route, r.inner)
	require.NoError(t, err)
}

func (r *configRig) challenge(child string, route ota.GatewayConfigRoute) ota.GatewayConfigRoute {
	route.AssignmentID = "assignment"
	challenge, err := ota.EncodeGatewayReport(route, fmt.Appendf(nil, `{"v":1,"kind":"sync","syncId":"%s","config":{"haveRevision":0}}`, route.SessionID))
	require.NoError(r.T, err)
	r.send(r.cloud, childCloud+child+"/desired", challenge)
	return route
}

func (r *configRig) send(c mqtt.Client, topic string, b []byte) {
	tok := c.Publish(topic, 1, false, b)
	require.True(r, tok.WaitTimeout(testMQTTConnect))
	require.NoError(r, tok.Error())
}

func (r *configRig) next(ch chan mqtt.Message) mqtt.Message {
	select {
	case m := <-ch:
		return m
	case <-time.After(testMQTTConnect):
		r.Fatal("missing bridge message")
		return nil
	}
}

func TestChildGetsOnlyExactRevision(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	m := r.next(r.got)
	require.Equal(t, "test/tenant1/device-desired/dev1", m.Topic())
	require.False(t, m.Retained())
	require.Equal(t, r.inner, m.Payload())
}

func TestNoSavedDesiredBeforeFreshSync(t *testing.T) {
	r := bridgeRig(t)
	r.settle(r.reportApplied())
	r.reboot()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	select {
	case <-r.got:
		t.Fatal("saved downlink delivered before a fresh sync")
	case <-time.After(time.Second):
	}
	r.bind()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	require.Equal(t, r.inner, r.next(r.got).Payload())
}

func TestDesiredCannotCrossChildren(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.cloud, childCloud+"dev2/desired", r.desired)
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	require.Equal(t, "test/tenant1/device-desired/dev1", r.next(r.got).Topic())
}

func TestReportNeedsCommittedResult(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	r.next(r.got)
	status := []byte(applied)
	r.send(r.local, "test/tenant1/device-reports/dev1", status)
	wire := r.next(r.reports).Payload()
	want, err := ota.EncodeGatewayReport(r.route, status)
	require.NoError(t, err)
	require.Equal(t, want, wire)
	r.reboot() // The broker already acknowledged the first copy.
	require.True(t, bytes.Equal(wire, r.next(r.reports).Payload()), "lost the original binding")
	r.settle(wire)
}

func (r *configRig) settle(wire []byte) {
	r.send(r.cloud, childCloud+"dev1/desired", wire)
	waitUntil(r.T, testMQTTConnect, func() bool {
		r.bridge.mu.Lock()
		defer r.bridge.mu.Unlock()
		return len(r.bridge.children["dev1"].Statuses) == 0
	})
}

func TestChildMoveEndsDelivery(t *testing.T) {
	r := bridgeRig(t)
	moved := bytes.Replace(r.desired, []byte(`"assignment"`), []byte(`"replacement"`), 1)
	r.send(r.cloud, childCloud+"dev1/desired", moved)
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	waitUntil(t, testMQTTConnect, func() bool {
		r.bridge.mu.Lock()
		defer r.bridge.mu.Unlock()
		return r.bridge.children["dev1"].route.SessionID == ""
	})
	require.Empty(t, r.got)
}

func TestChildSpoolRefusesOverflow(t *testing.T) {
	a := &Agent{log: testLogger(), uplink: &Uplink{}}
	a.cfg.Local.StoreDir = t.TempDir()
	b := configBridge{a: a, file: "reports", children: make(map[string]childState)}
	for i := range maxConfigChildren + 1 {
		b.capture(&nats.Msg{Subject: fmt.Sprintf("test.tenant1.device-reports.d%d", i), Data: []byte(childSync)})
	}
	require.Len(t, b.children, maxConfigChildren)
	require.Equal(t, int64(1), b.refused.Load())
}

func TestReconnectOpensFreshSession(t *testing.T) {
	r := bridgeRig(t)
	r.bridge.a.uplink.disconnect()
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	r.bind()
	require.Empty(t, r.got)
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	require.Equal(t, r.inner, r.next(r.got).Payload())
}

func (r *configRig) reportApplied() []byte {
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	r.next(r.got)
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(applied))
	return r.next(r.reports).Payload()
}

func TestChildSyncAlwaysGetsAnswer(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.cloud, childCloud+"dev1/desired", r.reportApplied())
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(childSync))
	r.bind()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	waitUntil(t, 5*time.Second, func() bool { return len(r.got) > 0 })
	require.Equal(t, r.inner, r.next(r.got).Payload())
}

func TestRefusedStatusReleasesNext(t *testing.T) {
	r := bridgeRig(t)
	head := r.reportApplied()
	second := bytes.Replace([]byte(applied), []byte(`"APPLIED"`), []byte(`"REJECTED","errors":["bad"]`), 1)
	r.send(r.local, "test/tenant1/device-reports/dev1", second)
	waitUntil(t, testMQTTConnect, func() bool {
		r.bridge.mu.Lock()
		defer r.bridge.mu.Unlock()
		return len(r.bridge.children["dev1"].Statuses) == 2
	})
	r.send(r.cloud, childCloud+"dev1/desired", head) // permanent refusal
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	want, err := ota.EncodeGatewayReport(r.route, second)
	require.NoError(t, err)
	require.Equal(t, want, r.next(r.reports).Payload())
}

func TestRenewalKeepsBindingAndSkipsOnlyTerminalDuplicate(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.cloud, childCloud+"dev1/desired", r.reportApplied())
	b := r.bridge
	b.mu.Lock()
	c := b.children["dev1"]
	remaining := time.Until(c.expires)
	c.expires = time.Now().Add(3 * time.Minute) // five minutes since first send
	b.children["dev1"] = c
	b.mu.Unlock()
	require.InDelta(t, 8*time.Minute, remaining, float64(5*time.Second))
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	r.next(r.got) // old binding still works during renewal
	r.bind()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	next := bytes.Replace(r.inner, []byte(`"revision":3`), []byte(`"revision":4`), 1)
	route := r.route
	route.AttemptID = "next"
	wire, err := ota.EncodeGatewayDesired(route, next)
	require.NoError(t, err)
	r.send(r.cloud, childCloud+"dev1/desired", wire)
	require.Equal(t, next, r.next(r.got).Payload())
}

func TestIdleChildrenMakeRoomOldestFirst(t *testing.T) {
	r := bridgeRig(t)
	for i := 2; i <= maxConfigChildren; i++ {
		r.send(r.local, fmt.Sprintf("test/tenant1/device-reports/dev%d", i), []byte(childSync))
	}
	for range 2 * (maxConfigChildren - 1) {
		m := r.next(r.reports)
		child := m.Topic()[len(childCloud) : len(m.Topic())-len("/reports")]
		route, _, err := ota.DecodeGatewayReport(m.Payload())
		require.NoError(t, err)
		if route.AssignmentID == "" {
			r.challenge(child, route)
		} else {
			r.send(r.cloud, childCloud+child+"/desired", m.Payload())
		}
	}
	b := r.bridge
	waitUntil(t, testMQTTConnect, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, c := range b.children {
			if c.Sync != nil {
				return false
			}
		}
		return len(b.children) == maxConfigChildren
	})
	require.True(t, r.local.Unsubscribe("test/tenant1/device-desired/+").WaitTimeout(testMQTTConnect))
	r.send(r.local, "test/tenant1/device-reports/new", []byte(childSync))
	waitUntil(t, 5*time.Second, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.children["new"].Sync != nil || b.refused.Load() != 0
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	require.NotNil(t, b.children["new"].Sync, "new child refused")
	require.Empty(t, b.children["dev1"].route.SessionID, "oldest idle child survived")
	require.Len(t, b.children, maxConfigChildren)
}
