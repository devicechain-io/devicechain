// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/unitswap"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	reportEID   = "89049032123451234512345678901235"
	reportICCID = "8947010000123456784"
	esimBody    = `{"v":1,"kind":"esim.inventory","credentials":{"eid":"` + reportEID +
		`","iccid":"` + reportICCID + `","activeProfile":"metering","connectivityProvider":"carrier"}}`
)

func esimConsumer(t *testing.T, api ConfigurationReportApi, dead *deadRecorder) *DeviceReportsConsumer {
	t.Helper()
	ms := &core.Microservice{InstanceId: "dc", FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	rc := NewDeviceReportsConsumer(ms, nil, core.NewNoOpLifecycleCallbacks(), api,
		deadletter.NewProducer(ms).NewSink(dead), NewDeviceReportsMetrics(ms))
	require.NoError(t, rc.Initialize(context.Background()))
	return rc
}

func TestESIMReportSubjectAndAppendTime(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, db.AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.DeviceReplacement{}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	ctx := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")
	add := func(ctx context.Context, token string) uint {
		d := model.Device{TokenReference: rdb.TokenReference{Token: token}}
		require.NoError(t, db.WithContext(ctx).Create(&d).Error)
		return d.ID
	}
	add(other, "dev-1")
	id := add(ctx, "dev-1")
	add(ctx, "dev-2")
	dead := &deadRecorder{}
	rc := esimConsumer(t, model.NewApi(&rdb.RdbManager{Database: db}), dead)
	at := time.Date(2024, 2, 3, 4, 5, 6, 123456000, time.UTC)
	deliver := func(body, token string, attempt int, appendedAt time.Time) {
		ack := &fakeAck{}
		msg := reportMsg(body, attempt, ack)
		msg.Subject = "dc.acme.device-reports." + token
		msg.AppendTime = appendedAt
		rc.handle(other, msg)
		require.Equal(t, 1, ack.acks)
	}
	deliver(strings.Replace(esimBody, `"v":1`, `"v":1,"deviceToken":"dev-2"`, 1), "dev-1", 1, at)
	require.Len(t, dead.msgs, 1)
	deliver(esimBody, "dev-1", 1, at)
	deliver(esimBody, "dev-1", 2, at)
	deliver(esimBody, "missing", 1, at)
	require.Len(t, dead.msgs, 1)
	var rows []model.DeviceESIM
	require.NoError(t, db.WithContext(ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	got := rows[0]
	require.Equal(t, id, got.ID)
	require.Equal(t, "acme", got.TenantId)
	require.Equal(t, model.ESIMDeviceReport, got.Source)
	require.Equal(t, at, *got.ObservedAt)
	require.Equal(t, reportEID, *got.EID)
	require.Equal(t, reportICCID, *got.ICCID)
	require.Equal(t, "metering", *got.ActiveProfile)
	require.Equal(t, "carrier", *got.ConnectivityProvider)
	// Both the real conflict and the model's checksum refusal settle immediately.
	deliver(esimBody, "dev-2", 1, at)
	deliver(strings.Replace(esimBody, reportICCID, reportICCID+"5", 1), "dev-2", 1, at)
	require.Len(t, dead.msgs, 3)
	for _, msg := range dead.msgs {
		letter, err := deadletter.Unmarshal(msg.Value)
		require.NoError(t, err)
		require.Empty(t, letter.Payload)
		require.NotContains(t, string(msg.Value), reportEID)
		require.NotContains(t, string(msg.Value), reportICCID)
	}

	// A later report omits part of the snapshot. Redelivery of the original
	// report still uses its original append time and cannot restore those values.
	const eidOnly = `{"v":1,"kind":"esim.inventory","credentials":{"eid":"` + reportEID + `"}}`
	later := at.Add(time.Second)
	deliver(eidOnly, "dev-1", 1, later)
	deliver(esimBody, "dev-1", 2, at)
	require.Len(t, dead.msgs, 3)
	rows = nil
	require.NoError(t, db.WithContext(ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, id, rows[0].ID)
	require.Equal(t, &later, rows[0].ObservedAt)
	require.Equal(t, reportEID, *rows[0].EID)
	require.Nil(t, rows[0].ICCID)
	require.Nil(t, rows[0].ActiveProfile)
	require.Nil(t, rows[0].ConnectivityProvider)
}

// acceptingReplacementBoundary stands in for the owners and the rollout qualification later
// slices supply: every owner acknowledges, nothing needs draining and the rollout qualifies.
// Production wires none, so replaceDevice is refused there.
type acceptingReplacementBoundary struct{}

func (acceptingReplacementBoundary) Exchange(_ context.Context, owner string, b unitswap.Binding, g uint) (unitswap.Receipt, error) {
	return unitswap.NewReceipt(b, owner, g), nil
}
func (acceptingReplacementBoundary) Admit(*gorm.DB) (control.PolicyStamp, error) {
	return control.PolicyStamp{Epoch: 1, Revision: 1}, nil
}
func (acceptingReplacementBoundary) Drain(context.Context, unitswap.Binding, string, control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	return nil, nil
}
func (acceptingReplacementBoundary) ClearMQTT(context.Context, unitswap.Binding, string, func(context.Context) error) error {
	return nil
}
func (acceptingReplacementBoundary) RouteProof(*gorm.DB, *model.Device) (model.ReplacementProof, error) {
	return model.ReplacementProof{
		DirectMQTT: true, MQTT5ListenerAbsent: true, ExternalMQTTExcluded: true,
		HTTPIngestExcluded: true, DelegatedWritersExcluded: true,
		LwM2MExcluded: true, SparkplugExcluded: true, UntaggedEffectsSettled: true,
	}, nil
}
func (acceptingReplacementBoundary) Qualify(*gorm.DB, unitswap.Binding, control.PolicyStamp) error {
	return nil
}

// The ID is public. Only a broker denial proves that an outgoing connection
// cannot choose the next unit's topic, even if it guesses the exact ID.
func TestESIMReplacementGrantAtBroker(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{Logger: logger.Discard})
	require.NoError(t, db.AutoMigrate(&model.DeviceType{}, &model.DeviceAlias{}, &model.Device{}, &model.DeviceCredential{}, &model.DeviceESIM{}, &model.DeviceReplacement{}, &model.UnitReplacement{}, &model.DeviceConfigurationRevision{}, &rdb.PurgedTenant{}, &model.DeviceClaim{}, &model.DeviceCertificateReset{}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	api.DeviceSecretKey = dmtest.DeviceSecretKey()
	api.Replacement = acceptingReplacementBoundary{}
	ctx := core.WithTenant(t.Context(), "acme")
	dt := model.DeviceType{TokenReference: rdb.TokenReference{Token: "radio"}}
	require.NoError(t, db.WithContext(ctx).Create(&dt).Error)
	device := model.Device{TokenReference: rdb.TokenReference{Token: "modem"}, DeviceTypeId: dt.ID}
	require.NoError(t, db.WithContext(ctx).Create(&device).Error)
	replace := func() (string, string) {
		res, err := api.ReplaceDevice(ctx, &model.DeviceReplaceRequest{DeviceToken: device.Token}, "operator", time.Now())
		require.NoError(t, err)
		return res.NewCredential.IssuedCredentialId, fmt.Sprintf("inst-1/acme/device-reports/modem~%d", res.Replacement.ID)
	}
	creds, err := natsauth.GenerateCredentials()
	require.NoError(t, err)
	nc, port := startCalloutBroker(t, creds)
	js, err := nc.JetStream()
	require.NoError(t, err)
	const stream = "ESIM_REPORTS"
	_, err = js.AddStream(&nats.StreamConfig{Name: stream, Subjects: messaging.StreamSubjects(nsInstance, streams.DeviceReports), Storage: nats.MemoryStorage})
	require.NoError(t, err)
	r := mustResponder(t, nc, api, testChecker(t, credentialtest.NewStore()), creds.IssuerSeed, nil)
	require.NoError(t, r.Start())
	t.Cleanup(func() { _ = r.Stop() })

	key, topic := replace()
	old := connectAs(t, port, device.Token, key)
	key, next := replace() // No kicker. The outgoing session is still live.
	send := func(c mqtt.Client, target string) {
		t.Helper()
		sent := c.Publish(target, 1, false, []byte(esimBody))
		require.True(t, sent.WaitTimeout(10*time.Second))
		require.NoError(t, sent.Error())
	}
	send(old, next)
	send(old, topic)
	send(old, "inst-1/acme/device-reports/modem")
	want := []string{"inst-1.acme.device-reports.modem", strings.ReplaceAll(topic, "/", ".")}
	require.Equal(t, want, captured(t, js, stream, want))
	old.Disconnect(100)
	current := connectAs(t, port, device.Token, key)
	send(current, next)
	want = append(want, strings.ReplaceAll(next, "/", "."))
	require.Equal(t, want, captured(t, js, stream, want))
	dead := &deadRecorder{}
	rc := esimConsumer(t, api, dead)
	for seq := uint64(1); seq <= 3; seq++ {
		raw, err := js.GetMsg(stream, seq)
		require.NoError(t, err)
		// What the gateway wrote straight into the stream proves its own publish time.
		published, ok := messaging.DevicePublishedAt(messaging.Message{AppendTime: raw.Time,
			Headers: map[string]string{"Nmqtt-Pub": raw.Header.Get("Nmqtt-Pub")}})
		require.True(t, ok, "headers %v", raw.Header)
		require.True(t, published.Equal(raw.Time))
		ack := &fakeAck{}
		msg := reportMsg(string(raw.Data), 1, ack)
		msg.Subject, msg.AppendTime = raw.Subject, raw.Time
		rc.handle(ctx, msg)
		require.Equal(t, 1, ack.acks)
		var rows []model.DeviceESIM
		require.NoError(t, db.WithContext(ctx).Find(&rows).Error)
		if seq < 3 {
			require.Empty(t, rows)
		} else {
			require.Len(t, rows, 1)
			require.Equal(t, reportICCID, *rows[0].ICCID)
		}
	}
	// Both refusals are visible: counted under their own reason, and lettered under the device.
	require.Equal(t, 2.0, testutil.ToFloat64(rc.rejected.WithLabelValues(model.ReportRejectedReplacedUnit)))
	require.Len(t, dead.msgs, 2)
	for _, msg := range dead.msgs {
		letter, err := deadletter.Unmarshal(msg.Value)
		require.NoError(t, err)
		require.Equal(t, device.Token, letter.Reference)
		require.Contains(t, letter.Summary, "hardware replacement")
		require.Empty(t, letter.Payload)
	}
}

func TestESIMReportRetryAndExhaustion(t *testing.T) {
	logs := logSink.Capture(t)
	dead := &deadRecorder{}
	api := &reportsApi{failures: 2, err: errors.New("driver detail " + reportEID + " " + reportICCID)}
	rc := esimConsumer(t, api, dead)
	ack := &fakeAck{}
	rc.handle(context.Background(), reportMsg(esimBody, 1, ack))
	require.Zero(t, ack.acks)
	require.Empty(t, dead.msgs)
	rc.handle(context.Background(), reportMsg(esimBody, messaging.MaxDeliver, ack))
	require.Equal(t, 1, ack.acks)
	require.Len(t, dead.msgs, 1)
	letter, err := deadletter.Unmarshal(dead.msgs[0].Value)
	require.NoError(t, err)
	require.Equal(t, deadletter.ReasonExhausted, letter.Reason)
	require.Empty(t, letter.Payload)
	require.NotContains(t, string(dead.msgs[0].Value), reportEID)
	require.NotContains(t, string(dead.msgs[0].Value), reportICCID)
	output := logs.String()
	require.Contains(t, output, "Device report failed; will retry on redelivery.")
	require.Contains(t, output, "Device report failed past the redelivery cap")
	require.NotContains(t, output, reportEID)
	require.NotContains(t, output, reportICCID)
}

func TestMalformedESIMReportKeepsIdentifiersOutOfLogsAndDeadLetters(t *testing.T) {
	logs := logSink.Capture(t)
	dead := &deadRecorder{}
	rc := esimConsumer(t, &reportsApi{}, dead)
	// A malformed kind can contain an identifier. Keep the report body and
	// decoder details out of operator output.
	body := strings.Replace(esimBody, "esim.inventory", reportEID, 1)
	ack := &fakeAck{}
	rc.handle(t.Context(), reportMsg(body, 1, ack))
	require.Equal(t, 1, ack.acks)
	require.Len(t, dead.msgs, 1)
	letter, err := deadletter.Unmarshal(dead.msgs[0].Value)
	require.NoError(t, err)
	require.Equal(t, deadletter.ReasonUnprocessable, letter.Reason)
	require.Empty(t, letter.Payload)
	require.NotContains(t, string(dead.msgs[0].Value), reportEID)
	require.NotContains(t, string(dead.msgs[0].Value), reportICCID)
	output := logs.String()
	require.Contains(t, output, "Device report refused: it does not decode.")
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "Device report refused: it does not decode.") {
			require.NotContains(t, line, `"error":`)
		}
	}
	require.NotContains(t, output, reportEID)
	require.NotContains(t, output, reportICCID)
}
