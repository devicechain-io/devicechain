// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

const (
	assistantDisabledCode    = "ASSISTANT_DISABLED"
	assistantUnavailableCode = "ASSISTANT_UNAVAILABLE"
	badInputCode             = "BAD_USER_INPUT"
	deviceArea               = "device-management"
	aiArea                   = "ai-inference"
)

var (
	assistantDisabled    = actiongate.Refusal(assistantDisabledCode, "Assistant proposals are disabled.", false)
	assistantUnavailable = actiongate.Refusal(assistantUnavailableCode, "The assistant could not check this alarm.", false)
)

// A nil AssistantProposals keeps issuance closed until the rollout switch is on.
type AssistantProposals struct {
	client *http.Client
	mint   func(context.Context, string) (string, error)
}

func NewAssistantProposals(mint func(context.Context, string) (string, error)) *AssistantProposals {
	return &AssistantProposals{client: callerread.NewHTTPClient(), mint: mint}
}

type assistantAckArgs struct {
	AlarmToken, RequestId string
	DryRun                bool
	ExpectedDigest        *string
}

func (r *SchemaResolver) ProposeAssistantAlarmAck(ctx context.Context, args assistantAckArgs) (*ackOutcome, error) {
	a := r.AssistantProposals
	if a == nil {
		return nil, assistantDisabled
	}
	c, ok := auth.ClaimsFromContext(ctx)
	tenant, tenantOK := core.TenantFromContext(ctx)
	member, signedIn := auth.BearerFromContext(ctx)
	_, scoped := auth.ScopeFromContext(ctx)
	if !ok || !tenantOK || !signedIn || c.Tenant != tenant || c.TokenType != auth.TokenTypeAccess ||
		c.SessionID == "" || c.Email == "" || c.Email != c.Username || c.ActingAsSuperuser || auth.IsAgentOrigin(c) || scoped ||
		!c.HasAuthority(auth.AIAssistant) || !c.HasAuthority(auth.AlarmRead) || !c.HasAuthority(auth.AlarmWrite) {
		return nil, auth.ErrForbidden
	}
	if !args.DryRun {
		return nil, actiongate.Refusal(badInputCode, "Submission is unavailable. No proposal was created and nothing was stored.", false)
	}
	if core.ValidateToken(args.AlarmToken) != nil || actiongate.CheckRequest(args.RequestId, nil) != nil || args.ExpectedDigest != nil {
		return nil, actiongate.Refusal(badInputCode, "Provide a valid alarm token and request ID, and omit expectedDigest on preview.", false)
	}

	var ai struct {
		AssistantStatus struct{ InstanceEnabled, TenantEnabled *bool }
	}
	const status = `{ assistantStatus { instanceEnabled tenantEnabled } }`
	err := callerread.Post(ctx, a.client, aiArea, callerread.AreaURL(aiArea), member, status, nil, &ai)
	s := ai.AssistantStatus
	if err != nil || s.InstanceEnabled == nil || s.TenantEnabled == nil {
		return nil, assistantUnavailable
	}
	if !*s.InstanceEnabled || !*s.TenantEnabled {
		return nil, assistantDisabled
	}
	grant, err := a.mint(ctx, member)
	if err != nil || grant == "" {
		return nil, auth.ErrForbidden
	}

	const ack = `mutation($input: AgentAlarmProposalInput!) {
		proposeAlarmAction(input: $input) {
			status verdict reasons digest requiredApprovals expiresAt targetCount
			preview { alarmToken deviceId raisedTime severity state acknowledged }
		}
	}`
	input := map[string]any{"action": "ACK", "alarmTokens": []string{args.AlarmToken}, "requestId": args.RequestId, "dryRun": true}
	var data struct{ ProposeAlarmAction ackOutcome }
	err = callerread.Post(ctx, a.client, deviceArea, callerread.AreaURL(deviceArea), grant, ack, map[string]any{"input": input}, &data)
	if err != nil {
		return nil, ackRefusal(err)
	}
	out := &data.ProposeAlarmAction
	// Reject even a successful peer reply that reflects the grant in a data field.
	raw, err := json.Marshal(out)
	if err != nil || bytes.Contains(raw, []byte(grant)) {
		return nil, assistantUnavailable
	}
	if out.Status() != actiongate.StatusDryRun || out.TargetCount != 1 {
		return nil, assistantUnavailable
	}
	if out.Verdict() == string(actiongate.VerdictRefuse) {
		out.Rows = nil
		return out, nil
	}
	if out.Verdict() != string(actiongate.VerdictApprove) || out.Digest() == "" || len(out.Rows) != 1 ||
		out.Expiry == nil || *out.Expiry == "" ||
		out.RequiredApprovals() < 1 || out.RequiredApprovals() > 2 {
		return nil, assistantUnavailable
	}
	p := &out.Rows[0]
	if p.AlarmToken() != args.AlarmToken || p.State() != "ACTIVE" || p.Ack == nil || *p.Ack ||
		p.RaisedTime() == "" || p.Severity() == "" {
		return nil, assistantUnavailable
	}
	if p.DeviceId != "" && auth.Authorize(ctx, auth.DeviceRead) == nil {
		const lookup = `query($ids: [ID!]!) { devicesById(ids: $ids) { id token name } }`
		var devices struct {
			DevicesById []struct {
				Id, Token string
				Name      *string
			}
		}
		vars := map[string]any{"ids": []string{p.DeviceId}}
		err := callerread.Post(ctx, a.client, deviceArea, callerread.AreaURL(deviceArea), member, lookup, vars, &devices)
		if rows := devices.DevicesById; err == nil && len(rows) == 1 && rows[0].Id == p.DeviceId {
			p.token, p.name = &rows[0].Token, rows[0].Name
		}
	}
	return out, nil
}

// Only fixed public refusals cross this boundary. Peer messages and arbitrary
// extensions can echo credentials.
func ackRefusal(err error) error {
	var response *callerread.ResponseError
	if errors.As(err, &response) && len(response.Errors) == 1 {
		code, _ := response.Errors[0].Extensions["code"].(string)
		switch code {
		case actiongate.CodeFenceClosed, actiongate.CodeFenceUnavailable, actiongate.CodePolicyUnavailable,
			actiongate.CodeRequestConflict, actiongate.ReasonDependencyChanged,
			actiongate.CodeAgentOnly, actiongate.CodeServiceTokenRefused, actiongate.CodeScopedNotSupported,
			actiongate.ReasonProposerNotInStanding, gqlcore.CodeForbidden, badInputCode:
			return actiongate.Refusal(code, "Device management refused the acknowledgement.", false)
		}
	}
	return assistantUnavailable
}

// The wire types keep the reviewed fields separate from the optional member lookup.
type ackOutcome struct {
	Result      string       `json:"status"`
	Decision    string       `json:"verdict"`
	Codes       []string     `json:"reasons"`
	Hash        string       `json:"digest"`
	Required    int32        `json:"requiredApprovals"`
	Expiry      *string      `json:"expiresAt"`
	Rows        []ackPreview `json:"preview"`
	TargetCount int32
}

func (o *ackOutcome) Status() string           { return o.Result }
func (o *ackOutcome) Verdict() string          { return o.Decision }
func (o *ackOutcome) Reasons() []string        { return o.Codes }
func (o *ackOutcome) Digest() string           { return o.Hash }
func (o *ackOutcome) RequiredApprovals() int32 { return o.Required }
func (o *ackOutcome) ExpiresAt() *string       { return o.Expiry }
func (o *ackOutcome) ProposalToken() *string   { return nil }
func (o *ackOutcome) ProposalState() *string   { return nil }
func (o *ackOutcome) Preview() *ackPreview {
	if len(o.Rows) != 1 {
		return nil
	}
	return &o.Rows[0]
}

type ackPreview struct {
	Alarm       string `json:"alarmToken"`
	Raised      string `json:"raisedTime"`
	Level       string `json:"severity"`
	Condition   string `json:"state"`
	Ack         *bool  `json:"acknowledged"`
	DeviceId    string
	token, name *string
}

func (p *ackPreview) AlarmToken() string   { return p.Alarm }
func (p *ackPreview) DeviceToken() *string { return p.token }
func (p *ackPreview) DeviceName() *string  { return p.name }
func (p *ackPreview) RaisedTime() string   { return p.Raised }
func (p *ackPreview) Severity() string     { return p.Level }
func (p *ackPreview) State() string        { return p.Condition }
func (p *ackPreview) Acknowledged() bool   { return *p.Ack }
