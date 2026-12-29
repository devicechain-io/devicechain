// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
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
	// IntentExecutionUnconfirmed: started, and the approval is not confirmed yet since.
	IntentExecutionUnconfirmed = "AWAITING_CONFIRMATION"
	// The next two close a permit: a counted reviewer no longer qualifies, or the reviewed plan is not the latest.
	IntentExecutionReviewerLost = "REVIEWER_LOST"
	IntentExecutionPlanChanged  = "PLAN_CHANGED"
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

// IntentTerms are what people reviewed, and what a permit lets happen: this publication, this value,
// these devices, under this approval.
type IntentTerms struct {
	IntentToken    string    `gorm:"size:128;not null"`
	IntentId       int64     `gorm:"not null"`
	Version        int32     `gorm:"not null"`
	Epoch          int64     `gorm:"not null"`
	CompilerBuild  string    `gorm:"size:64;not null"`
	Spec           string    `gorm:"type:text;not null"`
	SpecDigest     string    `gorm:"size:71;not null"`
	ApprovalDigest string    `gorm:"size:71;not null"`
	ApprovalRound  int32     `gorm:"not null"`
	Reviewers      string    `gorm:"type:text;not null"` // sign-in names with the identity incarnation that voted
	TermsDigest    string    `gorm:"size:71;not null"`
	DeviceCount    int32     `gorm:"not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	OfferedAt      time.Time `gorm:"not null"`
}

// IntentOffer is terms that wait for a person to start them. It permits nothing.
type IntentOffer struct {
	TenantId string `gorm:"primaryKey;size:128;not null"`
	Token    string `gorm:"primaryKey;size:128;not null"`
	IntentTerms
	Reviewed string `gorm:"type:text;not null"` // the reviewed devices, id and token, ascending
}

func (IntentOffer) TableName() string    { return "intent_offers" }
func (o IntentOffer) AuditLabel() string { return o.Token }

// IntentPermit is one person's decision to let one approval act. Every bulk change of the intent, and
// each of its lines, names the permit it runs under, and the statement that marks a line posted requires
// that permit to be open and to hold the line's device. A permit is never reopened and an approval
// never opens a second one.
type IntentPermit struct {
	ID       uint   `gorm:"primarykey"`
	TenantId string `gorm:"size:128;not null"`
	IntentTerms
	DailyLimit     int64     `gorm:"not null"`
	StartedBy      string    `gorm:"size:320;not null"`
	StartedSession string    `gorm:"size:128;not null"`
	StartedAt      time.Time `gorm:"not null"`
	// LeaseUntil is null until the approval was first confirmed after the start.
	LeaseUntil *time.Time

	LastWaveAt    *time.Time
	LastWaveToken string `gorm:"size:128;not null;default:''"`
	// LastCode is why the latest request for a wave made none, or empty when it made one.
	LastCode string `gorm:"size:64;not null;default:''"`

	ClosedAt *time.Time
	StopCode string `gorm:"size:64;not null;default:''"`
	ClosedBy string `gorm:"size:320;not null;default:''"`
}

func (IntentPermit) TableName() string    { return "intent_permits" }
func (p IntentPermit) AuditLabel() string { return p.IntentToken }

// intentPermitRuntime is the part of a permit that changes every minute and decides nothing new, so it
// is not journaled.
type intentPermitRuntime struct {
	ID         uint
	TenantId   string
	LeaseUntil *time.Time
	LastCode   string
}

func (intentPermitRuntime) TableName() string { return "intent_permits" }
func (intentPermitRuntime) AuditExempt() bool { return true }

// IntentPermitDevice is one reviewed device of an open permit. Closing the permit deletes them.
type IntentPermitDevice struct {
	TenantId    string `gorm:"primaryKey;size:128;not null"`
	PermitId    int64  `gorm:"primaryKey;autoIncrement:false"`
	DeviceId    int64  `gorm:"primaryKey;autoIncrement:false"`
	Incarnation int64  `gorm:"not null"`
	ConfigKey   *string
	Token       string `gorm:"size:128;not null"`
}

func (IntentPermitDevice) TableName() string { return "intent_permit_devices" }
func (IntentPermitDevice) AuditExempt() bool { return true }

// IntentExecution is what a person sees of one intent: terms waiting to be started, or its latest permit.
type IntentExecution struct {
	IntentTerms
	State  string
	Permit IntentPermit // zero while the terms only wait
}

func (o *IntentOffer) view() *IntentExecution {
	return &IntentExecution{IntentTerms: o.IntentTerms, State: IntentExecutionOffered}
}

func (p *IntentPermit) view() *IntentExecution {
	out := &IntentExecution{IntentTerms: p.IntentTerms, State: IntentExecutionActive, Permit: *p}
	if p.ClosedAt != nil {
		out.State = IntentExecutionStopped
	}
	return out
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
	Reviewers                  []PrincipalIncarnation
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
		if err := tx.Where("tenant_id = ?", tenant).Delete(&IntentOffer{}).Error; err != nil {
			return err
		}
		if err := CloseOutcomePermits(tx, tx.Where("tenant_id = ? AND revoked_at IS NULL", tenant), IntentExecutionTenantOff); err != nil {
			return err
		}
		waves, err = closeIntentPermits(tx, tx.Where("tenant_id = ?", tenant), IntentExecutionTenantOff, actor)
		return err
	})
	if err != nil {
		return IntentExecutionPolicy{}, err
	}
	api.abortIntentWaves(ctx, waves, actor)
	return out, nil
}

// IntentExecution reads the terms that wait to be started or, when none do, the latest permit. It is nil
// when no terms were ever offered.
func (api *Api) IntentExecution(ctx context.Context, token string) (*IntentExecution, error) {
	db := api.RDB.DB(ctx)
	offer, err := readIntentOffer(db, token)
	if err != nil {
		return nil, err
	}
	if offer != nil {
		return offer.view(), nil
	}
	permit, err := oneIntentPermit(db.Where("intent_token = ?", token).Order("id DESC"))
	if err != nil || permit == nil {
		return nil, err
	}
	return permit.view(), nil
}

// IntentPermits lists the tenant's open permits, for the automation area to confirm each approval.
func (api *Api) IntentPermits(ctx context.Context) ([]IntentPermit, error) {
	var rows []IntentPermit
	return rows, api.RDB.DB(ctx).Where("closed_at IS NULL").Order("id").Find(&rows).Error
}

func readIntentOffer(tx *gorm.DB, token string) (*IntentOffer, error) {
	var rows []IntentOffer
	if err := tx.Where("token = ?", token).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func oneIntentPermit(q *gorm.DB) (*IntentPermit, error) {
	var rows []IntentPermit
	if err := q.Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// checkIntentApprovalUnused refuses an approval that ever opened a permit, whatever was offered since,
// and any approval while the intent acts under another. The two unique keys of intent_permits decide a race.
func checkIntentApprovalUnused(tx *gorm.DB, token, digest string) error {
	used, err := oneIntentPermit(tx.Where("approval_digest = ?", digest))
	if err != nil {
		return err
	}
	if used != nil {
		return fleetErr(IntentExecutionNeedsReview, "this approval was already used; a new review is required")
	}
	open, err := oneIntentPermit(tx.Where("intent_token = ? AND closed_at IS NULL", token))
	if err == nil && open != nil {
		err = fleetErr(intentExecutionConflict, "this intent is acting under another approval; stop it first")
	}
	return err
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
		if err := requireIntentPolicy(tx, tenant); err != nil {
			return err
		}
		if err := checkIntentApprovalUnused(tx, row.Token, row.ApprovalDigest); err != nil {
			return err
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
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(row).Error
	})
	if err != nil {
		return nil, err
	}
	return row.view(), nil
}

// requireIntentPolicy shares the tenant's switch, so turning it off waits for this transaction and
// then closes what it opened.
func requireIntentPolicy(tx *gorm.DB, tenant string) error {
	policy, err := readIntentExecutionPolicy(tx, tenant, true)
	if err == nil && !policy.Enabled {
		err = fleetErr(IntentExecutionTenantOff, "this tenant does not allow intents to act")
	}
	return err
}

func (api *Api) intentExecutionTerms(ctx context.Context, tenant string, o IntentExecutionOffer) (*IntentOffer, error) {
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
	if len(o.Reviewers) == 0 || slices.ContainsFunc(o.Reviewers, func(p PrincipalIncarnation) bool { return p.Principal == "" || p.Incarnation == "" }) {
		return nil, invalid(errors.New("every reviewer's identity is required"))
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
	reviewers, err := json.Marshal(o.Reviewers)
	if err != nil {
		return nil, err
	}
	digest, err := ledger.Digest(struct {
		Kind, Tenant, Token, ApprovalDigest string
		ApprovalRound                       int32
		Reviewers                           []PrincipalIncarnation
		ExpiresAt                           time.Time
		Request                             IntentExecutionRequest
	}{"intent.execution", tenant, o.IntentToken, o.ApprovalDigest, o.ApprovalRound, o.Reviewers, o.ExpiresAt.UTC(), r})
	if err != nil {
		return nil, err
	}
	return &IntentOffer{TenantId: tenant, Token: o.IntentToken, Reviewed: string(reviewed),
		IntentTerms: IntentTerms{IntentToken: o.IntentToken, IntentId: o.IntentID, Version: o.Version, Epoch: o.Epoch,
			CompilerBuild: o.CompilerBuild, Spec: o.Spec, SpecDigest: o.SpecDigest, ApprovalDigest: o.ApprovalDigest,
			ApprovalRound: o.ApprovalRound, Reviewers: string(reviewers), TermsDigest: digest,
			DeviceCount: int32(len(r.Reviewed)), ExpiresAt: o.ExpiresAt.UTC()}}, nil
}

// intentReviewAuthorities are what a reviewer had to hold to vote, and must keep while the intent acts.
var intentReviewAuthorities = []string{string(auth.IntentRead), string(auth.DeviceRead), string(auth.DeviceWrite), string(auth.FleetOperate)}

// intentStartAuthorities are what the person who starts an intent must hold, and must keep while it acts.
const intentStartAuthorities = string(auth.IntentActuationPolicy) + " " + fleetStartAuthorities

// checkIntentReviewers confirms that every person whose vote counted still qualifies. It is bound to the
// identity that voted, so it survives a sign-out, and not a lost role, a reset or a deleted identity.
func (api *Api) checkIntentReviewers(ctx context.Context, terms *IntentTerms) error {
	var reviewers []PrincipalIncarnation
	if err := json.Unmarshal([]byte(terms.Reviewers), &reviewers); err != nil {
		return err
	}
	approvers := make([]reviewApprover, len(reviewers))
	for i, p := range reviewers {
		approvers[i] = reviewApprover{Sub: p.Principal, Incarnation: p.Incarnation}
	}
	return api.checkStandingOf(ctx, approvers, intentReviewAuthorities)
}

// IntentStarter checks the process switch and personal sign-in for either kind of intent.
func (api *Api) IntentStarter(ctx context.Context) (*auth.Claims, error) {
	if !api.IntentActing {
		return nil, fleetErr(IntentExecutionUnavailable, "acting intents are not enabled on this instance")
	}
	claims, _, err := api.fleetSecondFactor(ctx, "letting an intent act", "started")
	return claims, err
}

// StartIntentExecution opens the permit for the offered terms, on the strength of the terms digest the
// person presents. The person becomes the one every wave runs on behalf of, and must keep the
// authorities. Nothing is changed until the automation area has confirmed the approval once more.
func (api *Api) StartIntentExecution(ctx context.Context, token, termsDigest string, by FleetApprover) (*IntentExecution, error) {
	tenant, err := intentTenant(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := api.IntentStarter(ctx); err != nil {
		return nil, err
	}
	if code, err := api.intentRouteCode(ctx); err != nil {
		return nil, err
	} else if code != "" {
		return nil, fleetErr(code, "desired configuration is closed for this tenant while it enforces claims, so an intent cannot act")
	}
	offered := func(tx *gorm.DB) (*IntentOffer, error) {
		offer, err := readIntentOffer(tx, token)
		switch {
		case err != nil:
			return nil, err
		case offer == nil:
			return nil, fleetErr(intentExecutionConflict, "no approved terms wait to be started for this intent")
		case offer.TermsDigest != termsDigest:
			return nil, fleetErr(IntentExecutionTermsChanged, "the terms digest presented is not the current one; read the terms again")
		}
		return offer, nil
	}
	offer, err := offered(api.RDB.DB(ctx))
	if err != nil {
		return nil, err
	}
	if err := api.checkIntentReviewers(ctx, &offer.IntentTerms); err != nil {
		return nil, err
	}
	var permit *IntentPermit
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireIntentPolicy(tx, tenant); err != nil {
			return err
		}
		if offer, err = offered(tx.Clauses(clause.Locking{Strength: "UPDATE"})); err != nil {
			return err
		}
		if err := checkIntentApprovalUnused(tx, token, offer.ApprovalDigest); err != nil {
			return err
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		if !now.Before(offer.ExpiresAt) {
			return fleetErr(IntentExecutionExpired, "this approval has expired")
		}
		permit, err = openIntentPermit(tx, offer, by, now)
		return err
	})
	if rdb.IsUniqueViolation(err) {
		return nil, fleetErr(intentExecutionConflict, "this intent was started at the same time, or another started intent already holds this setting on one of its devices")
	}
	if err != nil {
		return nil, err
	}
	return permit.view(), nil
}

func openIntentPermit(tx *gorm.DB, offer *IntentOffer, by FleetApprover, now time.Time) (*IntentPermit, error) {
	spec, err := intent.Parse([]byte(offer.Spec))
	if err != nil {
		return nil, err
	}
	var reviewed []ExecutionIdentity
	if err := json.Unmarshal([]byte(offer.Reviewed), &reviewed); err != nil {
		return nil, err
	}
	permit := &IntentPermit{TenantId: offer.TenantId, IntentTerms: offer.IntentTerms, DailyLimit: spec.Reconcile.MaxActuationsPerDevicePerDay,
		StartedBy: by.Name, StartedSession: by.Session, StartedAt: now, LastCode: IntentExecutionUnconfirmed}
	if err := tx.Create(permit).Error; err != nil {
		return nil, err
	}
	devices := make([]IntentPermitDevice, len(reviewed))
	for i, d := range reviewed {
		devices[i] = IntentPermitDevice{TenantId: offer.TenantId, PermitId: int64(permit.ID), DeviceId: d.DeviceID,
			Incarnation: deviceIncarnationOf(uint(d.DeviceID)), Token: d.Token, ConfigKey: &spec.Point.ConfigKey}
	}
	if err := tx.CreateInBatches(&devices, fleetLinesPerInsert).Error; err != nil {
		return nil, err
	}
	return permit, tx.Where("token = ?", offer.Token).Delete(&IntentOffer{}).Error
}

// StopIntentExecution closes the intent's permit and withdraws terms that wait. It takes the row lock
// every line of its waves shares, so once it returns no further device is changed. The open wave is
// then aborted.
func (api *Api) StopIntentExecution(ctx context.Context, token, actor string) (*IntentExecution, error) {
	before, err := api.IntentExecution(ctx, token)
	if err != nil {
		return nil, err
	}
	if before == nil {
		return nil, rdb.NewNotFound("this intent was never allowed to act")
	}
	err = api.closeIntentPermit(ctx, IntentExecutionUserStop, actor, func(tx *gorm.DB) (*gorm.DB, error) {
		return tx.Where("intent_token = ?", token), tx.Where("token = ?", token).Delete(&IntentOffer{}).Error
	})
	if err != nil {
		return nil, err
	}
	after, err := api.IntentExecution(ctx, token)
	if err != nil || after != nil {
		return after, err
	}
	before.State, before.Permit.StopCode = IntentExecutionStopped, IntentExecutionUserStop
	return before, nil
}

// closeIntentPermit closes the open permits scope names, then aborts what they had started.
func (api *Api) closeIntentPermit(ctx context.Context, code, actor string, scope func(*gorm.DB) (*gorm.DB, error)) error {
	var waves []string
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		q, err := scope(tx)
		if err != nil {
			return err
		}
		waves, err = closeIntentPermits(tx, q, code, actor)
		return err
	})
	if err == nil {
		api.abortIntentWaves(ctx, waves, actor)
	}
	return err
}

// WithdrawIntentPermits closes every named permit that is still open, in one transaction: once it returns,
// none of them changes another device. The expiry sweep aborts what they left open.
func (api *Api) WithdrawIntentPermits(ctx context.Context, ids []uint) error {
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := closeIntentPermits(tx, tx.Where("id IN ?", ids), IntentExecutionWithdrawn, "")
		return err
	})
}

// closeIntentPermits closes the scope's open permits for good and answers their latest waves. The device
// list goes with the permission: it is of no further use, and it names devices.
func closeIntentPermits(tx, scope *gorm.DB, code, actor string) ([]string, error) {
	var rows []IntentPermit
	if err := scope.Clauses(clause.Locking{Strength: "UPDATE"}).Where("closed_at IS NULL").Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	now, err := fleetDBNow(tx)
	if err != nil {
		return nil, err
	}
	var waves []string
	for i := range rows {
		if err := tx.Model(&rows[i]).Updates(map[string]any{"closed_at": now, "stop_code": code, "closed_by": actor}).Error; err != nil {
			return nil, err
		}
		if err := tx.Where("permit_id = ?", rows[i].ID).Delete(&IntentPermitDevice{}).Error; err != nil {
			return nil, err
		}
		if rows[i].LastWaveToken != "" {
			waves = append(waves, rows[i].LastWaveToken)
		}
	}
	return waves, nil
}

// abortIntentWaves tidies up after a stop. The stop itself already holds: no line is
// posted under a closed permit. A wave that is finished, or that this cannot abort now, is left as it is.
func (api *Api) abortIntentWaves(ctx context.Context, waves []string, actor string) {
	for _, wave := range waves {
		if _, err := api.abortFleetOperation(ctx, wave, actor, false); err != nil && !isStaleDecision(err) && !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Warn().Err(err).Str("bulkChange", wave).Msg("Unable to abort a stopped intent's bulk change; its remaining lines are skipped instead")
		}
	}
}

// intentStrandedWaves selects the unfinished waves of closed permits: they were withdrawn, or a crash
// lost the abort that follows a stop. They write nothing, but no later approval of the intent makes a wave beside them.
func intentStrandedWaves(db *gorm.DB, _ time.Time) *gorm.DB {
	return db.Where("dispatch IN ? AND (EXISTS (SELECT 1 FROM intent_permits p WHERE p.tenant_id = fleet_operations.tenant_id"+
		" AND p.id = fleet_operations.intent_permit_id AND p.closed_at IS NOT NULL) OR EXISTS (SELECT 1 FROM outcome_offers o"+
		" WHERE o.tenant_id = fleet_operations.tenant_id AND o.permit_id = fleet_operations.intent_permit_id AND o.closed_at IS NOT NULL))",
		[]string{FleetDispatchReady, FleetDispatchRunning, FleetDispatchPaused})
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
