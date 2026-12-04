// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/devicechain-io/dc-update-management/schema"
	"github.com/stretchr/testify/require"
)

// oneDevice answers that dev-1 of acme exists, at incarnation 1.
type oneDevice struct{}

func (oneDevice) DeviceOf(_ context.Context, tenant, device string) (model.DeviceFacts, bool, error) {
	if tenant != "acme" || device != "dev-1" {
		return model.DeviceFacts{}, false, nil
	}
	return model.DeviceFacts{Incarnation: 1, Profile: "gateway"}, true, nil
}

func (d oneDevice) TokenIncarnationOpened(ctx context.Context, tenant, device string) (uint64, *time.Time, bool, error) {
	facts, found, err := d.DeviceOf(ctx, tenant, device)
	return facts.Incarnation, nil, found, err
}

// 🔴 A REPORT IS ORDERED BY ITS BROKER APPEND TIME, NOT BY THE CLOCK OF THE REPLICA THAT HANDLES IT.
// The consumer is the only place the append time is known, so it has to hand it to the model: a
// consumer that drops it makes every redelivered older report look like the newest one. This drives
// the consumer against the real model, so what is pinned is the observation time the row is stored
// with, not that some value was put on a context.
func TestAReportCarriesItsBrokerAppendTimeIntoTheModel(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for _, m := range schema.Migrations {
		require.NoError(t, m.Migrate(db))
	}
	require.NoError(t, rdb.RegisterTenantScoping(db))
	replica := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	api := &model.Api{RDB: &rdb.RdbManager{Database: db}, Clock: func() time.Time { return replica }, Devices: oneDevice{}}
	c := newConsumer(t, api)
	ctx := core.WithTenant(context.Background(), "acme")
	inventory := func(version string, appended time.Time) {
		t.Helper()
		body := `{"v":1,"kind":"update.inventory","component":"firmware","bootId":"b","running":{"version":"` + version + `"}}`
		ack := &ackRecorder{}
		m := messaging.NewConsumedMessage(reportsSubject, []byte(body), 1, nil, ack)
		m.AppendTime = appended
		c.handle(context.Background(), m)
		require.Equal(t, 1, ack.acks, "inventory %s was not settled", version)
	}
	firmware := func() model.DeviceInstalledComponent {
		t.Helper()
		rows, err := api.InstalledComponents(ctx, "dev-1")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}

	// The broker appended the report an hour before the replica handles it.
	t0 := replica.Add(-time.Hour)
	inventory("1.0.0", t0)
	got := firmware()
	require.Equal(t, "1.0.0", got.Version)
	require.True(t, got.ObservedAt.Equal(t0), "stored at %v, want the broker append time %v", got.ObservedAt, t0)

	// A newer report, then the first one redelivered: the redelivery keeps its append time and loses.
	inventory("2.0.0", t0.Add(time.Minute))
	inventory("1.0.0", t0)
	require.Equal(t, "2.0.0", firmware().Version, "a redelivered older report moved the version back")

	// Negative control: a message with no append time carries no stamp, and the platform's clock is used.
	inventory("3.0.0", time.Time{})
	got = firmware()
	require.Equal(t, "3.0.0", got.Version)
	require.True(t, got.ObservedAt.Equal(replica), "stored at %v, want the platform clock %v", got.ObservedAt, replica)
}
