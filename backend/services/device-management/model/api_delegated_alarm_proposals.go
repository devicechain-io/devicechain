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

type delegatedAlarmTarget struct {
	AlarmToken string    `json:"alarmToken"`
	AlarmID    uint      `json:"alarmId"`
	RaisedAt   time.Time `json:"raisedAt"`
	// ContributorVersion advances on every change to the alarm's contributor set, a
	// reactivation included. RaisedAt alone can repeat: a delayed raise from another rule
	// can open a fresh cycle on the same row with the same event time.
	ContributorVersion uint   `json:"contributorVersion"`
	DeviceToken        string `json:"deviceToken"`
	DeviceID           uint   `json:"deviceId"` // Device recreation always allocates a new row ID.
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

// forTargets is set by preview and submit, which need every target visible: a caller without
// alarm:read is refused there before user-management is asked. Receipt reads leave it unset,
// since a receipt stays listed with its targets withheld.
func (api *Api) authorizeDelegatedAlarm(ctx context.Context, customer string, forTargets bool) (delegatedAlarmCaller, error) {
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
	if !claims.HasAuthority(auth.AlarmDelegatedAckPropose) {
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
	return delegatedAlarmCaller{
		tenant: tenant, customer: customer, principal: claims.Username, session: string(claims.SessionID),
		grant: grant, claims: claims,
	}, nil
}

// PreviewDelegatedAlarmACK resolves every explicit target and computes the terms
// a customer would review. It creates no receipt or alarm effect.
func (api *Api) PreviewDelegatedAlarmACK(ctx context.Context, req DelegatedAlarmACKRequest) (*DelegatedAlarmPreview, error) {
	caller, err := api.authorizeDelegatedAlarm(ctx, req.Customer, true)
	if err != nil {
		return nil, err
	}
	return api.buildDelegatedAlarmPreview(ctx, caller, req, nil)
}

// buildDelegatedAlarmPreview resolves the targets in a snapshot of their own. within is the
// caller's open transaction, or nil; see delegatedAlarmSnapshot for how it is used.
func (api *Api) buildDelegatedAlarmPreview(ctx context.Context, caller delegatedAlarmCaller, req DelegatedAlarmACKRequest, within *gorm.DB) (*DelegatedAlarmPreview, error) {
	if len(req.AlarmTokens) == 0 || len(req.AlarmTokens) > MaxProposalAlarms {
		return nil, fmt.Errorf("a delegated ACK names 1 to %d alarms", MaxProposalAlarms)
	}
	if len(req.Rationale) > MaxProposalRationale || !utf8.ValidString(req.Rationale) || strings.ContainsRune(req.Rationale, 0) {
		return nil, fmt.Errorf("rationale must be valid text of at most %d bytes", MaxProposalRationale)
	}
	tokens := slices.Clone(req.AlarmTokens)
	for _, token := range tokens {
		if err := core.ValidateToken(token); err != nil {
			return nil, err
		}
	}
	slices.Sort(tokens)
	tokens = slices.Compact(tokens)
	targets, err := api.delegatedAlarmTargets(ctx, caller, tokens, within)
	if err != nil {
		return nil, err
	}
	terms := delegatedAlarmTerms{
		Protocol: delegatedAlarmAckV1, Tenant: caller.tenant, Customer: caller.customer,
		Membership: caller.grant.Membership, Principal: caller.principal, Session: caller.session, Targets: targets,
		Rationale: req.Rationale, Review: caller.grant.Review, TTLSeconds: caller.grant.TTLSeconds,
		ProposalsPerHour: actiongate.LimitsFor(caller.grant.ProposalsPerHour).ActionsPerHour,
	}
	encoded, err := actiongate.Canonical(terms)
	if err != nil {
		return nil, err
	}
	return &DelegatedAlarmPreview{Terms: terms, Digest: actiongate.Digest(delegatedAlarmAckV1, encoded, nil)}, nil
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
	// The propose grant and the customer anchor are not a licence to read alarms: a member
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
	err := api.delegatedAlarmSnapshot(ctx, within, func(tx *gorm.DB) error {
		for chunk := range slices.Chunk(tokens, rdb.MaxLookupKeys) {
			if err := visibleDelegatedAlarmChunk(tx, ctx, caller, chunk, visible); err != nil {
				return err
			}
			if delegatedAlarmVisibilityHook != nil {
				delegatedAlarmVisibilityHook()
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return visible, nil
}

// delegatedAlarmSnapshot runs fn in one read snapshot: READ ONLY and REPEATABLE READ on
// PostgreSQL, on a connection of its own even when the caller holds an open transaction, so
// the snapshot starts now rather than when that transaction began. Elsewhere (the SQLite unit
// tests, one connection, serialized) it runs in the caller's transaction when there is one.
func (api *Api) delegatedAlarmSnapshot(ctx context.Context, within *gorm.DB, fn func(tx *gorm.DB) error) error {
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() == "postgres" {
		return db.Transaction(fn, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	if within != nil {
		return fn(within)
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

	alarms := make([]*Alarm, 0, len(tokens))
	if err := rdb.FindByKeys(tx.WithContext(alarmCtx), &alarms, "token", tokens); err != nil {
		return err
	}
	stamped := make([]*Alarm, 0, len(alarms))
	deviceIDs := make([]uint, 0, len(alarms))
	for _, alarm := range alarms {
		if alarm.OriginatorType != string(entity.TypeDevice) || alarm.RaisedTime.IsZero() ||
			!slices.Contains(alarm.ScopeAnchors, stamp) {
			continue
		}
		stamped = append(stamped, alarm)
		deviceIDs = append(deviceIDs, alarm.OriginatorId)
	}
	if len(stamped) == 0 {
		return nil
	}
	var devices []Device
	if err := tx.WithContext(deviceCtx).Select("id", "token").Where("id IN ?", deviceIDs).Find(&devices).Error; err != nil {
		return err
	}
	deviceTokens := make(map[uint]string, len(devices))
	for _, device := range devices {
		deviceTokens[device.ID] = device.Token
	}
	for _, alarm := range stamped {
		deviceToken, owned := deviceTokens[alarm.OriginatorId]
		if !owned {
			continue
		}
		visible[alarm.Token] = delegatedAlarmTarget{
			AlarmToken: alarm.Token, AlarmID: alarm.ID, RaisedAt: alarm.RaisedTime.UTC(), ContributorVersion: alarm.ContributorVersion,
			DeviceToken: deviceToken, DeviceID: alarm.OriginatorId,
		}
	}
	return nil
}
