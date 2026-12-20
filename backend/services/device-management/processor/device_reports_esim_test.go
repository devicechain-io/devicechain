// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/prometheus/client_golang/prometheus"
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
