// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/devicechain-io/dc-update-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// oneDevice answers that dev-1 of acme exists, at incarnation 1.
type oneDevice struct{}

func (oneDevice) DeviceOf(_ context.Context, tenant, device string) (model.DeviceFacts, bool, error) {
	if tenant != "acme" || device != "dev-1" {
		return model.DeviceFacts{}, false, nil
	}
	return model.DeviceFacts{Incarnation: 1, Profile: "gateway"}, true, nil
}

func reportsAPI(t *testing.T, replica time.Time) *model.Api {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	for _, m := range schema.Migrations {
		require.NoError(t, m.Migrate(db))
	}
	require.NoError(t, rdb.RegisterTenantScoping(db))
	return &model.Api{RDB: &rdb.RdbManager{Database: db}, Clock: func() time.Time { return replica }, Devices: oneDevice{}}
}

func TestUpdatedWriteFailureLeavesReportForRedelivery(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	api := reportsAPI(t, now)
	ctx := core.WithTenant(context.Background(), "acme")
	db := api.RDB.DB(ctx)
	digest := "sha256:" + strings.Repeat("a", 64)
	art := model.Artifact{TokenReference: rdb.TokenReference{Token: "fw-1"}, Kind: model.KindFirmware,
		Name: "fw", Version: "1.0.0", Component: "firmware", Digest: digest, SizeBytes: 1,
		State: model.StateAvailable, TrustStatus: model.TrustUnverified, CompatibleProfiles: []byte(`["gateway"]`)}
	require.NoError(t, db.Create(&art).Error)
	asg := model.UpdateAssignment{Token: "asg-1", DeviceToken: "dev-1", Component: "firmware", ArtifactId: art.ID,
		DeviceIncarnation: sql.NullInt64{Int64: 1, Valid: true}}
	require.NoError(t, db.Create(&asg).Error)
	attempt := model.UpdateAttempt{Token: "att-1", AssignmentId: asg.ID, DeviceToken: "dev-1", Component: "firmware",
		State: string(ota.StateUpdating), TargetDigest: digest, TargetVersion: art.Version, RequiresReboot: true, InstallBootId: "a"}
	require.NoError(t, db.Create(&attempt).Error)
	failOnce := true
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:installed", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.DeviceInstalledComponent); ok && failOnce {
			failOnce = false
			tx.AddError(errors.New("installed version unavailable"))
		}
	}))
	c := newConsumer(t, api)
	body := strings.TrimSuffix(progressBody("RUNNING"), "}") + `,"running":{"version":"1.0.0","digest":"` + digest + `"}}`
	ack := &ackRecorder{}
	msg := messaging.NewConsumedMessage(reportsSubject, []byte(body), 1, nil, ack)
	msg.AppendTime = now.Add(-time.Minute)
	c.handle(context.Background(), msg)
	require.Zero(t, ack.acks)
	require.False(t, failOnce)
	var completed model.UpdateAttempt
	require.NoError(t, db.First(&completed, attempt.ID).Error)
	require.Equal(t, string(ota.StateUpdated), completed.State)
	rows, err := api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Empty(t, rows)

	msg.NumDelivered++
	c.handle(context.Background(), msg)
	require.Equal(t, 1, ack.acks)
	rows, err = api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, art.Version, rows[0].Version)
	require.Equal(t, digest, rows[0].Digest)
	require.True(t, rows[0].ObservedAt.Equal(msg.AppendTime))
	var after model.UpdateAttempt
	require.NoError(t, db.First(&after, attempt.ID).Error)
	require.Equal(t, completed.Version, after.Version)
}

// 🔴 A REPORT IS ORDERED BY ITS BROKER APPEND TIME, NOT BY THE CLOCK OF THE REPLICA THAT HANDLES IT.
// The consumer is the only place the append time is known, so it has to hand it to the model: a
// consumer that drops it makes every redelivered older report look like the newest one. This drives
// the consumer against the real model, so what is pinned is the observation time the row is stored
// with, not that some value was put on a context.
func TestAReportCarriesItsBrokerAppendTimeIntoTheModel(t *testing.T) {
	replica := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	api := reportsAPI(t, replica)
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

type offerPublisher func([]byte) error

func (p offerPublisher) PublishDesired(_ context.Context, _ string, body []byte, _ func() error) error {
	return p(body)
}

func TestFailedOfferIsSentAtNextSync(t *testing.T) {
	api := reportsAPI(t, time.Now())
	api.AllowUnverified = true
	var sent []byte
	calls := 0
	api.Desired = offerPublisher(func(body []byte) error {
		calls++
		if calls <= 2 {
			return errors.New("broker offline")
		}
		sent = body
		return nil
	})
	ctx := core.WithTenant(t.Context(), "acme")
	art := model.Artifact{TokenReference: rdb.TokenReference{Token: "fw"}, Kind: model.KindFirmware,
		Name: "fw", Version: "1", Component: "firmware", Digest: "sha256:" + strings.Repeat("a", 64),
		SizeBytes: 1, State: model.StateAvailable, CompatibleProfiles: []byte(`["gateway"]`)}
	require.NoError(t, api.RDB.DB(ctx).Create(&art).Error)
	v, err := api.AssignArtifact(ctx, "dev-1", "fw")
	require.NoError(t, err)
	require.Equal(t, 1, calls, "expected the immediate offer to be attempted")
	c := newConsumer(t, api)
	ack := &ackRecorder{}
	msg := messaging.NewConsumedMessage(reportsSubject, []byte(`{"v":1,"kind":"sync","bootId":"b","config":{"haveRevision":0}}`), 1, nil, ack)
	c.handle(t.Context(), msg)
	require.Zero(t, ack.acks, "failed publish acknowledged")
	msg.NumDelivered++
	c.handle(t.Context(), msg)
	require.Equal(t, 1, ack.acks)
	require.Contains(t, string(sent), "\"attemptId\":\""+v.Attempt.Token+"\"")
}

// A device in its window asks whether it may install: the answer names that question.
func TestASyncIsAnsweredWithItsOwnId(t *testing.T) {
	now := time.Date(2026, 11, 2, 2, 30, 0, 0, time.UTC) // a Monday
	api := reportsAPI(t, now)
	api.AllowUnverified = true
	var sent []byte
	api.Desired = offerPublisher(func(body []byte) error { sent = body; return nil })
	ctx := core.WithTenant(t.Context(), "acme")
	art := model.Artifact{TokenReference: rdb.TokenReference{Token: "fw"}, Kind: model.KindFirmware,
		Name: "fw", Version: "1", Component: "firmware", Digest: "sha256:" + strings.Repeat("a", 64),
		SizeBytes: 1, State: model.StateAvailable, CompatibleProfiles: []byte(`["gateway"]`)}
	require.NoError(t, api.RDB.DB(ctx).Create(&art).Error)
	v, err := api.AssignArtifact(ctx, "dev-1", "fw")
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.UpdateAssignment{}).Where("id = ?", v.Assignment.ID).
		Update("install_window", `{"timezone":"UTC","slots":[{"day":"MONDAY","start":"02:00","durationMinutes":120}]}`).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.UpdateAttempt{}).Where("id = ?", v.Attempt.ID).Update("state", string(ota.StateVerified)).Error)
	ack := &ackRecorder{}
	newConsumer(t, api).handle(t.Context(), messaging.NewConsumedMessage(reportsSubject,
		[]byte(`{"v":1,"kind":"sync","bootId":"b","config":{"haveRevision":0},"syncId":"b-3"}`), 1, nil, ack))
	require.Equal(t, 1, ack.acks)
	require.Contains(t, string(sent), `"syncId":"b-3"`)
}
