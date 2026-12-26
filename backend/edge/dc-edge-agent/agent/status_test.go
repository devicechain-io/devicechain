// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
)

// The agent says what it is on its gateway's own reports topic, on connect and again at the
// interval, in a report the platform's own decoder accepts.
func TestTheAgentReportsItsStatus(t *testing.T) {
	reports := make(chan []byte, 16)
	r := newCmdRigAgent(t, nil, func(c *config.Configuration) { c.Status.IntervalSeconds = 10 },
		func(a *Agent) { a.Version = "2.1.0" })
	sub := mqttConnect(t, r.cloudAddr, "cloud-reports-sub")
	if err := messaging.SubscribeMqttConfirmed(sub, "test/tenant1/device-reports/gw1", 1,
		func(_ mqtt.Client, m mqtt.Message) { reports <- m.Payload() }, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	r.a.uplink.connected <- struct{}{}
	for range 2 {
		select {
		case body := <-reports:
			rep, err := ota.DecodeDeviceReport(body)
			if err != nil {
				t.Fatalf("%s: %v", body, err)
			}
			if s := rep.EdgeStatus.Agent; s.Version != "2.1.0" || s.EverySeconds != 10 || !s.CommandsEnabled {
				t.Errorf("status = %+v", s)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("no status report")
		}
	}
}
