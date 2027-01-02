// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

const (
	assistantDisabledCode    = "ASSISTANT_DISABLED"
	assistantUnavailableCode = "ASSISTANT_UNAVAILABLE"
	outcomeUnknownCode       = "OUTCOME_UNKNOWN"
	badInputCode             = "BAD_USER_INPUT"
	deviceArea               = "device-management"
	aiArea                   = "ai-inference"
)

var (
	assistantDisabled    = actiongate.Refusal(assistantDisabledCode, "Assistant proposals are disabled.", false)
	assistantUnavailable = actiongate.Refusal(assistantUnavailableCode, "The assistant could not check this alarm.", false)
	outcomeUnknown       = actiongate.Refusal(outcomeUnknownCode, "The submission may have been stored. Repeat with the same request ID, alarm and expectedDigest.", false)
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
	if core.ValidateToken(args.AlarmToken) != nil || actiongate.CheckRequest(args.RequestId, nil) != nil {
		return nil, actiongate.Refusal(badInputCode, "Provide a valid alarm token and request ID.", false)
	}
	if args.DryRun && args.ExpectedDigest != nil {
		return nil, actiongate.Refusal(badInputCode, "Omit expectedDigest on preview.", false)
	}
	if !args.DryRun && (args.ExpectedDigest == nil || strings.TrimSpace(*args.ExpectedDigest) == "") {
		return nil, actiongate.Refusal(badInputCode, "Provide the preview's expectedDigest on submission.", false)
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

	input := map[string]any{"action": "ACK", "alarmTokens": []string{args.AlarmToken}, "requestId": args.RequestId, "dryRun": args.DryRun}
	if !args.DryRun {
		return a.submitAck(ctx, grant, input, *args.ExpectedDigest)
	}
	const ack = `mutation($input: AgentAlarmProposalInput!) {
		proposeAlarmAction(input: $input) {
			status verdict reasons digest requiredApprovals expiresAt targetCount
			preview { alarmToken deviceId raisedTime severity state acknowledged }
		}
	}`
	var data struct{ ProposeAlarmAction ackOutcome }
	err = callerread.Post(ctx, a.client, deviceArea, callerread.AreaURL(deviceArea), grant, ack, map[string]any{"input": input}, &data)
	if err != nil {
		return nil, ackRefusal(err, assistantUnavailable)
	}
	out := &data.ProposeAlarmAction
	out.Proposal = nil
	// Reject even a successful peer reply that reflects the grant in a data field.
	if out.reflects(grant) {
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
			if strings.Contains(*p.token, grant) || (p.name != nil && strings.Contains(*p.name, grant)) {
				p.token, p.name = nil, nil
			}
		}
	}
	return out, nil
}

// callerread.Post collapses non-2xx statuses into an opaque error. Keep the
// refusal signal per submission, sharing the same redirect policy and pool.
type ackTransport struct {
	http.RoundTripper
	refused bool
}

func (t *ackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(req)
	if resp != nil {
		t.refused = resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout
	}
	return resp, err
}

// Let device management find a prior receipt before comparing the current
// alarm with the review. Even an executed ACK can be recovered this way.
func (a *AssistantProposals) submitAck(ctx context.Context, grant string, input map[string]any, digest string) (*ackOutcome, error) {
	const submit = `mutation($input: AgentAlarmProposalInput!) {
		proposeAlarmAction(input: $input) {
			status verdict reasons digest requiredApprovals expiresAt targetCount
			proposal { token state }
		}
	}`
	if ctx.Err() != nil {
		return nil, assistantUnavailable
	}
	client := *a.client
	transport := &ackTransport{RoundTripper: client.Transport}
	client.Transport = transport
	input["expectedDigest"] = digest
	var data struct{ ProposeAlarmAction ackOutcome }
	err := callerread.Post(ctx, &client, deviceArea, callerread.AreaURL(deviceArea), grant, submit, map[string]any{"input": input}, &data)
	if err != nil {
		var op *net.OpError
		var response *callerread.ResponseError
		if transport.refused || (errors.As(err, &op) && op.Op == "dial") ||
			(errors.As(err, &response) && response.Validation) {
			return nil, assistantUnavailable
		}
		return nil, ackRefusal(err, outcomeUnknown)
	}
	out := &data.ProposeAlarmAction
	out.Rows = nil
	if !out.validReceipt(digest) || out.reflects(grant) {
		return nil, outcomeUnknown
	}
	return out, nil
}

func (o *ackOutcome) validReceipt(digest string) bool {
	if o.TargetCount != 1 || !actiongate.DigestEqual(o.Hash, digest) || o.Codes == nil {
		return false
	}
	if o.Proposal != nil && (o.Proposal.Token == "" || !actiongate.State(o.Proposal.State).Valid()) {
		return false
	}
	switch o.Result {
	case actiongate.StatusPending:
		return o.Proposal != nil && o.Proposal.State == string(actiongate.StateProposed) && o.Decision == string(actiongate.VerdictApprove)
	case actiongate.StatusExisting:
		return o.Proposal != nil && (o.Decision == string(actiongate.VerdictApprove) || o.Decision == string(actiongate.VerdictRefuse))
	case actiongate.StatusRefused:
		return o.Decision == string(actiongate.VerdictRefuse)
	default:
		return false
	}
}

func (o *ackOutcome) reflects(grant string) bool {
	raw, err := json.Marshal(o)
	return err != nil || bytes.Contains(raw, []byte(grant))
}

// Only fixed public refusals cross this boundary. Peer messages and arbitrary
// extensions can echo credentials.
func ackRefusal(err, fallback error) error {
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
	return fallback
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
	Proposal    *struct{ Token, State string }
	TargetCount int32
}

func (o *ackOutcome) Status() string           { return o.Result }
func (o *ackOutcome) Verdict() string          { return o.Decision }
func (o *ackOutcome) Reasons() []string        { return o.Codes }
func (o *ackOutcome) Digest() string           { return o.Hash }
func (o *ackOutcome) RequiredApprovals() int32 { return o.Required }
func (o *ackOutcome) ExpiresAt() *string       { return o.Expiry }

func (o *ackOutcome) ProposalToken() *string {
	if o.Proposal == nil {
		return nil
	}
	return &o.Proposal.Token
}

func (o *ackOutcome) ProposalState() *string {
	if o.Proposal == nil {
		return nil
	}
	return &o.Proposal.State
}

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
