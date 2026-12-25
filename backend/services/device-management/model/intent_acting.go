// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The states of an intent's permission to act.
const (
	IntentExecutionOffered = "OFFERED"
	IntentExecutionActive  = "ACTIVE"
	IntentExecutionStopped = "STOPPED"
)

// Why an acting intent stopped, holds, or was refused.
const (
	IntentExecutionUnavailable  = "INTENT_EXECUTION_OFF"
	IntentExecutionTenantOff    = "TENANT_EXECUTION_OFF"
	IntentExecutionClosed       = "DESIRED_CONFIGURATION_CLOSED"
	IntentExecutionTermsChanged = "TERMS_CHANGED"
	IntentExecutionNeedsReview  = "NEW_REVIEW_REQUIRED"
	IntentExecutionWithdrawn    = "APPROVAL_WITHDRAWN"
	IntentExecutionExpired      = "APPROVAL_EXPIRED"
	IntentExecutionNotActive    = "NOT_ACTIVE"
	IntentExecutionUserStop     = "USER"
	intentExecutionConflict     = "ILLEGAL_STATE"
)

// maxIntentApproval is the longest a permission to act may last, whatever its offer says.
const maxIntentApproval = 7 * 24 * time.Hour

// IntentExecutionPolicy is the tenant's own switch. No row reads as off.
type IntentExecutionPolicy struct {
	TenantId  string    `gorm:"primaryKey;size:128;not null"`
	Enabled   bool      `gorm:"not null"`
	ChangedAt time.Time `gorm:"not null"`
	ChangedBy string    `gorm:"size:320;not null"`
}

func (IntentExecutionPolicy) TableName() string { return "intent_execution_policies" }

// IntentExecution is one intent's permission to act, held here and not by the automation area: the
// area's credential may offer the terms of a finished review and ask for the next wave, and neither
// confers authority. A person starts exactly the terms TermsDigest names, under their own sign-in.
type IntentExecution struct {
	TenantId      string `gorm:"primaryKey;size:128;not null"`
	IntentToken   string `gorm:"primaryKey;size:128;not null"`
	IntentId      int64  `gorm:"not null"`
	Version       int32  `gorm:"not null"`
	Epoch         int64  `gorm:"not null"`
	CompilerBuild string `gorm:"size:64;not null"`
	Spec          string `gorm:"type:text;not null"`
	SpecDigest    string `gorm:"size:71;not null"`
	// ApprovalDigest and ApprovalRound name the review. A stopped intent never restarts on the same one.
	ApprovalDigest string    `gorm:"size:71;not null"`
	ApprovalRound  int32     `gorm:"not null"`
	Reviewed       string    `gorm:"type:text;not null"` // the reviewed devices, id and token, ascending
	TermsDigest    string    `gorm:"size:71;not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	OfferedAt      time.Time `gorm:"not null"`

	State          string `gorm:"size:16;not null"`
	StopCode       string `gorm:"size:64;not null;default:''"`
	StartedBy      string `gorm:"size:320;not null;default:''"`
	StartedSession string `gorm:"size:128;not null;default:''"`
	StartedAt      *time.Time
	StoppedBy      string `gorm:"size:320;not null;default:''"`
	StoppedAt      *time.Time

	// LastWaveAt outlives a new review, so stopping and restarting never buys an earlier wave.
	LastWaveAt    *time.Time
	LastWaveToken string `gorm:"size:128;not null;default:''"`
	// LastCode is why the latest request for a wave made none, or empty when it made one.
	LastCode string `gorm:"size:64;not null;default:''"`
}

func (IntentExecution) TableName() string    { return "intent_executions" }
func (e IntentExecution) AuditLabel() string { return e.IntentToken }

func (e *IntentExecution) request() (IntentExecutionRequest, error) {
	r := IntentExecutionRequest{IntentID: e.IntentId, Version: int64(e.Version), Epoch: e.Epoch, CompilerBuild: e.CompilerBuild}
	var err error
	if r.Spec, err = intent.Parse([]byte(e.Spec)); err != nil {
		return r, err
	}
	return r, json.Unmarshal([]byte(e.Reviewed), &r.Reviewed)
}

// IntentExecutionOffer is the terms of one finished review, as the automation area holds them.
type IntentExecutionOffer struct {
	IntentID, Epoch            int64
	IntentToken                string
	Version, ApprovalRound     int32
	CompilerBuild              string
	Spec                       string
	SpecDigest, ApprovalDigest string
	Members                    []int64
	ExpiresAt                  time.Time
}

func intentTenant(ctx context.Context) (string, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return "", core.ErrNoTenant
	}
	return tenant, nil
}

// IntentExecutionPolicy reads the tenant's switch.
func (api *Api) IntentExecutionPolicy(ctx context.Context) (IntentExecutionPolicy, error) {
	tenant, err := intentTenant(ctx)
	if err != nil {
		return IntentExecutionPolicy{}, err
	}
	return readIntentExecutionPolicy(api.RDB.DB(ctx), tenant, false)
}

func readIntentExecutionPolicy(tx *gorm.DB, tenant string, lock bool) (IntentExecutionPolicy, error) {
	out := IntentExecutionPolicy{}
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "SHARE"})
	}
	err := tx.Where("tenant_id = ?", tenant).Limit(1).Find(&out).Error
	out.TenantId = tenant
	return out, err
}

// SetIntentExecutionPolicy turns the tenant's switch. Turning it off stops every acting intent, so
// turning it on again starts none of them.
func (api *Api) SetIntentExecutionPolicy(ctx context.Context, enabled bool, actor string) (IntentExecutionPolicy, error) {
	tenant, err := intentTenant(ctx)
	if err != nil {
		return IntentExecutionPolicy{}, err
	}
	if enabled && !api.IntentActing {
		return IntentExecutionPolicy{}, fleetErr(IntentExecutionUnavailable, "acting intents are not enabled on this instance")
	}
	out := IntentExecutionPolicy{TenantId: tenant, Enabled: enabled, ChangedBy: actor}
	var waves []string
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if out.ChangedAt, err = fleetDBNow(tx); err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "tenant_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "changed_at", "changed_by"})}).Create(&out).Error; err != nil {
			return err
		}
		if enabled {
			return nil
		}
		waves, err = stopIntentExecutions(tx, tx.Where("tenant_id = ?", tenant), IntentExecutionTenantOff, actor)
		return err
	})
	if err != nil {
		return IntentExecutionPolicy{}, err
	}
	api.abortIntentWaves(ctx, waves, actor)
	return out, nil
}

// IntentExecution reads one intent's permission, or nil when none was ever offered.
func (api *Api) IntentExecution(ctx context.Context, token string) (*IntentExecution, error) {
	return readIntentExecution(api.RDB.DB(ctx), token, "")
}

func readIntentExecution(tx *gorm.DB, token, lock string) (*IntentExecution, error) {
	if lock != "" {
		tx = tx.Clauses(clause.Locking{Strength: lock})
	}
	var rows []IntentExecution
	if err := tx.Where("intent_token = ?", token).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// OfferIntentExecution stores the terms a person may then start. It starts nothing. The reviewed
// device ids are paired with their current tokens here, so a token moved to another device later
// is not a reviewed device.
func (api *Api) OfferIntentExecution(ctx context.Context, o IntentExecutionOffer) (*IntentExecution, error) {
	tenant, err := intentTenant(ctx)
	if err != nil {
		return nil, err
	}
	if !api.IntentActing {
		return nil, fleetErr(IntentExecutionUnavailable, "acting intents are not enabled on this instance")
	}
	row, err := api.intentExecutionTerms(ctx, tenant, o)
	if err != nil {
		return nil, err
	}
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		policy, err := readIntentExecutionPolicy(tx, tenant, true)
		if err != nil {
			return err
		}
		if !policy.Enabled {
			return fleetErr(IntentExecutionTenantOff, "this tenant does not allow intents to act")
		}
		if row.OfferedAt, err = fleetDBNow(tx); err != nil {
			return err
		}
		if limit := row.OfferedAt.Add(maxIntentApproval); row.ExpiresAt.After(limit) {
			row.ExpiresAt = limit
		}
		if !row.OfferedAt.Before(row.ExpiresAt) {
			return fleetErr(IntentExecutionExpired, "this approval has expired")
		}
		old, err := readIntentExecution(tx, o.IntentToken, "UPDATE")
		if err != nil {
			return err
		}
		if old == nil {
			return tx.Create(row).Error
		}
		same := old.ApprovalDigest == row.ApprovalDigest && old.ApprovalRound == row.ApprovalRound
		switch {
		case old.State == IntentExecutionActive && !same:
			return fleetErr(intentExecutionConflict, "this intent is acting under another approval; stop it first")
		case old.State == IntentExecutionStopped && same:
			return fleetErr(IntentExecutionNeedsReview, "this approval was already used and stopped (%s); a new review is required", old.StopCode)
		case same:
			row = old
			return nil
		}
		row.LastWaveAt, row.LastWaveToken = old.LastWaveAt, old.LastWaveToken
		return tx.Where("tenant_id = ? AND intent_token = ?", tenant, row.IntentToken).Select("*").Updates(row).Error
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (api *Api) intentExecutionTerms(ctx context.Context, tenant string, o IntentExecutionOffer) (*IntentExecution, error) {
	invalid := func(err error) error {
		return fleetErr(FleetCodeInvalidRequest, "the offered terms are not valid: %s", err)
	}
	spec, err := intent.Parse([]byte(o.Spec))
	if err != nil {
		return nil, invalid(err)
	}
	if digest, err := intent.SpecDigest(spec); err != nil || digest != o.SpecDigest {
		return nil, invalid(errors.New("the spec does not match its digest"))
	}
	if core.ValidateToken(o.IntentToken) != nil || o.ApprovalRound < 1 || len(o.ApprovalDigest) != 71 {
		return nil, invalid(errors.New("an intent token and the exact approval are required"))
	}
	ids := make([]uint, 0, len(o.Members))
	for _, id := range o.Members {
		ids = append(ids, uint(id))
	}
	devices, err := rdb.FindByIds[Device](api.RDB.DB(ctx).Select("id", "token"), ids)
	if err != nil {
		return nil, err
	}
	tokens := make(map[uint]string, len(devices))
	for _, d := range devices {
		tokens[d.ID] = d.Token
	}
	// A device deleted since the review is simply not a member any more.
	r := IntentExecutionRequest{IntentID: o.IntentID, Version: int64(o.Version), Epoch: o.Epoch, CompilerBuild: o.CompilerBuild, Spec: spec}
	for _, id := range ids {
		if token, ok := tokens[id]; ok {
			r.Reviewed = append(r.Reviewed, ExecutionIdentity{DeviceID: int64(id), Token: token})
		}
	}
	if err := r.validate(); err != nil {
		return nil, invalid(err)
	}
	reviewed, err := json.Marshal(r.Reviewed)
	if err != nil {
		return nil, err
	}
	digest, err := ledger.Digest(struct {
		Kind, Tenant, Token, ApprovalDigest string
		ApprovalRound                       int32
		ExpiresAt                           time.Time
		Request                             IntentExecutionRequest
	}{"intent.execution", tenant, o.IntentToken, o.ApprovalDigest, o.ApprovalRound, o.ExpiresAt.UTC(), r})
	if err != nil {
		return nil, err
	}
	return &IntentExecution{TenantId: tenant, IntentToken: o.IntentToken, IntentId: o.IntentID, Version: o.Version, Epoch: o.Epoch,
		CompilerBuild: o.CompilerBuild, Spec: o.Spec, SpecDigest: o.SpecDigest, ApprovalDigest: o.ApprovalDigest,
		ApprovalRound: o.ApprovalRound, Reviewed: string(reviewed), TermsDigest: digest, ExpiresAt: o.ExpiresAt.UTC(),
		State: IntentExecutionOffered}, nil
}

// StartIntentExecution lets the offered intent act, on the strength of the terms digest the person
// presents. The person becomes the one every wave runs on behalf of, and must keep the authorities.
func (api *Api) StartIntentExecution(ctx context.Context, token, termsDigest string, by FleetApprover) (*IntentExecution, error) {
	tenant, err := intentTenant(ctx)
	if err != nil {
		return nil, err
	}
	if !api.IntentActing {
		return nil, fleetErr(IntentExecutionUnavailable, "acting intents are not enabled on this instance")
	}
	if _, _, err := api.fleetSecondFactor(ctx, "letting an intent act", "started"); err != nil {
		return nil, err
	}
	if code, err := api.intentRouteCode(ctx); err != nil {
		return nil, err
	} else if code != "" {
		return nil, fleetErr(code, "desired configuration is closed for this tenant while it enforces claims, so an intent cannot act")
	}
	var row *IntentExecution
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		policy, err := readIntentExecutionPolicy(tx, tenant, true)
		if err != nil {
			return err
		}
		if !policy.Enabled {
			return fleetErr(IntentExecutionTenantOff, "this tenant does not allow intents to act")
		}
		if row, err = readIntentExecution(tx, token, "UPDATE"); err != nil {
			return err
		}
		if row == nil {
			return rdb.NewNotFound("no approved terms are offered for this intent")
		}
		if row.TermsDigest != termsDigest {
			return fleetErr(IntentExecutionTermsChanged, "the terms digest presented is not the current one; read the terms again")
		}
		if row.State != IntentExecutionOffered {
			return fleetErr(intentExecutionConflict, "this intent is %s, not waiting to start", row.State)
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		if !now.Before(row.ExpiresAt) {
			return fleetErr(IntentExecutionExpired, "this approval has expired")
		}
		row.State, row.StartedBy, row.StartedSession, row.StartedAt = IntentExecutionActive, by.Name, by.Session, &now
		return updateIntentExecution(tx, row, map[string]any{"state": row.State, "started_by": by.Name,
			"started_session": by.Session, "started_at": now, "last_code": ""})
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

func updateIntentExecution(tx *gorm.DB, row *IntentExecution, changes map[string]any) error {
	return tx.Model(&IntentExecution{}).Where("tenant_id = ? AND intent_token = ?", row.TenantId, row.IntentToken).Updates(changes).Error
}

// StopIntentExecution ends the intent's permission. It takes the row lock every line of its waves
// shares, so once it returns no further device is changed. The open wave is then aborted.
func (api *Api) StopIntentExecution(ctx context.Context, token, actor string) (*IntentExecution, error) {
	if err := api.stopIntentExecution(ctx, token, IntentExecutionUserStop, actor); err != nil {
		return nil, err
	}
	row, err := api.IntentExecution(ctx, token)
	if err == nil && row == nil {
		err = rdb.NewNotFound("this intent was never allowed to act")
	}
	return row, err
}

func (api *Api) stopIntentExecution(ctx context.Context, token, code, actor string) error {
	var waves []string
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		waves, err = stopIntentExecutions(tx, tx.Where("intent_token = ?", token), code, actor)
		return err
	})
	if err == nil {
		api.abortIntentWaves(ctx, waves, actor)
	}
	return err
}

// stopIntentExecutions stops the scope's rows and answers their latest waves. The reviewed device list
// goes with the permission: it is of no further use, and it names devices.
func stopIntentExecutions(tx, scope *gorm.DB, code, actor string) ([]string, error) {
	var rows []IntentExecution
	if err := scope.Clauses(clause.Locking{Strength: "UPDATE"}).Where("state <> ?", IntentExecutionStopped).
		Order("intent_token").Find(&rows).Error; err != nil {
		return nil, err
	}
	now, err := fleetDBNow(tx)
	if err != nil {
		return nil, err
	}
	var waves []string
	for i := range rows {
		if err := updateIntentExecution(tx, &rows[i], map[string]any{"state": IntentExecutionStopped, "stop_code": code,
			"stopped_by": actor, "stopped_at": now, "reviewed": "[]"}); err != nil {
			return nil, err
		}
		if rows[i].LastWaveToken != "" {
			waves = append(waves, rows[i].LastWaveToken)
		}
	}
	return waves, nil
}

// abortIntentWaves tidies up after a stop. The stop itself already holds: every line asks for the
// permission again. A wave that is finished, or that this cannot abort now, is left as it is.
func (api *Api) abortIntentWaves(ctx context.Context, waves []string, actor string) {
	for _, wave := range waves {
		if _, err := api.AbortFleetOperation(ctx, wave, actor); err != nil && !isStaleDecision(err) && !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Warn().Err(err).Str("bulkChange", wave).Msg("Unable to abort a stopped intent's bulk change; its remaining lines are skipped instead")
		}
	}
}

// intentRouteCode answers why the tenant's desired configuration is closed to acting intents, or
// empty when it is open. An unknown answer is an error, never open.
func (api *Api) intentRouteCode(ctx context.Context) (string, error) {
	enforced, err := api.ControlEnforced(ctx)
	if err != nil {
		return "", fmt.Errorf("the tenant's claims policy could not be confirmed: %w", err)
	}
	if enforced {
		return IntentExecutionClosed, nil
	}
	db := api.RDB.DB(ctx)
	err = db.Transaction(func(tx *gorm.DB) error { return intentRouteFence(tx, RouteDesiredConfiguration) }, routeTxOptions(db)...)
	if errors.Is(err, ErrDeviceRouteExcluded) {
		return IntentExecutionClosed, nil
	}
	return "", err
}

// intentRouteFence is replaced by tests: the closure record exists on PostgreSQL only.
var intentRouteFence = fenceDeviceRoute
