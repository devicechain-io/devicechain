// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

type ReplaySelection struct {
	Criteria   model.FailedEventSearchCriteria
	IDs        []string
	SourceArea *string
	Limit      int
}

type FailedReplay struct {
	API      *model.Api
	Instance string
	// Activation is the number dcctl issued when it switched replay on, after every writer
	// that claimed no receipts had stopped. Source coverage belongs to it.
	Activation  int64
	Read        func(context.Context, uint64) (messaging.StoredMessage, error)
	Resolve     func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error)
	Inactive    func(string) bool
	SourceHeads func(context.Context) ([]messaging.ReplaySourceHead, error)
	DeviceLock  func(context.Context, string, func(context.Context) error) error
	Unavailable error
}

func replayDeviceVerdict(p *resolvedevent.PFailureProvenance, current resolvedevent.ReplayDevice) resolvedevent.ReplayReason {
	_, reason := resolvedevent.ReplayEligible(p, current)
	return reason
}

func replayArchivePosition(row model.FailedEventRecord, subject string, archive messaging.StoredMessage) bool {
	if row.ArchiveTimeNanos != nil && archive.Time.UnixNano() != *row.ArchiveTimeNanos {
		return false
	}
	return archive.Subject == subject && archive.Sequence == uint64(row.RecordSeq) &&
		archive.Time.UnixMicro() == row.OccurredTime.UnixMicro()
}

func (r *FailedReplay) RecordSourceCoverage(ctx context.Context) error {
	heads, err := r.SourceHeads(ctx)
	if err != nil {
		return err
	}
	cutoffs := make([]model.ReplayCutoff, len(heads))
	for i, head := range heads {
		cutoffs[i] = model.ReplayCutoff{Route: head.Route, Generation: head.Generation, LastSequence: head.LastSequence}
	}
	return r.API.ActivateReplay(ctx, r.Activation, cutoffs)
}

func (r *FailedReplay) sourceCovered(ctx context.Context, db *gorm.DB, source string) (bool, error) {
	route, generation, sequence, ok := messaging.ReplaySourcePosition(source)
	if !ok {
		return false, nil
	}
	return model.ReplaySourceCovered(ctx, db, r.Activation, route, generation, sequence)
}

func (r *FailedReplay) Submit(ctx context.Context, selection ReplaySelection, job model.ReplayJob, dryRun bool) (*model.ReplayJob, []model.ReplayItem, error) {
	if r.Unavailable != nil {
		return nil, nil, r.Unavailable
	}
	if !dryRun {
		prior, items, err := r.API.ReplayStatusByRequest(ctx, job.RequestID, job.Selectors)
		if err != nil || prior != nil {
			return prior, items, err
		}
	}
	if dryRun {
		// v1.12 kept Preview locked off and #3540 never shipped. The durable
		// dry-run allowance has no released behavior to migrate.
		if err := r.API.DebitReplayDryRun(ctx); err != nil {
			return nil, nil, err
		}
	} else if err := r.API.DebitReplayAdmission(ctx); err != nil {
		return nil, nil, err
	}
	ids := selection.IDs
	job.Truncated = len(ids) > selection.Limit
	if job.Truncated {
		ids = ids[:selection.Limit]
	}
	rows, err := r.API.SelectReplayFailures(ctx, selection.Criteria, selection.SourceArea, ids, selection.Limit+1)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]model.FailedEventRecord, len(rows))
	for _, row := range rows {
		byID[row.RowID] = row
		if len(selection.IDs) == 0 {
			ids = append(ids, row.RowID)
		}
	}
	if len(ids) > selection.Limit {
		job.Truncated = true
		ids = ids[:selection.Limit]
	}
	items := make([]model.ReplayItem, 0, len(ids))
	previewCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, id := range ids {
		item := model.ReplayItem{FailureID: id, Status: model.ReplayPending}
		row, found := byID[id]
		if !found {
			item.Status, item.DetailCode = model.ReplayNotReplayable, "NOT_FOUND_OR_NOT_SELECTED"
		} else {
			item.OriginalReason = &row.Reason
			if dryRun {
				item, _ = r.prepare(previewCtx, row, item, true)
				if item.Status == model.ReplayPending {
					item.Status = model.ReplayUnavailable
				}
			}
		}
		items = append(items, item)
	}
	if dryRun {
		return &job, items, nil
	}
	id, err := r.API.SubmitReplay(ctx, job, items)
	if err != nil {
		return nil, nil, err
	}
	saved, outcomes, err := r.API.ReplayStatus(ctx, id)
	if err == nil && saved == nil {
		err = errors.New("the replay job is no longer available")
	}
	return saved, outcomes, err
}

func recordedReplayProvenance(row model.FailedEventRecord) *resolvedevent.PFailureProvenance {
	if row.PrincipalKind == nil || row.FailureStage == nil {
		return nil
	}
	p := &resolvedevent.PFailureProvenance{
		PrincipalKind: resolvedevent.PrincipalKind(*row.PrincipalKind), Stage: resolvedevent.FailureStage(*row.FailureStage),
		TenantId: row.TenantId,
	}
	if row.PrincipalId != nil {
		p.PrincipalId = *row.PrincipalId
	}
	if row.TargetDeviceToken != nil {
		p.TargetDeviceToken = *row.TargetDeviceToken
	}
	if row.TargetDeviceIncarnation != nil && *row.TargetDeviceIncarnation > 0 {
		p.TargetDeviceIncarnation = uint64(*row.TargetDeviceIncarnation)
	}
	return p
}

func replayableFailureReason(row model.FailedEventRecord, stage resolvedevent.FailureStage) bool {
	reason := resolvedevent.FailureReason(row.Reason)
	switch row.SourceArea {
	case areaDeviceManagement:
		return (stage == resolvedevent.FailureStage_POST_AUTH_DECODE && reason == resolvedevent.FailureReason_DecodeFailed) ||
			(stage == resolvedevent.FailureStage_POST_AUTH_RESOLVE &&
				(reason == resolvedevent.FailureReason_Invalid || reason == resolvedevent.FailureReason_ApiCallFailed))
	case areaEventManagement:
		return stage == resolvedevent.FailureStage_PERSISTENCE &&
			(reason == resolvedevent.FailureReason_Invalid || reason == resolvedevent.FailureReason_ApiCallFailed)
	default:
		return false
	}
}

func (r *FailedReplay) prepare(ctx context.Context, row model.FailedEventRecord, item model.ReplayItem, preview bool) (model.ReplayItem, *resolvedevent.ResolvedEvent) {
	finish := func(status, detail string) (model.ReplayItem, *resolvedevent.ResolvedEvent) {
		item.Status, item.DetailCode = status, detail
		return item, nil
	}
	if row.OccurredTime.Before(time.Now().Add(-model.MaxFailedEventSummarySpan)) && !row.OccurredTime.IsZero() {
		return finish(model.ReplayNotReplayable, "RECEIPT_WINDOW_EXPIRED")
	}
	p := recordedReplayProvenance(row)
	// Classify the recorded principal before a broker or registry lookup.
	target := resolvedevent.ReplayDevice{Token: p.GetTargetDeviceToken(), Incarnation: p.GetTargetDeviceIncarnation()}
	if reason := replayDeviceVerdict(p, target); reason != resolvedevent.ReplayAllowed {
		return finish(model.ReplayNotReplayable, string(reason))
	}
	if !replayableFailureReason(row, p.Stage) {
		return finish(model.ReplayNotReplayable, "UNSUPPORTED_FAILURE_REASON")
	}
	tenant, _ := core.TenantFromContext(ctx)
	if tenant == "" || tenant != p.TenantId || row.RecordSeq <= 0 {
		return finish(model.ReplayNotReplayable, "ARCHIVE_MISMATCH")
	}

	peerRequest := resolvedevent.ReplayResolveRequest{Tenant: tenant, Provenance: p}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	recovered, err := r.API.HasRecoveredFailure(ctx, row.RowID)
	if err != nil {
		return finish(model.ReplayPending, "STORE_UNAVAILABLE")
	}
	if recovered {
		return finish(model.ReplayDuplicate, "RECOVERY_RECEIPT")
	}
	if !row.PayloadRetained {
		return finish(model.ReplayPayloadGone, "PAYLOAD_NOT_RETAINED")
	}
	archive, err := r.Read(lookupCtx, uint64(row.RecordSeq))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return finish(model.ReplayPayloadGone, "ARCHIVE_EXPIRED")
	}
	if err != nil {
		return finish(model.ReplayPending, "ARCHIVE_UNAVAILABLE")
	}
	subject := messaging.ScopedSubject(r.Instance, tenant, streams.FailedEvents)
	var envelope resolvedevent.PFailedEvent
	if !replayArchivePosition(row, subject, archive) ||
		proto.Unmarshal(archive.Value, &envelope) != nil || envelope.Service != row.SourceArea ||
		int32(envelope.Reason) != row.Reason || len(envelope.Payload) == 0 || !proto.Equal(envelope.Provenance, p) {
		return finish(model.ReplayNotReplayable, "ARCHIVE_MISMATCH")
	}
	peerRequest.Archive = messaging.ReplayArchiveRef{
		Sequence: archive.Sequence, TimeNanos: archive.Time.UnixNano(),
		Digest: sha256.Sum256(archive.Value), Mode: "lookup",
	}
	checked, err := r.Resolve(lookupCtx, peerRequest)
	if err != nil || checked.Unavailable {
		return finish(model.ReplayPending, "DEVICE_LOOKUP_UNAVAILABLE")
	}
	if checked.Detail != "" {
		return finish(model.ReplayNotReplayable, checked.Detail)
	}
	if reason := replayDeviceVerdict(p, checked.Device); reason != resolvedevent.ReplayAllowed {
		return finish(model.ReplayNotReplayable, string(reason))
	}
	if row.SourceArea == areaDeviceManagement {
		peerRequest.Source = archive.Headers[messaging.HeaderReplaySource]
		if _, ok := messaging.ReplaySourceRoute(peerRequest.Source); !ok {
			return finish(model.ReplayNotReplayable, "SOURCE_ID_UNAVAILABLE")
		}
		covered, err := r.sourceCovered(lookupCtx, r.API.RDB.DB(lookupCtx), peerRequest.Source)
		if err != nil {
			return finish(model.ReplayPending, "SOURCE_COVERAGE_UNAVAILABLE")
		}
		if !covered {
			return finish(model.ReplayNotReplayable, "SOURCE_COVERAGE_UNVERIFIED")
		}
		duplicate, err := model.HasReplayReceipt(ctx, r.API.RDB.DB(ctx), target.Incarnation, peerRequest.Source)
		if err != nil {
			return finish(model.ReplayPending, "STORE_UNAVAILABLE")
		}
		if duplicate {
			return finish(model.ReplayDuplicate, "RECOVERY_RECEIPT")
		}
		peerRequest.Archive.Mode = "resolve"
		if preview {
			peerRequest.Archive.Mode = "validate"
		}
		result, err := r.Resolve(lookupCtx, peerRequest)
		switch {
		case err != nil || result.Unavailable:
			return finish(model.ReplayPending, "RESOLVER_UNAVAILABLE")
		case result.NewReason != 0:
			code := int32(result.NewReason)
			item.NewReason = &code
			return finish(model.ReplayStillFailing, "RESOLUTION_FAILED")
		case result.Detail != "":
			return finish(model.ReplayNotReplayable, result.Detail)
		case preview:
			return finish(model.ReplayWouldReplay, "ELIGIBLE")
		}
		envelope.Payload = result.Resolved
	}
	event, err := resolvedevent.UnmarshalResolvedEvent(envelope.Payload)
	if err != nil || event.SourceDeviceToken != target.Token || event.DeviceIncarnation != target.Incarnation {
		return finish(model.ReplayNotReplayable, "ARCHIVE_IDENTITY_MISMATCH")
	}
	if event.EventType == eventtype.StateChange {
		return finish(model.ReplayNotReplayable, resolvedevent.ReplayPresenceRefused)
	}
	// Always bind the event to the verified record and the tenant transaction.
	event.SourceDeviceToken, event.DeviceIncarnation = target.Token, target.Incarnation
	event.SenderPrincipalKind, event.SenderPrincipalId = &p.PrincipalKind, p.PrincipalId
	if row.SourceArea == areaDeviceManagement {
		event.RecoverySource = peerRequest.Source
	} else {
		if _, ok := messaging.ReplaySourceRoute(event.RecoverySource); !ok {
			return finish(model.ReplayNotReplayable, "SOURCE_ID_UNAVAILABLE")
		}
		covered, err := r.sourceCovered(lookupCtx, r.API.RDB.DB(lookupCtx), event.RecoverySource)
		if err != nil {
			return finish(model.ReplayPending, "SOURCE_COVERAGE_UNAVAILABLE")
		}
		if !covered {
			return finish(model.ReplayNotReplayable, "SOURCE_COVERAGE_UNVERIFIED")
		}
		duplicate, err := model.HasReplayReceipt(ctx, r.API.RDB.DB(ctx), target.Incarnation, event.RecoverySource)
		if err != nil {
			return finish(model.ReplayPending, "STORE_UNAVAILABLE")
		}
		if duplicate {
			return finish(model.ReplayDuplicate, "RECOVERY_RECEIPT")
		}
	}
	worker := EventPersistenceWorker{Api: r.API, replayEnabled: true}
	parent, err := worker.baseEvent(ctx, *event)
	if err == nil {
		var rows model.EventRows
		stored := model.ReplayStoredNone
		if err = buildRows(parent, *event, &rows); err == nil {
			stored, err = r.API.ReplayStored(ctx, r.API.RDB.DB(ctx), &parent, &rows)
		}
		if err == nil && preview && stored == model.ReplayStoredAll {
			return finish(model.ReplayDuplicate, "EVENT_ALREADY_STORED")
		}
		if err == nil && preview && stored == model.ReplayStoredPart {
			return finish(model.ReplayNotReplayable, replayPartlyStored)
		}
	}
	if err != nil && preview {
		return finish(model.ReplayPending, "STORE_OR_EVENT_UNAVAILABLE")
	}
	if preview {
		return finish(model.ReplayWouldReplay, "ELIGIBLE")
	}
	return item, event
}

func (r *FailedReplay) Run(ctx context.Context) {
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	var cursor string
	var nextPrune, nextCoverageRefresh time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
		now := time.Now()
		if r.Unavailable == nil && r.SourceHeads != nil && !now.Before(nextCoverageRefresh) {
			// A recreated stream gets its own cutoff. Keep recording coverage
			// independent of requests so preview only reads existing cutoffs.
			refresh, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := r.RecordSourceCoverage(refresh)
			cancel()
			nextCoverageRefresh = now.Add(time.Minute)
			if err != nil {
				log.Warn().Err(err).Msg("Refreshing failed-event replay source coverage")
			}
		}
		if !now.Before(nextPrune) {
			prune, cancel := context.WithTimeout(ctx, 5*time.Second)
			deleted, err := r.API.PruneReplayReceipts(prune, now)
			nextPrune = now.Add(time.Minute)
			if err != nil {
				log.Warn().Err(err).Msg("Pruning failed-event replay receipts")
			} else if jobs, err := r.API.PruneReplayJobs(prune, now); err != nil {
				log.Warn().Err(err).Msg("Pruning finished failed-event replays")
			} else if deleted == model.ReplayReceiptPruneBatch || jobs == model.ReplayJobPruneBatch {
				nextPrune = now
			}
			cancel()
		}
		if r.Unavailable != nil || r.Resolve == nil {
			continue
		}
		tenants, err := r.API.PendingReplayTenants(ctx, cursor)
		if err != nil {
			log.Warn().Err(err).Msg("Scanning failed-event replay jobs")
			continue
		}
		if len(tenants) < model.MaxReplayItems {
			cursor = ""
		} else {
			cursor = tenants[len(tenants)-1]
		}
		// Each failure is logged for its tenant, so the pass has nothing left to report.
		_, _ = core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
			if r.Inactive(tenant) {
				return nil
			}
			err := r.runItem(ctx, tenant)
			if err != nil && !errors.Is(err, rdb.ErrTenantPurged) {
				log.Warn().Err(err).Str("tenant", tenant).Msg("Attempting failed-event replay")
			}
			return err
		})
	}
}

// runItem attempts one of the tenant's items for at most ten seconds, well inside its claim.
func (r *FailedReplay) runItem(ctx context.Context, tenant string) error {
	attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	item, _, err := r.API.ClaimReplayItem(attempt)
	if err != nil || item == nil {
		return err
	}
	claimed := *item
	err = r.attemptItem(model.ReplayWorkerContext(attempt, item.JobID), tenant, item)
	// After a settled item this matches nothing. If it fails, the claim runs out by itself.
	release, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	return errors.Join(err, r.API.ReleaseReplayItem(model.ReplayWorkerContext(release, claimed.JobID), claimed))
}

func (r *FailedReplay) attemptItem(ctx context.Context, tenant string, item *model.ReplayItem) error {
	since := time.Now().Add(-model.MaxFailedEventSummarySpan)
	rows, err := r.API.SelectReplayFailures(ctx, model.FailedEventSearchCriteria{Since: &since}, nil, []string{item.FailureID}, 1)
	if err != nil {
		return err
	}
	var event *resolvedevent.ResolvedEvent
	var failure *model.FailedEventRecord
	if len(rows) == 0 {
		item.Status, item.DetailCode = model.ReplayPayloadGone, "INDEX_EXPIRED"
	} else {
		failure = &rows[0]
		result, prepared := r.prepare(ctx, *failure, *item, false)
		*item, event = result, prepared
	}
	if r.Inactive(tenant) || (event == nil && item.Status == model.ReplayPending) {
		return nil
	}
	return r.commitItem(ctx, tenant, *item, event, failure)
}

var errReplayWait = errors.New("replay item must wait")
var errReplayPartlyStored = errors.New("part of the replayed event is already stored")

const replayPartlyStored = "PARTLY_STORED"

var errReplayIgnored = errors.New("replay event has no stored readings")

func replayReadingCount(event *resolvedevent.ResolvedEvent) int {
	switch payload := event.Payload.(type) {
	case *resolvedevent.ResolvedLocationsPayload:
		return len(payload.Entries)
	case *resolvedevent.ResolvedAlertsPayload:
		return len(payload.Entries)
	case *resolvedevent.ResolvedMeasurementsPayload:
		readings := 0
		for _, sample := range payload.Entries {
			readings += len(sample.Entries)
		}
		return readings
	default:
		return 1
	}
}

func (r *FailedReplay) verifyDeviceForWrite(ctx context.Context, tx *gorm.DB, tenant string, event *resolvedevent.ResolvedEvent, record *model.FailedEventRecord) (string, error) {
	if record == nil || record.TenantId != tenant || r.Read == nil || r.Resolve == nil {
		return "ARCHIVE_MISMATCH", nil
	}
	if record.OccurredTime.Before(time.Now().Add(-model.MaxFailedEventSummarySpan)) {
		return "RECEIPT_WINDOW_EXPIRED", nil
	}
	if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
		return "", err
	}
	archive, err := r.Read(ctx, uint64(record.RecordSeq))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return "ARCHIVE_EXPIRED", nil
	}
	if err != nil {
		return "", err
	}
	if !replayArchivePosition(*record, messaging.ScopedSubject(r.Instance, tenant, streams.FailedEvents), archive) {
		return "ARCHIVE_MISMATCH", nil
	}
	checked, err := r.Resolve(ctx, resolvedevent.ReplayResolveRequest{
		Archive: messaging.ReplayArchiveRef{Sequence: archive.Sequence, TimeNanos: archive.Time.UnixNano(),
			Digest: sha256.Sum256(archive.Value), Mode: "lookup"},
	})
	if err != nil || checked.Unavailable {
		return "", errReplayWait
	}
	if checked.Detail != "" {
		return checked.Detail, nil
	}
	if checked.Device.Token != event.SourceDeviceToken || checked.Device.Incarnation != event.DeviceIncarnation {
		return "INCARNATION_MISMATCH", nil
	}
	return "", nil
}

func (r *FailedReplay) commitItem(ctx context.Context, tenant string, item model.ReplayItem, event *resolvedevent.ResolvedEvent, record *model.FailedEventRecord) error {
	if event == nil {
		return r.API.PersistInTx(ctx, func(tx *gorm.DB) error { return completeReplayClaim(ctx, tx, item) })
	}
	if r.DeviceLock == nil {
		return errors.New("replay device lifecycle fence is unavailable")
	}
	// The registry and event store are separate databases. The broker lock
	// spans the authoritative reread and the event store's transaction.
	work, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return r.DeviceLock(work, messaging.ReplayDeviceLock(tenant, event.SourceDeviceToken), func(locked context.Context) error {
		return r.commitFencedItem(locked, tenant, item, event, record)
	})
}

func (r *FailedReplay) commitFencedItem(ctx context.Context, tenant string, item model.ReplayItem, event *resolvedevent.ResolvedEvent, record *model.FailedEventRecord) error {
	worker := EventPersistenceWorker{Api: r.API, replayEnabled: true}
	var writeErr error
	err := r.API.PersistInTx(ctx, func(tx *gorm.DB) error {
		if event != nil {
			detail, err := r.verifyDeviceForWrite(ctx, tx, tenant, event, record)
			if err != nil {
				return err
			}
			if detail != "" {
				item.Status, item.DetailCode = model.ReplayNotReplayable, detail
				if detail == "ARCHIVE_EXPIRED" {
					item.Status = model.ReplayPayloadGone
				}
				return completeReplayClaim(ctx, tx, item)
			}
			// Asked again here: a pod that started with replay off since the item was
			// prepared may be storing events without receipts.
			covered, err := r.sourceCovered(ctx, tx, event.RecoverySource)
			if err != nil {
				return err
			}
			if !covered {
				item.Status, item.DetailCode = model.ReplayNotReplayable, "SOURCE_COVERAGE_UNVERIFIED"
				return completeReplayClaim(ctx, tx, item)
			}
			// The event write and the claim settlement commit together.
			outcome, err := worker.replayWrite(ctx, tx, *event)
			if err != nil {
				writeErr = err
				return err
			}
			item.Status, item.DetailCode = outcome, "COMMITTED"
			item.DeviceIncarnation = &event.DeviceIncarnation
			if outcome == model.ReplayDuplicate {
				item.DetailCode = "ALREADY_STORED"
			} else {
				parent, err := worker.baseEvent(ctx, *event)
				if err != nil {
					return err
				}
				item.EventID, item.EventOccurredTime = parent.EventId, &parent.OccurredTime
			}
		}
		return completeReplayClaim(ctx, tx, item)
	})
	switch {
	case errors.Is(err, errReplayWait):
		return nil
	case errors.Is(err, errReplayIgnored):
		item.Status, item.DetailCode = model.ReplayNotReplayable, "NO_STORED_READINGS"
	case errors.Is(err, errReplayPartlyStored):
		item.Status, item.DetailCode = model.ReplayNotReplayable, replayPartlyStored
	case writeErr != nil && errors.Is(classifyPersistFailure(writeErr), ErrDeterministic):
		code := int32(resolvedevent.FailureReason_Invalid)
		item.Status, item.NewReason, item.DetailCode = model.ReplayStillFailing, &code, "PERSISTENCE_FAILED"
	case writeErr != nil && ctx.Err() == nil && !errors.Is(writeErr, rdb.ErrTenantPurged) &&
		item.Generation >= messaging.MaxDeliver:
		code := int32(resolvedevent.FailureReason_ApiCallFailed)
		item.Status, item.NewReason, item.DetailCode = model.ReplayStillFailing, &code, "PERSISTENCE_FAILED"
	default:
		// An ambiguous commit or an unavailable store leaves the claim recoverable.
		return err
	}
	return r.API.PersistInTx(ctx, func(tx *gorm.DB) error {
		return completeReplayClaim(ctx, tx, item)
	})
}

func completeReplayClaim(ctx context.Context, tx *gorm.DB, item model.ReplayItem) error {
	won, err := model.SettleReplayItem(ctx, tx, item)
	if err == nil && !won {
		return errReplayWait
	}
	return err
}
