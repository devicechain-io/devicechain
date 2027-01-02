// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/prometheus/client_golang/prometheus"
)

// segmentReportsApi records the device each report kind was applied for.
type segmentReportsApi struct {
	ConfigurationReportApi
	named map[string]string
}

func (a *segmentReportsApi) ApplyDeviceESIMReport(_ context.Context, segment string, _ model.ESIMInventory) error {
	a.named["esim.inventory"] = segment
	return nil
}

func (a *segmentReportsApi) SyncDeviceConfiguration(_ context.Context, token string, _ int64) (*model.DeviceConfigurationRevision, error) {
	a.named["sync"] = token
	return &model.DeviceConfigurationRevision{}, nil
}

func (a *segmentReportsApi) ApplyDeviceConfigurationReport(_ context.Context, token string, _ int64, _ string,
	_ model.ConfigurationStatus, _ []string) error {
	a.named["config.status"] = token
	return nil
}

func (a *segmentReportsApi) ApplyEdgeAgentStatus(_ context.Context, token string, _ ota.EdgeAgentStatus, _ time.Time) error {
	a.named["edge.status"] = token
	return nil
}

// Reports on a hardware replacement topic retain the device token. Inventory
// and rule support also carry the replacement proof.
func TestReportsOnTheReplacementTopicAreTheDevices(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	api := &segmentReportsApi{named: map[string]string{}}
	rc := NewDeviceReportsConsumer(ms, nil, core.NewNoOpLifecycleCallbacks(), api,
		deadletter.NewProducer(ms).NewSink(&deadRecorder{}), NewDeviceReportsMetrics(ms))
	if err := rc.Initialize(context.Background()); err != nil {
		t.Fatalf("initializing the consumer: %v", err)
	}
	bodies := map[string]string{
		"esim.inventory": `{"v":1,"kind":"esim.inventory","credentials":{"iccid":"8947010000123456784"}}`,
		"sync":           `{"v":1,"kind":"sync","bootId":"b","config":{"haveRevision":0}}`,
		"config.status": `{"v":1,"kind":"config.status","revision":1,"digest":"sha256:` +
			strings.Repeat("a", 64) + `","status":"APPLIED"}`,
		"edge.status": `{"v":1,"kind":"edge.status","agent":{"version":"2.1.0","os":"linux","arch":"arm64","startedAt":"2026-12-25T10:00:00Z",` +
			`"everySeconds":60,"backlogEvents":0,"backlogBytes":0,"droppedEvents":0,"commandsEnabled":false,"waitingCommands":0}}`,
	}
	for _, body := range bodies {
		msg := messaging.NewConsumedMessage("dc.acme.device-reports.dev-1~42", []byte(body), 1, nil, &fakeAck{}).
			WithOrigin(messaging.Origin{Suffix: streams.DeviceReports, Stream: "dc_device-reports",
				Consumer: "dc_device-management_device-reports", Seq: 7})
		rc.handle(context.Background(), msg)
	}
	want := map[string]string{"esim.inventory": "dev-1~42", "sync": "dev-1", "config.status": "dev-1", "edge.status": "dev-1"}
	for kind, device := range want {
		if api.named[kind] != device {
			t.Errorf("%s was applied for %q, want %q", kind, api.named[kind], device)
		}
	}
	extended := strings.Replace(bodies["edge.status"], `"agent":{`,
		`"agent":{"edgeRules":{"gatewayId":7,"installation":"00000000-0000-0000-0000-000000000001",`+
			`"epoch":"00000000-0000-0000-0000-000000000002","semantics":1},`, 1)
	msg := messaging.NewConsumedMessage("dc.acme.device-reports.dev-1~42", []byte(extended), 1, nil, &fakeAck{}).
		WithOrigin(messaging.Origin{Suffix: streams.DeviceReports, Stream: "dc_device-reports",
			Consumer: "dc_device-management_device-reports", Seq: 7})
	msg.AppendTime = time.Now()
	rc.handle(context.Background(), msg)
	if api.named["edge.status"] != "dev-1~42" {
		t.Fatal("rule status lost the replacement proof")
	}
}
