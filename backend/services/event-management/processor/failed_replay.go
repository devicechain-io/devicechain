// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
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
	Read     func(context.Context, uint64) (messaging.StoredMessage, error)
	Resolve  func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error)
	Inactive func(string) bool
	Ceiling  core.TenantCeilingResolver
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

func (r *FailedReplay) Submit(ctx context.Context, selection ReplaySelection, job model.ReplayJob, dryRun bool) (*model.ReplayJob, []model.ReplayItem, error) {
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
	// This request only looks up the device. It runs the same predicate as execution.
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
	if row.SourceArea == areaDeviceManagement {
		peerRequest.Source = archive.Headers[messaging.HeaderReplaySource]
		if _, ok := messaging.ReplaySourceRoute(peerRequest.Source); !ok {
			return finish(model.ReplayNotReplayable, "SOURCE_ID_UNAVAILABLE")
		}
		duplicate, err := model.HasReplayReceipt(ctx, r.API.RDB.DB(ctx), target.Incarnation, peerRequest.Source)
		if err != nil {
			return finish(model.ReplayPending, "STORE_UNAVAILABLE")
		}
		if duplicate {
			return finish(model.ReplayDuplicate, "RECOVERY_RECEIPT")
		}
		if !preview {
			peerRequest.Payload = envelope.Payload
		}
		// The preview uses the same payload identity and type checks but leaves
		// resolution and decoder accounting to execution.
		result, err := r.Resolve(lookupCtx, peerRequestWithValidation(peerRequest, envelope.Payload))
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
	// Always bind the event to the verified record and the tenant transaction.
	event.SourceDeviceToken, event.DeviceIncarnation = target.Token, target.Incarnation
	if row.SourceArea == areaDeviceManagement {
		event.RecoverySource = peerRequest.Source
	}
	worker := EventPersistenceWorker{Api: r.API}
	parent, err := worker.baseEvent(ctx, *event)
	if err == nil {
		var exists bool
		exists, err = r.API.ReplayEventExists(ctx, r.API.RDB.DB(ctx), &parent, event.AltId)
		if exists && err == nil && (preview || event.RecoverySource == "") {
			return finish(model.ReplayDuplicate, "EVENT_ALREADY_STORED")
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

func peerRequestWithValidation(req resolvedevent.ReplayResolveRequest, archive []byte) resolvedevent.ReplayResolveRequest {
	if len(req.Payload) == 0 {
		req.ValidateOnly = true
		req.Payload = archive
	}
	return req
}

func (r *FailedReplay) Run(ctx context.Context) {
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	var cursor string
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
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
		for _, tenant := range tenants {
			if ctx.Err() != nil {
				return
			}
			if r.Inactive(tenant) {
				continue
			}
			attempt, cancel := context.WithTimeout(core.WithTenant(ctx, tenant), 10*time.Second)
			err = r.runItem(attempt, tenant)
			cancel()
			if err != nil && !errors.Is(err, rdb.ErrTenantPurged) {
				log.Warn().Err(err).Str("tenant", tenant).Msg("Attempting failed-event replay")
			}
		}
	}
}

func (r *FailedReplay) runItem(ctx context.Context, tenant string) error {
	item, actor, err := r.API.ClaimReplayItem(ctx)
	if err != nil || item == nil {
		return err
	}
	ctx = rdb.WithAuditActor(ctx, actor)
	since := time.Now().Add(-model.MaxFailedEventSummarySpan)
	rows, err := r.API.SelectReplayFailures(ctx, model.FailedEventSearchCriteria{Since: &since}, nil, []string{item.FailureID}, 1)
	if err != nil {
		return err
	}
	var event *resolvedevent.ResolvedEvent
	if len(rows) == 0 {
		item.Status, item.DetailCode = model.ReplayPayloadGone, "INDEX_EXPIRED"
	} else {
		result, prepared := r.prepare(ctx, rows[0], *item, false)
		*item, event = result, prepared
	}
	if r.Inactive(tenant) || (event == nil && item.Status == model.ReplayPending) {
		return nil
	}
	return r.commitItem(ctx, tenant, *item, event)
}

var errReplayWait = errors.New("replay item must wait")
var errReplayIgnored = errors.New("replay event has no stored readings")
var errReplayOversize = errors.New("replay event exceeds the reading burst")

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

func (r *FailedReplay) commitItem(ctx context.Context, tenant string, item model.ReplayItem, event *resolvedevent.ResolvedEvent) error {
	worker := EventPersistenceWorker{Api: r.API}
	var writeErr error
	err := r.API.PersistInTx(ctx, func(tx *gorm.DB) error {
		if event != nil {
			ceiling := r.Ceiling(tenant)
			if ceiling.Source != core.CeilingResolved && ceiling.Source != core.CeilingStatic {
				return errReplayWait
			}
			charge := replayReadingCount(event)
			if ceiling.RatePerSecond > 0 && charge > ceiling.Burst {
				return errReplayOversize
			}
			allowed, err := model.DebitReplayReadings(ctx, tx, ceiling.RatePerSecond, float64(ceiling.Burst), float64(charge))
			if err != nil {
				return err
			}
			if !allowed {
				return errReplayWait
			}
			outcome, err := worker.replayWrite(ctx, tx, *event)
			if err != nil {
				writeErr = err
				return err
			}
			item.Status, item.DetailCode = outcome, "COMMITTED"
			if outcome == model.ReplayDuplicate {
				item.DetailCode = "ALREADY_STORED"
			}
		}
		return completeReplayClaim(ctx, tx, item)
	})
	switch {
	case errors.Is(err, errReplayWait):
		return nil
	case errors.Is(err, errReplayOversize):
		code := int32(resolvedevent.FailureReason_Invalid)
		item.Status, item.NewReason, item.DetailCode = model.ReplayStillFailing, &code, "READING_BURST_EXCEEDED"
	case errors.Is(err, errReplayIgnored):
		item.Status, item.DetailCode = model.ReplayNotReplayable, "NO_STORED_READINGS"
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
