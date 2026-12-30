// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// The limits of an acting intent, beside the ones its own spec sets.
const (
	// intentWaveInterval keeps one intent at the reviewed four waves an hour. Its spec may ask for longer.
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

// intentThreshold is when a wave of n devices stops the intent: a tenth of them failed, or a tenth did
// not answer in time. One is always enough in a wave of fewer than twenty.
func intentThreshold(n int) int32 { return int32(max(1, n/10)) }

// planIntentWave and intentMemberNow are replaced by tests: both read through PostgreSQL only.
var (
	planIntentWave  = (*Api).previewIntentExecution
	intentMemberNow = (*Api).intentMemberOnTx
)

// RunIntentWave is the automation area's report on one permit: it has just confirmed the approval, or
// stopCode says why it no longer stands. A confirmed permit is renewed and its next wave is made if
// everything allows it; the answer says why none was. The caller confers no authority: a permit is
// opened by a person only, and the wave runs on behalf of that person.
func (api *Api) RunIntentWave(ctx context.Context, permitID uint, stopCode string) (string, error) {
	db := api.RDB.DB(ctx)
	permit, err := oneIntentPermit(db.Where("id = ? AND closed_at IS NULL", permitID))
	if err != nil {
		return "", err
	}
	if permit == nil {
		return IntentExecutionNotActive, nil
	}
	stop, err := api.intentPermitStop(ctx, permit, stopCode)
	if err != nil {
		return "", err // Not confirmed: the lease runs out unless a later request confirms it.
	}
	if stop != "" {
		return stop, api.closeIntentPermitID(ctx, permit.ID, stop)
	}
	if !api.IntentActing {
		return IntentExecutionUnavailable, api.noteIntentWaveCode(ctx, permit, IntentExecutionUnavailable)
	}
	renewed := db.Model(&intentPermitRuntime{}).Where("id = ? AND closed_at IS NULL", permit.ID).
		Update("lease_until", fleetTimestampAfter(db, intentPermitLease, time.Time{}))
	if renewed.Error != nil {
		return "", renewed.Error
	}
	if renewed.RowsAffected == 0 {
		return IntentExecutionNotActive, nil
	}
	code, err := api.nextIntentWave(ctx, permit)
	if code == intentNotReviewed || code == intentseam.CodeTargetTooLarge {
		return code, api.closeIntentPermitID(ctx, permit.ID, code)
	}
	return code, errors.Join(err, api.noteIntentWaveCode(ctx, permit, code))
}

// noteIntentWaveCode stores why the latest request made no wave, or empty when it made one.
func (api *Api) noteIntentWaveCode(ctx context.Context, permit *IntentPermit, code string) error {
	if code == permit.LastCode {
		return nil
	}
	return api.RDB.DB(ctx).Model(&intentPermitRuntime{}).Where("id = ?", permit.ID).Update("last_code", code).Error
}

func (api *Api) closeIntentPermitID(ctx context.Context, id uint, code string) error {
	return api.closeIntentPermit(ctx, code, "", func(tx *gorm.DB) (*gorm.DB, error) { return tx.Where("id = ?", id), nil })
}

// intentPermitStop answers why the permit must close, or empty when it still holds. An error means
// that could not be decided.
func (api *Api) intentPermitStop(ctx context.Context, permit *IntentPermit, reported string) (string, error) {
	if reported == IntentExecutionPlanChanged {
		// The first wave that started changes the plan people reviewed. From then on the permit's device
		// list is the plan. One that was only created changed nothing.
		var started int64
		if err := api.RDB.DB(ctx).Model(&FleetOperation{}).Where("intent_permit_id = ? AND started_at IS NOT NULL", permit.ID).Count(&started).Error; err != nil {
			return "", err
		}
		if started > 0 {
			reported = ""
		}
	}
	if reported != "" {
		return reported, nil
	}
	now, err := fleetDBNow(api.RDB.DB(ctx))
	if err != nil {
		return "", err
	}
	if !now.Before(permit.ExpiresAt) {
		return IntentExecutionExpired, nil
	}
	if err := api.checkIntentReviewers(ctx, &permit.IntentTerms); err != nil {
		var refusal *actiongate.Error
		if errors.As(err, &refusal) && refusal.Code == "APPROVER_NO_LONGER_QUALIFIES" {
			return IntentExecutionReviewerLost, nil
		}
		return "", err
	}
	switch holds := api.principalHolds(ctx, permit.StartedBy, strings.Fields(intentStartAuthorities)); {
	case holds == nil:
		return "", errors.New("the standing of the person who started the intent could not be confirmed")
	case !*holds:
		return FleetPauseAuthorityRevoked, nil
	}
	return api.lastIntentWaveStop(ctx, permit, now)
}

// lastIntentWaveStop looks at the previous wave's own outcome, so a wave that failed after its last line
// was applied stops the intent as surely as one that paused half way.
func (api *Api) lastIntentWaveStop(ctx context.Context, permit *IntentPermit, now time.Time) (string, error) {
	if permit.LastWaveToken == "" {
		return "", nil
	}
	op, err := api.fleetOperationByToken(ctx, permit.LastWaveToken)
	if err != nil || op == nil {
		return "", err
	}
	if !op.StartedAt.Valid {
		// Its maker aborts a wave it cannot start. One that is still READY lost its maker.
		if op.Dispatch == FleetDispatchReady && permit.LastWaveAt != nil && now.After(permit.LastWaveAt.Add(intentStartGrace)) {
			api.abortIntentWaves(ctx, []string{op.Token}, "")
		}
		return "", nil
	}
	return startedWaveStop(api.RDB.DB(ctx), op)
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

// nextIntentWave plans, creates and starts the wave that is due, or says why none is.
func (api *Api) nextIntentWave(ctx context.Context, permit *IntentPermit) (string, error) {
	if code, err := api.intentRouteCode(ctx); err != nil || code != "" {
		return code, err
	}
	// Asked without a lock only to spare the plan. The create asks again under the tenant's.
	if code, err := intentWaveDue(api.RDB.DB(ctx), permit); err != nil || code != "" {
		return code, err
	}
	r, err := permit.request(api.RDB.DB(ctx))
	if err != nil {
		return IntentWaveFailed, err
	}
	exhausted, err := api.intentDailyExhausted(ctx, permit)
	if err != nil {
		return IntentWaveFailed, err
	}
	plan, err := planIntentWave(api, ctx, r, "", exhausted)
	if err != nil {
		return IntentWaveFailed, err
	}
	if plan.Code != "" {
		return plan.Code, nil
	}
	if len(plan.Wave) == 0 {
		return IntentWaveEmpty, nil
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return IntentWaveFailed, err
	}
	threshold, rate, settle := intentThreshold(len(plan.Wave)), int32(1), int32(intentWaveSettleSeconds)
	name := []rune("Intent " + permit.IntentToken)
	req := &FleetOperationCreateRequest{Token: fmt.Sprintf("intent-%d-%s", permit.IntentId, hex.EncodeToString(random)),
		Name: string(name[:min(len(name), 128)]), Kind: FleetKindConfigSet, permit: permit,
		ConfigSet: &FleetConfigSetIntent{Key: r.Spec.Point.ConfigKey, ValueType: r.Spec.Value.ValueType, Value: r.Spec.Value.Value},
		Safety: FleetSafetyRequest{MaxPostsPerSecond: &rate, FailureThreshold: &threshold, AmbiguityThreshold: &threshold,
			SettleDeadlineSeconds: &settle}}
	for _, m := range plan.Wave {
		req.DeviceTokens = append(req.DeviceTokens, m.Token)
	}
	op, err := api.CreateFleetOperation(ctx, req, fmt.Sprintf("intent:%s@%d", permit.IntentToken, permit.Version))
	var refusal *FleetOperationError
	if errors.As(err, &refusal) && slices.Contains([]string{IntentExecutionNotActive, IntentWaveOpen, IntentWaveInterval, IntentWaveTenantLimit}, refusal.Code) {
		return refusal.Code, nil // Another replica, or another intent, was first.
	}
	if err != nil {
		return IntentWaveFailed, err
	}
	_, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, FleetApprover{Name: permit.StartedBy,
		Authorities: intentStartAuthorities, Session: permit.StartedSession, permit: permit})
	if err != nil {
		// Left READY it would hold one of the tenant's few places for a change that nobody else can start.
		api.abortIntentWaves(context.WithoutCancel(ctx), []string{op.Token}, "")
		return IntentWaveFailed, err
	}
	return "", nil
}

func (p *IntentPermit) request(db *gorm.DB) (IntentExecutionRequest, error) {
	r := IntentExecutionRequest{IntentID: p.IntentId, Version: int64(p.Version), Epoch: p.Epoch, CompilerBuild: p.CompilerBuild}
	var err error
	if r.Spec, err = intent.Parse([]byte(p.Spec)); err != nil {
		return r, err
	}
	return r, db.Model(&IntentPermitDevice{}).Select("device_id", "token").Where("permit_id = ?", p.ID).Order("device_id").Scan(&r.Reviewed).Error
}

// intentPermitsOf selects every permit the intent ever had.
func intentPermitsOf(db *gorm.DB, token string) *gorm.DB {
	return db.Model(&IntentPermit{}).Select("id").Where("intent_token = ?", token)
}

// intentWaveDue answers why the intent may not make a wave now: an earlier one is unfinished, the last
// was less than fifteen minutes or the approved interval ago, or the tenant's intents used their half of the day's changes.
func intentWaveDue(db *gorm.DB, permit *IntentPermit) (string, error) {
	spec, err := intent.Parse([]byte(permit.Spec))
	if err != nil {
		return "", err
	}
	interval := max(intentWaveInterval, time.Duration(min(spec.Reconcile.MinIntervalSeconds, intent.MaxIntervalSeconds))*time.Second)
	now, err := fleetDBNow(db)
	if err != nil {
		return "", err
	}
	var open, recent, today int64
	err = errors.Join(
		db.Model(&FleetOperation{}).Where("intent_permit_id IN (?)", intentPermitsOf(db, permit.IntentToken)).
			Where("dispatch IN ? OR (dispatch = ? AND evidence = ?)", []string{FleetDispatchPlanning, FleetDispatchReady, FleetDispatchRunning, FleetDispatchPaused},
				FleetDispatchDispatched, FleetEvidenceOpen).Count(&open).Error,
		db.Model(&IntentPermit{}).Where("intent_token = ? AND last_wave_at > ?", permit.IntentToken, now.Add(-interval)).Count(&recent).Error,
		intentWaveCount(db, &today))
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

var intentProtocols = []ledger.DriverProtocol{fleetProtocolIntent, ledger.OutcomeProtocol}

func intentWaveCount(db *gorm.DB, today *int64) error {
	return db.Model(&FleetOperation{}).Where("driver_protocol IN ? AND created_at > ?", intentProtocols, fleetTimestampAfter(db, -24*time.Hour, time.Time{})).Count(today).Error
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

// intentDailyExhausted lists the permit's devices that this intent already wrote as often as its spec
// allows in the last 24 hours, so the plan leaves them out.
func (api *Api) intentDailyExhausted(ctx context.Context, permit *IntentPermit) (map[int64]bool, error) {
	db := api.RDB.DB(ctx)
	var devices []int64
	err := db.Model(&IntentPermitDevice{}).Where("permit_id = ? AND EXISTS (SELECT 1 FROM intent_permits p WHERE p.tenant_id = intent_permit_devices.tenant_id"+
		" AND p.id = intent_permit_devices.permit_id AND "+intentPostsSQL+" >= p.daily_limit)", permit.ID,
		fleetTimestampAfter(db, -24*time.Hour, time.Time{})).Pluck("device_id", &devices).Error
	out := make(map[int64]bool, len(devices))
	for _, id := range devices {
		out[id] = true
	}
	return out, err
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
