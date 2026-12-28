// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// The limits of an acting intent, beside the ones its own spec sets.
const (
	// intentWaveInterval keeps one intent at the reviewed four waves an hour.
	intentWaveInterval = 15 * time.Minute
	// intentWavesPerTenantDay leaves half of the tenant's daily bulk changes to people.
	intentWavesPerTenantDay = ledger.TenantCreatesPerDay / 2
	// intentWaveSettleSeconds is how long a device may take to report before it counts as unanswered.
	intentWaveSettleSeconds = 3600
	// intentPermitLease is how long a permit posts without a new confirmation of its approval. The
	// automation area confirms every minute, so four in a row may be missed (a rolling restart of either
	// area), and an area that is disabled or unreachable stops posting within five minutes by itself.
	intentPermitLease = 5 * time.Minute
	// intentStartGrace is how long a wave may take from creation to start before a crash is assumed.
	intentStartGrace = time.Minute
)

// Why a request for the next wave made none.
const (
	IntentWaveOpen        = "WAVE_OPEN"
	IntentWaveInterval    = "WAVE_INTERVAL"
	IntentWaveTenantLimit = "TENANT_WAVE_LIMIT"
	IntentWaveEmpty       = "NOTHING_ELIGIBLE"
	IntentWaveFailed      = "WAVE_FAILED"
	IntentWaveAborted     = "WAVE_ABORTED"
	intentDailyLimit      = "DAILY_LIMIT"
	intentPermitLapsed    = "PERMIT_LAPSED"
	intentNotReviewed     = "UNREVIEWED_MEMBER"
)

// intentMemberNow is replaced by tests: it reads through PostgreSQL only.
var intentMemberNow = (*Api).intentMemberOnTx

func (api *Api) closeIntentPermitID(ctx context.Context, id uint, code string) error {
	return api.closeIntentPermit(ctx, code, "", func(tx *gorm.DB) (*gorm.DB, error) { return tx.Where("id = ?", id), nil })
}

// startedWaveStop answers why a wave that started ends its permit, or empty.
func startedWaveStop(db *gorm.DB, op *FleetOperation) (string, error) {
	failed, err := fleetFailureCount(db, op)
	if err != nil {
		return "", err
	}
	unanswered, err := fleetAmbiguityCount(db, op)
	if err != nil {
		return "", err
	}
	switch {
	case op.FailureThreshold.Valid && failed >= int64(op.FailureThreshold.Int32):
		return FleetPauseFailureThreshold, nil
	case op.AmbiguityThreshold.Valid && unanswered >= int64(op.AmbiguityThreshold.Int32):
		return FleetPauseAmbiguity, nil
	case op.Dispatch == FleetDispatchAborted:
		return IntentWaveAborted, nil
	case op.Dispatch == FleetDispatchPaused:
		// Nothing resumes an intent's wave, so a pause, a person's included, ends the permit.
		return op.PauseReason, nil
	}
	return "", nil
}

// intentPermitsOf selects every permit the intent ever had.
func intentPermitsOf(db *gorm.DB, token string) *gorm.DB {
	return db.Model(&IntentPermit{}).Select("id").Where("intent_token = ?", token)
}

// intentWaveDue answers why the intent may not make a wave now: an earlier one is unfinished, the last
// was less than fifteen minutes ago, or the tenant's intents used their half of the day's changes.
func intentWaveDue(db *gorm.DB, permit *IntentPermit) (string, error) {
	now, err := fleetDBNow(db)
	if err != nil {
		return "", err
	}
	var open, recent, today int64
	err = errors.Join(
		db.Model(&FleetOperation{}).Where("intent_permit_id IN (?)", intentPermitsOf(db, permit.IntentToken)).
			Where("dispatch IN ? OR (dispatch = ? AND evidence = ?)", []string{FleetDispatchPlanning, FleetDispatchReady, FleetDispatchRunning, FleetDispatchPaused},
				FleetDispatchDispatched, FleetEvidenceOpen).Count(&open).Error,
		db.Model(&IntentPermit{}).Where("intent_token = ? AND last_wave_at > ?", permit.IntentToken, now.Add(-intentWaveInterval)).Count(&recent).Error,
		db.Model(&FleetOperation{}).Where("driver_protocol = ? AND created_at > ?", int32(fleetProtocolIntent), now.Add(-24*time.Hour)).Count(&today).Error)
	switch {
	case err != nil:
		return "", err
	case open > 0:
		return IntentWaveOpen, nil
	case recent > 0:
		return IntentWaveInterval, nil
	case today >= intentWavesPerTenantDay:
		return IntentWaveTenantLimit, nil
	}
	return "", nil
}

// admitIntentWave takes the wave in the transaction that creates it, under the tenant's admission lock:
// two replicas, two intents of the tenant and a stop all meet here.
func admitIntentWave(tx *gorm.DB, permit *IntentPermit, wave string) error {
	locked, err := lockIntentPermit(tx, permit.ID, "UPDATE")
	if err != nil {
		return err
	}
	code, err := intentWaveDue(tx, locked)
	if err != nil {
		return err
	}
	if code != "" {
		return fleetErr(code, "the intent's next bulk change is not due")
	}
	// The last wave is finished, so its outcome is final. If it settled after this pass judged it, the next
	// pass must still find it: refused here, its token is not replaced. Read without a lock, because a
	// start takes the operation's before the admission lock this transaction holds.
	var last []FleetOperation
	if err := tx.Where("token = ? AND started_at IS NOT NULL", locked.LastWaveToken).Limit(1).Find(&last).Error; err != nil {
		return err
	}
	for i := range last {
		if stop, err := startedWaveStop(tx, &last[i]); err != nil {
			return err
		} else if stop != "" {
			return fleetErr(IntentWaveOpen, "the intent's last bulk change ended with %s", stop)
		}
	}
	now, err := fleetDBNow(tx)
	if err != nil {
		return err
	}
	return tx.Model(locked).Updates(map[string]any{"last_wave_at": now, "last_wave_token": wave}).Error
}

// lockIntentPermit locks an open permit, or refuses.
func lockIntentPermit(tx *gorm.DB, id uint, strength string) (*IntentPermit, error) {
	permit, err := rdb.LockPinned[IntentPermit](tx, id, strength)
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && permit.ClosedAt != nil {
		return nil, fleetErr(IntentExecutionNotActive, "the intent was stopped")
	}
	return permit, err
}

// intentPostsSQL counts how often the intent, under any of its permits, wrote one device since a time.
const intentPostsSQL = `(SELECT count(*) FROM fleet_operation_lines x JOIN intent_permits q ON q.tenant_id = x.tenant_id AND q.id = x.intent_permit_id
	WHERE x.tenant_id = p.tenant_id AND x.target_id = intent_permit_devices.device_id AND x.posted_at > ? AND q.intent_token = p.intent_token)`

// intentPermitSQL holds for a line that its own permit covers now. The statement that marks the line
// posted carries it, in the transaction that changes the device.
const intentPermitSQL = `EXISTS (SELECT 1 FROM intent_permits p JOIN intent_permit_devices ON intent_permit_devices.tenant_id = p.tenant_id AND intent_permit_devices.permit_id = p.id
	WHERE p.tenant_id = fleet_operation_lines.tenant_id AND p.id = fleet_operation_lines.intent_permit_id
	AND p.closed_at IS NULL AND p.lease_until > ? AND p.expires_at > ?
	AND intent_permit_devices.device_id = fleet_operation_lines.target_id AND intent_permit_devices.incarnation = fleet_operation_lines.target_incarnation
	AND ` + intentPostsSQL + ` < p.daily_limit)`

func underIntentPermit(tx, q *gorm.DB) *gorm.DB {
	now := fleetTimestamp(tx)
	return q.Where(intentPermitSQL, now, now, fleetTimestampAfter(tx, -24*time.Hour, time.Time{}))
}

// intentLineGate is asked in the transaction that would change the device, after its lock is held and
// before the change. It shares the permit row, so a stop waits for this transaction and every later one
// sees it. A refusal skips the line: nothing failed, the device is left as it was.
func (api *Api) intentLineGate(tx *gorm.DB, op *FleetOperation, line *FleetOperationLine, device uint) (*fleetDecision, error) {
	if !fleetIntentStarted(op) {
		return nil, nil
	}
	skip := func(code string) (*fleetDecision, error) {
		return &fleetDecision{string(ledger.PostingSkipped), code, "the intent may not change this device now"}, nil
	}
	if !api.IntentActing {
		return skip(IntentExecutionUnavailable)
	}
	permit, err := lockIntentPermit(tx, uint(line.IntentPermitId.Int64), "SHARE")
	var refusal *FleetOperationError
	if errors.As(err, &refusal) {
		return skip(refusal.Code)
	}
	if err != nil {
		return nil, err
	}
	var covered int64
	if err := underIntentPermit(tx, tx.Model(&FleetOperationLine{}).Where("id = ?", line.ID)).Count(&covered).Error; err != nil {
		return nil, err
	}
	if covered != 1 {
		code, err := intentRefusalOf(tx, permit, line)
		if err != nil {
			return nil, err
		}
		return skip(code)
	}
	active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
	if err != nil {
		return nil, err
	}
	if active.Mode == control.ModeEnforce {
		return skip(IntentExecutionClosed)
	}
	code, err := intentMemberNow(api, tx, permit, device, line.TargetKey)
	if err != nil {
		return nil, err
	}
	if code != "ELIGIBLE" {
		return skip(code)
	}
	return nil, nil
}

// intentRefusalOf only names, for a person, what the permit's predicate refused.
func intentRefusalOf(tx *gorm.DB, permit *IntentPermit, line *FleetOperationLine) (string, error) {
	now, err := fleetDBNow(tx)
	if err != nil {
		return "", err
	}
	if !now.Before(permit.ExpiresAt) {
		return IntentExecutionExpired, nil
	}
	if permit.LeaseUntil == nil || !now.Before(*permit.LeaseUntil) {
		return intentPermitLapsed, nil
	}
	var known int64
	err = tx.Model(&IntentPermitDevice{}).Where("permit_id = ? AND device_id = ? AND incarnation = ?", permit.ID, line.TargetId, line.TargetIncarnation).Count(&known).Error
	if err != nil || known == 0 {
		return intentNotReviewed, err
	}
	return intentDailyLimit, nil
}

// intentMemberOnTx classifies one device of an open wave again, by the rules that planned it: still
// in the group, still different from the declared value, no recent manual write, and no hold or
// claim. The claims lock is the ordinary writer's, so no claim can land between this and the write.
func (api *Api) intentMemberOnTx(tx *gorm.DB, permit *IntentPermit, device uint, token string) (string, error) {
	spec, err := intent.Parse([]byte(permit.Spec))
	if err != nil {
		return "", err
	}
	if err := api.lockAttributeControl(tx, device, control.Activation{PolicyStamp: control.PolicyStamp{Tenant: permit.TenantId}}); err != nil {
		return "", err
	}
	member, found, err := intentseam.ExecutionRowOf(tx, spec, int64(device))
	if err != nil {
		return "", err
	}
	if !found || member.Token != token {
		return "NOT_A_MEMBER", nil
	}
	var snapshot attributeControlSnapshot
	ctx := controlFactContext(tx.Statement.Context)
	if err := api.readAttributeControlSnapshot(tx.WithContext(ctx), permit.TenantId, device, &snapshot); err != nil {
		return "", err
	}
	coverage := snapshot.coverage.Devices[device]
	if coverage == nil {
		return "", errors.New("missing claim coverage for the device")
	}
	m, err := executionMember(ctx, spec, member, snapshot.version.at, coverage, nil, (*ControlClaim).Covers)
	return m.Code, err
}
