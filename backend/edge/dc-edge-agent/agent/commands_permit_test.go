// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// refusingAdapter takes no command until allow is set.
func refusingAdapter(allow *atomic.Bool) *fakeAdapter {
	return &fakeAdapter{fn: func(int, string, []byte) error {
		if allow.Load() {
			return nil
		}
		return fmt.Errorf("%w: down", errNotSubmitted)
	}}
}

// heldThroughTwoTries waits until the stored command was looked at twice more, and fails if it was
// handed over although the platform said nothing.
func (r *cmdRig) heldThroughTwoTries() {
	r.t.Helper()
	tries := func() uint64 {
		info, err := r.a.cmd.inbox.ConsumerInfo()
		if err != nil {
			r.t.Fatal(err)
		}
		return info.Delivered.Consumer
	}
	before := tries()
	waitUntil(r.t, 20*time.Second, func() bool { return tries() >= before+2 || r.a.cmd.delivered.Load() > 0 })
	if r.a.cmd.delivered.Load() != 0 {
		r.t.Fatal("the command was handed over on an old permission")
	}
}

// GUARD: kills a permission that never ends. The device may be replaced while the local side is
// down, so what the platform said long ago does not speak for the device that is there now.
func TestThePlatformsPermissionEnds(t *testing.T) {
	var allow atomic.Bool
	fa := refusingAdapter(&allow)
	r := newCmdRigAgent(t, fa, nil, func(a *Agent) { a.cmd.permit = 500 * time.Millisecond })
	sent := time.Now()
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	waitUntil(t, 10*time.Second, func() bool { return fa.count() >= 1 && time.Since(sent) > 2*time.Second })
	allow.Store(true)
	r.heldThroughTwoTries()
	r.a.cmd.toldMu.Lock()
	r.a.cmd.permit = time.Minute
	r.a.cmd.toldMu.Unlock()
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", repeated))
	waitUntil(t, 15*time.Second, func() bool { return r.a.cmd.delivered.Load() == 1 })
}

// GUARD: kills a permission that outlives the link it came over.
func TestALostLinkEndsThePlatformsPermission(t *testing.T) {
	var allow atomic.Bool
	fa := refusingAdapter(&allow)
	r := newCmdRigAgent(t, fa, nil, func(a *Agent) { a.cmd.permit = time.Hour })
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	waitUntil(t, 10*time.Second, func() bool { return fa.count() >= 1 })
	other := mqttConnect(t, r.cloudAddr, r.a.uplink.clientID) // the broker ends the agent's session
	waitUntil(t, 15*time.Second, func() bool { told, _ := r.a.cmd.standing("cmd-1", "dev1", 1); return !told })
	other.Disconnect(0)
	allow.Store(true)
	waitUntil(t, 30*time.Second, r.a.uplink.Connected)
	r.heldThroughTwoTries()
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", repeated))
	waitUntil(t, 15*time.Second, func() bool { return r.a.cmd.delivered.Load() == 1 })
}

// GUARD: kills listening for commands before the platform knows this store. Such a command is meant
// for the store of the box before, and is lost here; while nobody listens it goes back to the queue.
func TestTheStoreIsReportedBeforeTheAgentListens(t *testing.T) {
	r := cloudOnly(t)
	r.storeDir = dctest.JetStreamStoreDir(t)
	sub := mqttConnect(t, r.cloudAddr, "cloud-reports-sub")
	reported := make(chan struct{}, 16)
	if err := messaging.SubscribeMqttConfirmed(sub, "test/tenant1/device-reports/gw1", 1, func(mqtt.Client, mqtt.Message) {
		select {
		case reported <- struct{}{}:
		default:
		}
	}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	early := make(chan struct{})
	go func() {
		defer close(early)
		<-reported
		r.publish("dev1", cmdEnvelope("early", "dev1", "n1", `,"storeId":"the-box-before","deviceIncarnation":"1"`))
	}()
	fa := &fakeAdapter{}
	r.agentTweak = func(a *Agent) { a.uplink.storeSettle = 2 * time.Second }
	r.boot(fa, nil)
	<-early
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	waitUntil(t, 15*time.Second, func() bool { return fa.count() == 1 })
	if got := r.a.cmd.refused.Load(); got != 0 {
		t.Fatalf("the agent took and refused %d commands before the platform knew its store", got)
	}
}
