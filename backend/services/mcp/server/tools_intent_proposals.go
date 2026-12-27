// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const intentProposalDescription = " Propose ONE new automation intent: a configuration value the devices of one published dynamic group version should hold. The platform checks the document and counts the devices. If people approve, the intent is created and published in SHADOW: it is evaluated and changes no device, and letting it act is a separate review by people. It cannot change an intent that exists. The approval is bound to the document and the devices: if either changed, the proposal is refused (DEPENDENCY_CHANGED) and you propose again. Start with dryRun: true. Supply your own requestId unchanged on retries. After approval, get_proposal(area: \"automation\").resultRef is the intent's token."

func registerIntentProposals(s *mcp.Server, c *Catalog, t *Tools, enabled bool) {
	registerAction(s, c, &mcp.Tool{Name: "propose_intent", Description: proposalNotice + intentProposalDescription, InputSchema: intentProposalSchema()},
		[]string{coreauth.ScopeActIntents}, ActionRisk{Impact: ImpactNormal, Reversible: true,
			Discloses: "stores a request for people to review: the intent, its device group and the agent's rationale; if people approve it, an intent that only observes is published"}, enabled, t.ProposeIntent)
}

type ProposeIntentInput struct {
	Token       string          `json:"token"`
	Name        string          `json:"name"`
	Description *string         `json:"description,omitempty"`
	Spec        json.RawMessage `json:"spec"`
	RequestID   string          `json:"requestId"`
	Rationale   *string         `json:"rationale,omitempty"`
	DryRun      *bool           `json:"dryRun,omitempty"`

	ExpectedDigest *string `json:"expectedDigest,omitempty"`
}

type IntentProposalDeclaration struct {
	DeclaredValueType *string `json:"declaredValueType,omitempty" prov:"platform"`
	Count             int     `json:"count"`
}

// IntentProposalPreview leaves out the platform's sentence about a refusal, which may quote stored
// text: the codes say the same.
type IntentProposalPreview struct {
	Eligibility      string                      `json:"eligibility" prov:"platform"`
	TargetCode       *string                     `json:"targetCode,omitempty" prov:"platform"`
	OtherIntentToken *string                     `json:"otherIntentToken,omitempty" prov:"id"`
	MemberCount      *int                        `json:"memberCount,omitempty"`
	PresentCount     *int                        `json:"presentCount,omitempty"`
	Declarations     []IntentProposalDeclaration `json:"declarations,omitempty"`
}

type IntentProposalOutcome struct {
	Status            string                 `json:"status" prov:"platform"`
	Verdict           string                 `json:"verdict" prov:"platform"`
	RequiredApprovals int                    `json:"requiredApprovals"`
	Reasons           []string               `json:"reasons" prov:"platform"`
	Digest            string                 `json:"digest" prov:"platform"`
	ExpiresAt         *string                `json:"expiresAt,omitempty" prov:"platform"`
	TargetCount       int                    `json:"targetCount"`
	Preview           *IntentProposalPreview `json:"preview,omitempty"`
	Proposal          *Proposal              `json:"proposal,omitempty"`
	Submit            *ProposalSubmit        `json:"submit,omitempty"`
}

// ProposedIntent is what the platform stored for an intent proposal. Its name, description and
// document are the agent's own words, so they travel under the proposal's untrusted block.
type ProposedIntent struct {
	Token      string `json:"token" prov:"id"`
	SpecDigest string `json:"specDigest" prov:"platform"`
}

type proposedIntentResponse struct {
	ProposedIntent
	Name        string `json:"name"`
	Description string `json:"description"`
	Spec        string `json:"spec"`
}

const intentProposalFields = proposalFields + ` resultRef intent { token name description spec specDigest }`

var proposeIntentMutation = newDocument("automation", `mutation ProposeIntent($input: AgentIntentProposalInput!) {
 proposeIntent(input: $input) { status verdict requiredApprovals reasons digest expiresAt targetCount preview { eligibility targetCode otherIntentToken memberCount presentCount declarations { declaredValueType count } } proposal { `+intentProposalFields+` } }
}`)
var getIntentProposalQuery = newDocument("automation", `query GetIntentProposal($token: String!) { agentProposal(token: $token) { `+intentProposalFields+` } }`)
var listMyIntentProposalsQuery = newDocument("automation", `query ListMyIntentProposals($criteria: AgentProposalSearchCriteria!) { agentProposals(criteria: $criteria) { results { `+intentProposalFields+` } pagination { totalRecords } } }`)

func (p proposalResponse) intentOutput() Proposal {
	out := p.output()
	out.Owner = &ProposalOwner{Area: "automation", Token: p.Token}
	if p.Intent != nil {
		stored := p.Intent.ProposedIntent
		out.Intent = &stored
		out.Untrusted.Name, out.Untrusted.Description = mark(SourceAgent, p.Intent.Name), mark(SourceAgent, p.Intent.Description)
		out.Untrusted.Spec = mark(SourceAgent, p.Intent.Spec)
	}
	return out
}

func (t *Tools) ProposeIntent(ctx context.Context, req *mcp.CallToolRequest, in ProposeIntentInput) (*mcp.CallToolResult, IntentProposalOutcome, error) {
	var out IntentProposalOutcome
	token, err := proposalCaller(req, []string{coreauth.ScopeActIntents})
	if err != nil {
		return nil, out, err
	}
	if err := checkProposalRequest(in.RequestID, in.Rationale); err != nil {
		return nil, out, err
	}
	if !targetTokenPattern.MatchString(in.Token) {
		return nil, out, invalidProposalInput("token must be an intent token (letters, digits and hyphens, at most 128 characters)")
	}
	// Explicit allowlist: no tenant, owner, authority or lifecycle can be forwarded.
	input := map[string]any{"token": in.Token, "name": in.Name, "spec": string(in.Spec), "requestId": in.RequestID}
	if in.Description != nil {
		input["description"] = *in.Description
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
			IntentProposalOutcome
			Stored *proposalResponse `json:"proposal"`
		} `json:"proposeIntent"`
	}
	if err = t.queryAutomation(ctx, proposeIntentMutation, token, map[string]any{"input": input}, &resp); err != nil {
		recordProposalError(ctx, err)
		return nil, out, olderProposalService(err)
	}
	if resp.Outcome == nil || !completeOutcome(resp.Outcome.Status, resp.Outcome.Verdict, resp.Outcome.Stored) {
		return nil, out, invalidProposalInput("intent proposal response is unavailable or incomplete")
	}
	recordProposalDecision(ctx, resp.Outcome.Stored, resp.Outcome.Verdict, resp.Outcome.Reasons)
	out = resp.Outcome.IntentProposalOutcome
	out.Submit = out.submission(in)
	if resp.Outcome.Stored != nil {
		p := resp.Outcome.Stored.intentOutput()
		out.Proposal = &p
	}
	return provenanceResult(out), out, nil
}

func intentProposalSchema() map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	number := func(description string) map[string]any {
		return map[string]any{"type": "integer", "minimum": 1, "description": description}
	}
	object := func(required []string, properties map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": properties}
	}
	return object([]string{"token", "name", "spec", "requestId"}, map[string]any{
		"token":       map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Token the intent will have. A tenant never uses one twice."},
		"name":        map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Name people see for the intent."},
		"description": map[string]any{"type": "string", "maxLength": 1024},
		"spec": object([]string{"target", "point", "value", "class", "ceiling", "reconcile"}, map[string]any{
			"target":  object([]string{"groupToken", "groupVersion"}, map[string]any{"groupToken": text("Dynamic device group."), "groupVersion": number("Published version of the group.")}),
			"point":   object([]string{"configKey"}, map[string]any{"configKey": text("Shared configuration key.")}),
			"value":   object([]string{}, map[string]any{"valueType": text("STRING, LONG, DOUBLE, BOOLEAN or JSON. Omit to unset."), "value": text("The value as text. Omit to unset."), "unset": map[string]any{"type": "boolean"}}),
			"class":   map[string]any{"type": "string", "enum": []string{"SCHEDULE", "OPTIMIZATION"}},
			"ceiling": object([]string{"maxDevices"}, map[string]any{"maxDevices": number("Most devices the group may hold.")}),
			"reconcile": object([]string{"minIntervalSeconds", "maxLinesPerReconcile", "maxActuationsPerDevicePerDay", "manualDwellSeconds"}, map[string]any{
				"minIntervalSeconds": number("Least seconds between evaluations."), "maxLinesPerReconcile": number("Most device changes per evaluation."),
				"maxActuationsPerDevicePerDay": number("Most changes to one device in a day."),
				"manualDwellSeconds":           map[string]any{"type": "integer", "minimum": 0, "description": "Seconds to leave a device alone after a person changed it."}}),
		}),
		"requestId":      map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Caller supplied idempotency key; use the same key for retries."},
		"rationale":      map[string]any{"type": "string", "maxLength": 2048, "description": "Why you ask, shown to the approvers as untrusted text."},
		"dryRun":         map[string]any{"type": "boolean"},
		"expectedDigest": map[string]any{"type": "string", "maxLength": 128, "description": "Optional digest of the dry run that was checked. When the intent or its devices are no longer the same, the call is refused and nothing is stored."},
	})
}
