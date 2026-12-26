// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type fleetOTAPeer interface {
	FleetOTAHandoff(ctx context.Context, request ota.FleetHandoff, send bool) (*ota.FleetReceipt, error)
	FleetOTAAttemptStatus(ctx context.Context, request ota.FleetHandoff, assignment, attempt string) (*ota.FleetAttemptStatus, error)
}

func (p FleetOTAPeer) FleetOTAHandoff(ctx context.Context, req ota.FleetHandoff, send bool) (*ota.FleetReceipt, error) {
	tenant, err := ctxTenant(ctx)
	if err != nil || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	const fields = `(request:$request){ assignmentToken attemptToken refusalCode refusalDetail }`
	query := `query($request:OtaFleetRequest!){ decision:otaFleetReceipt` + fields + ` }`
	if send {
		query = `mutation($request:OtaFleetRequest!){ decision:otaFleetHandoff` + fields + ` }`
	}
	var out struct{ Decision *ota.FleetReceipt }
	err = p.Client.Query(ctx, p.URL, tenant, query, map[string]any{"request": req}, &out)
	return out.Decision, err
}

// The predicates below hold for every handoff kind, not only firmware.
const fleetOTAPending = string(ledger.PostingDispatching)
const fleetOTAPendingSQL = "posting = '" + fleetOTAPending + "' AND redacted_at IS NULL"
const fleetOTAPostedUnresolved = "posting = 'POSTED' AND redacted_at IS NULL AND (settlement IS NULL OR settlement = 'AMBIGUOUS')"
const fleetOTAUnresolved = "((" + fleetOTAPendingSQL + ") OR (" + fleetOTAPostedUnresolved + "))"

func fleetOTAPendingLines(db *gorm.DB, op uint) *gorm.DB {
	return db.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetOTAPendingSQL, op)
}

// The caller already holds the ordinary shared posting fence. Serialize capacity
// checks with other OTA posters on the header row before looking at occupancy.
func (api *Api) reserveFleetOTA(tx *gorm.DB, op *FleetOperation, line *FleetOperationLine) (FleetPostOutcome, error) {
	if _, err := rdb.LockPinned[FleetOperation](tx, op.ID, "UPDATE"); err != nil {
		return "", err
	}
	var intent fleetOTAContractIntent
	if err := json.Unmarshal([]byte(op.Intent), &intent); err != nil {
		return "", err
	}
	if intent.MaxInFlight < 1 || intent.MaxInFlight > 1000 ||
		!line.TargetIncarnation.Valid || line.TargetIncarnation.Int64 <= 0 ||
		(intent.MinimumTrust == ota.TrustSigned && core.ValidateToken(intent.SignerToken) != nil) {
		return "", errors.New("invalid sealed OTA capacity or signer")
	}
	if intent.CanaryFirst && line.Ordinal != 1 {
		var canary FleetOperationLine
		if err := fleetOTACanaryLine(tx, op.ID, &canary); err != nil {
			return "", err
		}
		if !fleetOTACanaryPassed(&canary) {
			return FleetPostCapacity, nil
		}
	}
	var occupied int64
	if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetOTAUnresolved, op.ID).
		Count(&occupied).Error; err != nil {
		return "", err
	}
	if occupied >= int64(intent.MaxInFlight) {
		return FleetPostCapacity, nil
	}
	return api.reserveFleetLine(tx, op, line)
}

func (api *Api) reserveFleetHandoff(tx *gorm.DB, op *FleetOperation, line *FleetOperationLine) (FleetPostOutcome, error) {
	if op.Kind == FleetKindOTAAssign {
		return api.reserveFleetOTA(tx, op, line)
	}
	if !line.TargetIncarnation.Valid || line.TargetIncarnation.Int64 <= 0 {
		return "", errors.New("the line has no sealed device incarnation")
	}
	return api.reserveFleetLine(tx, op, line)
}

// reserveFleetLine commits this instance to handing the line over, in the tenant's present life.
func (api *Api) reserveFleetLine(tx *gorm.DB, op *FleetOperation, line *FleetOperationLine) (FleetPostOutcome, error) {
	source := api.RDB.Microservice.InstanceId
	if err := core.ValidateToken(source); err != nil {
		return "", err
	}
	if err := controljournal.LockCaptureFence(tx); err != nil {
		return "", err
	}
	now, err := fleetDBNow(tx)
	if err != nil {
		return "", err
	}
	tenant, _ := core.TenantFromContext(tx.Statement.Context)
	inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
	if err != nil {
		return "", err
	}
	if !inc.Known {
		return "", errors.New("the tenant epoch is unknown")
	}
	return FleetPostReserved, fleetClaimLineOnTx(tx, line.ID, map[string]any{
		"posting": fleetOTAPending, "ota_source_instance": source, "ota_tenant_epoch": inc.Epoch.UTC(), "posted_epoch": op.ExecutionEpoch,
		// The reservation's age, by the database clock: posting overwrites it with the real post time.
		"posted_at": now,
	}, line)
}

// fleetHandoffDecision is the other service's one answer to a line. assignment names what it made.
type fleetHandoffDecision struct {
	assignment, attempt        string
	refusalCode, refusalDetail string
	// withdrawn: the line was never sent because its change was aborted.
	withdrawn bool
}

// decideFleetHandoff asks for the line's decision; nil means none is due yet.
func (api *Api) decideFleetHandoff(ctx context.Context, op *FleetOperation, line *FleetOperationLine, until time.Time) (*fleetHandoffDecision, error) {
	if op.Kind == FleetKindCommandsSend {
		return api.decideFleetCommand(ctx, op, line, until)
	}
	// Consult the same receipt key before sending. An absent receipt covers both
	// a crash before the first send and a receiver rollback.
	req, err := fleetOTARequest(op, line)
	if err != nil {
		return nil, err
	}
	receipt, err := api.OTAHandoff.FleetOTAHandoff(ctx, req, false)
	if err == nil && receipt == nil {
		receipt, err = api.OTAHandoff.FleetOTAHandoff(ctx, req, true)
	}
	if err != nil {
		return nil, err
	}
	if receipt == nil {
		return nil, errors.New("missing OTA assignment decision")
	}
	return &fleetHandoffDecision{assignment: receipt.AssignmentToken, attempt: receipt.AttemptToken,
		refusalCode: receipt.RefusalCode, refusalDetail: receipt.RefusalDetail}, nil
}

// sendFleetHandoff hands a committed reservation over and records the answer. until is when a recovery
// must stop asking; it is zero when this pass, under its own lease, has just committed the reservation.
func (api *Api) sendFleetHandoff(ctx context.Context, op *FleetOperation, lineID uint, until time.Time) (FleetPostResult, error) {
	if op.Kind != FleetKindCommandsSend { // which gives each of its questions its own limit
		limited, cancel := context.WithTimeout(ctx, FleetStandingTimeout)
		defer cancel()
		ctx = limited
	}
	db := api.RDB.DB(ctx)
	var line FleetOperationLine
	if err := fleetOTAPendingLines(db, op.ID).First(&line, lineID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return FleetPostResult{Outcome: FleetPostLostRace}, nil
		}
		return FleetPostResult{}, err
	}
	decision, err := api.decideFleetHandoff(ctx, op, &line, until)
	if err != nil {
		return FleetPostResult{}, err
	}
	if decision == nil {
		return FleetPostResult{Outcome: FleetPostReserved}, fleetOTAPendingLines(db, op.ID).Where("id = ?", line.ID).
			UpdateColumn("next_attempt_at", fleetTimestampAfter(db, 5*time.Second, time.Time{})).Error
	}
	changes := map[string]any{}
	var result FleetPostResult
	switch {
	case decision.refusalCode != "" && decision.assignment == "" && decision.attempt == "":
		result = FleetPostResult{Outcome: FleetPostRefused, Code: decision.refusalCode}
		changes["posting"], changes["code"], changes["detail"] = FleetPostingRefused, decision.refusalCode, ledger.TruncateDetail(decision.refusalDetail)
		if decision.withdrawn {
			result.Outcome, changes["posting"] = FleetPostSkipped, FleetPostingCancelled
		}
	case decision.refusalCode == "" && core.ValidateToken(decision.assignment) == nil && core.ValidateToken(decision.attempt) == nil:
		result = FleetPostResult{Outcome: FleetPosted}
		changes["posting"], changes["posted_at"], changes["next_attempt_at"] = FleetPostingPosted, fleetTimestamp(db), nil
		changes["ota_assignment_token"], changes["ota_attempt_token"] = decision.assignment, decision.attempt
	default:
		return FleetPostResult{}, errors.New("invalid handoff receipt")
	}
	write := fleetOTAPendingLines(db, op.ID).Where("id = ? AND ota_source_instance = ? AND ota_tenant_epoch = ?",
		line.ID, line.OTASourceInstance.String, line.OTATenantEpoch.Time.UTC()).Updates(changes)
	if write.Error == nil && write.RowsAffected == 0 {
		result.Outcome = FleetPostLostRace
	}
	return result, write.Error
}

func fleetOTARequest(op *FleetOperation, line *FleetOperationLine) (ota.FleetHandoff, error) {
	var intent fleetOTAContractIntent
	if err := json.Unmarshal([]byte(op.Intent), &intent); err != nil {
		return ota.FleetHandoff{}, err
	}
	artifactID, err := strconv.ParseUint(intent.ArtifactID, 10, strconv.IntSize)
	if err != nil {
		return ota.FleetHandoff{}, err
	}
	if !line.OTATenantEpoch.Valid {
		return ota.FleetHandoff{}, errors.New("OTA reservation is missing its tenant epoch")
	}
	var generation *int64
	if line.PostedValue.Valid {
		value, err := strconv.ParseInt(line.PostedValue.String, 10, 64)
		if err != nil || value < 0 {
			return ota.FleetHandoff{}, errors.New("invalid sealed OTA physical generation")
		}
		generation = &value
	}
	return ota.FleetHandoff{
		TenantEpoch:    line.OTATenantEpoch.Time.UTC(),
		SourceInstance: line.OTASourceInstance.String, OperationID: line.OperationId, LineID: int64(line.ID),
		DeviceToken: line.TargetKey, DeviceIncarnation: line.TargetIncarnation.Int64,
		UnitGeneration: generation,
		ArtifactID:     uint(artifactID), ArtifactToken: intent.ArtifactToken, Digest: intent.Digest,
		Component: intent.Component, MinimumTrust: intent.MinimumTrust, SignerToken: intent.SignerToken,
	}, nil
}

// fleetHandoffBudget is how long one pass may spend starting handoffs of one change. Every change of a
// pass is waited for, so an owner that only times out must not hold the other tenants up.
var fleetHandoffBudget = 10 * time.Second

// Recover committed reservations even after pause or abort.
func (api *Api) retryFleetHandoff(ctx context.Context, op *FleetOperation, caps FleetCaps, mode fleetScaleMode, res *FleetDriveResult, until time.Time) (retryErr error) {
	db := api.RDB.DB(ctx)
	if err := api.ageOutAskedFleetHandoffs(ctx, op); err != nil {
		return err
	}
	limit := FleetDriverWorkers
	if op.Kind == FleetKindCommandsSend {
		limit = fleetCommandRecoveries // no in-flight limit holds these back, so an outage leaves more
	}
	var ids []uint
	if err := fleetOTAPendingLines(db, op.ID).
		Where("next_attempt_at IS NULL OR next_attempt_at <= ?", fleetTimestamp(db)).
		Order("next_attempt_at NULLS FIRST, id").Limit(limit).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return err
	}
	caps, err := api.fleetPacingCaps(ctx, op, caps, mode.on)
	if err != nil {
		return err
	}
	allowed, err := api.fleetAllowed(ctx, op, caps, mode.on)
	if err != nil {
		return err
	}
	granted, err := api.acquireFleetPermits(ctx, op.ID, op.TargetKind, len(ids), allowed, time.Time{}, caps, mode)
	if err != nil {
		return err
	}
	// A reservation is handed to a person only after the retry this pass gave it went unanswered, so one
	// that sat through an outage of this service is still tried first: the retry is safe (the receipt).
	var unanswered []uint
	defer func() {
		own, cancel := context.WithTimeout(context.WithoutCancel(ctx), FleetStandingTimeout)
		defer cancel()
		retryErr = errors.Join(retryErr, ageOutFleetHandoffs(api.RDB.DB(own), op, unanswered))
	}()
	for _, id := range ids[:granted] {
		if !time.Now().Before(until) {
			break
		}
		result, err := api.sendFleetHandoff(ctx, op, id, until)
		if errors.Is(err, errFleetNoRoom) {
			break
		}
		switch {
		case err != nil:
			unanswered = append(unanswered, id)
			res.Hold = FleetHoldPostError
			retryErr = errors.Join(retryErr, err, api.RecordFleetLineRetry(ctx, id, FleetHoldPostError, time.Time{}))
		case result.Outcome == FleetPostReserved:
			unanswered = append(unanswered, id) // nothing is recorded: too old, it is not waited for either
		case result.Outcome == FleetPosted:
			res.Posted++
		case result.Outcome == FleetPostRefused:
			res.Refused++
		}
	}
	return retryErr
}

// FleetOTAUnansweredCode is the reason code of a reservation the update-management side never
// answered.
const FleetOTAUnansweredCode = "OTA_HANDOFF_UNANSWERED"

// ageOutAskedFleetHandoffs runs before anything that can use up the pass: it hands over the reservations
// whose owner was asked after the seven days and did not answer then either.
func (api *Api) ageOutAskedFleetHandoffs(ctx context.Context, op *FleetOperation) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), FleetStandingTimeout)
	defer cancel()
	db := api.RDB.DB(ctx)
	var old []FleetOperationLine
	if err := fleetOTAPendingLines(db, op.ID).Select("id", "posted_at", "last_error_at").
		Where("last_error_at IS NOT NULL AND posted_at < ?", fleetTimestampAfter(db, -fleetOTAUnreadableAfter, time.Time{})).
		Order("id").Limit(fleetCommandOutcomes).Find(&old).Error; err != nil {
		return err
	}
	var ids []uint
	for _, line := range old {
		if line.LastErrorAt.Time.Sub(line.PostedAt.Time) >= fleetOTAUnreadableAfter {
			ids = append(ids, line.ID)
		}
	}
	return ageOutFleetHandoffs(db, op, ids)
}

// ageOutFleetHandoffs hands those of the given reservations that are still pending after seven
// days, by the database clock, to a person. It is never treated as "not sent": the other service may
// have accepted the handoff and lost the reply, so the line becomes a posted, ambiguous one that only a
// person's verdict settles (settlement reads evidence by attempt token, and a line never answered has
// none). Without this, a line the other service never answers would hold the operation's evidence open
// for good.
func ageOutFleetHandoffs(db *gorm.DB, op *FleetOperation, lineIDs []uint) error {
	kind := fleetHandoffKinds[op.Kind]
	if len(lineIDs) == 0 {
		return nil
	}
	return db.Model(&FleetOperationLine{}).
		Where("operation_id = ? AND id IN ? AND ("+fleetOTAExposurePending+") AND posted_at < ?", op.ID, lineIDs,
			fleetTimestampAfter(db, -fleetOTAUnreadableAfter, time.Time{})).
		UpdateColumns(map[string]any{"posting": FleetPostingPosted, "settlement": ledger.SettlementAmbiguous,
			"settled_at": fleetTimestamp(db), "code": kind.unanswered, "detail": kind.unansweredDetail}).Error
}
