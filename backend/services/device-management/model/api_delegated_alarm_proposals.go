// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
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
	stamp := auth.AnchorKindCustomer + ":" + caller.customer
	// For this bounded token lookup, apply the selected stamp below while keeping
	// the original claims for the alarm position-withholding callback.
	claims := *caller.claims
	claims.ScopeAnchors = nil
	alarms, err := api.AlarmsByToken(auth.WithClaims(ctx, &claims), tokens)
	if err != nil {
		return nil, err
	}
	byToken := make(map[string]*Alarm, len(alarms))
	deviceIDs := make([]uint, 0, len(alarms))
	for _, alarm := range alarms {
		if alarm.OriginatorType != string(entity.TypeDevice) || alarm.RaisedTime.IsZero() ||
			!slices.Contains(alarm.ScopeAnchors, stamp) {
			return nil, errDelegatedAlarmTarget
		}
		byToken[alarm.Token] = alarm
		deviceIDs = append(deviceIDs, alarm.OriginatorId)
	}
	if len(byToken) != len(tokens) {
		return nil, errDelegatedAlarmTarget
	}
	// The Device scope rule uses current tracked edges. Narrow it to exactly the
	// selected customer so a second anchor in the same membership cannot qualify.
	deviceClaims := *caller.claims
	deviceClaims.ScopeAnchors = []string{stamp}
	var devices []Device
	if err := api.RDB.DB(auth.WithClaims(ctx, &deviceClaims)).Select("id", "token").
		Where("id IN ?", deviceIDs).Find(&devices).Error; err != nil {
		return nil, err
	}
	deviceTokens := make(map[uint]string, len(devices))
	for _, device := range devices {
		deviceTokens[device.ID] = device.Token
	}
	targets := make([]delegatedAlarmTarget, 0, len(tokens))
	for _, token := range tokens {
		alarm := byToken[token]
		deviceToken, owned := deviceTokens[alarm.OriginatorId]
		if !owned {
			return nil, errDelegatedAlarmTarget
		}
		targets = append(targets, delegatedAlarmTarget{
			AlarmToken: token, AlarmID: alarm.ID, RaisedAt: alarm.RaisedTime.UTC(), ContributorVersion: alarm.ContributorVersion,
			DeviceToken: deviceToken, DeviceID: alarm.OriginatorId,
		})
	}
	return targets, nil
}
