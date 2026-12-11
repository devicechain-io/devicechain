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
// customer review policy. Only the in-process tests wire this seam in this slice.
type DelegatedAlarmAuthority interface {
	AuthorizeDelegatedAlarm(ctx context.Context, customer string) (DelegatedAlarmGrant, error)
}

type DelegatedAlarmGrant struct {
	Membership       string
	Review           approval.Approvers
	TTLSeconds       int64
	ProposalsPerHour int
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

func (api *Api) authorizeDelegatedAlarm(ctx context.Context, customer string) (delegatedAlarmCaller, error) {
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
	// The staged console grant comes first. It is not in the grantable vocabulary yet, so no
	// role can carry it and every real caller stops here, before the policy seam or any
	// ledger read. HasAuthority also refuses it on any token that is not a person's own
	// console session: "*" does not satisfy it.
	if !claims.HasAuthority(auth.AlarmDelegatedAckPropose) {
		return delegatedAlarmCaller{}, auth.ErrForbidden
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
		grant.ProposalsPerHour < 1 || review.Required < 1 ||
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
	caller, err := api.authorizeDelegatedAlarm(ctx, req.Customer)
	if err != nil {
		return nil, err
	}
	preview, _, err := api.buildDelegatedAlarmPreview(ctx, caller, req)
	return preview, err
}

func (api *Api) buildDelegatedAlarmPreview(ctx context.Context, caller delegatedAlarmCaller, req DelegatedAlarmACKRequest) (*DelegatedAlarmPreview, []byte, error) {
	if len(req.AlarmTokens) == 0 || len(req.AlarmTokens) > MaxProposalAlarms {
		return nil, nil, fmt.Errorf("a delegated ACK names 1 to %d alarms", MaxProposalAlarms)
	}
	if len(req.Rationale) > MaxProposalRationale || !utf8.ValidString(req.Rationale) || strings.ContainsRune(req.Rationale, 0) {
		return nil, nil, fmt.Errorf("rationale must be valid text of at most %d bytes", MaxProposalRationale)
	}
	tokens := slices.Clone(req.AlarmTokens)
	for _, token := range tokens {
		if err := core.ValidateToken(token); err != nil {
			return nil, nil, err
		}
	}
	slices.Sort(tokens)
	tokens = slices.Compact(tokens)
	targets, err := api.delegatedAlarmTargets(ctx, caller, tokens)
	if err != nil {
		return nil, nil, err
	}
	terms := delegatedAlarmTerms{
		Protocol: delegatedAlarmAckV1, Tenant: caller.tenant, Customer: caller.customer,
		Membership: caller.grant.Membership, Principal: caller.principal, Session: caller.session, Targets: targets,
		Rationale: req.Rationale, Review: caller.grant.Review, TTLSeconds: caller.grant.TTLSeconds,
		ProposalsPerHour: actiongate.LimitsFor(caller.grant.ProposalsPerHour).ActionsPerHour,
	}
	encoded, err := actiongate.Canonical(terms)
	if err != nil {
		return nil, nil, err
	}
	return &DelegatedAlarmPreview{Terms: terms, Digest: actiongate.Digest(delegatedAlarmAckV1, encoded, nil)}, encoded, nil
}

func (api *Api) delegatedAlarmTargets(ctx context.Context, caller delegatedAlarmCaller, tokens []string) ([]delegatedAlarmTarget, error) {
	visible, err := api.visibleDelegatedAlarmTargets(ctx, caller, tokens)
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

// visibleDelegatedAlarmTargets resolves the tokens the caller can see right now under the
// selected customer, and leaves out every other token without saying why. A target is
// visible when its alarm is a device alarm the caller can read, its current cycle carries
// the selected customer's stamp, and its source device belongs to that customer by the
// current tracked edges. The preview requires every token to be visible; a receipt read
// returns only the stored targets that still are.
func (api *Api) visibleDelegatedAlarmTargets(ctx context.Context, caller delegatedAlarmCaller, tokens []string) (map[string]delegatedAlarmTarget, error) {
	visible := make(map[string]delegatedAlarmTarget, len(tokens))
	for chunk := range slices.Chunk(tokens, rdb.MaxLookupKeys) {
		if err := api.visibleDelegatedAlarmChunk(ctx, caller, chunk, visible); err != nil {
			return nil, err
		}
	}
	return visible, nil
}

func (api *Api) visibleDelegatedAlarmChunk(ctx context.Context, caller delegatedAlarmCaller, tokens []string, visible map[string]delegatedAlarmTarget) error {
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
	// Both reads see one snapshot. Otherwise a cycle stamped for the customer and a device
	// that belonged to it could be observed at two different moments, neither of which made
	// the target visible.
	read := func(tx *gorm.DB) error {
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
	db := api.RDB.DB(alarmCtx)
	if db.Dialector.Name() != "postgres" {
		return db.Transaction(read)
	}
	return db.Transaction(read, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}
