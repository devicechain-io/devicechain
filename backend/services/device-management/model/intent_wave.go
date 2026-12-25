// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The limits of an acting intent, beside the ones its own spec sets.
const (
	// intentWaveInterval keeps one intent at the reviewed four waves an hour.
	intentWaveInterval = 15 * time.Minute
	// intentWavesPerTenantDay leaves half of the tenant's daily bulk changes to people.
	intentWavesPerTenantDay = ledger.TenantCreatesPerDay / 2
	// intentWaveSettleSeconds is how long a device may take to report before it counts as unanswered.
	intentWaveSettleSeconds = 3600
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
)

// IntentWaveRequest names the exact approval the automation area has just confirmed. Standing is
// false when the area found that the approval no longer stands, which stops the intent.
type IntentWaveRequest struct {
	IntentID, Epoch            int64
	IntentToken                string
	Version, ApprovalRound     int32
	SpecDigest, ApprovalDigest string
	Standing                   bool
}

// intentThresholds is when a wave of n devices stops the intent: a tenth of them failed, or half of
// them did not answer in time. One failure is always enough in a wave of fewer than twenty.
func intentThresholds(n int) (failed, unanswered int32) {
	return int32(max(1, n/10)), int32(max(1, n/2))
}

// planIntentWave and intentMemberNow are replaced by tests: both read through PostgreSQL only.
var (
	planIntentWave  = (*Api).previewIntentExecution
	intentMemberNow = (*Api).intentMemberOnTx
)

// RunIntentWave starts the next wave of an acting intent if everything allows it, and answers why
// it did not otherwise. The caller confers no authority: a request the stored terms do not cover
// stops the intent, and the wave runs on behalf of the person who started it.
func (api *Api) RunIntentWave(ctx context.Context, r IntentWaveRequest) (string, error) {
	db := api.RDB.DB(ctx)
	row, err := readIntentExecution(db, r.IntentToken, "")
	if err != nil {
		return "", err
	}
	if row == nil || row.State != IntentExecutionActive {
		return IntentExecutionNotActive, nil
	}
	stop, code, err := api.judgeIntentWave(ctx, row, r)
	if err != nil {
		return "", err
	}
	if stop {
		return code, api.stopIntentExecution(ctx, row.IntentToken, code, "")
	}
	if code == "" {
		code, err = api.startIntentWave(ctx, row)
	}
	if code != row.LastCode {
		if uerr := updateIntentExecution(db, row, map[string]any{"last_code": code}); uerr != nil {
			return code, errors.Join(err, uerr)
		}
	}
	return code, err
}

// judgeIntentWave decides whether the intent stops, waits (a code), or may plan a wave (no code).
func (api *Api) judgeIntentWave(ctx context.Context, row *IntentExecution, r IntentWaveRequest) (stop bool, code string, err error) {
	if !api.IntentActing {
		return false, IntentExecutionUnavailable, nil
	}
	if r.IntentID != row.IntentId || r.Version != row.Version || r.Epoch != row.Epoch || r.SpecDigest != row.SpecDigest ||
		r.ApprovalDigest != row.ApprovalDigest || r.ApprovalRound != row.ApprovalRound {
		return true, IntentExecutionTermsChanged, nil
	}
	if !r.Standing {
		return true, IntentExecutionWithdrawn, nil
	}
	db := api.RDB.DB(ctx)
	now, err := fleetDBNow(db)
	if err != nil {
		return false, "", err
	}
	if !now.Before(row.ExpiresAt) {
		return true, IntentExecutionExpired, nil
	}
	policy, err := readIntentExecutionPolicy(db, row.TenantId, false)
	if err != nil {
		return false, "", err
	}
	if !policy.Enabled {
		return true, IntentExecutionTenantOff, nil
	}
	if stop, code, err := api.judgeLastIntentWave(ctx, row); err != nil || code != "" {
		return stop, code, err
	}
	if code, err := api.intentRouteCode(ctx); err != nil || code != "" {
		return false, code, err
	}
	if row.LastWaveAt != nil && now.Before(row.LastWaveAt.Add(intentWaveInterval)) {
		return false, IntentWaveInterval, nil
	}
	var waves int64
	if err := db.Model(&FleetOperation{}).Where("driver_protocol = ? AND created_at > ?", int32(fleetProtocolIntent),
		now.Add(-24*time.Hour)).Count(&waves).Error; err != nil {
		return false, "", err
	}
	if waves >= intentWavesPerTenantDay {
		return false, IntentWaveTenantLimit, nil
	}
	return false, "", nil
}

// judgeLastIntentWave looks at the previous wave's own outcome, so a wave that failed after its
// last line was applied stops the intent as surely as one that paused half way.
func (api *Api) judgeLastIntentWave(ctx context.Context, row *IntentExecution) (stop bool, code string, err error) {
	if row.LastWaveToken == "" {
		return false, "", nil
	}
	op, err := api.fleetOperationByToken(ctx, row.LastWaveToken)
	if err != nil || op == nil || !op.StartedAt.Valid {
		// Reserved, but never started: a crash between the two. Nobody else can start it.
		return false, "", err
	}
	if row.StartedAt != nil && row.LastWaveAt != nil && row.LastWaveAt.Before(*row.StartedAt) {
		// It ran under an earlier approval, which it already stopped or outlived. Only wait for it to end.
		if op.Dispatch == FleetDispatchRunning || op.Dispatch == FleetDispatchPaused || op.Evidence == FleetEvidenceOpen {
			return false, IntentWaveOpen, nil
		}
		return false, "", nil
	}
	db := api.RDB.DB(ctx)
	failed, err := fleetFailureCount(db, op)
	if err != nil {
		return false, "", err
	}
	unanswered, err := fleetAmbiguityCount(db, op)
	if err != nil {
		return false, "", err
	}
	switch {
	case op.FailureThreshold.Valid && failed >= int64(op.FailureThreshold.Int32):
		return true, FleetPauseFailureThreshold, nil
	case op.AmbiguityThreshold.Valid && unanswered >= int64(op.AmbiguityThreshold.Int32):
		return true, FleetPauseAmbiguity, nil
	case op.Dispatch == FleetDispatchAborted:
		return true, IntentWaveAborted, nil
	case op.Dispatch == FleetDispatchPaused && op.PauseReason != FleetPauseUser:
		return true, op.PauseReason, nil
	case op.Dispatch == FleetDispatchRunning, op.Dispatch == FleetDispatchPaused, op.Evidence == FleetEvidenceOpen:
		return false, IntentWaveOpen, nil
	}
	return false, "", nil
}

func (api *Api) startIntentWave(ctx context.Context, row *IntentExecution) (string, error) {
	r, err := row.request()
	if err != nil {
		return IntentWaveFailed, err
	}
	exhausted, err := api.intentDailyExhausted(ctx, row, r.Spec.Reconcile.MaxActuationsPerDevicePerDay)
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
	wave := fmt.Sprintf("intent-%d-%s", row.IntentId, hex.EncodeToString(random))
	if code, err := api.reserveIntentWave(ctx, row, wave); err != nil || code != "" {
		return code, err
	}
	failed, unanswered := intentThresholds(len(plan.Wave))
	rate, settle := int32(1), int32(intentWaveSettleSeconds)
	name := []rune("Intent " + row.IntentToken)
	req := &FleetOperationCreateRequest{Token: wave, Name: string(name[:min(len(name), 128)]), Kind: FleetKindConfigSet, standing: true,
		ConfigSet: &FleetConfigSetIntent{Key: r.Spec.Point.ConfigKey, ValueType: r.Spec.Value.ValueType, Value: r.Spec.Value.Value},
		Safety: FleetSafetyRequest{MaxPostsPerSecond: &rate, FailureThreshold: &failed, AmbiguityThreshold: &unanswered,
			SettleDeadlineSeconds: &settle}}
	for _, m := range plan.Wave {
		req.DeviceTokens = append(req.DeviceTokens, m.Token)
	}
	op, err := api.CreateFleetOperation(ctx, req, fmt.Sprintf("intent:%s@%d", row.IntentToken, row.Version))
	if err != nil {
		return IntentWaveFailed, err
	}
	_, err = api.StartFleetOperation(ctx, wave, op.ContractDigest, FleetApprover{Name: row.StartedBy,
		Authorities: fleetStartAuthorities, Session: row.StartedSession, standing: true})
	if err != nil {
		return IntentWaveFailed, err
	}
	return "", nil
}

// reserveIntentWave is the one place a wave is taken. Two replicas asking at once meet here, and a
// stop that came first wins.
func (api *Api) reserveIntentWave(ctx context.Context, seen *IntentExecution, wave string) (string, error) {
	var code string
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := readIntentExecution(tx, seen.IntentToken, "UPDATE")
		if err != nil {
			return err
		}
		if row == nil || row.State != IntentExecutionActive || row.TermsDigest != seen.TermsDigest {
			code = IntentExecutionNotActive
			return nil
		}
		if row.LastWaveToken != seen.LastWaveToken {
			code = IntentWaveOpen
			return nil
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		return updateIntentExecution(tx, row, map[string]any{"last_wave_at": now, "last_wave_token": wave})
	})
	return code, err
}

// intentDailyExhausted lists the devices this intent already wrote as often as its spec allows in
// the last 24 hours. The count follows the token, so publishing a new version does not reset it.
func (api *Api) intentDailyExhausted(ctx context.Context, row *IntentExecution, limit int64) (map[int64]bool, error) {
	db := api.RDB.DB(ctx)
	now, err := fleetDBNow(db)
	if err != nil {
		return nil, err
	}
	var ops []int64
	// A wave applies its last line within minutes of its creation, so two days cover every post.
	if err := db.Model(&FleetOperation{}).Where("driver_protocol = ? AND created_at > ? AND substr(initiator, 1, ?) = ?",
		int32(fleetProtocolIntent), now.Add(-48*time.Hour), len("intent:"+row.IntentToken+"@"), "intent:"+row.IntentToken+"@").
		Order("id").Limit(2*ledger.TenantCreatesPerDay).Pluck("id", &ops).Error; err != nil || len(ops) == 0 {
		return nil, err
	}
	var devices []int64
	if err := db.Model(&FleetOperationLine{}).Where("operation_id IN ? AND posted_at > ? AND target_id IS NOT NULL", ops, now.Add(-24*time.Hour)).
		Group("target_id").Having("count(*) >= ?", limit).Pluck("target_id", &devices).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(devices))
	for _, id := range devices {
		out[id] = true
	}
	return out, nil
}

// intentLineGate is asked in the transaction that would change the device, after its lock is held.
// It shares the policy and permission rows, so a stop waits for this transaction and every later
// one sees it. A refusal skips the line: nothing failed, the device is left as it was.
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
	tenant, err := intentTenant(tx.Statement.Context)
	if err != nil {
		return nil, err
	}
	policy, err := readIntentExecutionPolicy(tx, tenant, true)
	if err != nil {
		return nil, err
	}
	if !policy.Enabled {
		return skip(IntentExecutionTenantOff)
	}
	row, err := intentExecutionOfWave(tx, op.Token)
	if err != nil {
		return nil, err
	}
	if row == nil || row.State != IntentExecutionActive {
		return skip(IntentExecutionNotActive)
	}
	now, err := fleetDBNow(tx)
	if err != nil {
		return nil, err
	}
	if !now.Before(row.ExpiresAt) {
		return skip(IntentExecutionExpired)
	}
	active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
	if err != nil {
		return nil, err
	}
	if active.Mode == control.ModeEnforce {
		return skip(IntentExecutionClosed)
	}
	code, err := intentMemberNow(api, tx, row, device, line.TargetKey)
	if err != nil {
		return nil, err
	}
	if code != "ELIGIBLE" {
		return skip(code)
	}
	return nil, nil
}

func intentExecutionOfWave(tx *gorm.DB, wave string) (*IntentExecution, error) {
	var rows []IntentExecution
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("last_wave_token = ?", wave).Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// intentMemberOnTx classifies one device of an open wave again, by the rules that planned it: still
// in the group, still different from the declared value, no recent manual write, and no hold or
// claim. The claims lock is the ordinary writer's, so no claim can land between this and the write.
func (api *Api) intentMemberOnTx(tx *gorm.DB, row *IntentExecution, device uint, token string) (string, error) {
	r, err := row.request()
	if err != nil {
		return "", err
	}
	if err := api.lockAttributeControl(tx, device, control.Activation{PolicyStamp: control.PolicyStamp{Tenant: row.TenantId}}); err != nil {
		return "", err
	}
	member, found, err := intentseam.ExecutionRowOf(tx, r.Spec, int64(device))
	if err != nil {
		return "", err
	}
	if !found || member.Token != token {
		return "NOT_A_MEMBER", nil
	}
	var snapshot attributeControlSnapshot
	ctx := controlFactContext(tx.Statement.Context)
	if err := api.readAttributeControlSnapshot(tx.WithContext(ctx), row.TenantId, device, &snapshot); err != nil {
		return "", err
	}
	coverage := snapshot.coverage.Devices[device]
	if coverage == nil {
		return "", errors.New("missing claim coverage for the device")
	}
	m, err := executionMember(ctx, r.Spec, member, snapshot.version.at, coverage, nil, (*ControlClaim).Covers)
	return m.Code, err
}
