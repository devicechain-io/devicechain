// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func TestReplayPersistenceArchiveRequiresTrackedSource(t *testing.T) {
	api := newFailedStore(t).Api
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayItem{}, &model.ReplayReceipt{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}, &model.Event{}))
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC().Truncate(time.Microsecond)
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PERSISTENCE}
	p.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "d", "acme", "d", 12)
	row := model.FailedEventRecord{OccurredTime: at, RecordSeq: 42, SourceArea: "event-management",
		Reason: int32(resolvedevent.FailureReason_ApiCallFailed), PayloadRetained: true}
	row.TenantId = "acme"
	indexProvenance(&row, p, "acme")
	event := batchEvent(1, false, at)
	event.SourceDeviceToken, event.DeviceIncarnation = "d", 12
	payload, err := resolvedevent.MarshalResolvedEvent(&event)
	require.NoError(t, err)
	wire, err := proto.Marshal(&resolvedevent.PFailedEvent{Service: row.SourceArea,
		Reason: resolvedevent.FailureReason(row.Reason), Payload: payload, Provenance: p})
	require.NoError(t, err)
	engine := FailedReplay{
		API: api, Instance: "inst",
		Read: func(context.Context, uint64) (messaging.StoredMessage, error) {
			return messaging.StoredMessage{Subject: "inst.acme.failed-events", Sequence: 42, Time: at, Value: wire}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{Token: "d", Incarnation: 12}}, nil
		},
	}
	item, prepared := engine.prepare(ctx, row, model.ReplayItem{}, false)
	require.Nil(t, prepared)
	require.Equal(t, model.ReplayNotReplayable, item.Status)
	require.Equal(t, "SOURCE_ID_UNAVAILABLE", item.DetailCode)

	presence := event
	presence.EventType, presence.Payload = eventtype.StateChange, &resolvedevent.ResolvedStateChangePayload{}
	tracked := wire
	payload, err = resolvedevent.MarshalResolvedEvent(&presence)
	require.NoError(t, err)
	wire, err = proto.Marshal(&resolvedevent.PFailedEvent{Service: row.SourceArea,
		Reason: resolvedevent.FailureReason(row.Reason), Payload: payload, Provenance: p})
	require.NoError(t, err)
	for _, preview := range []bool{true, false} {
		item, prepared = engine.prepare(ctx, row, model.ReplayItem{}, preview)
		require.Nil(t, prepared)
		require.Equal(t, model.ReplayNotReplayable, item.Status)
		require.Equal(t, resolvedevent.ReplayPresenceRefused, item.DetailCode)
	}
	wire = tracked

	// Dry-run may read a recorded cutoff, but must not establish one for a
	// newly observed stream generation. Activation belongs to the worker.
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayCutoff{}))
	event.RecoverySource = "inbound-events:1:2:0"
	payload, err = resolvedevent.MarshalResolvedEvent(&event)
	require.NoError(t, err)
	wire, err = proto.Marshal(&resolvedevent.PFailedEvent{Service: row.SourceArea,
		Reason: resolvedevent.FailureReason(row.Reason), Payload: payload, Provenance: p})
	require.NoError(t, err)
	engine.SourceHeads = func(context.Context) ([]messaging.ReplaySourceHead, error) {
		return []messaging.ReplaySourceHead{{Route: "inbound-events", Generation: 1, LastSequence: 2}}, nil
	}
	item, prepared = engine.prepare(ctx, row, model.ReplayItem{}, true)
	require.Nil(t, prepared)
	require.Equal(t, model.ReplayNotReplayable, item.Status)
	require.Equal(t, "SOURCE_COVERAGE_UNVERIFIED", item.DetailCode)
	cutoffs, err := api.ReplayCutoffs(ctx)
	require.NoError(t, err)
	require.Empty(t, cutoffs)
}

func TestLiveReplayKeysPreserveUncoveredDeliveries(t *testing.T) {
	for _, useAltID := range []bool{false, true} {
		t.Run(strconv.FormatBool(useAltID), func(t *testing.T) {
			testLiveReplayKeysPreserveUncoveredDeliveries(t, useAltID)
		})
	}
}

func testLiveReplayKeysPreserveUncoveredDeliveries(t *testing.T, useAltID bool) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayCutoff{}, &model.ReplayReceipt{}))
	ctx := core.WithTenant(context.Background(), "acme")
	event := batchEvent(1, useAltID, batchT0)
	_, err := worker.PersistEvent(ctx, event)
	require.NoError(t, err)

	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	event.DeviceIncarnation, event.SenderPrincipalKind, event.RecoverySource = 7, &direct, "inbound-events:1:2:0"
	worker.replayEnabled = true
	worker.incarnationFloor = 7
	_, err = worker.PersistEvent(ctx, event)
	require.NoError(t, err)
	require.EqualValues(t, 1, tenantEvents(t, db, "acme"), "a mixed-version redelivery must keep its event key")

	require.NoError(t, api.RecordReplayCutoff(ctx, model.ReplayCutoff{
		Route: "inbound-events", Generation: 1, LastSequence: 2,
	}))
	resend := batchEvent(1, useAltID, batchT0)
	if useAltID {
		resend = batchEvent(2, true, batchT0)
		resend.AltId, resend.OccurredTime, resend.SourceDeviceToken = event.AltId, event.OccurredTime, event.SourceDeviceToken
	}
	resend.DeviceIncarnation, resend.SenderPrincipalKind, resend.RecoverySource = 7, &direct, "inbound-events:1:3:0"
	_, err = worker.PersistEvent(ctx, resend)
	require.NoError(t, err)
	require.EqualValues(t, 1, tenantEvents(t, db, "acme"), "a same-device resend keeps its deduplication across activation")

	event.DeviceIncarnation, event.RecoverySource = 8, "inbound-events:1:4:0"
	_, err = worker.PersistEvent(ctx, event)
	require.NoError(t, err)
	if useAltID {
		require.EqualValues(t, 1, tenantEvents(t, db, "acme"), "alternate IDs share the live device key")
	} else {
		require.EqualValues(t, 2, tenantEvents(t, db, "acme"), "a certified successor uses its own content-derived key")
	}
}

func TestReplayEventIdentityIncludesDeviceIncarnation(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	worker.replayEnabled = true
	require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}))
	ctx := core.WithTenant(context.Background(), "acme")
	event := batchEvent(1, false, batchT0)
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	event.DeviceIncarnation, event.SenderPrincipalKind, event.RecoverySource = 4, &direct, "inbound-events:1:2:0"
	predecessor, err := worker.baseEvent(ctx, event)
	require.NoError(t, err)
	_, err = worker.PersistEvent(ctx, event)
	require.NoError(t, err)
	event.DeviceIncarnation, event.RecoverySource = 8, "inbound-events:1:3:0"
	successor, err := worker.baseEvent(ctx, event)
	require.NoError(t, err)
	require.NotEqual(t, predecessor.EventId, successor.EventId)
	_, err = worker.PersistEvent(ctx, event)
	require.NoError(t, err)
	require.EqualValues(t, 2, tenantEvents(t, db, "acme"))
	var stored []uint64
	require.NoError(t, db.WithContext(ctx).Model(&model.Event{}).Order("device_incarnation").Pluck("device_incarnation", &stored).Error)
	require.Equal(t, []uint64{4, 8}, stored)
}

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
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayItem{}, &model.ReplayReceipt{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}, &model.Event{}))
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC().Truncate(time.Microsecond)
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PERSISTENCE}
	p.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "d", "acme", "d", 12)
	row := model.FailedEventRecord{OccurredTime: at, RecordSeq: 42, SourceArea: "event-management",
		Reason: int32(resolvedevent.FailureReason_ApiCallFailed), PayloadRetained: true}
	indexProvenance(&row, p, "acme")
	_, err := api.InsertFailedEventRecord(ctx, &row)
	require.NoError(t, err)
	require.NoError(t, api.DebitReplayAdmission(ctx), "seed an existing tenant budget before installing the write spies")
	// The one write a dry run makes is to its own durable allowance on the tenant's budget row.
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:no_replay_writes", func(db *gorm.DB) {
		if db.Statement.Table == "replay_budgets" {
			return
		}
		t.Errorf("dry-run attempted create on %s", db.Statement.Table)
		_ = db.AddError(errors.New("dry-run write"))
	}))
	require.NoError(t, api.RDB.Database.Callback().Update().Before("gorm:update").Register("test:no_replay_writes", func(db *gorm.DB) {
		if db.Statement.Table == "replay_budgets" {
			return
		}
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
	worker.replayEnabled = true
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
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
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

func TestReplayClaimIsAuditedAsWorkerForTheJob(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
	ctx := core.WithTenant(context.Background(), "acme")
	id, err := api.SubmitReplay(ctx, model.ReplayJob{RequestID: "request", Actor: "submitter"}, []model.ReplayItem{
		{FailureID: "failure", Status: model.ReplayPending},
	})
	require.NoError(t, err)
	item, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.NotNil(t, item)
	var audit rdb.AuditEvent
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).
		Where("tenant_id = ? AND table_name = ? AND operation = ?", "acme", "replay_items", "update").
		Take(&audit).Error)
	require.Equal(t, "failed-event-replay:"+id, audit.Actor)
}

func TestReplayOutcomeKeepsCommittedEventIdentity(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	worker.replayEnabled = true
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}, &model.ReplayReceipt{}))
	ctx := core.WithTenant(context.Background(), "acme")
	id, err := api.SubmitReplay(ctx, model.ReplayJob{RequestID: "request", Actor: "submitter"}, []model.ReplayItem{
		{FailureID: "failure", Status: model.ReplayPending},
	})
	require.NoError(t, err)
	item, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.NotNil(t, item)
	event := batchEvent(1, false, batchT0)
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	event.DeviceIncarnation, event.SenderPrincipalKind, event.RecoverySource = 7, &direct, "inbound-events:1:2:0"
	archivedAt := time.Now().UTC()
	failure := model.FailedEventRecord{TenantScoped: rdb.TenantScoped{TenantId: "acme"}, RecordSeq: 42, OccurredTime: archivedAt}
	engine := FailedReplay{
		API: api, Instance: "inst", Ceiling: fixedReplayCeiling(1, 10, 10),
		DeviceLock: func(ctx context.Context, key string, run func(context.Context) error) error {
			require.Equal(t, messaging.ReplayDeviceLock("acme", event.SourceDeviceToken), key)
			return run(ctx)
		},
		Read: func(context.Context, uint64) (messaging.StoredMessage, error) {
			return messaging.StoredMessage{Subject: "inst.acme.failed-events", Sequence: 42, Time: archivedAt}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{
				Token: event.SourceDeviceToken, Incarnation: event.DeviceIncarnation,
			}}, nil
		},
	}
	require.NoError(t, engine.commitItem(ctx, "acme", *item, &event, &failure))
	base, err := worker.baseEvent(ctx, event)
	require.NoError(t, err)
	var recorded struct {
		Status            string
		DeviceIncarnation uint64
		EventID           []byte
		EventOccurredTime time.Time
	}
	require.NoError(t, db.WithContext(ctx).Raw(
		"SELECT status, device_incarnation, event_id, event_occurred_time FROM replay_items WHERE tenant_id = ? AND job_id = ?",
		"acme", id).Scan(&recorded).Error)
	require.Equal(t, model.ReplayReplayed, recorded.Status)
	require.EqualValues(t, 7, recorded.DeviceIncarnation)
	require.Equal(t, base.EventId, recorded.EventID)
	require.True(t, base.OccurredTime.Equal(recorded.EventOccurredTime))
}

// Dry runs draw on one durable allowance per tenant, so adding replicas, or a rollout's surge
// pods, does not multiply it.
func TestReplayPreviewAdmissionAcrossReplicas(t *testing.T) {
	api := newFailedStore(t).Api
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayBudget{}))
	ctx := core.WithTenant(context.Background(), "acme")
	admitted := 0
	for range 3 {
		replay := FailedReplay{API: model.NewApi(api.RDB)}
		for range 10 {
			_, _, err := replay.Submit(ctx, ReplaySelection{Limit: 1}, model.ReplayJob{}, true)
			if err == nil {
				admitted++
				continue
			}
			require.ErrorIs(t, err, model.ErrReplayAdmissionLimited)
		}
	}
	require.Equal(t, 10, admitted, "three replicas share the tenant's burst of ten")
}

func TestReplayAdmissionLimitsEmptyJobsAndPreviews(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dryRun bool
	}{{"preview", true}, {"live", false}} {
		t.Run(tc.name, func(t *testing.T) {
			api := newFailedStore(t).Api
			require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
			replay := FailedReplay{API: api}
			ctx := core.WithTenant(context.Background(), "acme")
			source := "device-management"
			sel := ReplaySelection{SourceArea: &source, Limit: model.MaxReplayItems}
			refused := 0
			for i := range 20 {
				_, _, err := replay.Submit(ctx, sel, model.ReplayJob{
					Actor: "operator", RequestID: strconv.Itoa(i),
				}, tc.dryRun)
				if err != nil {
					require.ErrorIs(t, err, model.ErrReplayAdmissionLimited)
					refused++
				}
			}
			require.Positive(t, refused)
			require.Less(t, refused, 20, "at least one request used the available budget")
			var jobs int64
			require.NoError(t, api.RDB.DB(ctx).Model(&model.ReplayJob{}).Count(&jobs).Error)
			if tc.dryRun {
				require.Zero(t, jobs, "previews never create replay jobs")
			} else {
				require.EqualValues(t, 20-refused, jobs, "every admitted request has an idempotency record")
			}
			var budgets int64
			require.NoError(t, api.RDB.DB(ctx).Model(&model.ReplayBudget{}).Count(&budgets).Error)
			require.EqualValues(t, 1, budgets, "previews and submissions each keep a durable allowance on the tenant's row")
			var dryRun model.ReplayBudget
			require.NoError(t, api.RDB.DB(ctx).Take(&dryRun).Error)
			if tc.dryRun {
				require.False(t, dryRun.DryRun.At.IsZero())
				require.True(t, dryRun.Admission.At.IsZero(), "a preview never spends the submission allowance")
			} else {
				require.True(t, dryRun.DryRun.At.IsZero(), "a submission never spends the preview allowance")
			}
		})
	}
}

func TestLiveWritesSkipReplayReceiptsWhenOff(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(*EventPersistenceWorker, context.Context, resolvedevent.ResolvedEvent) error
	}{
		{"single", func(worker *EventPersistenceWorker, ctx context.Context, event resolvedevent.ResolvedEvent) error {
			_, err := worker.PersistEvent(ctx, event)
			return err
		}},
		{"grouped", func(worker *EventPersistenceWorker, ctx context.Context, event resolvedevent.ResolvedEvent) error {
			return worker.Api.PersistInTx(ctx, func(tx *gorm.DB) error {
				_, err := worker.writeGrouped(tx, []pendingEvent{{ctx: ctx, event: &event}})
				return err
			})
		}},
		{"each", func(worker *EventPersistenceWorker, ctx context.Context, event resolvedevent.ResolvedEvent) error {
			return worker.Api.PersistInTx(ctx, func(tx *gorm.DB) error {
				_, err := worker.writeEach(tx, []pendingEvent{{ctx: ctx, event: &event}})
				return err
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := make(map[string]int64)
			for _, input := range []struct{ name, recoverySource string }{
				{"unstamped", ""},
				{"stamped", "inbound-events:1:2:0"},
			} {
				t.Run(input.name, func(t *testing.T) {
					// Use a fresh worker and database for both writes so first-use SQL
					// and duplicate detection cannot skew the comparison.
					worker, db, statements := newFencedPersistenceWorker(t)
					require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}))
					ctx := core.WithTenant(t.Context(), "acme")
					event := batchEvent(1, false, batchT0)
					direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
					event.DeviceIncarnation = 7
					event.SenderPrincipalKind = &direct
					event.RecoverySource = input.recoverySource

					statements.Arm(true)
					require.NoError(t, tc.write(worker, ctx, event))
					counts[input.name], _ = statements.Counts()
					statements.Arm(false)

					var incarnations []uint64
					require.NoError(t, db.WithContext(ctx).Model(&model.Event{}).Where("device_token = ?", event.SourceDeviceToken).
						Pluck("device_incarnation", &incarnations).Error)
					require.Equal(t, []uint64{0}, incarnations, "the live event must persist with its legacy identity")
					var receipts int64
					require.NoError(t, sysDB(db).Model(&model.ReplayReceipt{}).Count(&receipts).Error)
					require.Zero(t, receipts, "live writes must not insert replay receipts while replay is off")
				})
			}
			require.Equal(t, counts["unstamped"], counts["stamped"], "the stamp must not add a statement to the write transaction")
		})
	}
}
