// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ota"
	"gorm.io/gorm"
)

func fleetOTACanaryLine(db *gorm.DB, operation uint, line *FleetOperationLine) error {
	return db.Where("operation_id = ? AND ordinal = 1", operation).Take(line).Error
}

func fleetOTACanary(db *gorm.DB, op *FleetOperation) (*FleetOperationLine, error) {
	var intent fleetOTAContractIntent
	if err := json.Unmarshal([]byte(op.Intent), &intent); err != nil || !intent.CanaryFirst {
		return nil, err
	}
	var line FleetOperationLine
	if err := fleetOTACanaryLine(db, op.ID, &line); err != nil {
		return nil, err
	}
	if fleetOTACanaryPassed(&line) {
		return nil, nil
	}
	return &line, nil
}

// fleetOTACanaryPassed reports whether the rest may be sent the update: the first line was confirmed
// by the device, or by a person who resolved it.
func fleetOTACanaryPassed(line *FleetOperationLine) bool {
	return line.Settlement.String == string(ledger.SettlementConfirmed) ||
		line.Settlement.String == string(ledger.SettlementResolvedConfirmed)
}

// fleetOTACanaryAmbiguous pauses an operation whose first line is ambiguous.
const fleetOTACanaryAmbiguous = "OTA_CANARY_AMBIGUOUS"

func fleetOTACanaryFailure(line *FleetOperationLine) string {
	switch {
	case line == nil:
		return ""
	case line.RedactedAt.Valid:
		return "OTA_CANARY_ERASED"
	case line.Posting == FleetPostingRefused || line.Posting == string(ledger.PostingSkipped):
		return "OTA_CANARY_REFUSED"
	case line.Settlement.String == string(ledger.SettlementAmbiguous):
		// The first line decides whether the rest go out, and nobody knows what it did: hold the
		// operation for a person, who resolves the line (or aborts) before it can resume.
		return fleetOTACanaryAmbiguous
	case line.Settlement.String == string(ledger.SettlementResolvedFailed):
		// A fixed reason: the line's code may still say why it was ambiguous.
		return "OTA_CANARY_RESOLVED_FAILED"
	case line.Settlement.String == string(ledger.SettlementFailed),
		line.Settlement.String == string(ledger.SettlementSuperseded):
		return "OTA_CANARY_" + line.Code
	}
	return ""
}

func (p FleetOTAPeer) FleetOTAAttemptStatus(ctx context.Context, req ota.FleetHandoff, assignment, attempt string) (*ota.FleetAttemptStatus, error) {
	tenant, err := ctxTenant(ctx)
	if err != nil || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	const query = `query($request:OtaFleetRequest!,$assignment:String!,$attempt:String!){
		status:otaFleetAttemptStatus(request:$request,assignmentToken:$assignment,attemptToken:$attempt){
			state version failureCode failureDetail
		}
	}`
	var out struct{ Status *ota.FleetAttemptStatus }
	err = p.Client.Query(ctx, p.URL, tenant, query, map[string]any{"request": req, "assignment": assignment, "attempt": attempt}, &out)
	return out.Status, err
}

func (api *Api) settleFleetOTA(ctx context.Context, op *FleetOperation) error {
	db := api.RDB.DB(ctx)
	var lines []FleetOperationLine
	if err := db.Where("operation_id = ? AND "+fleetOTAPostedUnresolved+" AND ota_attempt_token IS NOT NULL", op.ID).
		Where("next_attempt_at IS NULL OR next_attempt_at <= ?", fleetTimestamp(db)).
		Order("next_attempt_at NULLS FIRST, id").Limit(FleetDriverWorkers).Find(&lines).Error; err != nil {
		return err
	}
	var failures error
	for _, line := range lines {
		req, err := fleetOTARequest(op, &line)
		var status *ota.FleetAttemptStatus
		if err == nil {
			ask, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
			status, err = api.OTAHandoff.FleetOTAAttemptStatus(ask, req, line.OTAAssignmentToken.String, line.OTAAttemptToken.String)
			cancel()
		}
		unreadable := err == nil && status == nil // an authenticated null answer, not a failed call
		if err != nil {
			status = nil
		}
		if unreadable {
			err = markFleetOTAUnreadable(db, &line)
		}
		failures = errors.Join(failures, err, applyFleetOTAStatus(db, &line, status))
	}
	if op.Dispatch == FleetDispatchDispatched || op.Dispatch == FleetDispatchAborted {
		remaining := db.Model(&FleetOperationLine{}).Select("1").Where("operation_id = ? AND "+fleetOTAUnresolved, op.ID)
		err := fleetOperationAudit(db, op.Kind).Model(&FleetOperation{}).Where("id = ? AND "+fleetOTASQL, op.ID).
			Where("evidence = 'OPEN' AND dispatch IN ('DISPATCHED','ABORTED') AND NOT EXISTS (?)", remaining).
			UpdateColumns(map[string]any{"evidence": fleetEvidenceClosedText, "closed_at": fleetTimestamp(db)}).Error
		failures = errors.Join(failures, err)
	}
	return failures
}

// fleetOTAPollDelay paces the repeat poll of a line whose evidence has not advanced: a second at first,
// growing with the time since the line posted to five minutes, so a line held UNKNOWN or whose receipt
// is gone costs little. It paces only; the database clock still decides when a line is due.
func fleetOTAPollDelay(posted sql.NullTime, now time.Time) time.Duration {
	if !posted.Valid {
		return time.Second
	}
	return min(max(now.Sub(posted.Time)/20, time.Second), 5*time.Minute)
}

// FleetOTAUnreadableCode is the reason code of a posted line that never produced a readable status.
const FleetOTAUnreadableCode = "OTA_STATUS_UNREADABLE"

// fleetOTAUnreadableAfter is how long a posted line may go without any readable status before it is
// handed to a person as ambiguous.
const fleetOTAUnreadableAfter = 7 * 24 * time.Hour

// markFleetOTAUnreadable hands a posted line that has never had a readable status to a person: seven
// days after posting, by the database clock, the update-management side still answers (authenticated)
// that it knows no such attempt, so the line becomes AMBIGUOUS and the ordinary resolve applies. It is
// not closed on its own. Real evidence that arrives later still wins while nobody has resolved the line,
// because applyFleetOTAStatus overwrites any unresolved line with a newer version.
func markFleetOTAUnreadable(db *gorm.DB, line *FleetOperationLine) error {
	return db.Model(&FleetOperationLine{}).
		Where("id = ? AND tenant_id = ? AND operation_id = ? AND "+fleetOTAPostedUnresolved, line.ID, line.TenantId, line.OperationId).
		Where("settlement IS NULL AND evidence_revision IS NULL AND posted_at < ?", fleetTimestampAfter(db, -fleetOTAUnreadableAfter, time.Time{})).
		UpdateColumns(map[string]any{"settlement": ledger.SettlementAmbiguous, "settled_at": fleetTimestamp(db),
			"code": FleetOTAUnreadableCode, "detail": "no readable attempt status since the line was posted"}).Error
}

func applyFleetOTAStatus(db *gorm.DB, line *FleetOperationLine, status *ota.FleetAttemptStatus) error {
	q := db.Model(&FleetOperationLine{}).Where("id = ? AND tenant_id = ? AND operation_id = ? AND "+fleetOTAPostedUnresolved,
		line.ID, line.TenantId, line.OperationId).
		Where("ota_source_instance = ? AND ota_tenant_epoch = ? AND ota_assignment_token = ? AND ota_attempt_token = ?",
			line.OTASourceInstance, line.OTATenantEpoch, line.OTAAssignmentToken, line.OTAAttemptToken)
	// Advance the poll position even on a miss or dependency error so other lines get a turn.
	if status == nil || !status.State.Valid() || status.Version < 0 ||
		line.EvidenceRevision.Valid && status.Version <= line.EvidenceRevision.Int64 {
		return q.UpdateColumn("next_attempt_at", fleetTimestampAfter(db, fleetOTAPollDelay(line.PostedAt, time.Now()), time.Time{})).Error
	}
	var settlement ledger.Settlement
	switch status.State {
	case ota.StateUpdated:
		settlement = ledger.SettlementConfirmed
	case ota.StateFailed, ota.StateTimedOut:
		settlement = ledger.SettlementFailed
	case ota.StateUnknown:
		settlement = ledger.SettlementAmbiguous
	case ota.StateCancelled:
		settlement = ledger.SettlementSuperseded
	}
	detail := status.FailureDetail
	if detail == "" {
		detail = status.FailureCode
	}
	code := string(status.State)
	// F7 closes the lifecycle while preserving the last reducer state.
	if !status.State.Terminal() && status.FailureCode == ota.FleetDeviceReplaced {
		settlement, code, detail = ledger.SettlementSuperseded, ota.FleetDeviceReplaced, string(ota.StateUnknown)
	}
	var verdict, at any
	if settlement != "" {
		verdict, at = settlement, fleetTimestamp(db)
	}
	return q.Where("evidence_revision IS NULL OR evidence_revision < ?", status.Version).
		UpdateColumns(map[string]any{"settlement": verdict, "settled_at": at, "evidence_revision": status.Version,
			"code": code, "detail": detail, "next_attempt_at": fleetTimestampAfter(db, time.Second, time.Time{})}).Error
}
