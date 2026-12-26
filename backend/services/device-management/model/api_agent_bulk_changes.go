// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A bulk change an agent asks for. The platform plans it when it is proposed and stores the
// contract digest inside what people approve. The final approval plans it again, refuses anything
// but the same contract, and then creates and starts it as the approving person: the agent never
// holds the right to do either.

// MaxProposalDevices bounds one proposal: a list a person can still review.
const MaxProposalDevices = 1000

// MaxProposalCurrentValues bounds the distinct present values shown for one proposal.
const MaxProposalCurrentValues = 20

// ProposalImpactDisruptive marks a change that takes devices out of service.
const ProposalImpactDisruptive = "DISRUPTIVE"

// proposableBulkKinds are the bulk-change kinds an agent may ask for. Firmware assignment has its
// own review, and a reversal is a person's correction.
var proposableBulkKinds = []string{FleetKindConfigSet, FleetKindFacetsSet, FleetKindDevicesSetEnabled, FleetKindGroupsMembership}

// BulkChangeProposalRequest is an agent's request. Change.Token is ignored: the platform names it.
type BulkChangeProposalRequest struct {
	Change    FleetOperationCreateRequest
	RequestId string
	Rationale *string
	DryRun    bool
	// ExpectedDigest is what the caller's dry run answered; nil asks for no comparison.
	ExpectedDigest *string
}

// BulkChangeProposalOutcome is the answer, with the plan the platform computed once the policy allowed it.
type BulkChangeProposalOutcome struct {
	actiongate.Outcome[AgentProposal]
	Plan *FleetPlan
}

// ProposedBulkChange is the stored action of a bulk-change proposal.
type ProposedBulkChange struct {
	Name   string          `json:"name"`
	Kind   string          `json:"kind"`
	Intent json.RawMessage `json:"intent"`
	Safety ledger.Safety   `json:"safety"`
	// RequestDigest is what was asked, ContractDigest what the platform planned for it.
	RequestDigest  string `json:"requestDigest"`
	ContractDigest string `json:"contractDigest"`
	// ValuesDigest covers what the devices held for a config.set's key (proposedValuesDigest).
	ValuesDigest string `json:"valuesDigest,omitempty"`
}

// proposedValuesDigest is the digest of what the devices hold for the key a config.set writes:
// every value whole, in ascending device order. Other kinds answer "". It is the same whenever the
// values are, so a dry run carries the digest its proposal will. It is made under the instance's
// key because the agent sees it: a plain hash could be compared with guesses at a value it may
// not read.
func (api *Api) proposedValuesDigest(ctx context.Context, db *gorm.DB, change *FleetConfigSetIntent, tokens []string) (string, error) {
	if change == nil {
		return "", nil
	}
	if api.DeviceSecretKey == nil {
		return "", errNoDeviceSecretKey
	}
	var ids []uint
	if err := db.Model(&Device{}).Where("token IN ?", tokens).Order("id").Pluck("id", &ids).Error; err != nil {
		return "", err
	}
	h := sha256.New()
	for some := range slices.Chunk(ids, valuesPerRead) {
		var held []EntityAttribute
		if err := rdb.FindByKeys(db.Select("entity_id", "value_type", "value").
			Where("entity_type = ? AND scope = ? AND attr_key = ? AND value IS NOT NULL", string(entity.TypeDevice), string(AttributeScopeShared), strings.TrimSpace(change.Key)).
			Order("entity_id"), &held, "entity_id", some); err != nil {
			return "", err
		}
		for _, a := range held {
			fmt.Fprintf(h, "%d:%s:%d:%s", a.EntityId, a.ValueType, len(a.Value.String), a.Value.String)
		}
	}
	tenant, _ := core.TenantFromContext(ctx)
	return api.DeviceSecretKey.AccessTokenDigest(tenant, "proposed-values:"+hex.EncodeToString(h.Sum(nil)))
}

// valuesPerRead bounds one read of proposedValuesDigest: values may be large (MaxAttributeValueBytes).
const valuesPerRead = 100

// ProposedBulkChangeOf decodes the action of p, or nil for another kind.
func ProposedBulkChangeOf(p *AgentProposal) (*ProposedBulkChange, error) {
	if p.Kind != string(actiongate.KindBulkChange) {
		return nil, nil
	}
	var out ProposedBulkChange
	if err := json.Unmarshal(p.Payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// request rebuilds the create request under token, with the limits resolved when it was proposed.
func (c *ProposedBulkChange) request(token string, devices []string) (*FleetOperationCreateRequest, error) {
	narrow := func(v *int64) *int32 {
		if v == nil {
			return nil
		}
		n := int32(*v)
		return &n
	}
	req := &FleetOperationCreateRequest{Token: token, Name: c.Name, Kind: c.Kind, DeviceTokens: devices, Safety: FleetSafetyRequest{
		MaxPostsPerSecond: narrow(c.Safety.MaxPostsPerSecond), FailureThreshold: narrow(c.Safety.FailureThreshold),
		AmbiguityThreshold: narrow(c.Safety.AmbiguityThreshold), SettleDeadlineSeconds: narrow(&c.Safety.SettleDeadlineSeconds)}}
	var intent any
	switch c.Kind {
	case FleetKindConfigSet:
		req.ConfigSet = &FleetConfigSetIntent{}
		intent = req.ConfigSet
	case FleetKindFacetsSet:
		req.FacetsSet = &FleetFacetsSetIntent{}
		intent = req.FacetsSet
	case FleetKindDevicesSetEnabled:
		req.DevicesSetEnabled = &FleetDevicesSetEnabledIntent{}
		intent = req.DevicesSetEnabled
	case FleetKindGroupsMembership:
		req.GroupsMembership = &FleetGroupsMembershipIntent{}
		intent = req.GroupsMembership
	default:
		return nil, fmt.Errorf("unimplemented bulk change kind %q", c.Kind)
	}
	return req, json.Unmarshal(c.Intent, intent)
}

// ProposeBulkChange plans an agent's bulk change and records the request
// (actiongate.Book.Propose). It changes nothing and creates no bulk change. A device the plan
// would refuse makes the whole proposal a refusal, so what people review is what runs.
func (api *Api) ProposeBulkChange(ctx context.Context, proposer actiongate.Proposer, in BulkChangeProposalRequest) (result *BulkChangeProposalOutcome, resultErr error) {
	defer func() {
		if !in.DryRun {
			status := ""
			if result != nil {
				status = result.Status
			}
			api.AgentMetrics.proposal(actiongate.KindBulkChange, status, resultErr)
		}
	}()
	if err := actiongate.CheckRequest(in.RequestId, in.Rationale); err != nil {
		return nil, err
	}
	req := in.Change
	if !slices.Contains(proposableBulkKinds, req.Kind) {
		return nil, fleetErr(FleetCodeInvalidRequest, "an agent may propose only these kinds of bulk change: %v", proposableBulkKinds)
	}
	if req.Name == "" || len(req.Name) > 128 {
		return nil, fleetErr(FleetCodeInvalidRequest, "name must be 1-128 characters")
	}
	// Sorted, so the digest depends only on what is asked.
	req.DeviceTokens = normalizeFleetTokens(req.DeviceTokens)
	slices.Sort(req.DeviceTokens)
	if n := len(req.DeviceTokens); n > MaxProposalDevices {
		return nil, fleetErr(FleetCodeOperationTooLarge, "a proposal names at most %d devices, got %d", MaxProposalDevices, n)
	}
	asked, err := normalizeFleetRequest(&req)
	if err != nil {
		return nil, err
	}
	stored := ProposedBulkChange{Name: req.Name, Kind: req.Kind, Intent: json.RawMessage(asked.intentJSON),
		Safety: asked.safety, RequestDigest: asked.requestDigest}
	ask := actiongate.Ask[AgentProposal]{Kind: actiongate.KindBulkChange, RequestId: in.RequestId, Rationale: in.Rationale, DryRun: in.DryRun, ExpectedDigest: in.ExpectedDigest,
		Impact: ProposalImpactNormal, TargetCount: len(req.DeviceTokens)}
	if req.DevicesSetEnabled != nil && !req.DevicesSetEnabled.Enabled {
		ask.Impact = ProposalImpactDisruptive
	}
	if ask.Targets, err = actiongate.Canonical(req.DeviceTokens); err != nil {
		return nil, err
	}
	ask.Dependencies = []byte("{}")
	seal := func(ask *actiongate.Ask[AgentProposal]) (err error) {
		if ask.Payload, err = actiongate.Canonical(stored); err == nil {
			ask.Digest = actiongate.Digest(ask.Kind, ask.Payload, ask.Targets)
		}
		return err
	}
	if err := seal(&ask); err != nil {
		return nil, err
	}
	var plan *FleetPlan
	ask.Prepare = func(ask *actiongate.Ask[AgentProposal]) (err error) {
		if plan, err = api.PlanFleetOperation(ctx, &req); err != nil {
			return err
		}
		ask.Refusals = slices.Sorted(maps.Keys(plan.RefusalCounts))
		stored.ContractDigest = plan.ContractDigest
		if stored.ValuesDigest, err = api.proposedValuesDigest(ctx, api.RDB.DB(ctx), req.ConfigSet, req.DeviceTokens); err != nil {
			return err
		}
		return seal(ask)
	}
	ask.Same = func(prior *AgentProposal) bool {
		was, err := ProposedBulkChangeOf(prior)
		return err == nil && was != nil && was.Name == req.Name && was.RequestDigest == stored.RequestDigest
	}
	out, err := api.agentBook().Propose(ctx, proposer, ask)
	if err != nil {
		return nil, err
	}
	result = &BulkChangeProposalOutcome{Outcome: *out}
	// A refusal comes with a plan only when the plan is the refusal: the tokens it names are the caller's.
	if out.Verdict == actiongate.VerdictApprove || (plan != nil && plan.Refused > 0) {
		result.Plan = plan
	}
	return result, nil
}

// executeBulkProposal carries out a finally approved bulk change: plan again, create under the
// proposal's own effect token (so a retry resumes the same change), ask the decision again, and
// start it in the transaction that consumes the proposal.
func (api *Api) executeBulkProposal(ctx context.Context, approver actiongate.Approver, p *AgentProposal, next []actiongate.Approval, required int, willRetry bool) (result *AgentProposal, resultErr error) {
	started := time.Now()
	defer func() {
		if !willRetry || !errors.Is(resultErr, actiongate.ErrNotPending) {
			api.AgentMetrics.execution(actiongate.KindBulkChange, executionResult(result, resultErr), time.Since(started))
		}
	}()
	ctx = rdb.WithAgentAttribution(ctx, rdb.AgentAttribution{ClientID: p.ProposerClient, OnBehalfOf: p.ProposerSub, Proposal: p.Token})
	refuse := func(reasons ...string) (*AgentProposal, error) {
		ended, err := api.agentBook().End(ctx, p.Token, actiongate.StateRefused, approver.Principal, nil, reasons, time.Now().UTC())
		if err == nil {
			api.abandonProposedChange(ctx, p, approver.Principal)
		}
		return ended, err
	}
	stored, err := ProposedBulkChangeOf(p)
	if err != nil {
		return nil, err
	}
	var devices []string
	if err := json.Unmarshal(p.TargetSet, &devices); err != nil {
		return nil, err
	}
	req, err := stored.request(p.EffectToken, devices)
	if err != nil {
		return nil, err
	}
	plan, err := api.PlanFleetOperation(ctx, req)
	var refusal *FleetOperationError
	switch {
	case errors.As(err, &refusal) && refusal.Code != FleetCodeKindNotExecutable:
		// The key, facet or group it names is no longer what it was.
		return refuse(actiongate.ReasonDependencyChanged)
	case err != nil:
		return nil, err
	case plan.ContractDigest != stored.ContractDigest:
		return refuse(actiongate.ReasonDependencyChanged)
	}
	if values, err := api.proposedValuesDigest(ctx, api.RDB.DB(ctx), req.ConfigSet, devices); err != nil {
		return nil, err
	} else if values != stored.ValuesDigest {
		// A device holds another value than the one the change was reviewed against.
		return refuse(actiongate.ReasonDependencyChanged)
	}
	op, err := api.CreateFleetOperation(ctx, req, approver.Principal)
	if err != nil {
		return nil, err
	}
	if op.ContractDigest != stored.ContractDigest || op.Dispatch != FleetDispatchReady {
		// Targets changed between the two plans, or somebody ended this change by its own token.
		return refuse(actiongate.ReasonDependencyChanged)
	}
	for reenabled := false; ; reenabled = true {
		generation, err := api.startProposedChange(ctx, approver, p, op, next, required)
		var refused *actiongate.RefusedByPolicy
		switch {
		case err == nil:
			return api.AgentProposalByToken(ctx, p.Token, nil)
		case errors.As(err, &refused):
			return refuse(refused.Reasons...)
		case errors.Is(err, errFenceNeedsReenable) && reenabled:
			return nil, actiongate.ErrFenceClosed
		case !errors.Is(err, errFenceNeedsReenable):
			return nil, err
		}
		if err := api.reenableFence(ctx, generation); err != nil {
			return nil, err
		}
	}
}

// startProposedChange asks the decision and starts op, consuming the proposal in the start's own
// transaction. It answers the decision's actuation generation.
//
// 🔴 THE DECISION IS ASKED BEFORE THE TRANSACTION, not inside it: a start takes the tenant's and the
// instance's admission locks, and no remote call may run under those. It is refused inside once it
// is older than the commit-point bound.
func (api *Api) startProposedChange(ctx context.Context, approver actiongate.Approver, p *AgentProposal, op *FleetOperation, next []actiongate.Approval, required int) (int, error) {
	asked := time.Now()
	dctx, cancel := context.WithTimeout(ctx, actiongate.CommitPointDeadline)
	defer cancel()
	dec, err := api.AgentDecider.Execution(dctx, p.ExecutionQuestion(actiongate.Principals(next), actiongate.ApproverSessions(next)))
	if err != nil {
		return 0, actiongate.DecisionError(err)
	}
	if err := p.CheckFinal(dec, approver, next, required, time.Now().UTC()); err != nil {
		return 0, err
	}
	by := FleetApprover{Name: approver.Principal, Authorities: "device:write fleet:operate", Session: approver.Sid}
	_, err = api.startFleetOperation(ctx, op.Token, op.ContractDigest, by, func(tx *gorm.DB) error {
		var locked AgentProposal
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("token = ?", p.Token).First(&locked).Error; err != nil {
			return actiongate.ExecutionLockError(err)
		}
		if locked.State != string(actiongate.StateProposed) || locked.Revision != p.Revision {
			return actiongate.ErrNotPending
		}
		if api.KillFeed == nil || !api.KillFeed.Fresh(api.KillFeed.Now()) {
			return actiongate.ErrFenceUnavailable
		}
		state, err := fenceReadTx(tx)
		if err != nil {
			return err
		}
		if err := fenceVerdictErr(state, dec.ActuationGeneration); err != nil {
			return err
		}
		now := time.Now().UTC()
		set, err := locked.FinalSet(dec, approver, next, required, op.Token, now)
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
	})
	return dec.ActuationGeneration, err
}

// refuseProposedChange keeps a change an agent proposed off the ordinary start: only its proposal's
// final approval starts it. The proposal's effect token is the mark, and it is stored before the
// change exists, so reading it ahead of the start's transaction misses nothing. Every effect token
// begins with actiongate.TokenPrefix, so an ordinary change never reads the ledger.
func (api *Api) refuseProposedChange(ctx context.Context, token string) error {
	if !strings.HasPrefix(token, actiongate.TokenPrefix) {
		return nil
	}
	var n int64
	if err := api.RDB.DB(ctx).Model(&AgentProposal{}).Where("effect_token = ?", token).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return fleetErr(FleetCodeIllegalTransition, "an agent proposed this bulk change: only the final approval of its proposal starts it")
	}
	return nil
}

// abandonProposedChange ends the READY bulk change an earlier, interrupted approval may have
// created for p. Best effort: one left behind has started nothing and expires by itself.
func (api *Api) abandonProposedChange(ctx context.Context, p *AgentProposal, actor string) {
	op, err := api.fleetOperationByToken(ctx, p.EffectToken)
	if err != nil || op == nil || op.Dispatch != FleetDispatchReady {
		return
	}
	_, _ = api.fleetControl(ctx, op.Token, fleetEventAbort, func(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
		if op.Dispatch != FleetDispatchReady {
			return nil, nil, illegal(op, "abandoned")
		}
		return fleetAbortChanges(tx, op, now, actor, "", fleetEventAbort)
	})
}

// ProposalCurrentValue counts the targets of a config.set that hold one value now. A nil Value
// counts the devices that hold none.
type ProposalCurrentValue struct {
	Value     *string
	ValueType *string
	Devices   int
}

// ProposalCurrentValues is what the devices of a config.set proposal hold NOW for its key: Held most
// common first and at most MaxProposalCurrentValues, Digest over every one (what an approval sends
// back), and whether it differs from when the change was proposed.
type ProposalCurrentValues struct {
	Held    []ProposalCurrentValue
	Digest  string
	Changed bool
}

// checkValuesSeen refuses an approval by a person whose page showed other values than the proposal
// was planned over: they reviewed another change than the one that would run.
func (api *Api) checkValuesSeen(ctx context.Context, token string, seen *string) error {
	p, err := api.AgentProposalByToken(ctx, token, nil)
	if err != nil {
		return err
	}
	stored, err := ProposedBulkChangeOf(p)
	if err != nil || stored == nil || stored.ValuesDigest == "" {
		return err
	}
	if seen == nil || *seen != stored.ValuesDigest {
		return actiongate.ErrDigestMismatch
	}
	return nil
}

// ProposalCurrentValues reads them in one snapshot, so the digest is of the values shown. Other
// kinds answer nil.
func (api *Api) ProposalCurrentValues(ctx context.Context, p *AgentProposal) (*ProposalCurrentValues, error) {
	stored, err := ProposedBulkChangeOf(p)
	if err != nil || stored == nil || stored.Kind != FleetKindConfigSet {
		return nil, err
	}
	var intent FleetConfigSetIntent
	var tokens []string
	if err := errors.Join(json.Unmarshal(stored.Intent, &intent), json.Unmarshal(p.TargetSet, &tokens)); err != nil {
		return nil, err
	}
	var rows []struct {
		ValueType sql.NullString
		Value     sql.NullString
		Devices   int
	}
	out := &ProposalCurrentValues{}
	if err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(ctx context.Context, db *gorm.DB) (err error) {
		if out.Digest, err = api.proposedValuesDigest(ctx, db, &intent, tokens); err != nil {
			return err
		}
		return db.Model(&Device{}).
			Joins("LEFT JOIN entity_attributes a ON a.tenant_id = devices.tenant_id AND a.entity_type = ? AND a.entity_id = devices.id AND a.scope = ? AND a.attr_key = ? AND a.deleted_at IS NULL",
				string(entity.TypeDevice), string(AttributeScopeShared), intent.Key).
			Where("devices.token IN ?", tokens).
			Select("a.value_type, a.value, count(*) AS devices").Group("a.value_type, a.value").
			Order("devices DESC, a.value_type, a.value").Limit(MaxProposalCurrentValues).Scan(&rows).Error
	}); err != nil {
		return nil, err
	}
	out.Changed = out.Digest != stored.ValuesDigest
	for _, r := range rows {
		v := ProposalCurrentValue{Devices: r.Devices}
		if r.Value.Valid {
			v.Value = &r.Value.String
		}
		if r.ValueType.Valid {
			v.ValueType = &r.ValueType.String
		}
		out.Held = append(out.Held, v)
	}
	return out, nil
}

// proposalRights are what a person needs to read and to decide a proposal of each kind this area
// holds. The first write is also the structural check made before the proposal is read.
type proposalRights struct {
	Read    auth.Authority
	Write   []auth.Authority
	Propose auth.Authority
}

// ProposalRights is this area's vocabulary; command proposals belong to command-delivery.
var ProposalRights = map[actiongate.Kind]proposalRights{
	actiongate.KindAlarmAck:   {auth.AlarmRead, []auth.Authority{auth.AlarmWrite}, auth.AlarmPropose},
	actiongate.KindAlarmClear: {auth.AlarmRead, []auth.Authority{auth.AlarmWrite}, auth.AlarmPropose},
	actiongate.KindBulkChange: {auth.DeviceRead, []auth.Authority{auth.FleetOperate, auth.DeviceWrite}, auth.BulkChangePropose},
}
