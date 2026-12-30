// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An intent an agent asks for. The platform previews it when it is proposed and stores, inside what
// people approve, the spec's digest and device-management's digest of the devices it targets. The
// final approval observes the target again, refuses anything but the same answer, and then creates
// and publishes the intent as the approving person. A published intent only observes; letting it
// act is a separate review by people.

// AgentProposal is one intent an AI agent asked for: this area's ledger row.
//
// 🔴 IT DECLARES NO SCOPE RULE, ON PURPOSE: a member limited to part of the tenant is refused by the
// store as well as by the gate.
type AgentProposal struct {
	gorm.Model
	rdb.TenantScoped
	actiongate.Record
}

// DefaultOrder pages the ledger newest first, ending on the id so the order is total.
func (AgentProposal) DefaultOrder() string {
	return "agent_proposals.created_at DESC, agent_proposals.id DESC"
}

// AuditLabel names the proposal in the journal by its server-generated token.
func (p AgentProposal) AuditLabel() string { return p.Token }

var _ rdb.AuditLabeler = AgentProposal{}

// LedgerScope separates this area's proposal counters from another area's.
const LedgerScope = "automation"

// ReasonTokenInUse refuses a proposal whose intent token the tenant has already used.
const ReasonTokenInUse = "TOKEN_IN_USE"

// IntentProposalRequest is an agent's request for a new intent.
type IntentProposalRequest struct {
	Intent    CreateRequest
	RequestId string
	Rationale *string
	DryRun    bool
	// ExpectedDigest is what the caller's dry run answered; nil asks for no comparison.
	ExpectedDigest *string
	// ReadsIntents says the caller may read the tenant's intents. Without it the answer names no
	// other intent.
	ReadsIntents bool
}

// IntentProposalOutcome is the answer, with what the platform observed once the policy allowed it.
type IntentProposalOutcome struct {
	actiongate.Outcome[AgentProposal]
	Preview *Preview
}

// ProposedIntent is the stored action of a proposal.
type ProposedIntent struct {
	Token       string          `json:"token"`
	Name        string          `json:"name"`
	Description *string         `json:"description,omitempty"`
	Spec        json.RawMessage `json:"spec"`
	SpecDigest  string          `json:"specDigest"`
	// StateDigest is what device-management answered about the target's devices: which they are and
	// what they hold for the key.
	StateDigest string `json:"stateDigest"`
	// OversizeDigest covers the values StateDigest reports by length alone, when there are any.
	OversizeDigest string `json:"oversizeDigest,omitempty"`
}

// ProposedIntentOf decodes the action of p.
func ProposedIntentOf(p *AgentProposal) (*ProposedIntent, error) {
	var out ProposedIntent
	if err := json.Unmarshal(p.Payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (api *Api) agentBook() actiongate.Book[AgentProposal, *AgentProposal] {
	return actiongate.Book[AgentProposal, *AgentProposal]{DB: api.RDB.DB, Decider: api.AgentDecider, Scope: LedgerScope}
}

func (api *Api) intentTokenUsed(ctx context.Context, tenant, token string) (bool, error) {
	var n int64
	err := api.RDB.DB(ctx).Model(&Intent{}).Where("tenant_id = ? AND token = ?", tenant, token).Count(&n).Error
	return n > 0, err
}

// ProposeIntent previews an agent's intent and records the request (actiongate.Book.Propose). It
// creates no intent. A spec that could not be published now makes the proposal a refusal.
func (api *Api) ProposeIntent(ctx context.Context, proposer actiongate.Proposer, in IntentProposalRequest) (*IntentProposalOutcome, error) {
	if err := actiongate.CheckRequest(in.RequestId, in.Rationale); err != nil {
		return nil, err
	}
	if err := core.ValidateToken(in.Intent.Token); err != nil {
		return nil, fmt.Errorf("token: %w", err)
	}
	tenant, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	d, err := newDraft(in.Intent, api.admissionSnapshot())
	if err != nil {
		return nil, err
	}
	spec, err := intent.Parse([]byte(d.canonical))
	if err != nil {
		return nil, refuse(CodeInvalidSpec, "%v", err)
	}
	ask := actiongate.Ask[AgentProposal]{Kind: actiongate.KindIntentPublish, RequestId: in.RequestId, Rationale: in.Rationale,
		DryRun: in.DryRun, ExpectedDigest: in.ExpectedDigest, Impact: "NORMAL"}
	stored := ProposedIntent{Token: d.Token, Name: d.Name, Description: d.Description, Spec: json.RawMessage(d.canonical), SpecDigest: d.digest}
	if ask.Targets, err = actiongate.Canonical([]string{fmt.Sprintf("%s:%d", spec.Target.GroupToken, spec.Target.GroupVersion)}); err != nil {
		return nil, err
	}
	ask.Dependencies = []byte("{}") // the state digest in the payload is the dependency
	seal := func(ask *actiongate.Ask[AgentProposal]) (err error) {
		if ask.Payload, err = actiongate.Canonical(stored); err == nil {
			ask.Digest = actiongate.Digest(ask.Kind, ask.Payload, ask.Targets)
		}
		return err
	}
	if err := seal(&ask); err != nil {
		return nil, err
	}
	var preview *Preview
	ask.Prepare = func(ask *actiongate.Ask[AgentProposal]) (err error) {
		if preview, err = api.Preview(ctx, d.canonical, nil); err != nil {
			return withoutOtherIntents(err, in.ReadsIntents)
		}
		used, err := api.intentTokenUsed(ctx, tenant, d.Token)
		if err != nil {
			return err
		}
		if preview.Eligibility != Eligible {
			ask.Refusals = append(ask.Refusals, preview.Eligibility)
		}
		if used {
			ask.Refusals = append(ask.Refusals, ReasonTokenInUse)
		}
		if o := preview.Observed; o != nil {
			if len(ask.Refusals) == 0 {
				ask.TargetCount = int(o.MemberCount)
			}
			if o.Digest != nil {
				stored.StateDigest = *o.Digest
			}
			if o.OversizeCount > 0 && len(ask.Refusals) == 0 {
				octx, cancel := WithPublishDeadline(ctx)
				defer cancel()
				if stored.OversizeDigest, err = api.oversizeDigest(octx, spec, stored.StateDigest, preview.bound); err != nil {
					return err
				}
			}
		}
		return seal(ask)
	}
	ask.Same = func(prior *AgentProposal) bool {
		was, err := ProposedIntentOf(prior)
		return err == nil && was.Token == stored.Token && was.Name == stored.Name && was.SpecDigest == stored.SpecDigest &&
			nullString(was.Description) == nullString(stored.Description)
	}
	out, err := api.agentBook().Propose(ctx, proposer, ask)
	if err != nil {
		return nil, err
	}
	result := &IntentProposalOutcome{Outcome: *out}
	if out.Verdict != actiongate.VerdictApprove {
		result.TargetCount = 0 // also for a request the rate limits refused after the devices were counted
	}
	switch {
	case preview == nil: // refused by the policy, or a repeated request
	case out.Verdict == actiongate.VerdictApprove:
		result.Preview = preview
	case preview.Eligibility != Eligible:
		// The refusal and nothing beside it.
		why := *preview
		why.Observed = nil
		if !in.ReadsIntents && aboutAnotherIntent(why.Eligibility) {
			why.Reason, why.TargetCode, why.OtherIntentToken = "", "", ""
		}
		result.Preview = &why
	}
	return result, nil
}

// aboutAnotherIntent reports whether an eligibility code comes from one of the tenant's other
// intents.
func aboutAnotherIntent(code string) bool {
	return code == CodeOverlappingIntent || code == CodeCandidateTargetRejected || code == CodeStoredSpecInvalid
}

// withoutOtherIntents drops the words of a preview's failure, which can name another intent, for a
// caller who may not read intents.
func withoutOtherIntents(err error, readsIntents bool) error {
	var e *Error
	if readsIntents || !errors.As(err, &e) || e.Code != CodeDependencyUnavailable {
		return err
	}
	plain := refuse(e.Code, "the intent could not be checked now; try again")
	plain.SeamCode = e.SeamCode
	return plain
}

// AgentProposalByToken reads one proposal. viewer, when non-nil, restricts it to that agent's own.
func (api *Api) AgentProposalByToken(ctx context.Context, token string, viewer *actiongate.Proposer) (*AgentProposal, error) {
	return api.agentBook().ByToken(ctx, token, viewer)
}

// AgentProposalSearchResults is one page of the ledger.
type AgentProposalSearchResults struct {
	Results    []AgentProposal
	Pagination rdb.SearchResultsPagination
}

// AgentProposals pages the ledger, newest first.
func (api *Api) AgentProposals(ctx context.Context, pag rdb.Pagination, search actiongate.Search, viewer *actiongate.Proposer) (*AgentProposalSearchResults, error) {
	filters, err := search.Filter(viewer)
	if err != nil {
		return nil, err
	}
	results := make([]AgentProposal, 0)
	found, err := api.RDB.FindPage(ctx, &AgentProposal{}, filters, pag, &results)
	if err != nil {
		return nil, err
	}
	return &AgentProposalSearchResults{Results: results, Pagination: found}, nil
}

// ApproveAgentProposal records approver's approval, bound to digest (actiongate.Book.Approve). The
// final approval creates and publishes the intent.
func (api *Api) ApproveAgentProposal(ctx context.Context, approver actiongate.Approver, token, digest string) (*AgentProposal, error) {
	return api.agentBook().Approve(ctx, approver, token, digest,
		func(ctx context.Context, p *AgentProposal, next []actiongate.Approval, required int, _ bool) (*AgentProposal, error) {
			return api.executeIntentProposal(ctx, approver, p, next, required)
		})
}

// RejectAgentProposal ends the proposal as REJECTED by person, with an optional note.
func (api *Api) RejectAgentProposal(ctx context.Context, person actiongate.Approver, token string, note *string) (*AgentProposal, error) {
	return api.agentBook().Reject(ctx, person, token, note)
}

// executeIntentProposal carries out a finally approved intent. What it could not do now ends the
// proposal; what may pass (a busy dependency, a full quota, another publish) leaves it pending.
func (api *Api) executeIntentProposal(ctx context.Context, approver actiongate.Approver, p *AgentProposal, next []actiongate.Approval, required int) (*AgentProposal, error) {
	ctx = rdb.WithAgentAttribution(ctx, rdb.AgentAttribution{ClientID: p.ProposerClient, OnBehalfOf: p.ProposerSub, Proposal: p.Token})
	stored, err := ProposedIntentOf(p)
	if err != nil {
		return nil, err
	}
	err = api.publishProposed(ctx, stored, p.ProposerSub, approver.Principal, func(ctx context.Context) (func(*gorm.DB) error, error) {
		return api.consumeProposal(ctx, approver, p, next, required, stored.Token)
	})
	var refused *actiongate.RefusedByPolicy
	var refusal *Error
	reasons := []string{}
	switch {
	case err == nil:
		return api.AgentProposalByToken(ctx, p.Token, nil)
	case errors.As(err, &refused):
		reasons = refused.Reasons
	case errors.Is(err, errProposalMoved):
		reasons = append(reasons, actiongate.ReasonDependencyChanged)
	case errors.As(err, &refusal) && (eligibilityCode(refusal.Code) || refusal.Code == CodeInvalidSpec):
		reasons = append(reasons, actiongate.ReasonDependencyChanged, refusal.Code)
	default:
		return nil, err
	}
	return api.agentBook().End(ctx, p.Token, actiongate.StateRefused, approver.Principal, nil, reasons, time.Now().UTC())
}

// errProposalMoved: what was approved is no longer what would be published.
var errProposalMoved = errors.New("the proposed intent or its devices changed since it was proposed")

// publishProposed creates and publishes stored in ONE lifecycle transaction, so a refusal leaves no
// draft behind. It is Publish's two phases over an intent that does not exist yet. decide is asked
// after Phase A, with no transaction open, and what it returns runs last inside the transaction.
func (api *Api) publishProposed(ctx context.Context, stored *ProposedIntent, proposer, actor string, decide func(context.Context) (func(*gorm.DB) error, error)) error {
	tenant, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if err := checkActor(actor); err != nil {
		return err
	}
	release, err := api.admission.Enter(tenant)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := WithPublishDeadline(ctx)
	defer cancel()

	policy := api.admissionSnapshot()
	d, err := newDraft(CreateRequest{Token: stored.Token, Name: stored.Name, Description: stored.Description, Spec: string(stored.Spec)}, policy)
	if err != nil {
		return err
	}
	spec, err := policy.parse([]byte(d.canonical))
	if err != nil {
		return refuse(CodeInvalidSpec, "%v", err)
	}
	if used, err := api.intentTokenUsed(ctx, tenant, stored.Token); err != nil {
		return err
	} else if used || d.digest != stored.SpecDigest {
		return errProposalMoved
	}
	candidates, err := candidateGroup(api.RDB.DB(ctx), tenant, spec.Point.ConfigKey, string(spec.Class))
	if err != nil {
		return err
	}
	prep, err := phaseA(ctx, Request{Intent: Draft{Token: stored.Token, Lifecycle: intent.LifecycleDraft, Spec: []byte(d.canonical)},
		ExpectedDraftDigest: stored.SpecDigest, Candidates: candidates}, api.Seam, api.Rulings, policy, api.parseStored)
	if err != nil {
		return err
	}
	if prep.StateDigest != stored.StateDigest {
		return errProposalMoved
	}
	if stored.OversizeDigest != "" {
		if large, err := api.oversizeDigest(ctx, spec, prep.StateDigest, policy.ceiling()); err != nil {
			return err
		} else if large != stored.OversizeDigest {
			return errProposalMoved
		}
	}
	consume, err := decide(ctx)
	if err != nil {
		return err
	}
	if api.betweenPhases != nil {
		api.betweenPhases()
	}
	// The person the agent acted for and the approver both stand behind the draft, so neither can
	// later pass for an independent reviewer of it.
	authors := []string{actor}
	if proposer != actor {
		authors = append(authors, proposer)
	}
	return api.writeAdmitted(ctx, tenant, policy, func(tx *gorm.DB, now time.Time) error {
		created, err := d.insert(tx, tenant, actor, authors, now)
		if err != nil {
			return err
		}
		if err := api.commitPublish(tx, now, created, OpPublish, 0, prep, actor); err != nil {
			return err
		}
		return consume(tx)
	})
}

// consumeProposal asks user-management the final decision, under the approver's own token, and
// returns the write that moves p to EXECUTED.
//
// 🔴 THE DECISION IS ASKED BEFORE THE TRANSACTION: no remote call runs under the tenant's intent
// lock. It carries the tenant's kill switch, which this area hears of in no other way (it has no
// broker), so it is refused inside once it is older than the commit-point bound.
func (api *Api) consumeProposal(ctx context.Context, approver actiongate.Approver, p *AgentProposal, next []actiongate.Approval, required int, resultRef string) (func(*gorm.DB) error, error) {
	asked := time.Now()
	dctx, cancel := context.WithTimeout(ctx, actiongate.CommitPointDeadline)
	defer cancel()
	dec, err := api.AgentDecider.Execution(dctx, p.ExecutionQuestion(actiongate.Principals(next), actiongate.ApproverSessions(next)))
	if err != nil {
		return nil, actiongate.DecisionError(err)
	}
	if err := p.CheckFinal(dec, approver, next, required, time.Now().UTC()); err != nil {
		return nil, err
	}
	return func(tx *gorm.DB) error {
		var locked AgentProposal
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("token = ?", p.Token).First(&locked).Error; err != nil {
			return actiongate.ExecutionLockError(err)
		}
		if locked.State != string(actiongate.StateProposed) || locked.Revision != p.Revision {
			return actiongate.ErrNotPending
		}
		now := time.Now().UTC()
		set, err := locked.FinalSet(dec, approver, next, required, resultRef, now)
		if err != nil {
			return err
		}
		// Transition itself refuses a proposal past its expiry.
		if err := actiongate.Transition(tx, &AgentProposal{}, p.Token, actiongate.StateProposed, actiongate.StateExecuted, now, set); err != nil {
			return err
		}
		if time.Since(asked) >= actiongate.CommitPointIdleBound {
			return actiongate.ErrPolicyUnavailable
		}
		return nil
	}, nil
}

// ExpireAgentProposals marks overdue proposals EXPIRED, tenant by tenant. Approval enforces the
// expiry itself, so a late pass lets nothing through.
func (api *Api) ExpireAgentProposals(ctx context.Context) error {
	now := time.Now().UTC()
	tenants, err := api.RDB.TenantsWithMatching(ctx, &AgentProposal{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("state = ? AND expires_at <= ?", string(actiongate.StateProposed), now)
	})
	if err != nil {
		return err
	}
	_, err = core.ForEachTenant(rdb.WithAuditActor(ctx, "system"), tenants, func(tctx context.Context, _ string) error {
		_, err := actiongate.ExpireDue(tctx, api.RDB.DB(tctx), &AgentProposal{}, now)
		return err
	})
	return err
}
