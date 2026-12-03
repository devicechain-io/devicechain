// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestReplayRejectsIneligibleBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		kind  resolvedevent.PrincipalKind
		stage resolvedevent.FailureStage
		inc   uint64
		want  resolvedevent.ReplayReason
	}{
		{resolvedevent.PrincipalKind_UNKNOWN, resolvedevent.FailureStage_PERSISTENCE, 12, resolvedevent.ReplayUnknownProvenance},
		{resolvedevent.PrincipalKind_GATEWAY_DELEGATED, resolvedevent.FailureStage_POST_AUTH_RESOLVE, 12, resolvedevent.ReplayDelegatedNotRevalidated},
		{resolvedevent.PrincipalKind_INTEGRATION_DELEGATED, resolvedevent.FailureStage_POST_AUTH_DECODE, 12, resolvedevent.ReplayDelegatedNotRevalidated},
		{resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED, resolvedevent.FailureStage_POST_AUTH_RESOLVE, 12, resolvedevent.ReplayBrokerAsserted},
		{resolvedevent.PrincipalKind_PLATFORM, resolvedevent.FailureStage_PERSISTENCE, 12, resolvedevent.ReplayPlatformAuthored},
		{resolvedevent.PrincipalKind_DEVICE_DIRECT, resolvedevent.FailureStage_PRE_AUTH, 12, resolvedevent.ReplayBeforeAuthentication},
		{resolvedevent.PrincipalKind_DEVICE_DIRECT, resolvedevent.FailureStage_RESOLVE_WITHOUT_AUTH, 12, resolvedevent.ReplayBeforeAuthentication},
		{resolvedevent.PrincipalKind_DEVICE_DIRECT, resolvedevent.FailureStage_PERSISTENCE, 11, resolvedevent.ReplayIncarnationMismatch},
		{resolvedevent.PrincipalKind_DEVICE_DIRECT, resolvedevent.FailureStage_PERSISTENCE, 12, resolvedevent.ReplayAllowed},
	} {
		t.Run(string(tc.want), func(t *testing.T) {
			p := &resolvedevent.PFailureProvenance{Stage: tc.stage, PrincipalKind: tc.kind,
				TenantId: "acme", PrincipalId: "d", TargetDeviceToken: "d", TargetDeviceIncarnation: tc.inc}
			require.Equal(t, tc.want, replayDeviceVerdict(p, resolvedevent.ReplayDevice{Token: "d", Incarnation: 12}))
		})
	}
	require.Equal(t, resolvedevent.ReplayUnknownProvenance, replayDeviceVerdict(nil, resolvedevent.ReplayDevice{}))
}

func TestReplayArchiveRequiresExactTenantSubjectAndPosition(t *testing.T) {
	at := time.Unix(1000, 123000000).UTC()
	row := model.FailedEventRecord{OccurredTime: at, RecordSeq: 5}
	stored := messaging.StoredMessage{Subject: "instance.acme.failed-events", Sequence: 5, Time: at}
	require.True(t, replayArchivePosition(row, "instance.acme.failed-events", stored))
	stored.Subject = "instance.foreign.failed-events"
	require.False(t, replayArchivePosition(row, "instance.acme.failed-events", stored))
	stored.Subject, stored.Sequence = "instance.acme.failed-events", 6
	require.False(t, replayArchivePosition(row, "instance.acme.failed-events", stored))
	stored.Sequence, stored.Time = 5, at.Add(time.Millisecond)
	require.False(t, replayArchivePosition(row, "instance.acme.failed-events", stored))
	precise := at.UnixNano()
	row.ArchiveTimeNanos = &precise
	stored.Time = at.Add(time.Nanosecond)
	require.False(t, replayArchivePosition(row, "instance.acme.failed-events", stored))
}

func TestReplayPreviewDoesNotWriteAndReportsExactArchiveExpiry(t *testing.T) {
	api := newFailedStore(t).Api
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayItem{}, &model.ReplayReceipt{}, &model.Event{}))
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC().Truncate(time.Microsecond)
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PERSISTENCE}
	p.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "d", "acme", "d", 12)
	row := model.FailedEventRecord{OccurredTime: at, RecordSeq: 42, SourceArea: "event-management",
		Reason: int32(resolvedevent.FailureReason_ApiCallFailed), PayloadRetained: true}
	indexProvenance(&row, p, "acme")
	_, err := api.InsertFailedEventRecord(ctx, &row)
	require.NoError(t, err)
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:no_replay_writes", func(db *gorm.DB) {
		t.Errorf("dry-run attempted create on %s", db.Statement.Table)
		_ = db.AddError(errors.New("dry-run write"))
	}))
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:no_replay_writes", func(db *gorm.DB) {
		t.Errorf("dry-run attempted update on %s", db.Statement.Table)
		_ = db.AddError(errors.New("dry-run write"))
	}))
	replay := FailedReplay{
		API: api, Instance: "inst",
		Read: func(_ context.Context, seq uint64) (messaging.StoredMessage, error) {
			require.EqualValues(t, 42, seq)
			return messaging.StoredMessage{}, nats.ErrMsgNotFound
		},
		Resolve: func(_ context.Context, req resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			require.Empty(t, req.Payload)
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{Token: "d", Incarnation: 12}}, nil
		},
	}
	job, items, err := replay.Submit(ctx, ReplaySelection{IDs: []string{row.RowID}, Limit: 1}, model.ReplayJob{}, true)
	require.NoError(t, err)
	require.Empty(t, job.ID)
	require.Len(t, items, 1)
	require.Equal(t, model.ReplayPayloadGone, items[0].Status)
	require.Equal(t, "ARCHIVE_EXPIRED", items[0].DetailCode)
}

func TestReplayRejectsIneligibleBeforeReadingOrDispatching(t *testing.T) {
	engine := &FailedReplay{
		Read: func(context.Context, uint64) (messaging.StoredMessage, error) {
			t.Fatal("ineligible archive was fetched")
			return messaging.StoredMessage{}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			t.Fatal("ineligible archive reached device-management")
			return resolvedevent.ReplayResolveResponse{}, nil
		},
	}
	row := model.FailedEventRecord{RecordSeq: 42, SourceArea: "event-management",
		Reason: int32(resolvedevent.FailureReason_Unauthenticated), PayloadRetained: true}
	item, event := engine.prepare(core.WithTenant(context.Background(), "acme"), row, model.ReplayItem{}, false)
	require.Nil(t, event)
	require.Equal(t, model.ReplayNotReplayable, item.Status)
	require.Equal(t, "UNKNOWN_PROVENANCE", item.DetailCode)
}

func TestReplayWriterUsesOriginalSourceAndCanonicalEventKeys(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}))
	ctx := core.WithTenant(context.Background(), "acme")
	write := func(event resolvedevent.ResolvedEvent) string {
		var outcome string
		require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
			var err error
			outcome, err = worker.replayWrite(ctx, tx, event)
			return err
		}))
		return outcome
	}

	// A resolved legacy event has no alternate ID and no source marker.
	legacy := batchEvent(1, false, batchT0)
	_, err := worker.PersistEvent(ctx, legacy)
	require.NoError(t, err)
	require.Equal(t, model.ReplayDuplicate, write(legacy))

	// Resolve the same original source after a change in the decoder. Its payload
	// digest changes, and only the receipt shared with normal ingestion can dedup it.
	const source = "inbound-events:1:2:0"
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	original := batchEvent(2, false, batchT0)
	original.DeviceIncarnation, original.SenderPrincipalKind, original.RecoverySource = 4, &direct, source
	_, err = worker.PersistEvent(ctx, original)
	require.NoError(t, err)
	changed := batchEvent(2, false, batchT0)
	changed.DeviceIncarnation, changed.SenderPrincipalKind, changed.RecoverySource = 4, &direct, source
	changed.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "42"
	require.Equal(t, model.ReplayDuplicate, write(changed))

	empty := batchEvent(3, false, batchT0)
	empty.DeviceIncarnation, empty.SenderPrincipalKind, empty.RecoverySource = 4, &direct, "inbound-events:1:3:0"
	empty.Payload = &resolvedevent.ResolvedMeasurementsPayload{}
	_, err = worker.PersistEvent(ctx, empty)
	require.NoError(t, err)
	found, err := model.HasReplayReceipt(ctx, db, 4, empty.RecoverySource)
	require.NoError(t, err)
	require.False(t, found)
	require.EqualValues(t, 2, tenantEvents(t, db, "acme"))
}

func TestReplayFilterCountsEveryRefusalAgainstCandidateLimit(t *testing.T) {
	api := newFailedStore(t).Api
	ctx := core.WithTenant(context.Background(), "acme")
	now := time.Now()
	for i := range model.MaxReplayItems + 1 {
		_, err := api.InsertFailedEventRecord(ctx, &model.FailedEventRecord{
			OccurredTime: now, RecordSeq: int64(i + 1), SourceArea: "device-management",
			Reason: int32(resolvedevent.FailureReason_Unauthenticated),
		})
		require.NoError(t, err)
	}
	engine := &FailedReplay{API: api}
	source := "device-management"
	job, items, err := engine.Submit(ctx, ReplaySelection{SourceArea: &source, Limit: model.MaxReplayItems}, model.ReplayJob{}, true)
	require.NoError(t, err)
	require.True(t, job.Truncated)
	require.Len(t, items, model.MaxReplayItems)
	for _, item := range items {
		require.Equal(t, model.ReplayNotReplayable, item.Status)
	}
}
