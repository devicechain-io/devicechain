// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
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
	r.bindReport(r.next(r.reports).Payload(), "open")
	return r
}

func (r *configRig) bind() {
	r.bindReport(r.next(r.reports).Payload(), "renew_"+r.route.AssignmentID)
}

func (r *configRig) bindReport(wire []byte, assignment string) {
	t := r.T
	route, sync, err := ota.DecodeGatewayReport(wire)
	require.NotEqual(t, r.route.SessionID, route.SessionID)
	require.NoError(t, err)
	require.Equal(t, childSync, string(sync))
	require.Equal(t, assignment, route.AssignmentID)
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

func (r *configRig) deliver() {
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	require.Equal(r.T, r.inner, r.next(r.got).Payload())
}

func (r *configRig) lateStatus(original ota.GatewayConfigRoute) {
	want, err := ota.EncodeGatewayReport(original, []byte(applied))
	require.NoError(r.T, err)
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(applied))
	waitUntil(r.T, 5*time.Second, func() bool { return len(r.reports) > 0 })
	require.Equal(r.T, want, r.next(r.reports).Payload())
}

func TestChildStatusAfterNewerRevision(t *testing.T) {
	r := bridgeRig(t)
	r.deliver()
	var err error
	r.inner, err = ota.EncodeConfigRevision(4, docHash, `{"sampleIntervalSeconds":30}`)
	require.NoError(t, err)
	route := r.route
	route.AttemptID = "attempt2"
	r.desired, err = ota.EncodeGatewayDesired(route, r.inner)
	require.NoError(t, err)
	r.deliver()
	r.lateStatus(r.route)
}

func TestChildStatusAfterUplinkReconnect(t *testing.T) {
	r := bridgeRig(t)
	r.deliver()
	original := r.route
	r.bridge.a.uplink.disconnect()
	r.bind()
	r.lateStatus(original)
}

func TestChildReceiptBeforePublish(t *testing.T) {
	r := bridgeRig(t)
	b := r.bridge
	b.mu.Lock()
	file := b.file
	b.file = "missing/" + file
	b.mu.Unlock()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	waitUntil(t, testMQTTConnect, func() bool { return b.refused.Load() > 0 })
	select {
	case <-r.got:
		t.Fatal("published without a durable receipt")
	case <-time.After(time.Second):
	}
	b.mu.Lock()
	b.file = file
	c := b.children["dev1"]
	b.mu.Unlock()
	require.Empty(t, c.Current.Sent)
	require.EqualValues(t, 3, c.revision)
	r.deliver()
	original := r.route
	r.reboot()
	r.bind()
	r.lateStatus(original)
}

func TestChildOlderRevisionAfterFailedReceipt(t *testing.T) {
	r := bridgeRig(t)
	b := r.bridge
	b.mu.Lock()
	file := b.file
	b.file = "missing/" + file
	b.mu.Unlock()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	waitUntil(t, testMQTTConnect, func() bool { return b.refused.Load() > 0 })
	b.mu.Lock()
	b.file = file
	b.mu.Unlock()
	older, err := ota.EncodeConfigRevision(2, docHash, `{"sampleIntervalSeconds":30}`)
	require.NoError(t, err)
	route := r.route
	route.AttemptID = "delayed"
	wire, err := ota.EncodeGatewayDesired(route, older)
	require.NoError(t, err)
	r.send(r.cloud, childCloud+"dev1/desired", wire)
	r.deliver() // the first document the child gets is revision 3
}

// The agent stops with a status only in JetStream and starts again after the
// lease. The status must go out on its own route, before any renewal.
func TestChildStatusReplayedAfterLease(t *testing.T) {
	r := bridgeRig(t)
	r.deliver()
	original := r.route
	b := r.bridge
	info, err := b.a.js.ConsumerInfo(childReportStream, childReportStream)
	require.NoError(t, err)
	info.Config.AckWait = 2 * time.Second
	_, err = b.a.js.UpdateConsumer(childReportStream, &info.Config)
	require.NoError(t, err)
	until := time.Now().Add(3 * time.Second)
	b.mu.Lock()
	c := b.children["dev1"]
	c.Current.Until = until
	saved := b.save("dev1", c)
	b.file = "missing/" + b.file
	b.mu.Unlock()
	require.True(t, saved)
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(applied))
	waitUntil(t, testMQTTConnect, func() bool { return b.refused.Load() > 0 })
	require.True(t, time.Now().Before(until), "the status must be published inside the lease")
	// While the report waits, a renewal that is due must not start.
	b.mu.Lock()
	c = b.children["dev1"]
	c.expires, c.next = time.Time{}, time.Time{}
	b.children["dev1"] = c
	b.mu.Unlock()
	b.retry()
	b.mu.Lock()
	opening := b.children["dev1"].opening
	b.mu.Unlock()
	require.Empty(t, opening.route.SessionID, "a renewal overtook a waiting report")
	time.Sleep(time.Until(until)) // sleep-ok: the lease has to end, nothing signals it
	r.reboot()
	want, err := ota.EncodeGatewayReport(original, []byte(applied))
	require.NoError(t, err)
	got := r.next(r.reports).Payload()
	require.Equal(t, string(want), string(got))
	r.settle(want)
	r.bind()
}

// A child that left and came back can report before the agent stops. The
// replay runs before the child subscribes again.
func TestChildReturnClearsDetach(t *testing.T) {
	now := time.Now()
	c := childState{DetachedAt: now.Add(-time.Minute)}
	c.opening = configSession{route: ota.GatewayConfigRoute{SessionID: "second", AssignmentID: "two"}, expires: now.Add(configLease)}
	c.confirm()
	require.Zero(t, c.DetachedAt)
}

func TestChildStatusAfterAgentRestart(t *testing.T) {
	r := bridgeRig(t)
	r.deliver()
	original := r.route
	r.reboot()
	r.bind()
	r.lateStatus(original)
}

func TestChildRetryNeverFallsBackToOpen(t *testing.T) {
	r := bridgeRig(t)
	r.reboot()
	check := func() {
		route, _, err := ota.DecodeGatewayReport(r.next(r.reports).Payload())
		require.NoError(t, err)
		require.Equal(t, "renew_"+r.route.AssignmentID, route.AssignmentID)
	}
	check()
	b := r.bridge
	b.mu.Lock()
	c := b.children["dev1"]
	c.opening.expires, c.next = time.Time{}, time.Time{}
	b.children["dev1"] = c
	b.mu.Unlock()
	b.retry()
	check()
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(childSync))
	route, _, err := ota.DecodeGatewayReport(r.next(r.reports).Payload())
	require.NoError(t, err)
	require.Equal(t, "open", route.AssignmentID)
}

func TestChildStatusRequiresDelivery(t *testing.T) {
	r := bridgeRig(t)
	r.deliver()
	b := r.bridge
	for _, bad := range [][]byte{
		bytes.Replace([]byte(applied), []byte(`"revision":3`), []byte(`"revision":2`), 1),
		bytes.Replace([]byte(applied), []byte(docHash), append([]byte("sha256:"), bytes.Repeat([]byte("0"), 64)...), 1),
	} {
		before := b.refused.Load()
		_, err := b.a.js.Publish("test.tenant1.device-reports.dev1", bad)
		require.NoError(t, err)
		waitUntil(t, testMQTTConnect, func() bool {
			info, err := b.a.js.StreamInfo(childReportStream)
			return err == nil && info.State.Msgs == 0
		})
		b.mu.Lock()
		statuses := b.children["dev1"].Statuses
		b.mu.Unlock()
		require.Empty(t, statuses)
		require.Equal(t, before+1, b.refused.Load())
	}
}

func TestRepeatedPendingSyncSkipsWrite(t *testing.T) {
	a := &Agent{log: testLogger(), uplink: &Uplink{instanceID: "test", tenant: "tenant1"}}
	a.cfg.Local.StoreDir = t.TempDir()
	b := configBridge{a: a, file: "reports", children: make(map[string]childState)}
	m := &nats.Msg{Subject: "test.tenant1.device-reports.dev1", Data: []byte(childSync)}
	require.True(t, b.storeReport(m))
	b.file = "missing/reports"
	require.True(t, b.storeReport(m))
	require.Equal(t, uint64(1), b.children["dev1"].Order)
	require.Zero(t, b.refused.Load())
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
	a := &Agent{log: testLogger(), uplink: &Uplink{instanceID: "test", tenant: "tenant1"}}
	a.cfg.Local.StoreDir = t.TempDir()
	b := configBridge{a: a, file: "reports", children: make(map[string]childState)}
	for i := range maxConfigChildren {
		b.children[fmt.Sprint(i)] = childState{Statuses: [][]byte{[]byte(applied)}}
	}
	b.capture(&nats.Msg{Subject: "test.tenant1.device-reports.new", Data: []byte(childSync)})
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
	r.bindReport(r.next(r.reports).Payload(), "open")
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

func TestRenewalKeepsBindingAndRepeatsRevision(t *testing.T) {
	r := bridgeRig(t)
	r.settle(r.reportApplied())
	b := r.bridge
	b.mu.Lock()
	c := b.children["dev1"]
	remaining := time.Until(c.expires)
	c.expires = time.Now().Add(21 * time.Minute)
	b.children["dev1"] = c
	b.mu.Unlock()
	b.retry()
	b.mu.Lock()
	early := b.children["dev1"].opening
	c.expires = time.Now().Add(20 * time.Minute) // thirty minutes since first send
	b.children["dev1"] = c
	b.mu.Unlock()
	require.Empty(t, early.route.SessionID)
	require.InDelta(t, 50*time.Minute, remaining, float64(5*time.Second))
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	r.next(r.got) // old binding still works during renewal
	first := r.next(r.reports)
	b.mu.Lock()
	c = b.children["dev1"]
	c.next = time.Now().Add(-time.Second)
	b.children["dev1"] = c
	b.mu.Unlock()
	b.retry()
	require.Equal(t, first.Payload(), r.next(r.reports).Payload())
	b.mu.Lock()
	retry := b.children["dev1"].opening
	b.mu.Unlock()
	require.Equal(t, c.opening, retry, "retry changed the session or lease")
	original := r.route
	r.bindReport(first.Payload(), "renew_"+original.AssignmentID)
	// A held document may never be repeated on the replacement session.
	r.lateStatus(original)
	want, err := ota.EncodeGatewayReport(original, []byte(applied))
	require.NoError(t, err)
	r.settle(want)
	r.deliver()
	r.lateStatus(r.route)
}

func TestLostStatusGetsRepeatedRevision(t *testing.T) {
	r := bridgeRig(t)
	status := r.reportApplied()
	r.bridge.a.uplink.disconnect()
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	require.Equal(t, status, r.next(r.reports).Payload())
	r.bridge.retry()
	r.bridge.mu.Lock()
	opening := r.bridge.children["dev1"].opening
	r.bridge.mu.Unlock()
	require.Empty(t, opening.route.SessionID)
	r.settle(status) // DM permanently refused the old report after the outage.
	r.bind()
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	waitUntil(t, 5*time.Second, func() bool { return len(r.got) > 0 })
	require.Equal(t, r.inner, r.next(r.got).Payload())
}

func TestQueuedStatusBlocksChildSync(t *testing.T) {
	r := bridgeRig(t)
	status := r.reportApplied()
	b := r.bridge
	b.capture(&nats.Msg{Subject: "test.tenant1.device-reports.dev1", Data: []byte(childSync)})
	b.retry() // head sent, still waiting for its settlement
	b.mu.Lock()
	opening := b.children["dev1"].opening
	b.mu.Unlock()
	require.Empty(t, opening.route.SessionID, "session opened before status settled")
	r.settle(status)
	r.bindReport(r.next(r.reports).Payload(), "open")
}

func TestSubscriptionReturnOpensFreshSession(t *testing.T) {
	r := bridgeRig(t)
	r.deliver()
	original := r.route
	const topic = "test/tenant1/device-desired/+"
	require.NoError(t, mqtt.WaitTokenTimeout(r.local.Unsubscribe(topic), testMQTTConnect))
	waitUntil(t, testMQTTConnect, func() bool { return !r.bridge.subscribed("dev1") })
	r.bridge.retry()
	require.Empty(t, r.reports)
	require.NoError(t, messaging.SubscribeMqttConfirmed(r.local, topic, 1, func(_ mqtt.Client, m mqtt.Message) { r.got <- m }, testMQTTConnect))
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	r.bind()
	r.lateStatus(original)
}

func TestChildStatusUsesRouteAtPublication(t *testing.T) {
	now := time.Now()
	c := childState{Current: reportSession{
		Route: ota.GatewayConfigRoute{SessionID: "first", AssignmentID: "one"},
		Until: now.Add(time.Minute),
		Sent:  []delivery{{3, docHash, now}},
	}}
	status := &ota.ConfigStatusReport{Revision: 3, Digest: docHash}
	require.Empty(t, c.reportRoute(status, now.Add(-time.Second)))
	old := c.Current
	c.opening = configSession{route: ota.GatewayConfigRoute{SessionID: "second", AssignmentID: "two"}, expires: now.Add(configLease)}
	c.confirm()
	c.Current.Sent = []delivery{{3, docHash, now.Add(time.Second)}}
	require.Equal(t, old.Route, c.reportRoute(status, now))
	require.Equal(t, c.route, c.reportRoute(status, now.Add(2*time.Second)))
	c.Previous.Until = now
	require.Empty(t, c.reportRoute(status, now))
}

func TestDeadOpeningStartsFreshSession(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(childSync))
	first, _, err := ota.DecodeGatewayReport(r.next(r.reports).Payload())
	require.NoError(t, err)
	bound := r.challenge("dev1", first)
	for range 3 {
		got, _, err := ota.DecodeGatewayReport(r.next(r.reports).Payload())
		require.NoError(t, err)
		require.Equal(t, bound, got)
		b := r.bridge
		b.mu.Lock()
		c := b.children["dev1"]
		c.next = time.Now()
		b.children["dev1"] = c
		b.mu.Unlock()
		b.retry()
	}
	next, _, err := ota.DecodeGatewayReport(r.next(r.reports).Payload())
	require.NoError(t, err)
	require.Equal(t, "renew_"+bound.AssignmentID, next.AssignmentID)
	require.NotEqual(t, first.SessionID, next.SessionID)
}

func TestCaptureRetriesStoreFailure(t *testing.T) {
	r := bridgeRig(t)
	r.send(r.cloud, childCloud+"dev1/desired", r.desired)
	r.next(r.got)
	b := r.bridge
	// Shorten the real consumer's redelivery interval for the test.
	info, err := b.a.js.ConsumerInfo(childReportStream, childReportStream)
	require.NoError(t, err)
	require.Positive(t, info.Config.AckWait)
	info.Config.AckWait = time.Second
	_, err = b.a.js.UpdateConsumer(childReportStream, &info.Config)
	require.NoError(t, err)
	b.mu.Lock()
	file := b.file
	b.file = "missing/" + file
	b.mu.Unlock()
	r.send(r.local, "test/tenant1/device-reports/dev1", []byte(applied))
	waitUntil(t, 5*time.Second, func() bool { return b.refused.Load() > 0 })
	// The child disconnects before capture succeeds. Its original status
	// must still drain, without keeping the old session open for delivery.
	r.local.Disconnect(100)
	waitUntil(t, testMQTTConnect, func() bool { return !b.subscribed("dev1") })
	b.retry()
	b.mu.Lock()
	c := b.children["dev1"]
	b.file = file
	b.mu.Unlock()
	require.Empty(t, c.route.AssignmentID)
	require.Zero(t, c.revision)
	require.Empty(t, c.digest)
	waitUntil(t, 5*time.Second, func() bool { return len(r.reports) > 0 })
	want, err := ota.EncodeGatewayReport(r.route, []byte(applied))
	require.NoError(t, err)
	require.Equal(t, want, r.next(r.reports).Payload())
	// A later publish cannot borrow the detached session. The terminal
	// refusal must also drain from JetStream.
	_, err = b.a.js.Publish("test.tenant1.device-reports.dev1", []byte(applied))
	require.NoError(t, err)
	waitUntil(t, 5*time.Second, func() bool {
		info, err := b.a.js.StreamInfo(childReportStream)
		return err == nil && info.State.Msgs == 0
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	require.Equal(t, [][]byte{want}, b.children["dev1"].Statuses)
}

func TestRepeatedChallengeCannotSettleBoundSync(t *testing.T) {
	c := childState{Sync: []byte(childSync), next: time.Now()}
	c.opening.route.SessionID = "nonce"
	c.opening.route.AssignmentID = "open"
	c.opening.expires = c.next.Add(configLease)
	b := configBridge{children: map[string]childState{"dev1": c}, a: &Agent{}, file: "reports"}
	b.a.cfg.Local.StoreDir = t.TempDir()
	route := c.opening.route
	route.AssignmentID = "assignment"
	challenge, err := ota.EncodeGatewayReport(route, []byte(`{"v":1,"kind":"sync","syncId":"nonce","config":{"haveRevision":0}}`))
	require.NoError(t, err)
	echo, err := ota.EncodeGatewayReport(route, c.Sync)
	require.NoError(t, err)
	bad, err := ota.EncodeGatewayReport(route, []byte(`{"v":1,"kind":"sync","syncId":"nonce","config":{"haveRevision":1}}`))
	require.NoError(t, err)
	b.receive("dev1", c, bad)
	require.Equal(t, "open", b.children["dev1"].opening.route.AssignmentID)
	b.receive("dev1", c, challenge)
	c = b.children["dev1"]
	require.Equal(t, route, c.opening.route)
	b.receive("dev1", c, echo) // no bound send yet
	require.NotNil(t, b.children["dev1"].Sync)
	c.next = time.Now().Add(configRetry)
	b.children["dev1"] = c
	b.receive("dev1", c, challenge)
	require.NotNil(t, b.children["dev1"].Sync, "repeated challenge retired sync")
	b.receive("dev1", c, append(echo, ' '))
	require.NotNil(t, b.children["dev1"].Sync, "inexact echo retired sync")
	b.receive("dev1", c, echo)
	require.Nil(t, b.children["dev1"].Sync)
	require.Equal(t, c.opening.expires, b.children["dev1"].expires)
}

func TestChildReportStreamIsolatesSubjects(t *testing.T) {
	cfg := cmdConfigNoListener("127.0.0.1:1883", dctest.JetStreamStoreDir(t))
	cfg.ChildConfiguration, cfg.Commands.Enabled = true, false
	a := newAgent(t, cfg, nil)
	_, err := a.bootstrapStream(t.Context())
	require.NoError(t, err)
	a.srv, err = a.newServer(t.Context(), true)
	require.NoError(t, err)
	defer a.srv.Shutdown()
	require.NoError(t, a.connect())
	defer a.nc.Close()
	js := a.js
	info, err := js.StreamInfo(childReportStream)
	require.NoError(t, err)
	info.Config.MaxMsgs, info.Config.MaxMsgsPerSubject = maxConfigChildren, -1
	info.Config.MaxBytes = maxConfigChildren * ota.MaxReportBytes
	_, err = js.UpdateStream(&info.Config)
	require.NoError(t, err)
	first, err := js.Publish("test.tenant1.device-reports.dev1", []byte(applied))
	require.NoError(t, err)
	require.NoError(t, a.ensureChildCapture(js))
	for range maxConfigChildren {
		_, err = js.Publish("test.tenant1.device-reports.dev2", []byte(childSync))
		require.NoError(t, err)
	}
	got, err := js.GetMsg(childReportStream, first.Sequence)
	require.NoError(t, err, "noisy child evicted sibling")
	require.Equal(t, applied, string(got.Data))
	info, err = js.StreamInfo(childReportStream)
	require.NoError(t, err)
	require.EqualValues(t, maxChildStatuses+2, info.State.Msgs)
}

func TestCapturePrecedesLocalMQTT(t *testing.T) {
	cfg := cmdConfigNoListener("127.0.0.1:1883", dctest.JetStreamStoreDir(t))
	cfg.ChildConfiguration, cfg.Commands.Enabled = true, false
	a := newAgent(t, cfg, nil)
	_, err := a.bootstrapStream(t.Context())
	require.NoError(t, err)
	a.srv, err = a.newServer(t.Context(), true)
	require.NoError(t, err)
	defer a.srv.Shutdown()
	devicePublish(t, a.mqttAddr(t), "early", "test/tenant1/device-reports/dev1", []byte(childSync))
	require.NoError(t, a.connect())
	defer a.nc.Close()
	require.NoError(t, a.startChildConfig(t.Context()))
	b := a.uplink.bridge
	waitUntil(t, 5*time.Second, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return bytes.Equal(b.children["dev1"].Sync, []byte(childSync))
	})
}

func TestChildCaptureAcrossDisabledRestart(t *testing.T) {
	for _, gateway := range []string{"gw1", "gw2"} {
		t.Run(gateway, func(t *testing.T) {
			cfg := cmdConfigNoListener(fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t)), dctest.JetStreamStoreDir(t))
			cfg.ChildConfiguration, cfg.Commands.Enabled = true, false
			stop := runReady(t, newAgent(t, cfg, nil))
			stop()
			// Next boot stops after local capture, before the consumer binds.
			a := newAgent(t, cfg, nil)
			var err error
			a.srv, err = a.newServer(t.Context(), true)
			require.NoError(t, err)
			defer a.srv.Shutdown()
			require.NoError(t, a.connect())
			defer a.nc.Close()
			_, err = a.js.Publish("test.tenant1.device-reports.dev1", []byte(childSync))
			require.NoError(t, err)
			a.nc.Close()
			a.srv.Shutdown()
			a.srv.WaitForShutdown()

			cfg.ChildConfiguration, cfg.Uplink.GatewayToken = false, gateway
			off := newAgent(t, cfg, nil)
			stop = runReady(t, off)
			info, err := off.js.ConsumerInfo(childReportStream, childReportStream)
			stop()
			if gateway == "gw1" {
				require.NoError(t, err)
				require.False(t, info.PushBound)
			}
			cfg.ChildConfiguration, cfg.Uplink.GatewayToken = true, "gw1"
			on := startAgent(t, cfg)
			b := on.uplink.bridge
			waitUntil(t, testMQTTConnect, func() bool {
				s, err := on.js.StreamInfo(childReportStream)
				return err == nil && s.State.Msgs == 0
			})
			b.mu.Lock()
			defer b.mu.Unlock()
			if gateway == "gw1" {
				require.Equal(t, childSync, string(b.children["dev1"].Sync))
			} else {
				require.Empty(t, b.children)
			}
		})
	}
}

func TestDesiredSubscriptionRetriesOnSameConnection(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, ln.SetDeadline(time.Now().Add(5*time.Second)))
	up := testUplink(t)
	up.broker, up.bridge = "tcp://"+ln.Addr().String(), &configBridge{}
	go up.Run(t.Context())
	conn, err := ln.Accept()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(6*time.Second)))
	_, err = packets.ReadPacket(conn)
	require.NoError(t, err)
	require.NoError(t, packets.NewControlPacket(packets.Connack).Write(conn))
	for i, code := range []byte{0, 0x80, 1} {
		p, err := packets.ReadPacket(conn)
		require.NoError(t, err, "expected subscription %d on original connection", i)
		sub := p.(*packets.SubscribePacket)
		if i > 0 {
			require.Equal(t, []string{childCloud + "+/desired"}, sub.Topics)
		}
		ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
		ack.MessageID, ack.ReturnCodes = sub.MessageID, []byte{code}
		require.NoError(t, ack.Write(conn))
	}
	waitUntil(t, 5*time.Second, func() bool {
		up.bridge.mu.Lock()
		defer up.bridge.mu.Unlock()
		return up.bridge.client != nil && up.Connected()
	})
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
		if route.AssignmentID == "open" {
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
