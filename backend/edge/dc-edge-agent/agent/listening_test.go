// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/devicechain-io/dc-microservice/messaging"
)

// state is the command's ledger state, empty before the agent has accepted it.
func (r *cmdRig) state(token string) string {
	r.t.Helper()
	if _, err := r.a.cmd.kv.Get(token); err != nil {
		return ""
	}
	return r.ledger(token).State
}

// stayQueued fails when the command leaves the inbox state within a few delivery attempts.
func (r *cmdRig) stayQueued(token string) {
	r.t.Helper()
	waitUntil(r.t, 10*time.Second, func() bool { return r.state(token) != "" })
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if st := r.state(token); st != stAccepted {
			r.t.Fatalf("state = %s, want accepted: nobody listens for this command", st)
		}
	}
}

func (r *cmdRig) childReceives(token string) {
	r.t.Helper()
	select {
	case <-r.childGot:
	case <-time.After(20 * time.Second):
		r.t.Fatalf("the child never received %s", token)
	}
	waitUntil(r.t, 5*time.Second, func() bool { return r.state(token) == stDelivered })
}

// persistentChild connects a device that asks the broker to keep its session.
func (r *cmdRig) persistentChild(id string) mqtt.Client {
	r.t.Helper()
	c := mqtt.NewClient(testMQTTOptions(r.agentAddr, "child-"+id).SetCleanSession(false).SetAutoReconnect(false).
		SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) { r.childGot <- append([]byte(nil), m.Payload()...) }))
	if tok := c.Connect(); !tok.WaitTimeout(15*time.Second) || tok.Error() != nil {
		r.t.Fatalf("connect: %v", tok.Error())
	}
	r.t.Cleanup(func() { c.Disconnect(100) })
	return c
}

// The broker acknowledges a publish nobody subscribed to. A command must not be spent on it.
func TestACommandWaitsForItsDeviceToListen(t *testing.T) {
	r := newCmdRig(t, nil, nil)
	r.child("other") // somebody else's subscription does not count
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	r.stayQueued("cmd-1")

	r.child("dev1")
	r.childReceives("cmd-1")
}

// A device with a persistent session is away, not gone: the broker keeps the command for it.
func TestACommandIsHandedToAPersistentSessionThatIsAway(t *testing.T) {
	r := newCmdRig(t, nil, nil)
	r.childGot = make(chan []byte, 16)
	c := r.persistentChild("dev1")
	if err := messaging.SubscribeMqttConfirmed(c, "test/tenant1/device-commands/dev1", 1, nil, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	c.Disconnect(100)

	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	waitUntil(t, 15*time.Second, func() bool { return r.state("cmd-1") == stDelivered })
	if len(r.childGot) != 0 {
		t.Fatal("the device received the command while it was away")
	}
	r.persistentChild("dev1")
	r.childReceives("cmd-1")
}

// An agent that stops under a connected device leaves the queue of its clean session behind. The
// broker throws that queue away when the device returns, so it does not count as listening.
func TestAQueueLeftByACleanSessionDoesNotCount(t *testing.T) {
	r := newCmdRig(t, nil, nil)
	c := mqtt.NewClient(testMQTTOptions(r.agentAddr, "child-dev1").SetCleanSession(true).SetAutoReconnect(false))
	if tok := c.Connect(); !tok.WaitTimeout(15*time.Second) || tok.Error() != nil {
		t.Fatalf("connect: %v", tok.Error())
	}
	if err := messaging.SubscribeMqttConfirmed(c, "test/tenant1/device-commands/dev1", 1, nil, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	left, err := r.a.js.StreamInfo(mqttSessionStream)
	if err != nil || left.State.Msgs == 0 {
		t.Fatalf("no session record while the device is connected (err %v)", err)
	}
	// Put the record back as a kill leaves it, whatever an orderly stop cleans up.
	record, err := r.a.js.GetMsg(mqttSessionStream, left.State.LastSeq)
	if err != nil {
		t.Fatal(err)
	}
	c.Disconnect(100)
	waitUntil(t, 5*time.Second, func() bool {
		info, err := r.a.js.StreamInfo(mqttSessionStream)
		return err == nil && info.State.Msgs < left.State.Msgs
	})
	if _, err := r.a.js.Publish(record.Subject, record.Data); err != nil {
		t.Fatal(err)
	}

	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	r.stayQueued("cmd-1")
	r.child("dev1")
	r.childReceives("cmd-1")
}
