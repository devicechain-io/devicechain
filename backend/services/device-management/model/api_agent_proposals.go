// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Alarm proposals are executed on final human approval after a fresh policy decision.
// Agent tokens can propose, but never directly acknowledge or clear alarms.

// LedgerScope separates this area's proposal counters from another area's (actiongate.LockCounters).
const LedgerScope = "device-management"

// AlarmProposalAction is what an alarm proposal asks for.
type AlarmProposalAction string

const (
	AlarmProposalAck   AlarmProposalAction = "ACK"
	AlarmProposalClear AlarmProposalAction = "CLEAR"
)

// kind is the ledger kind of the action, "" for an unknown one.
func (a AlarmProposalAction) kind() actiongate.Kind {
	switch a {
	case AlarmProposalAck:
		return actiongate.KindAlarmAck
	case AlarmProposalClear:
		return actiongate.KindAlarmClear
	}
	return ""
}

// Bounds of an alarm proposal.
const (
	MaxProposalAlarms    = 100
	MaxProposalRequestId = actiongate.MaxRequestId
	MaxProposalRationale = actiongate.MaxRationale
)

// Outcome statuses of a proposal request.
const (
	ProposalStatusDryRun          = actiongate.StatusDryRun
	ProposalStatusPending         = actiongate.StatusPending
	ProposalStatusRefused         = actiongate.StatusRefused
	ProposalStatusExisting        = actiongate.StatusExisting
	ReasonAlarmNotFound           = "ALARM_NOT_FOUND"
	ProposalImpactNormal          = "NORMAL"
	proposalDependencyRaisedTimes = "raisedTimes"
)

// AlarmProposalRequest is an agent's request to acknowledge or clear alarms.
type AlarmProposalRequest struct {
	Action      AlarmProposalAction
	AlarmTokens []string
	RequestId   string
	Rationale   *string
	DryRun      bool
	// ExpectedDigest is what the caller's dry run answered; nil asks for no comparison.
	ExpectedDigest *string
}

// AlarmProposalPreview is what the platform computed about one target alarm, now: never the
// agent's account of it.
type AlarmProposalPreview struct {
	DeviceId     uint
	RaisedTime   time.Time
	Severity     string
	AlarmToken   string
	State        string
	Acknowledged bool
	// HidesLiveCondition is true for a CLEAR of an alarm whose condition is still active: clearing
	// it would hide a condition that is still true.
	HidesLiveCondition bool
}

// ProposalOutcome is the answer to a proposal request. Preview is empty for a repeated request.
type ProposalOutcome struct {
	actiongate.Outcome[AgentProposal]
	Preview []AlarmProposalPreview
}

// agentBook is this area's proposal ledger.
func (api *Api) agentBook() actiongate.Book[AgentProposal, *AgentProposal] {
	return actiongate.Book[AgentProposal, *AgentProposal]{DB: api.RDB.DB, Decider: api.AgentDecider, Scope: LedgerScope}
}

// normalizeAlarmProposal validates and normalizes a request: tokens deduplicated and sorted, so
// permutations of the same target set bind the same occurrences.
func normalizeAlarmProposal(req AlarmProposalRequest) (actiongate.Kind, []string, error) {
	kind := req.Action.kind()
	if kind == "" {
		return "", nil, fmt.Errorf("unknown alarm action %q", req.Action)
	}
	if err := actiongate.CheckRequest(req.RequestId, req.Rationale); err != nil {
		return "", nil, err
	}
	if len(req.AlarmTokens) == 0 || len(req.AlarmTokens) > MaxProposalAlarms {
		return "", nil, fmt.Errorf("a proposal names 1 to %d alarms", MaxProposalAlarms)
	}
	var tokens []string
	for i, t := range req.AlarmTokens {
		if err := core.ValidateToken(t); err != nil {
			return "", nil, fmt.Errorf("alarmTokens[%d]: %w", i, err)
		}
		if !slices.Contains(tokens, t) {
			tokens = append(tokens, t)
		}
	}
	slices.Sort(tokens)
	return kind, tokens, nil
}

func printable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return utf8.ValidString(s)
}

type alarmOccurrence struct {
	alarmCycle
	State        string `json:"state"`
	Acknowledged bool   `json:"acknowledged"`
}

func occurrenceOfAlarm(a *Alarm) alarmOccurrence {
	return alarmOccurrence{alarmCycle: cycleOfAlarm(a), State: a.State, Acknowledged: a.Acknowledged}
}

type alarmProposalPayload struct {
	Action      AlarmProposalAction        `json:"action"`
	Alarms      []string                   `json:"alarms"`
	Occurrences map[string]alarmOccurrence `json:"occurrences"`
}

// alarmProposalForm is the canonical action and target set of an alarm proposal.
type alarmProposalForm struct {
	payload, targets, dependencies []byte
	digest                         string
	preview                        []AlarmProposalPreview
	missing                        []string
}

// buildAlarmProposal reads the target alarms NOW, under the caller's own context, and builds the
// canonical form. An alarm that does not exist (or that the caller cannot see) is listed in
// missing.
func (api *Api) buildAlarmProposal(ctx context.Context, kind actiongate.Kind, action AlarmProposalAction, tokens []string) (*alarmProposalForm, error) {
	found, err := api.AlarmsByToken(ctx, tokens)
	if err != nil {
		return nil, err
	}
	byToken := map[string]*Alarm{}
	for _, a := range found {
		byToken[a.Token] = a
	}
	f := &alarmProposalForm{}
	occurrences := make(map[string]alarmOccurrence, len(tokens))
	// Keep raisedTimes for overlapping executors that only understand that check.
	raised := map[string]string{}
	for _, t := range tokens {
		a, ok := byToken[t]
		if !ok {
			f.missing = append(f.missing, t)
			continue
		}
		occurrences[t] = occurrenceOfAlarm(a)
		raised[t] = occurrences[t].RaisedAt.Format(time.RFC3339Nano)
		var deviceId uint
		if a.OriginatorType == string(entity.TypeDevice) {
			deviceId = a.OriginatorId
		}
		f.preview = append(f.preview, AlarmProposalPreview{
			DeviceId: deviceId, RaisedTime: occurrences[t].RaisedAt, Severity: a.Severity,
			AlarmToken: t, State: a.State, Acknowledged: a.Acknowledged,
			HidesLiveCondition: action == AlarmProposalClear && a.State == string(AlarmStateActive),
		})
	}
	if f.payload, err = actiongate.Canonical(alarmProposalPayload{Action: action, Alarms: tokens, Occurrences: occurrences}); err != nil {
		return nil, err
	}
	if f.targets, err = actiongate.Canonical(tokens); err != nil {
		return nil, err
	}
	if f.dependencies, err = actiongate.Canonical(map[string]any{proposalDependencyRaisedTimes: raised}); err != nil {
		return nil, err
	}
	f.digest = actiongate.Digest(kind, f.payload, f.targets)
	return f, nil
}

// ProposeAlarmAction records an agent's request to acknowledge or clear alarms
// (actiongate.Book.Propose). proposer comes from actiongate.AuthorizeProposer, which the resolver
// has already applied. Proposals change no alarms.
func (api *Api) ProposeAlarmAction(ctx context.Context, proposer actiongate.Proposer, req AlarmProposalRequest) (result *ProposalOutcome, resultErr error) {
	defer func() {
		if !req.DryRun {
			api.AgentMetrics.proposal(req.Action.kind(), result.status(), resultErr)
		}
	}()
	kind, tokens, err := normalizeAlarmProposal(req)
	if err != nil {
		return nil, err
	}
	form, err := api.buildAlarmProposal(ctx, kind, req.Action, tokens)
	if err != nil {
		return nil, err
	}
	ask := actiongate.Ask[AgentProposal]{Kind: kind, RequestId: req.RequestId, Rationale: req.Rationale, DryRun: req.DryRun,
		Impact: ProposalImpactNormal, Payload: form.payload, Targets: form.targets, Dependencies: form.dependencies,
		Digest: form.digest, ExpectedDigest: req.ExpectedDigest, TargetCount: len(tokens)}
	// A retry can arrive after the effect itself changed the alarm. Compare the
	// caller's request to the receipt, independent of the current occurrence.
	ask.Same = func(prior *AgentProposal) bool {
		var stored []string
		return prior.Kind == string(kind) && json.Unmarshal(prior.TargetSet, &stored) == nil &&
			slices.Equal(stored, tokens) &&
			actiongate.CheckExpectedDigest(req.ExpectedDigest, prior.Digest) == nil
	}
	if len(form.missing) > 0 {
		ask.Refusals = []string{ReasonAlarmNotFound}
	}
	out, err := api.agentBook().Propose(ctx, proposer, ask)
	if err != nil {
		return nil, err
	}
	result = &ProposalOutcome{Outcome: *out}
	if out.Status != ProposalStatusExisting {
		result.Preview = form.preview
	}
	return result, nil
}

func (o *ProposalOutcome) status() string {
	if o == nil {
		return ""
	}
	return o.Status
}

// AgentProposalByToken reads one proposal of the tenant. viewer, when non-nil, restricts it to
// that agent's own proposals.
func (api *Api) AgentProposalByToken(ctx context.Context, token string, viewer *actiongate.Proposer) (*AgentProposal, error) {
	return api.agentBook().ByToken(ctx, token, viewer)
}

// AgentProposalSearchCriteria filters the ledger.
type AgentProposalSearchCriteria struct {
	rdb.Pagination
	actiongate.Search
}

// AgentProposalSearchResults is one page of the ledger.
type AgentProposalSearchResults struct {
	Results    []AgentProposal
	Pagination rdb.SearchResultsPagination
}

// AgentProposals pages the ledger, newest first. viewer, when non-nil, restricts it to that
// agent's own proposals.
func (api *Api) AgentProposals(ctx context.Context, criteria AgentProposalSearchCriteria, viewer *actiongate.Proposer) (*AgentProposalSearchResults, error) {
	if criteria.Kind != nil {
		if _, ok := ProposalRights[actiongate.Kind(*criteria.Kind)]; !ok {
			return nil, fmt.Errorf("unknown proposal kind %q", *criteria.Kind)
		}
	}
	filters, err := criteria.Filter(viewer)
	if err != nil {
		return nil, err
	}
	results := make([]AgentProposal, 0)
	pag, err := api.RDB.FindPage(ctx, &AgentProposal{}, filters, criteria.Pagination, &results)
	if err != nil {
		return nil, err
	}
	return &AgentProposalSearchResults{Results: results, Pagination: pag}, nil
}

// The refusals of a person's decision.
var (
	errProposalExpired    = actiongate.ErrExpired
	errConcurrentApproval = actiongate.ErrConcurrentApproval
)

// ApproveAgentProposal records approver's approval of the proposal token, bound to digest
// (actiongate.Book.Approve). The final approval executes atomically, with the decision asked again
// as the last act before commit.
func (api *Api) ApproveAgentProposal(ctx context.Context, approver actiongate.Approver, token, digest string) (result *AgentProposal, resultErr error) {
	defer func() { api.AgentMetrics.approval(result, resultErr) }()
	if err := api.checkValuesSeen(ctx, token, approver.ValuesSeen); err != nil {
		return nil, err
	}
	return api.agentBook().Approve(ctx, approver, token, digest,
		func(ctx context.Context, p *AgentProposal, next []actiongate.Approval, required int, willRetry bool) (*AgentProposal, error) {
			if p.Kind == string(actiongate.KindBulkChange) {
				return api.executeBulkProposal(ctx, approver, p, next, required, willRetry)
			}
			return api.executeAlarmProposal(ctx, approver, p, next, required, willRetry)
		})
}

// RejectAgentProposal ends the proposal token as REJECTED by person, with an optional note: any
// person who could approve the kind may stop it.
func (api *Api) RejectAgentProposal(ctx context.Context, person actiongate.Approver, token string, note *string) (*AgentProposal, error) {
	p, err := api.agentBook().Reject(ctx, person, token, note)
	if err == nil && p.Kind == string(actiongate.KindBulkChange) {
		api.abandonProposedChange(ctx, p, person.Principal)
	}
	return p, err
}

// ExpireAgentProposals moves due PROPOSED rows to EXPIRED in independently committed tenant pages.
// It uses one database-time cutoff for both eligibility and the ledger stamps in this pass.
func (api *Api) ExpireAgentProposals(ctx context.Context) (int64, error) {
	db := api.RDB.DB(ctx)
	now, err := rdb.WallNow(db, db.NowFunc)
	if err != nil {
		return 0, err
	}
	now = now.UTC()
	n, err := api.sweepTenantRows(rdb.WithAuditActor(ctx, "system"), &AgentProposal{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("state = ? AND expires_at <= ?", string(actiongate.StateProposed), now)
	}, func(tctx context.Context, _ string, ids []uint) (int64, error) {
		db := api.RDB.DB(tctx).Session(&gorm.Session{NowFunc: func() time.Time { return now }})
		return actiongate.ExpireDue(tctx, db.Where("id IN ?", ids), &AgentProposal{}, now)
	})
	if api.AgentMetrics != nil {
		api.AgentMetrics.expired.Add(float64(n))
	}
	return n, err
}
