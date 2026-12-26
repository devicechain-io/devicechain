// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// A bulk change an agent asks for. The platform plans it when it is proposed and stores the
// contract digest inside what people approve. The final approval plans it again, refuses anything
// but the same contract, and then creates and starts it as the approving person: the agent never
// holds the right to do either.

// MaxProposalDevices bounds one proposal: a list a person can still review.
const MaxProposalDevices = 1000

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
