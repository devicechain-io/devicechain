// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

var (
	ErrFleetEvidenceNotReady    = errors.New("EVIDENCE_NOT_READY")
	ErrFleetEvidencePurged      = errors.New("EVIDENCE_PURGED")
	ErrFleetEvidenceUnavailable = errors.New("EVIDENCE_UNAVAILABLE")
	ErrFleetEvidenceTooLarge    = errors.New("EVIDENCE_TOO_LARGE")
)

// WriteFleetEvidenceBody captures one tenant's operation into a staging writer.
// The caller owns authorization, lifecycle checks, and private staging. Discard
// any staged bytes on error, including a failure to commit the read transaction.
func (api *Api) WriteFleetEvidenceBody(ctx context.Context, token, issuerID string, dst io.Writer) (bulkevidence.BodySummary, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return bulkevidence.BodySummary{}, ErrFleetEvidenceUnavailable
	}
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() != "postgres" {
		return bulkevidence.BodySummary{}, ErrFleetEvidenceUnavailable
	}
	tx := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if tx.Error != nil {
		return bulkevidence.BodySummary{}, tx.Error
	}
	defer tx.Rollback()

	// Every read below goes through the model, so the tenant-scope callback injects
	// the tenant predicate; tenant is additionally carried into the header and
	// manifest. transaction_timestamp() is the snapshot's start, fixed for the whole
	// REPEATABLE READ transaction, so reading it separately names the same instant.
	var capturedAt time.Time
	if err := tx.Raw(`SELECT transaction_timestamp()`).Scan(&capturedAt).Error; err != nil {
		return bulkevidence.BodySummary{}, err
	}
	var operation FleetOperation
	if err := tx.Model(&FleetOperation{}).Where("token = ?", token).Take(&operation).Error; err != nil {
		return bulkevidence.BodySummary{}, err
	}
	if err := checkFleetHandoffRead(ctx, &operation); err != nil {
		return bulkevidence.BodySummary{}, err
	}
	snapshot := fleetEvidenceSnapshot{tx: tx, tenant: tenant, operation: operation}
	summary, err := snapshot.write(dst, issuerID, capturedAt)
	if err != nil {
		switch {
		case errors.Is(err, bulkevidence.ErrLimit):
			err = ErrFleetEvidenceTooLarge
		case errors.Is(err, bulkevidence.ErrSchema), errors.Is(err, bulkevidence.ErrIntegrity):
			err = fmt.Errorf("%w: %w", ErrFleetEvidenceUnavailable, err)
		}
		return bulkevidence.BodySummary{}, err
	}
	if err := tx.Commit().Error; err != nil {
		return bulkevidence.BodySummary{}, err
	}
	return summary, nil
}

const (
	fleetEvidencePage         = 256
	fleetEvidenceContractPage = 32
)

type fleetEvidenceSnapshot struct {
	tx        *gorm.DB
	tenant    string
	operation FleetOperation
}

// FleetEvidenceStatus checks the operation header for the advisory export lookup.
// The export still checks the complete evidence view in its snapshot transaction.
func (api *Api) FleetEvidenceStatus(ctx context.Context, token string) (string, error) {
	op, err := api.FleetOperationByToken(ctx, token)
	if err != nil || op == nil {
		return "", err
	}
	return op.Evidence, fleetEvidenceEligibility(*op, time.Now())
}

// FleetEvidenceExtraAuthorities names what a firmware change's evidence asks of the caller's live
// standing beyond the export's own two: it names the artifact the change installs.
func (api *Api) FleetEvidenceExtraAuthorities(ctx context.Context, token string) ([]string, error) {
	op, err := api.FleetOperationByToken(ctx, token)
	if err != nil || op == nil {
		return nil, err
	}
	if op.Kind == FleetKindOTAAssign {
		return []string{string(auth.ArtifactRead)}, nil
	}
	return nil, nil
}

func fleetEvidenceEligibility(op FleetOperation, capturedAt time.Time) error {
	if op.Kind == FleetKindCommandsSend {
		return ErrFleetEvidenceUnavailable // the signed body has no form for this kind yet
	}
	if op.LinesPurgedAt.Valid || op.PurgedLineCount != 0 || op.PauseReason == fleetRetentionExpired {
		return ErrFleetEvidencePurged
	}
	switch op.Dispatch {
	case FleetDispatchDispatched, FleetDispatchAborted:
	case FleetDispatchPlanning, FleetDispatchReady, FleetDispatchRunning, FleetDispatchPaused, "DRAFT":
		return ErrFleetEvidenceNotReady
	default:
		return ErrFleetEvidenceUnavailable
	}
	switch op.Evidence {
	case FleetEvidenceOpen:
		if !capturedAt.Before(op.CreatedAt.Add(fleetOpenRetention)) {
			return ErrFleetEvidencePurged
		}
	case fleetEvidenceClosedText:
		if !op.ClosedAt.Valid {
			return ErrFleetEvidenceUnavailable
		}
		if !capturedAt.Before(op.ClosedAt.Time.Add(fleetClosedRetention)) {
			return ErrFleetEvidencePurged
		}
	default:
		return ErrFleetEvidenceUnavailable
	}
	if !fleetUsesDeviceReports(&op) && !fleetOTAExplicit(&op) {
		return ErrFleetEvidenceUnavailable
	}
	if op.TargetCount > bulkevidence.MaxTargets {
		return bulkevidence.ErrLimit
	}
	if op.Dispatch == FleetDispatchAborted && op.PlanDigest == "" {
		// A planning operation can be aborted before it acquires a contract or lines.
		return ErrFleetEvidenceNotReady
	}
	return nil
}

func (s fleetEvidenceSnapshot) write(dst io.Writer, issuerID string, capturedAt time.Time) (bulkevidence.BodySummary, error) {
	op := s.operation
	if err := fleetEvidenceEligibility(op, capturedAt); err != nil {
		return bulkevidence.BodySummary{}, err
	}
	intent := json.RawMessage(op.Intent)
	if !fleetOTAExplicit(&op) {
		config, err := fleetIntentFrom(op.Intent)
		if err != nil {
			return bulkevidence.BodySummary{}, ErrFleetEvidenceUnavailable
		}
		intent, err = ledger.Canonical(bulkevidence.Intent{
			Key: config.Key, ValueType: fleetEvidenceOptionalString(config.ValueType), Value: config.Value,
			Unset: config.Unset, Reverse: config.Reverse, OverrideAll: config.OverrideAll,
		})
		if err != nil {
			return bulkevidence.BodySummary{}, ErrFleetEvidenceUnavailable
		}
	}
	header := bulkevidence.Header{
		Type: "header", IssuerID: issuerID, TenantID: s.tenant, ChangeToken: op.Token,
		CapturedAt: fleetEvidenceTimestamp(capturedAt), Name: op.Name, Kind: op.Kind,
		Intent:        intent,
		RequestDigest: op.RequestDigest, PlanDigest: op.PlanDigest,
		ContractVersion: int64(op.ContractVersion), ContractDigest: op.ContractDigest,
		DriverProtocol: int64(op.DriverProtocol), TargetKind: op.TargetKind, TargetCount: int64(op.TargetCount),
		ConfiguredLimits: fleetEvidenceLimits(op.MaxPostsPerSecond, op.FailureThreshold, op.AmbiguityThreshold, op.SettleDeadlineS),
		EffectiveLimits:  fleetEvidenceLimits(op.EffPostsPerSecond, op.EffFailureThreshold, op.EffAmbiguityThreshold, op.SettleDeadlineS),
		DispatchState:    op.Dispatch, EvidenceState: op.Evidence, Unsettled: op.Evidence == FleetEvidenceOpen,
		ExecutionEpoch: op.ExecutionEpoch, Initiator: op.Initiator, Grantee: fleetEvidenceOptionalString(op.Grantee),
		BrokerFailClosed: op.BrokerFailClosed, CreatedAt: fleetEvidenceTimestamp(op.CreatedAt),
		StartedAt: fleetEvidenceNullTime(op.StartedAt), GrantBoundAt: fleetEvidenceNullTime(op.GrantBoundAt),
		DispatchedAt: fleetEvidenceNullTime(op.DispatchedAt), ClosedAt: fleetEvidenceNullTime(op.ClosedAt),
		ExpiresAt: fleetEvidenceNullTime(op.ExpiresAt),
	}
	return bulkevidence.WriteBody(dst, header, func(yield func(any) error) error {
		if err := s.contracts(yield); err != nil {
			return err
		}
		// Index journal IDs before emitting targets, which can refer forward to
		// their resolution. Stream the event contents in a second pass.
		refs, err := s.journalRefs()
		if err != nil {
			return err
		}
		lines, err := s.targets(refs, yield)
		if err != nil {
			return err
		}
		return s.events(refs, lines, yield)
	})
}

func (s fleetEvidenceSnapshot) contracts(yield func(any) error) error {
	after := int64(math.MinInt64)
	for {
		var page []struct {
			FleetOperationContract
			Oversized bool
		}
		if err := s.tx.Model(&FleetOperationContract{}).Select(`version, digest, approval_kind, policy_version, proposed_by,
			approved_by, authorities, approved_at, activated_at, expires_at, step_up_at,
			CASE WHEN octet_length(body) <= ? THEN body ELSE '' END AS body,
			octet_length(body) > ? AS oversized`, bulkevidence.MaxRecordSize, bulkevidence.MaxRecordSize).
			Where("operation_id = ? AND version > CAST(? AS BIGINT)", s.operation.ID, after).
			Order("version").Limit(fleetEvidenceContractPage).Scan(&page).Error; err != nil {
			return err
		}
		for _, row := range page {
			after = int64(row.Version)
			if row.Oversized {
				return bulkevidence.ErrLimit
			}
			projected, err := projectFleetEvidenceContract(row.FleetOperationContract)
			if err != nil {
				return err
			}
			if err := yield(projected); err != nil {
				return err
			}
		}
		if len(page) < fleetEvidenceContractPage {
			return nil
		}
	}
}

func projectFleetEvidenceContract(row FleetOperationContract) (bulkevidence.Contract, error) {
	if row.Body == "" {
		return bulkevidence.Contract{}, ErrFleetEvidencePurged
	}
	var body bulkevidence.ContractBody
	if err := json.Unmarshal([]byte(row.Body), &body); err != nil {
		return bulkevidence.Contract{}, ErrFleetEvidenceUnavailable
	}
	canonical, err := ledger.Canonical(body)
	if err != nil || !bytes.Equal(canonical, []byte(row.Body)) {
		return bulkevidence.Contract{}, ErrFleetEvidenceUnavailable
	}
	return bulkevidence.Contract{
		Type: "contract", Version: int64(row.Version), Digest: row.Digest, Body: body,
		ApprovalKind: row.ApprovalKind, PolicyVersion: int64(row.PolicyVersion),
		ProposedBy: row.ProposedBy, ApprovedBy: fleetEvidenceNull(row.ApprovedBy.Valid, row.ApprovedBy.String),
		Authorities: strings.Fields(row.Authorities.String),
		ApprovedAt:  fleetEvidenceNullTime(row.ApprovedAt), ActivatedAt: fleetEvidenceNullTime(row.ActivatedAt),
		ExpiresAt: fleetEvidenceNullTime(row.ExpiresAt), StepUpAt: fleetEvidenceNullTime(row.StepUpAt),
	}, nil
}

func (s fleetEvidenceSnapshot) journalRefs() (map[int64]int64, error) {
	refs := make(map[int64]int64)
	after := int64(math.MinInt64)
	for {
		var ids []int64
		if err := s.tx.Model(&FleetOperationEvent{}).Where("operation_id = ? AND id > ?", s.operation.ID, after).
			Order("id").Limit(fleetEvidencePage).Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
		if len(refs)+len(ids) > bulkevidence.MaxEvents {
			return nil, bulkevidence.ErrLimit
		}
		for _, id := range ids {
			after = id
			refs[id] = int64(len(refs)) + 1
		}
		if len(ids) < fleetEvidencePage {
			return refs, nil
		}
	}
}

func (s fleetEvidenceSnapshot) events(refs map[int64]int64, lines map[int64]fleetEvidenceLine, yield func(any) error) error {
	after := int64(math.MinInt64)
	count := 0
	for {
		var page []FleetOperationEvent
		if err := s.tx.Model(&FleetOperationEvent{}).Select(`id, line_id, epoch, at, kind, reason, actor, from_grantee,
			to_grantee, contract_version, revision, status, ref_event_id`).
			Where("operation_id = ? AND id > ?", s.operation.ID, after).
			Order("id").Limit(fleetEvidencePage).Find(&page).Error; err != nil {
			return err
		}
		for _, row := range page {
			after = int64(row.ID)
			count++
			if refs[after] != int64(count) {
				return ErrFleetEvidenceUnavailable
			}
			event, err := projectFleetEvidenceEvent(row, int64(count), refs, lines)
			if err != nil {
				return err
			}
			if err := yield(event); err != nil {
				return err
			}
		}
		if len(page) < fleetEvidencePage {
			break
		}
	}
	if count != len(refs) {
		return ErrFleetEvidenceUnavailable
	}
	return nil
}

type fleetEvidenceLine struct {
	ordinal  int64
	redacted bool
}

func (s fleetEvidenceSnapshot) targets(refs map[int64]int64, yield func(any) error) (map[int64]fleetEvidenceLine, error) {
	lines := make(map[int64]fleetEvidenceLine)
	after := int64(math.MinInt64)
	isOTA := fleetOTAExplicit(&s.operation)
	columns := `id, ordinal, target_key, target_id, refused_at_plan, posting,
		settlement, code, attempts, last_error_code, posted_revision, posted_at, settle_by, settled_at,
		evidence_basis, evidence_revision, evidence_flag, override_changed,
		resolution_id, resolved_by, resolved_at, redacted_at`
	if isOTA {
		columns += ", detail, ota_assignment_token, ota_attempt_token"
	}
	var hasEvidence bool
	for {
		var page []FleetOperationLine
		if err := s.tx.Model(&FleetOperationLine{}).Select(columns).
			Where("operation_id = ? AND ordinal > CAST(? AS BIGINT)", s.operation.ID, after).
			Order("ordinal").Limit(fleetEvidencePage).Find(&page).Error; err != nil {
			return nil, err
		}
		live, err := s.liveTargets(page)
		if err != nil {
			return nil, err
		}
		for _, row := range page {
			after = int64(row.Ordinal)
			if after != int64(len(lines))+1 || after > int64(s.operation.TargetCount) {
				return nil, ErrFleetEvidencePurged
			}
			// A slot is redacted once erasure stamped it, or while its historical
			// device has disappeared ahead of the erasure repair.
			redacted := row.RedactedAt.Valid || (row.TargetId.Valid && !live[row.TargetId.Int64])
			line := fleetEvidenceLine{ordinal: after, redacted: redacted}
			projected, err := projectFleetEvidenceTarget(row, line, refs)
			if err != nil {
				return nil, err
			}
			if isOTA {
				if redacted {
					projected.EvidenceRevision = nil
				} else {
					projected.OTAAssignmentToken = fleetEvidenceNull(row.OTAAssignmentToken.Valid, row.OTAAssignmentToken.String)
					projected.OTAAttemptToken = fleetEvidenceNull(row.OTAAttemptToken.Valid, row.OTAAttemptToken.String)
					projected.OTAReason = fleetEvidenceOptionalString(row.Detail)
				}
			}
			hasEvidence = hasEvidence || row.Posting == FleetPostingPosted || (isOTA && row.Posting == fleetOTAPending)
			lines[int64(row.ID)] = line
			if err := yield(projected); err != nil {
				return nil, err
			}
		}
		if len(page) < fleetEvidencePage {
			break
		}
	}
	if len(lines) != int(s.operation.TargetCount) {
		return nil, ErrFleetEvidencePurged
	}
	if s.operation.Dispatch == FleetDispatchAborted && s.operation.PostedLineCount == 0 && !hasEvidence {
		return nil, ErrFleetEvidencePurged
	}
	return lines, nil
}

// liveTargets reports which of a page's target devices still exist (not
// soft-deleted) in the same snapshot, read through the device model so the
// tenant predicate is injected.
func (s fleetEvidenceSnapshot) liveTargets(page []FleetOperationLine) (map[int64]bool, error) {
	ids := make([]int64, 0, len(page))
	for _, row := range page {
		if row.TargetId.Valid {
			ids = append(ids, row.TargetId.Int64)
		}
	}
	live := make(map[int64]bool, len(ids))
	if len(ids) == 0 {
		return live, nil
	}
	var found []int64
	if err := s.tx.Model(&Device{}).Where("id IN ?", ids).Pluck("id", &found).Error; err != nil {
		return nil, err
	}
	for _, id := range found {
		live[id] = true
	}
	return live, nil
}

func projectFleetEvidenceTarget(row FleetOperationLine, line fleetEvidenceLine, refs map[int64]int64) (bulkevidence.Target, error) {
	resolution, err := fleetEvidenceRef(row.ResolutionId, refs)
	if err != nil {
		return bulkevidence.Target{}, err
	}
	if row.EvidenceFlag != "" && row.EvidenceFlag != "EVIDENCE_CONTRADICTS_VERDICT" {
		return bulkevidence.Target{}, ErrFleetEvidenceUnavailable
	}
	token := fleetEvidenceOptionalString(row.TargetKey)
	if line.redacted {
		token = nil
	}
	return bulkevidence.Target{
		Type: "target", Ordinal: line.ordinal, TargetToken: token, RefusedAtPlan: row.RefusedAtPlan, Redacted: line.redacted,
		Posting: row.Posting, Settlement: fleetEvidenceNull(row.Settlement.Valid, row.Settlement.String),
		ReasonCode: fleetEvidenceOptionalString(row.Code), Attempts: int64(row.Attempts),
		LastErrorCode: fleetEvidenceOptionalString(row.LastErrorCode), PostedRevision: fleetEvidenceNull(row.PostedRevision.Valid, row.PostedRevision.Int64),
		PostedAt: fleetEvidenceNull(row.Posting == "POSTED" && row.PostedAt.Valid, fleetEvidenceTimestamp(row.PostedAt.Time)), SettleBy: fleetEvidenceNullTime(row.SettleBy), SettledAt: fleetEvidenceNullTime(row.SettledAt),
		EvidenceBasis:    fleetEvidenceNull(row.EvidenceBasis.Valid, row.EvidenceBasis.String),
		EvidenceRevision: fleetEvidenceNull(row.EvidenceRevision.Valid, row.EvidenceRevision.Int64),
		Contradiction:    row.EvidenceFlag == "EVIDENCE_CONTRADICTS_VERDICT", OverrideChanged: row.OverrideChanged,
		ResolvedBy: fleetEvidenceNull(row.ResolvedBy.Valid, row.ResolvedBy.String), ResolvedAt: fleetEvidenceNullTime(row.ResolvedAt),
		ResolutionEvent: resolution,
	}, nil
}

func projectFleetEvidenceEvent(row FleetOperationEvent, ref int64, refs map[int64]int64, lines map[int64]fleetEvidenceLine) (bulkevidence.Event, error) {
	refEvent, err := fleetEvidenceRef(row.RefEventId, refs)
	if err != nil {
		return bulkevidence.Event{}, err
	}
	actor := fleetEvidenceNull(row.Actor.Valid, row.Actor.String)
	from := fleetEvidenceNull(row.FromGrantee.Valid, row.FromGrantee.String)
	to := fleetEvidenceNull(row.ToGrantee.Valid, row.ToGrantee.String)
	var ordinal *int64
	if row.LineId.Valid {
		line, ok := lines[row.LineId.Int64]
		if !ok {
			return bulkevidence.Event{}, ErrFleetEvidencePurged
		}
		ordinal = &line.ordinal
		if line.redacted {
			actor, from, to = nil, nil, nil
		}
	}
	return bulkevidence.Event{
		Type: "event", Ref: ref, Kind: row.Kind, At: fleetEvidenceTimestamp(row.At), Actor: actor,
		FromGrantee: from, ToGrantee: to, ReasonCode: fleetEvidenceOptionalString(row.Reason),
		ContractVersion: fleetEvidenceNull(row.ContractVersion.Valid, int64(row.ContractVersion.Int32)),
		Ordinal:         ordinal, Epoch: fleetEvidenceNull(row.Epoch.Valid, row.Epoch.Int64),
		Revision: fleetEvidenceNull(row.Revision.Valid, row.Revision.Int64),
		Status:   fleetEvidenceNull(row.Status.Valid, row.Status.String), RefEvent: refEvent,
	}, nil
}

func fleetEvidenceRef(id sql.NullInt64, refs map[int64]int64) (*int64, error) {
	if !id.Valid {
		return nil, nil
	}
	ref, ok := refs[id.Int64]
	if !ok {
		return nil, ErrFleetEvidenceUnavailable
	}
	return &ref, nil
}

func fleetEvidenceLimits(rate int32, failure, ambiguity sql.NullInt32, deadline int32) bulkevidence.Limits {
	posts := int64(rate)
	return bulkevidence.Limits{
		MaxPostsPerSecond: &posts, SettleDeadlineSeconds: int64(deadline),
		FailureThreshold:   fleetEvidenceNull(failure.Valid, int64(failure.Int32)),
		AmbiguityThreshold: fleetEvidenceNull(ambiguity.Valid, int64(ambiguity.Int32)),
	}
}

func fleetEvidenceTimestamp(t time.Time) bulkevidence.Timestamp {
	return bulkevidence.Timestamp(t.UTC().Format(bulkevidence.TimestampLayout))
}

func fleetEvidenceNullTime(t sql.NullTime) *bulkevidence.Timestamp {
	return fleetEvidenceNull(t.Valid, fleetEvidenceTimestamp(t.Time))
}

func fleetEvidenceOptionalString(s string) *string {
	return fleetEvidenceNull(s != "", s)
}

func fleetEvidenceNull[T any](valid bool, value T) *T {
	if !valid {
		return nil
	}
	return &value
}
