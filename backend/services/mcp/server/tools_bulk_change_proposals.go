// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const bulkChangeProposalDescription = " Propose ONE bulk change over a list of 1 to 1000 devices, named by token. The platform plans it and returns the plan; a device that cannot be changed refuses the whole proposal, with a code. People approve that exact plan: if the change or the devices no longer produce it, or a device's current value for the key changed, the proposal is refused (DEPENDENCY_CHANGED) and you propose again. kind is config.set (configSet), facets.set (facetsSet), devices.setEnabled (devicesSetEnabled) or groups.membership (groupsMembership). Start with dryRun: true, and check how many devices the plan admits. Supply your own requestId unchanged on retries. After approval, get_proposal(token).resultRef is the bulk change's token."

func registerBulkChangeProposals(s *mcp.Server, c *Catalog, t *Tools, enabled bool) {
	registerAction(s, c, &mcp.Tool{Name: "propose_bulk_change", Description: proposalNotice + bulkChangeProposalDescription, InputSchema: bulkChangeProposalSchema()},
		[]string{coreauth.ScopeActBulkChanges}, ActionRisk{Impact: ImpactDisruptive, Reversible: false,
			Discloses: "stores a request for people to review: the change, its devices and the agent's rationale; if people approve it, every named device is changed"}, enabled, t.ProposeBulkChange)
}

type ProposeBulkChangeInput struct {
	Name              string         `json:"name"`
	Kind              string         `json:"kind"`
	ConfigSet         map[string]any `json:"configSet,omitempty"`
	FacetsSet         map[string]any `json:"facetsSet,omitempty"`
	DevicesSetEnabled map[string]any `json:"devicesSetEnabled,omitempty"`
	GroupsMembership  map[string]any `json:"groupsMembership,omitempty"`
	DeviceTokens      []string       `json:"deviceTokens"`
	FailureThreshold  *int           `json:"failureThreshold,omitempty"`
	MaxPostsPerSecond *int           `json:"maxPostsPerSecond,omitempty"`
	RequestID         string         `json:"requestId"`
	Rationale         *string        `json:"rationale,omitempty"`
	DryRun            *bool          `json:"dryRun,omitempty"`
	ExpectedDigest    *string        `json:"expectedDigest,omitempty"`
}

type BulkChangePlanRefusal struct {
	Token string `json:"token" prov:"id"`
	Code  string `json:"code" prov:"platform"`
}

type BulkChangePlan struct {
	AdmittedCount  int                     `json:"admittedCount"`
	RefusedCount   int                     `json:"refusedCount"`
	Refusals       []BulkChangePlanRefusal `json:"refusals"`
	ContractDigest string                  `json:"contractDigest" prov:"platform"`
}

type BulkChangeProposalOutcome struct {
	Status            string          `json:"status" prov:"platform"`
	Verdict           string          `json:"verdict" prov:"platform"`
	RequiredApprovals int             `json:"requiredApprovals"`
	Reasons           []string        `json:"reasons" prov:"platform"`
	Digest            string          `json:"digest,omitempty" prov:"platform"`
	ExpiresAt         *string         `json:"expiresAt,omitempty" prov:"platform"`
	TargetCount       int             `json:"targetCount"`
	Plan              *BulkChangePlan `json:"plan,omitempty"`
	Proposal          *Proposal       `json:"proposal,omitempty"`
	Submit            *ProposalSubmit `json:"submit,omitempty"`
}

// ProposedBulkChange is what the platform stored for a bulk-change proposal. Its name and the
// change itself are the agent's own words, so they travel under the proposal's untrusted block.
type ProposedBulkChange struct {
	Kind           string `json:"kind" prov:"platform"`
	ContractDigest string `json:"contractDigest" prov:"platform"`
}

type bulkChangeResponse struct {
	ProposedBulkChange
	Name   string `json:"name"`
	Change string `json:"change"`
}

const bulkProposalFields = proposalFields + ` resultRef bulkChange { name kind change contractDigest }`

var proposeBulkChangeMutation = newDocument("device-management", `mutation ProposeBulkChange($input: AgentBulkChangeProposalInput!) {
 proposeBulkChange(input: $input) { status verdict requiredApprovals reasons digest expiresAt targetCount plan { admittedCount refusedCount refusals { token code } contractDigest } proposal { `+bulkProposalFields+` } }
}`)

// The two reads a caller holding act:bulk-changes uses. Any other caller keeps the documents a
// v2.0 device-management pod also answers, so an upgrade in progress breaks nobody's alarm reads.
var getBulkProposalQuery = newDocument("device-management", `query GetBulkProposal($token: String!) { agentProposal(token: $token) { `+bulkProposalFields+` } }`)
var listMyBulkProposalsQuery = newDocument("device-management", `query ListMyBulkProposals($criteria: AgentProposalSearchCriteria!) { agentProposals(criteria: $criteria) { results { `+bulkProposalFields+` } pagination { totalRecords } } }`)

func (t *Tools) ProposeBulkChange(ctx context.Context, req *mcp.CallToolRequest, in ProposeBulkChangeInput) (*mcp.CallToolResult, BulkChangeProposalOutcome, error) {
	var out BulkChangeProposalOutcome
	token, err := proposalCaller(req, []string{coreauth.ScopeActBulkChanges})
	if err != nil {
		return nil, out, err
	}
	if err := checkProposalRequest(in.RequestID, in.Rationale); err != nil {
		return nil, out, err
	}
	if len(in.DeviceTokens) < 1 || len(in.DeviceTokens) > 1000 {
		return nil, out, invalidProposalInput("deviceTokens must contain 1 to 1000 tokens")
	}
	for _, tok := range in.DeviceTokens {
		if !targetTokenPattern.MatchString(tok) {
			return nil, out, invalidProposalInput("deviceTokens must be device tokens (letters, digits and . _ : - only, at most 128 characters)")
		}
	}
	// Explicit allowlist: no tenant, impact, token or authority can be forwarded.
	input := map[string]any{"name": in.Name, "kind": in.Kind, "deviceTokens": in.DeviceTokens, "requestId": in.RequestID}
	for field, change := range map[string]map[string]any{"configSet": in.ConfigSet, "facetsSet": in.FacetsSet,
		"devicesSetEnabled": in.DevicesSetEnabled, "groupsMembership": in.GroupsMembership} {
		if change != nil {
			input[field] = change
		}
	}
	safety := map[string]any{}
	if in.FailureThreshold != nil {
		safety["failureThreshold"] = *in.FailureThreshold
	}
	if in.MaxPostsPerSecond != nil {
		safety["maxPostsPerSecond"] = *in.MaxPostsPerSecond
	}
	if len(safety) > 0 {
		input["safety"] = safety
	}
	if in.Rationale != nil {
		input["rationale"] = *in.Rationale
	}
	if in.DryRun != nil {
		input["dryRun"] = *in.DryRun
	}
	if in.ExpectedDigest != nil {
		input["expectedDigest"] = *in.ExpectedDigest
	}
	var resp struct {
		Outcome *struct {
			BulkChangeProposalOutcome
			Stored *proposalResponse `json:"proposal"`
		} `json:"proposeBulkChange"`
	}
	if err = t.gql.Query(ctx, proposeBulkChangeMutation, token, map[string]any{"input": input}, &resp); err != nil {
		recordProposalError(ctx, err)
		return nil, out, olderProposalService(err)
	}
	if resp.Outcome == nil || !completeOutcome(resp.Outcome.Status, resp.Outcome.Verdict, resp.Outcome.Stored) {
		return nil, out, invalidProposalInput("bulk change proposal response is unavailable or incomplete")
	}
	recordProposalDecision(ctx, resp.Outcome.Stored, resp.Outcome.Verdict, resp.Outcome.Reasons)
	out = resp.Outcome.BulkChangeProposalOutcome
	out.Submit = out.submission(in)
	if resp.Outcome.Stored != nil {
		p := resp.Outcome.Stored.output()
		out.Proposal = &p
	}
	return provenanceResult(out), out, nil
}

func bulkChangeProposalSchema() map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	object := func(required []string, properties map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": properties}
	}
	return object([]string{"name", "kind", "deviceTokens", "requestId"}, map[string]any{
		"name": map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Name people see for the change."},
		"kind": map[string]any{"type": "string", "enum": []string{"config.set", "facets.set", "devices.setEnabled", "groups.membership"}},
		"configSet": object([]string{"key"}, map[string]any{"key": text("Shared configuration key."), "value": text("New value as text. Omit to unset."),
			"valueType": text("STRING, LONG, DOUBLE, BOOLEAN or JSON. Omit to unset."), "unset": map[string]any{"type": "boolean"}}),
		"facetsSet":         object([]string{"key", "valueType", "value"}, map[string]any{"key": text("Declared facet key."), "valueType": text("The facet's declared type."), "value": text("New value as text.")}),
		"devicesSetEnabled": object([]string{"enabled"}, map[string]any{"enabled": map[string]any{"type": "boolean"}}),
		"groupsMembership":  object([]string{"groupToken", "action"}, map[string]any{"groupToken": text("Static device group."), "action": map[string]any{"type": "string", "enum": []string{"ADD", "REMOVE"}}}),
		"deviceTokens":      map[string]any{"type": "array", "minItems": 1, "maxItems": 1000, "items": map[string]any{"type": "string"}},
		"failureThreshold":  map[string]any{"type": "integer", "minimum": 1, "description": "Failed devices that pause the change."},
		"maxPostsPerSecond": map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "Most devices changed per second; default 10."},
		"requestId":         map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Caller supplied idempotency key; use the same key for retries."},
		"rationale":         map[string]any{"type": "string", "maxLength": 2048, "description": "Why you ask, shown to the approvers as untrusted text."},
		"dryRun":            map[string]any{"type": "boolean"},
		"expectedDigest":    map[string]any{"type": "string", "maxLength": 128, "description": "Optional digest of the dry run that was checked. When the change is no longer the same, the call is refused and nothing is stored."},
	})
}
