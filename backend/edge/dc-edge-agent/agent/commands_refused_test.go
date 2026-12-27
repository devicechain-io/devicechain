// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/ota"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

// grantingBroker is a cloud broker that gives the gateway the platform's own grant, or the one of a
// platform up to v2.0, which has the old command topic only. Everybody else may do anything.
func grantingBroker(t *testing.T, port int, storeDir string, upgraded bool) *natsserver.Server {
	t.Helper()
	p, err := natsauth.DevicePermissions("test", "tenant1", "gw1")
	if err != nil {
		t.Fatal(err)
	}
	subs := slices.Clone([]string(p.Sub.Allow))
	if !upgraded {
		subs = slices.DeleteFunc(subs, func(s string) bool { return strings.HasSuffix(s, "."+messaging.SegmentCommands) })
		if len(subs) != len(p.Sub.Allow)-1 || !slices.Contains(subs, "test.tenant1.gateways.gw1.devices.*.commands") {
			t.Fatalf("not the grant of an older platform: %v", subs)
		}
	}
	srv, err := natsserver.NewServer(&natsserver.Options{
		ServerName: "granting", Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: storeDir, NoSigs: true, NoLog: true,
		Users: []*natsserver.User{{Username: "platform", Password: "made-up"},
			{Username: "tenant1:gw1", Password: "made-up", Permissions: &natsserver.Permissions{
				Publish:   &natsserver.SubjectPermission{Allow: p.Pub.Allow},
				Subscribe: &natsserver.SubjectPermission{Allow: subs}}}},
		NoAuthUser: "platform",
		MQTT:       natsserver.MQTTOpts{Host: "127.0.0.1", Port: port, NoAuthUser: "platform"},
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(15 * time.Second) {
		t.Fatal("the broker is not ready")
	}
	t.Cleanup(srv.Shutdown)
	return srv
}

// GUARD: kills an uplink that goes down because its platform is older than the agent. Such an agent
// sends its telemetry as before, says that it takes no commands, and takes them after the upgrade.
func TestAnAgentAheadOfItsPlatformKeepsSendingEvents(t *testing.T) {
	t.Setenv("DC_TEST_GATEWAY_SECRET", "made-up")
	cloudDir := dctest.JetStreamStoreDir(t)
	srv := grantingBroker(t, -1, cloudDir, false)
	port := dctest.MQTTPort(t, srv)
	r := &cmdRig{t: t, cloudAddr: fmt.Sprintf("127.0.0.1:%d", port), storeDir: dctest.JetStreamStoreDir(t)}

	reports, events := make(chan []byte, 64), make(chan string, 64)
	listen := func(id string) {
		c := mqttConnect(t, r.cloudAddr, id)
		for topic, h := range map[string]mqtt.MessageHandler{
			"test/tenant1/device-reports/gw1":            func(_ mqtt.Client, m mqtt.Message) { reports <- m.Payload() },
			"test/tenant1/gateways/gw1/devices/+/events": func(_ mqtt.Client, m mqtt.Message) { events <- m.Topic() },
		} {
			if err := messaging.SubscribeMqttConfirmed(c, topic, 1, h, 5*time.Second); err != nil {
				t.Fatal(err)
			}
		}
	}
	// said waits for the report a connect ends with.
	said := func() *ota.EdgeAgentStatus {
		t.Helper()
		for {
			select {
			case body := <-reports:
				rep, err := ota.DecodeDeviceReport(body)
				if err != nil {
					t.Fatalf("%s: %v", body, err)
				}
				if rep.EdgeStatus.Agent.Connected {
					return rep.EdgeStatus.Agent
				}
			case <-time.After(30 * time.Second):
				t.Fatal("no status report after a connect")
			}
		}
	}
	sendsEvents := func(id string) {
		t.Helper()
		devicePublish(t, r.agentAddr, id, "test/tenant1/devices/"+id+"/events", []byte(`{"eventType":"Measurement"}`))
		select {
		case topic := <-events:
			if !strings.Contains(topic, id) {
				t.Fatalf("event on %s, want one of %s", topic, id)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the agent stopped sending events")
		}
	}

	listen("cloud-1")
	r.boot(nil, func(c *config.Configuration) {
		c.Uplink.Username, c.Uplink.PasswordEnv = "tenant1:gw1", "DC_TEST_GATEWAY_SECRET"
	})
	if s := said(); s.CommandsEnabled || s.StoreID != "" {
		t.Fatalf("the agent says it takes commands it cannot hear: %+v", s)
	}
	sendsEvents("dev2")
	if !r.a.uplink.Connected() {
		t.Fatal("the uplink went down")
	}

	srv.Shutdown()
	srv.WaitForShutdown()
	waitUntil(t, 15*time.Second, func() bool { return !r.a.uplink.Connected() })
	grantingBroker(t, port, cloudDir, true)
	for len(reports) > 0 {
		<-reports
	}
	listen("cloud-2")
	waitUntil(t, 30*time.Second, r.a.uplink.Connected)
	signalOne(r.a.uplink.connected) // its own report may have gone out before anybody listened here
	if s := said(); !s.CommandsEnabled || s.StoreID == "" {
		t.Fatalf("after the platform's upgrade the agent does not say that it takes commands: %+v", s)
	}
	r.cloud = mqttConnect(t, r.cloudAddr, "cloud-pub")
	r.child("dev1")
	r.send("dev1", cmdEnvelope("cmd-1", "dev1", "n1", ""))
	r.childReceives("cmd-1")
	sendsEvents("dev3")
}
