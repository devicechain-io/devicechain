// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package loadtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-simulator/internal/fakemqtt"
	"github.com/devicechain-io/dc-simulator/mqttload"
	"github.com/devicechain-io/dc-simulator/sim"
)

func TestMQTTVerdictRequiresCompleteBurstShare(t *testing.T) {
	m := mqttMeasured{
		Profile: MQTTProfile{
			Devices: 100, Rate: 100, MinAccepted: 1, MinOfferedRatio: 0.95,
			Burst: mqttload.Burst{Size: 4, Fraction: 0.05},
			MQTT:  mqttload.Config{QoS: 1},
		},
		// One member of each four-event burst was sent. All other traffic made it through.
		Drive:     mqttload.Snapshot{Sent: 385, Acked: 385, SkippedInflight: 15, PlainConns: 100},
		Held:      4 * time.Second,
		Persisted: 385,
		Reached:   true,
		Identity:  &IdentityReport{},
		Mode:      IdentityFull,
	}
	invariants, _, _ := mqttVerdict(m)
	if !invariantByName(invariants, InvLoadOffered).Passed {
		t.Fatal("fixture must clear the event delivery floor")
	}
	for _, tt := range []struct {
		name             string
		complete, broken int64
		want             int
	}{
		{"none sent", 0, 5, ExitFail},
		{"none scheduled", 0, 0, ExitFail},
		{"below floor", 18, 2, ExitFail},
		{"at floor", 19, 1, ExitPass},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m.Burst = MQTTBurst{CompleteBursts: tt.complete, BrokenBursts: tt.broken}
			invariants, storage, loss := mqttVerdict(m)
			report := MQTTReport{Invariants: invariants, Storage: storage, Loss: loss}
			if got := report.ExitCode(); got != tt.want {
				t.Fatalf("exit %d, want %d\n%s", got, tt.want, report.Human())
			}
		})
	}
}

func TestMQTTRunReportsBurstBrokenByInflightCap(t *testing.T) {
	broker := fakemqtt.New(t)
	p := mqttTestProfile(broker, IdentityFull)
	p.Rate, p.Duration, p.MinAccepted = 4, 300*time.Millisecond, 1
	p.Burst = mqttload.Burst{Size: 4, Fraction: 1}
	p.MQTT.MaxInflight, p.MQTT.AckTimeout = 1, 2*time.Second

	var run mqttRun
	ready := make(chan struct{})
	broker.OnPublish = func(_, _ string, _ []byte) {
		<-ready
		// Hold the first PUBACK until the three remaining members hit the cap.
		deadline := time.Now().Add(time.Second)
		for run.Fleet.Counters.Snapshot().SkippedInflight < 3 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	run = startRun(t, broker, p, 1)
	close(ready)
	report, err := run.driveAndReconcile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	burst := report.Drive.Burst
	if burst == nil || burst.CompleteBursts != 0 || burst.BrokenBursts != 1 ||
		report.Drive.Acked != 1 || report.Drive.SkippedInflight != 3 ||
		!inv(t, report, InvLoadOffered).Passed || !inv(t, report, InvPubackDurability).Passed || report.ExitCode() != ExitFail {
		t.Fatalf("expected one broken burst with every sent event reconciled\n%s", report.Human())
	}
	data, err := report.JSON()
	if err != nil || !strings.Contains(string(data), `"completeBursts": 0`) || !strings.Contains(string(data), `"brokenBursts": 1`) {
		t.Fatalf("burst counts absent from JSON: %s (%v)", data, err)
	}
}

func TestRunMQTTRejectsBurstFlagsBeforeSetup(t *testing.T) {
	for _, tt := range []struct {
		name  string
		burst mqttload.Burst
	}{
		{"size", mqttload.Burst{Size: 1, Fraction: 1}},
		{"interval", mqttload.Burst{Size: 4, Interval: 4 * time.Second, Fraction: 1}},
		{"fraction", mqttload.Burst{Size: 4, Fraction: 1.1}},
		{"fraction rounds to zero", mqttload.Burst{Size: 4, Fraction: 0.001}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := MQTTProfile{
				Devices: 100, Rate: 100, Duration: time.Minute, Identity: IdentityFull,
				Burst: tt.burst,
				MQTT:  mqttload.Config{QoS: 1, Broker: "tcp://localhost:1883"},
			}
			// Setup needs the handshake's event endpoint. The burst error must come first.
			_, err := RunMQTT(context.Background(), &sim.Handshake{InstanceId: "i", Tenant: "t"}, p)
			if err == nil || !strings.Contains(err.Error(), "burst "+strings.Fields(tt.name)[0]) {
				t.Fatalf("RunMQTT returned %v before rejecting the invalid burst %s", err, tt.name)
			}
		})
	}
}
