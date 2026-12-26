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
	if op.Kind != FleetKindOTAAssign {
		return nil, nil
	}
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

// settleFleetHandoff reads what became of posted lines, then closes an operation nothing is owed to.
func (api *Api) settleFleetHandoff(ctx context.Context, op *FleetOperation) error {
	db := api.RDB.DB(ctx)
	limit, settle := FleetDriverWorkers, api.settleFleetOTA
	if op.Kind == FleetKindCommandsSend {
		limit, settle = fleetCommandOutcomes, api.settleFleetCommands
	}
	var lines []FleetOperationLine
	if err := db.Where("operation_id = ? AND "+fleetOTAPostedUnresolved+" AND ota_attempt_token IS NOT NULL", op.ID).
		Where("next_attempt_at IS NULL OR next_attempt_at <= ?", fleetTimestamp(db)).
		Order("next_attempt_at NULLS FIRST, id").Limit(limit).Find(&lines).Error; err != nil {
		return err
	}
	var failures error
	if len(lines) != 0 {
		failures = settle(ctx, db, op, lines)
	}
	if op.Dispatch == FleetDispatchDispatched || op.Dispatch == FleetDispatchAborted {
		remaining := db.Model(&FleetOperationLine{}).Select("1").Where("operation_id = ? AND "+fleetOTAUnresolved, op.ID)
		err := fleetOperationAudit(db, op.Kind).Model(&FleetOperation{}).Where("id = ? AND ("+fleetHandoffSQL+")", op.ID).
			Where("evidence = 'OPEN' AND dispatch IN ('DISPATCHED','ABORTED') AND NOT EXISTS (?)", remaining).
			UpdateColumns(map[string]any{"evidence": fleetEvidenceClosedText, "closed_at": fleetTimestamp(db)}).Error
		failures = errors.Join(failures, err)
	}
	return failures
}

func (api *Api) settleFleetOTA(ctx context.Context, db *gorm.DB, op *FleetOperation, lines []FleetOperationLine) (failures error) {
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
	if status == nil || !status.State.Valid() {
		return applyFleetHandoffEvidence(db, line, nil)
	}
	found := fleetHandoffEvidence{version: status.Version, code: string(status.State), detail: status.FailureDetail}
	switch status.State {
	case ota.StateUpdated:
		found.settlement = ledger.SettlementConfirmed
	case ota.StateFailed, ota.StateTimedOut:
		found.settlement = ledger.SettlementFailed
	case ota.StateUnknown:
		found.settlement = ledger.SettlementAmbiguous
	case ota.StateCancelled:
		found.settlement = ledger.SettlementSuperseded
	}
	if found.detail == "" {
		found.detail = status.FailureCode
	}
	// F7 closes the lifecycle while preserving the last reducer state.
	if !status.State.Terminal() && status.FailureCode == ota.FleetDeviceReplaced {
		found.settlement, found.code, found.detail = ledger.SettlementSuperseded, ota.FleetDeviceReplaced, string(ota.StateUnknown)
	}
	return applyFleetHandoffEvidence(db, line, &found)
}

// fleetHandoffEvidence is what the other service knows of a line. An empty settlement is still open.
type fleetHandoffEvidence struct {
	settlement   ledger.Settlement
	code, detail string
	version      int64
}

// applyFleetHandoffEvidence stores evidence newer than the line has, on the exact handoff it belongs to.
func applyFleetHandoffEvidence(db *gorm.DB, line *FleetOperationLine, found *fleetHandoffEvidence) error {
	q := db.Model(&FleetOperationLine{}).Where("id = ? AND tenant_id = ? AND operation_id = ? AND "+fleetOTAPostedUnresolved,
		line.ID, line.TenantId, line.OperationId).
		Where("ota_source_instance = ? AND ota_tenant_epoch = ? AND ota_assignment_token = ? AND ota_attempt_token = ?",
			line.OTASourceInstance, line.OTATenantEpoch, line.OTAAssignmentToken, line.OTAAttemptToken)
	// Advance the poll position even on a miss or dependency error so other lines get a turn.
	if found == nil || found.version < 0 ||
		line.EvidenceRevision.Valid && found.version <= line.EvidenceRevision.Int64 {
		return q.UpdateColumn("next_attempt_at", fleetTimestampAfter(db, fleetOTAPollDelay(line.PostedAt, time.Now()), time.Time{})).Error
	}
	var verdict, at any
	if found.settlement != "" {
		verdict, at = found.settlement, fleetTimestamp(db)
	}
	return q.Where("evidence_revision IS NULL OR evidence_revision < ?", found.version).
		UpdateColumns(map[string]any{"settlement": verdict, "settled_at": at, "evidence_revision": found.version,
			"code": found.code, "detail": ledger.TruncateDetail(found.detail), "next_attempt_at": fleetTimestampAfter(db, time.Second, time.Time{})}).Error
}
