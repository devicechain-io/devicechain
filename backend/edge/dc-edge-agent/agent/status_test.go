// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"fmt"
	"runtime"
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

func TestEdgeStatusBytesRequireBothOptIns(t *testing.T) {
	for _, site := range []bool{false, true} {
		r := newCmdRigAgent(t, nil, func(c *config.Configuration) {
			c.EdgeAlarms.Enabled = site
			c.Status.Disabled = true
			c.Commands.Enabled = false
		}, func(a *Agent) {
			a.uplink.preview = make(chan ota.EdgePreview, 1)
		})
		a := r.a
		legacy := fmt.Sprintf(`{"v":1,"kind":"edge.status","agent":{"version":%q,"os":%q,"arch":%q,`+
			`"startedAt":%q,"everySeconds":%d,"backlogEvents":0,"backlogBytes":0,"droppedEvents":0,`+
			`"commandsEnabled":false,"waitingCommands":0,"connected":true}}`,
			a.Version, runtime.GOOS, runtime.GOARCH, a.startedAt.Format(time.RFC3339Nano), a.cfg.Status.IntervalSeconds)
		for _, fleet := range []bool{false, true, false} {
			if fleet {
				a.uplink.preview <- ota.EdgePreview{GatewayID: 7, StartedAt: a.startedAt, Until: time.Now().Add(time.Minute)}
			}
			body, err := a.statusBody(true)
			if err != nil {
				t.Fatal(err)
			}
			if !site || !fleet {
				if string(body) != legacy {
					t.Fatalf("site=%t fleet=%t: changed legacy bytes: %s", site, fleet, body)
				}
				continue
			}
			rep, err := ota.DecodeDeviceReport(body)
			if err != nil {
				t.Fatal(err)
			}
			want := ota.EdgeRulesStatus{GatewayID: 7, Installation: a.installId, Epoch: a.streamEpoch, Semantics: 1}
			if got := rep.EdgeStatus.Agent.EdgeRules; got == nil || *got != want {
				t.Fatalf("capability = %+v", got)
			}
		}
	}
}
