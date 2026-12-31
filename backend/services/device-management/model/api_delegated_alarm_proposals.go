// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const delegatedAlarmAckV1 actiongate.Kind = "DELEGATED_ALARM_ACK_V1"

var (
	errDelegatedAlarmTarget = errors.New("a delegated ACK target is unavailable")
	errDelegatedAlarmDigest = errors.New("delegated ACK preview has changed")
)

// DelegatedAlarmAuthority checks the original caller's live console session, explicit
// delegation grant and enabled membership for the selected customer in the context's
// tenant. A successful answer supplies that membership's stable identity and the
// customer review policy, with signed evidence of the proposer binding.
type DelegatedAlarmAuthority interface {
	AuthorizeDelegatedAlarm(ctx context.Context, customer string) (DelegatedAlarmGrant, error)
}

type DelegatedAlarmGrant struct {
	Membership       string
	Review           approval.Approvers
	TTLSeconds       int64
	ProposalsPerHour int
	ProposerProof    string
	// ProofExpiresAt is when the proposer proof lapses. A receipt never outlives it: review
	// presents the proof, and an expired one is refused.
	ProofExpiresAt time.Time
}

type DelegatedAlarmACKRequest struct {
	Customer    string
	AlarmTokens []string
	Rationale   string
}

type alarmCycle struct {
	AlarmID  uint      `json:"alarmId"`
	RaisedAt time.Time `json:"raisedAt"`
	// ContributorVersion advances on every change to the alarm's contributor set, a
	// reactivation included. RaisedAt alone can repeat: a delayed raise from another rule
	// can open a fresh cycle on the same row with the same event time.
	ContributorVersion uint `json:"contributorVersion"`
}

func cycleOfAlarm(a *Alarm) alarmCycle {
	return alarmCycle{AlarmID: a.ID, RaisedAt: a.RaisedTime.UTC(), ContributorVersion: a.ContributorVersion}
}

type delegatedAlarmTarget struct {
	AlarmToken string `json:"alarmToken"`
	alarmCycle
	DeviceToken string `json:"deviceToken"`
	DeviceID    uint   `json:"deviceId"` // Device recreation always allocates a new row ID.
}

type delegatedAlarmTerms struct {
	Protocol         actiongate.Kind        `json:"protocol"`
	Tenant           string                 `json:"tenant"`
	Customer         string                 `json:"customer"`
	Membership       string                 `json:"membership"`
	Principal        string                 `json:"principal"`
	Session          string                 `json:"session"`
	Targets          []delegatedAlarmTarget `json:"targets"`
	Rationale        string                 `json:"rationale"`
	Review           approval.Approvers     `json:"review"`
	TTLSeconds       int64                  `json:"ttlSeconds"`
	ProposalsPerHour int                    `json:"proposalsPerHour"`
}

type DelegatedAlarmPreview struct {
	Terms  delegatedAlarmTerms
	Digest string
}

type delegatedAlarmCaller struct {
	tenant, customer, principal, session string
	grant                                DelegatedAlarmGrant
	claims                               *auth.Claims
}

// forTargets is set by preview, submit and review, which need every target visible: a caller without
// alarm:read is refused there before user-management is asked. Receipt reads leave it unset,
// since a receipt stays listed with its targets withheld.
func delegatedAlarmSession(ctx context.Context, customer string, grant auth.Authority, forTargets bool) (delegatedAlarmCaller, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	tenant, hasTenant := core.TenantFromContext(ctx)
	scope, scoped := auth.ScopeFromContext(ctx)
	if !ok || !hasTenant || core.IsSystemContext(ctx) || claims.Tenant != tenant ||
		claims.TokenType != auth.TokenTypeAccess || claims.ActingAsSuperuser ||
		claims.Username == "" || claims.SessionID == "" ||
		strings.HasPrefix(claims.Username, auth.ServiceAccountSubjectPrefix) ||
		strings.HasPrefix(claims.Subject, auth.ServiceAccountSubjectPrefix) ||
		claims.ClientId != "" || claims.Scope != "" || len(claims.Audience) != 0 ||
		!scoped || core.ValidateToken(customer) != nil ||
		!slices.Contains(scope.Anchors(), auth.AnchorKindCustomer+":"+customer) {
		return delegatedAlarmCaller{}, auth.ErrForbidden
	}
	// The explicit console grant comes first, before any remote lookup or ledger read.
	// HasAuthority restricts it to the person's own session and does not honor "*".
	if !claims.HasAuthority(grant) {
		return delegatedAlarmCaller{}, auth.ErrForbidden
	}
	if forTargets {
		if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
			if errors.Is(err, auth.ErrForbidden) {
				return delegatedAlarmCaller{}, errDelegatedAlarmTarget
			}
			return delegatedAlarmCaller{}, err
		}
	}
	return delegatedAlarmCaller{
		tenant: tenant, customer: customer, principal: claims.Username, session: string(claims.SessionID), claims: claims,
	}, nil
}

func (api *Api) authorizeDelegatedAlarm(ctx context.Context, customer string, forTargets bool) (delegatedAlarmCaller, error) {
	caller, err := delegatedAlarmSession(ctx, customer, auth.AlarmDelegatedAckPropose, forTargets)
	if err != nil {
		return delegatedAlarmCaller{}, err
	}
	if api.DelegatedAlarmAuthority == nil {
		return delegatedAlarmCaller{}, actiongate.ErrPolicyUnavailable
	}
	grant, err := api.DelegatedAlarmAuthority.AuthorizeDelegatedAlarm(ctx, customer)
	if err != nil {
		return delegatedAlarmCaller{}, err
	}
	review := &grant.Review
	if grant.Membership == "" || len(grant.Membership) > 128 ||
		grant.TTLSeconds < 1 || grant.TTLSeconds > int64(actiongate.MaxExpiry/time.Second) ||
		grant.ProposalsPerHour < 1 || grant.ProofExpiresAt.IsZero() || review.Required < 1 ||
		review.StepUpMaxAgeSeconds < 1 || review.SelfRule != approval.SelfNever ||
		review.Policy.Source == "" || review.Policy.Version == "" || len(review.Authorities) == 0 {
		return delegatedAlarmCaller{}, actiongate.ErrPolicyUnavailable
	}
	review.Authorities = slices.Clone(review.Authorities)
	slices.Sort(review.Authorities)
	review.Authorities = slices.Compact(review.Authorities)
	caller.grant = grant
	return caller, nil
}

// PreviewDelegatedAlarmACK resolves every explicit target and computes the terms
// a customer would review. It creates no receipt or alarm effect.
func (api *Api) PreviewDelegatedAlarmACK(ctx context.Context, req DelegatedAlarmACKRequest) (*DelegatedAlarmPreview, error) {
	caller, err := api.authorizeDelegatedAlarm(ctx, req.Customer, true)
	if err != nil {
		return nil, err
	}
	if err := req.normalize(); err != nil {
		return nil, err
	}
	return api.buildDelegatedAlarmPreview(ctx, caller, req, nil)
}

func (req *DelegatedAlarmACKRequest) normalize() error {
	if len(req.AlarmTokens) == 0 || len(req.AlarmTokens) > MaxProposalAlarms {
		return fmt.Errorf("a delegated ACK names 1 to %d alarms", MaxProposalAlarms)
	}
	if len(req.Rationale) > MaxProposalRationale || !utf8.ValidString(req.Rationale) || strings.ContainsRune(req.Rationale, 0) {
		return fmt.Errorf("rationale must be valid text of at most %d bytes", MaxProposalRationale)
	}
	tokens := slices.Clone(req.AlarmTokens)
	for _, token := range tokens {
		if err := core.ValidateToken(token); err != nil {
			return err
		}
	}
	slices.Sort(tokens)
	req.AlarmTokens = slices.Compact(tokens)
	return nil
}

// A submit passes its ledger transaction for the check after LockCounters.
func (api *Api) buildDelegatedAlarmPreview(ctx context.Context, caller delegatedAlarmCaller, req DelegatedAlarmACKRequest, within *gorm.DB) (*DelegatedAlarmPreview, error) {
	targets, err := api.delegatedAlarmTargets(ctx, caller, req.AlarmTokens, within)
	if err != nil {
		return nil, err
	}
	terms := delegatedAlarmTerms{
		Protocol: delegatedAlarmAckV1, Tenant: caller.tenant, Customer: caller.customer,
		Membership: caller.grant.Membership, Principal: caller.principal, Session: caller.session, Targets: targets,
		Rationale: req.Rationale, Review: caller.grant.Review, TTLSeconds: caller.grant.TTLSeconds,
		ProposalsPerHour: actiongate.LimitsFor(caller.grant.ProposalsPerHour).ActionsPerHour,
	}
	digest, err := terms.digest()
	if err != nil {
		return nil, err
	}
	return &DelegatedAlarmPreview{Terms: terms, Digest: digest}, nil
}

func (terms delegatedAlarmTerms) digest() (string, error) {
	encoded, err := actiongate.Canonical(terms)
	if err != nil {
		return "", err
	}
	return actiongate.Digest(delegatedAlarmAckV1, encoded, nil), nil
}

func (api *Api) delegatedAlarmTargets(ctx context.Context, caller delegatedAlarmCaller, tokens []string, within *gorm.DB) ([]delegatedAlarmTarget, error) {
	visible, err := api.visibleDelegatedAlarmTargets(ctx, caller, tokens, within)
	if err != nil {
		return nil, err
	}
	if len(visible) != len(tokens) {
		return nil, errDelegatedAlarmTarget
	}
	targets := make([]delegatedAlarmTarget, 0, len(tokens))
	for _, token := range tokens {
		targets = append(targets, visible[token])
	}
	return targets, nil
}

// delegatedAlarmVisibilityHook runs inside the visibility snapshot after each lookup batch
// (tests only): it is where a test commits a change between two batches of one read.
var delegatedAlarmVisibilityHook func()

// visibleDelegatedAlarmTargets resolves the tokens the caller can see right now under the
// selected customer, and leaves out every other token without saying why. A target is
// visible when the caller holds alarm:read, its alarm is a device alarm the caller can read,
// its current cycle carries the selected customer's stamp, and its source device belongs to
// that customer by the current tracked edges. Every batch is read in ONE snapshot, so a
// receipt page can never combine targets observed at different moments. The preview
// requires every token to be visible; a receipt read returns only the stored targets that
// still are.
func (api *Api) visibleDelegatedAlarmTargets(ctx context.Context, caller delegatedAlarmCaller, tokens []string, within *gorm.DB) (map[string]delegatedAlarmTarget, error) {
	visible := make(map[string]delegatedAlarmTarget, len(tokens))
	// The delegated grant and the customer anchor are not a licence to read alarms: a member
	// who has lost alarm:read sees no target, here or through the ordinary alarm readers.
	if _, err := auth.AuthorizeScoped(auth.WithClaims(ctx, caller.claims), auth.AlarmRead); err != nil {
		if errors.Is(err, auth.ErrForbidden) {
			return visible, nil
		}
		return nil, err
	}
	if len(tokens) == 0 {
		return visible, nil
	}
	read := func(tx *gorm.DB) error {
		for chunk := range slices.Chunk(tokens, rdb.MaxLookupKeys) {
			if err := visibleDelegatedAlarmChunk(tx, ctx, caller, chunk, visible); err != nil {
				return err
			}
			if delegatedAlarmVisibilityHook != nil {
				delegatedAlarmVisibilityHook()
			}
		}
		return nil
	}
	var err error
	if within != nil {
		err = read(within)
	} else {
		err = delegatedAlarmSnapshot(api.RDB.DB(ctx), read)
	}
	if err != nil {
		return nil, err
	}
	return visible, nil
}

// delegatedAlarmSnapshot keeps all statements of a standalone read on one snapshot.
func delegatedAlarmSnapshot(db *gorm.DB, fn func(tx *gorm.DB) error) error {
	if db.Dialector.Name() == "postgres" {
		return db.Transaction(fn, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	return db.Transaction(fn)
}

func visibleDelegatedAlarmChunk(tx *gorm.DB, ctx context.Context, caller delegatedAlarmCaller, tokens []string, visible map[string]delegatedAlarmTarget) error {
	stamp := auth.AnchorKindCustomer + ":" + caller.customer
	// For this bounded token lookup, apply the selected stamp below while keeping
	// the original claims for the alarm position-withholding callback.
	claims := *caller.claims
	claims.ScopeAnchors = nil
	alarmCtx := auth.WithClaims(ctx, &claims)
	// The Device scope rule uses current tracked edges. Narrow it to exactly the
	// selected customer so a second anchor in the same membership cannot qualify.
	deviceClaims := *caller.claims
	deviceClaims.ScopeAnchors = []string{stamp}
	deviceCtx := auth.WithClaims(ctx, &deviceClaims)

	// Submit fits in one lookup (MaxProposalAlarms <= rdb.MaxLookupKeys). Joining
	// the scoped devices gives the alarm and its ownership one statement snapshot
	// AFTER the counter lock wait, without borrowing a second connection. Build
	// the subquery first so any refusal by its scope callbacks is returned.
	devices := tx.WithContext(deviceCtx).Session(&gorm.Session{DryRun: true, Logger: logger.Discard}).
		Select("id, tenant_id, token AS device_token").Find(&[]Device{})
	if devices.Error != nil {
		return devices.Error
	}
	var alarms []struct {
		Alarm
		DeviceToken string
	}
	query := tx.WithContext(alarmCtx).Model(&Alarm{}).
		Select("alarms.id, alarms.token, alarms.originator_type, alarms.originator_id, alarms.raised_time, alarms.contributor_version, alarms.scope_anchors, d.device_token").
		Joins("JOIN (?) AS d ON d.id = alarms.originator_id AND d.tenant_id = alarms.tenant_id", devices)
	if err := rdb.FindByKeys(query, &alarms, "token", tokens); err != nil {
		return err
	}
	for _, alarm := range alarms {
		if alarm.OriginatorType != string(entity.TypeDevice) || alarm.RaisedTime.IsZero() ||
			!slices.Contains(alarm.ScopeAnchors, stamp) {
			continue
		}
		visible[alarm.Token] = delegatedAlarmTarget{
			AlarmToken: alarm.Token, alarmCycle: cycleOfAlarm(&alarm.Alarm),
			DeviceToken: alarm.DeviceToken, DeviceID: alarm.OriginatorId,
		}
	}
	return nil
}
