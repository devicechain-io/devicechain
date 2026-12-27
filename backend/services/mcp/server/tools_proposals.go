// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// targetTokenPattern bounds what an agent may put in a target. A refused proposal is stored with
// its targets even when no such alarm or device exists, so a free-form string here would come back to the
// model, unmarked, as an identifier.
var targetTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

const proposalNotice = "Preview. A person must approve in the console Approvals inbox; NOTHING happens until a person approves it in the console. An agent can never approve."

func registerProposals(s *mcp.Server, c *Catalog, t *Tools, enabled bool) {
	registerAction(s, c, &mcp.Tool{Name: "propose_alarm_action", InputSchema: proposalInputSchema(), Description: proposalNotice + " Propose acknowledging or clearing 1 to 100 alarms. Supply your own requestId idempotency key unchanged on retries; dryRun checks without storing."}, []string{coreauth.ScopeActAlarms}, ActionRisk{Impact: ImpactNormal, Reversible: false, Discloses: "stores a request for people to review, including alarm targets and the agent's rationale"}, enabled, t.ProposeAlarmAction)
	registerAction(s, c, &mcp.Tool{Name: "get_proposal", InputSchema: proposalGetSchema(), Description: proposalNotice + " Read one proposal by token. area defaults to device-management; command-delivery requires act:commands, automation (intents) act:intents. Follow your own executed command proposal through get_proposal(area: \"command-delivery\").resultRef (the command token)."}, nil, ActionRisk{Impact: ImpactNormal, Reversible: true, ReadOnly: true, Discloses: "reveals a proposal's targets, author and approval state"}, enabled, t.GetProposal)
	registerAction(s, c, &mcp.Tool{Name: "list_my_proposals", InputSchema: proposalListSchema(), Description: proposalNotice + " List your own proposals, paged and optionally filtered by state and kind."}, nil, ActionRisk{Impact: ImpactNormal, Reversible: true, ReadOnly: true, Discloses: "reveals your own proposals and their approval states a page at a time"}, enabled, t.ListMyProposals)
}

type ProposeAlarmActionInput struct {
	Action      string   `json:"action" jsonschema:"ack or clear"`
	AlarmTokens []string `json:"alarmTokens" jsonschema:"1 to 100 alarm tokens"`
	RequestID   string   `json:"requestId" jsonschema:"caller supplied idempotency key; 1 to 128 printable characters; never changed"`
	Rationale   *string  `json:"rationale,omitempty"`
	DryRun      *bool    `json:"dryRun,omitempty"`
	// ExpectedDigest is the digest of the dry run this submits.
	ExpectedDigest *string `json:"expectedDigest,omitempty"`
}
type AlarmProposalPreview struct {
	AlarmToken         string `json:"alarmToken" prov:"id"`
	State              string `json:"state" prov:"platform"`
	Acknowledged       bool   `json:"acknowledged"`
	HidesLiveCondition bool   `json:"hidesLiveCondition"`
}
type ProposalUntrusted struct {
	Command      *Marked   `json:"command,omitempty" prov:"agent"`
	Payload      *Marked   `json:"payload,omitempty" prov:"agent"`
	DeviceToken  *Marked   `json:"deviceToken,omitempty" prov:"device-reported"`
	Rationale    *Marked   `json:"rationale,omitempty" prov:"agent"`
	Note         *Marked   `json:"note,omitempty" prov:"operator"`
	Name         *Marked   `json:"name,omitempty" prov:"agent"`
	Description  *Marked   `json:"description,omitempty" prov:"agent"`
	Spec         *Marked   `json:"spec,omitempty" prov:"agent"`
	Change       *Marked   `json:"change,omitempty" prov:"agent"`
	OtherTargets []*Marked `json:"otherTargets,omitempty" prov:"device-reported"`
}
type ProposalApproval struct {
	Principal  string `json:"principal" prov:"id"`
	ApprovedAt string `json:"approvedAt" prov:"platform"`
}
type Proposal struct {
	Owner             *ProposalOwner      `json:"owner,omitempty"`
	DeviceToken       string              `json:"deviceToken,omitempty" prov:"id"`
	CommandCutoff     *string             `json:"commandCutoff,omitempty" prov:"platform"`
	ResultRef         *string             `json:"resultRef,omitempty" prov:"id"`
	Token             string              `json:"token" prov:"id"`
	Kind              string              `json:"kind" prov:"platform"`
	State             string              `json:"state" prov:"platform"`
	Targets           []string            `json:"targets" prov:"id"`
	TargetsNote       string              `json:"targetsNote,omitempty" prov:"platform"`
	Digest            string              `json:"digest" prov:"platform"`
	Impact            string              `json:"impact" prov:"platform"`
	TargetCount       int                 `json:"targetCount"`
	ProposerPrincipal string              `json:"proposerPrincipal" prov:"id"`
	ProposerClient    string              `json:"proposerClient" prov:"id"`
	ClientAttested    bool                `json:"clientAttested"`
	PolicyVersion     int                 `json:"policyVersion"`
	RequiredApprovals int                 `json:"requiredApprovals"`
	Approvals         []ProposalApproval  `json:"approvals"`
	Reasons           []string            `json:"reasons" prov:"platform"`
	CreatedAt         string              `json:"createdAt" prov:"platform"`
	ExpiresAt         string              `json:"expiresAt" prov:"platform"`
	DecidedAt         *string             `json:"decidedAt,omitempty" prov:"platform"`
	DecidedBy         *string             `json:"decidedBy,omitempty" prov:"id"`
	BulkChange        *ProposedBulkChange `json:"bulkChange,omitempty"`
	Intent            *ProposedIntent     `json:"intent,omitempty"`
	ReviewURL         string              `json:"reviewUrl,omitempty" prov:"platform" jsonschema:"the console page where people decide this proposal"`
	Untrusted         *ProposalUntrusted  `json:"untrusted,omitempty"`
}
type proposalResponse struct {
	Proposal
	DeviceToken   string                  `json:"deviceToken"`
	Command       string                  `json:"command"`
	Payload       string                  `json:"payload"`
	CommandCutoff *string                 `json:"commandCutoff"`
	ResultRef     *string                 `json:"resultRef"`
	Rationale     string                  `json:"rationale"`
	Note          string                  `json:"note"`
	Bulk          *bulkChangeResponse     `json:"bulkChange"`
	Intent        *proposedIntentResponse `json:"intent"`
}

func (p proposalResponse) output() Proposal {
	out := p.Proposal
	out.Untrusted = &ProposalUntrusted{Rationale: mark(SourceAgent, p.Rationale), Note: mark(SourceOperator, p.Note)}
	out.ResultRef = p.ResultRef
	if p.Bulk != nil {
		change := p.Bulk.ProposedBulkChange
		out.BulkChange = &change
		out.Untrusted.Name, out.Untrusted.Change = mark(SourceAgent, p.Bulk.Name), mark(SourceAgent, p.Bulk.Change)
	}
	out.Targets = make([]string, 0, len(p.Targets))
	for _, target := range p.Targets {
		if targetTokenPattern.MatchString(target) {
			out.Targets = append(out.Targets, target)
			continue
		}
		// Stored targets may bypass MCP input validation. Preserve even empty invalid
		// values as untrusted text, using the least-trusting source class.
		out.Untrusted.OtherTargets = append(out.Untrusted.OtherTargets, &Marked{Value: target, Source: SourceDevice})
	}
	if len(out.Untrusted.OtherTargets) > 0 {
		out.TargetsNote = "some stored targets are not alarm or device tokens and are shown as untrusted text"
	}
	return out
}

type ProposalOutcome struct {
	Status            string                 `json:"status" prov:"platform"`
	Verdict           string                 `json:"verdict" prov:"platform"`
	RequiredApprovals int                    `json:"requiredApprovals"`
	Reasons           []string               `json:"reasons" prov:"platform"`
	Digest            string                 `json:"digest" prov:"platform"`
	ExpiresAt         *string                `json:"expiresAt,omitempty" prov:"platform"`
	TargetCount       int                    `json:"targetCount"`
	Preview           []AlarmProposalPreview `json:"preview"`
	Proposal          *Proposal              `json:"proposal,omitempty"`
	Submit            *ProposalSubmit        `json:"submit,omitempty"`
}

const proposalFields = `token kind state targets digest impact targetCount proposerPrincipal proposerClient clientAttested rationale policyVersion requiredApprovals approvals { principal approvedAt } reasons createdAt expiresAt decidedAt decidedBy note`

var proposeAlarmActionMutation = newDocument("device-management", `mutation ProposeAlarmAction($input: AgentAlarmProposalInput!) {
 proposeAlarmAction(input: $input) { status verdict requiredApprovals reasons digest expiresAt targetCount preview { alarmToken state acknowledged hidesLiveCondition } proposal { `+proposalFields+` } }
}`)
var getProposalQuery = newDocument("device-management", `query GetProposal($token: String!) { agentProposal(token: $token) { `+proposalFields+` } }`)
var listMyProposalsQuery = newDocument("device-management", `query ListMyProposals($criteria: AgentProposalSearchCriteria!) { agentProposals(criteria: $criteria) { results { `+proposalFields+` } pagination { totalRecords } } }`)

func proposalCaller(req *mcp.CallToolRequest, required []string) (string, error) {
	if !carriesActScope(req.Extra, required) {
		return "", fmt.Errorf("%s", markedErrorText(actScopeRefusal))
	}
	token, _, err := callerToken(req)
	return token, err
}

// checkProposalRequest checks the two fields every proposal carries.
func checkProposalRequest(requestID string, rationale *string) error {
	if len(requestID) < 1 || len(requestID) > 128 || !utf8.ValidString(requestID) ||
		strings.ContainsFunc(requestID, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return invalidProposalInput("requestId must contain 1 to 128 printable characters")
	}
	if rationale != nil && (!utf8.ValidString(*rationale) || len(*rationale) > 2048) {
		return invalidProposalInput("rationale must be valid text of at most 2048 bytes")
	}
	return nil
}

// completeOutcome reports whether an area answered a proposal request in full. A stored proposal
// must be named.
func completeOutcome(status, verdict string, stored *proposalResponse) bool {
	named := stored != nil && stored.Token != ""
	return status != "" && verdict != "" && (named || status != "PENDING_APPROVAL" && status != "EXISTING")
}
func invalidProposalInput(message string) error { return fmt.Errorf("%s", markedErrorText(message)) }
func (t *Tools) ProposeAlarmAction(ctx context.Context, req *mcp.CallToolRequest, in ProposeAlarmActionInput) (*mcp.CallToolResult, ProposalOutcome, error) {
	var out ProposalOutcome
	token, err := proposalCaller(req, []string{coreauth.ScopeActAlarms})
	if err != nil {
		return nil, out, err
	}
	action := ""
	switch in.Action {
	case "ack":
		action = "ACK"
	case "clear":
		action = "CLEAR"
	default:
		return nil, out, invalidProposalInput("action must be ack or clear")
	}
	if err := checkProposalRequest(in.RequestID, in.Rationale); err != nil {
		return nil, out, err
	}
	if len(in.AlarmTokens) < 1 || len(in.AlarmTokens) > 100 {
		return nil, out, invalidProposalInput("alarmTokens must contain 1 to 100 tokens")
	}
	for _, tok := range in.AlarmTokens {
		if !targetTokenPattern.MatchString(tok) {
			return nil, out, invalidProposalInput("alarmTokens must be alarm tokens (letters, digits and . _ : - only, at most 128 characters)")
		}
	}
	input := map[string]any{"action": action, "alarmTokens": in.AlarmTokens, "requestId": in.RequestID}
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
			ProposalOutcome
			Stored *proposalResponse `json:"proposal"`
		} `json:"proposeAlarmAction"`
	}
	if err = t.gql.Query(ctx, proposeAlarmActionMutation, token, map[string]any{"input": input}, &resp); err != nil {
		recordProposalError(ctx, err)
		return nil, out, olderProposalService(err)
	}
	if resp.Outcome == nil || !completeOutcome(resp.Outcome.Status, resp.Outcome.Verdict, resp.Outcome.Stored) {
		return nil, out, invalidProposalInput("alarm proposal response is unavailable or incomplete")
	}
	recordProposalDecision(ctx, resp.Outcome.Stored, resp.Outcome.Verdict, resp.Outcome.Reasons)
	out = resp.Outcome.ProposalOutcome
	out.Submit = out.submission(in)
	if resp.Outcome.Stored != nil {
		p := resp.Outcome.Stored.output()
		out.Proposal = &p
	}
	return provenanceResult(out), out, nil
}

// proposalLedger is one area's ledger, as the two proposal reads use it.
type proposalLedger struct {
	area      string
	get, list document
	kinds     []string
	output    func(proposalResponse) Proposal
}

// proposalLedgerFor chooses the ledger of area and returns the caller's token for it. Only
// device-management's is readable with any act scope: the others need their own.
func proposalLedgerFor(req *mcp.CallToolRequest, area string) (proposalLedger, string, error) {
	var ledger proposalLedger
	var scopes []string
	switch area {
	case "", "device-management":
		ledger = proposalLedger{area: "device-management", get: getProposalQuery, list: listMyProposalsQuery,
			kinds: []string{"ALARM_ACK", "ALARM_CLEAR", "BULK_CHANGE"}, output: proposalResponse.output}
		if carriesActScope(req.Extra, []string{coreauth.ScopeActBulkChanges}) {
			ledger.get, ledger.list = getBulkProposalQuery, listMyBulkProposalsQuery
		}
	case "command-delivery":
		scopes = []string{coreauth.ScopeActCommands}
		ledger = proposalLedger{area: area, get: getCommandProposalQuery, list: listMyCommandProposalsQuery,
			kinds: []string{"COMMAND_SEND"}, output: proposalResponse.commandOutput}
	case "automation":
		scopes = []string{coreauth.ScopeActIntents}
		ledger = proposalLedger{area: area, get: getIntentProposalQuery, list: listMyIntentProposalsQuery,
			kinds: []string{"INTENT_PUBLISH"}, output: proposalResponse.intentOutput}
	default:
		return ledger, "", invalidProposalInput("area must be device-management, command-delivery or automation")
	}
	token, err := proposalCaller(req, scopes)
	return ledger, token, err
}

func (t *Tools) queryProposals(ctx context.Context, ledger proposalLedger, doc document, token string, variables map[string]any, out any) error {
	if ledger.area == "automation" { // an optional area: say so when it is not enabled
		return t.queryAutomation(ctx, doc, token, variables, out)
	}
	return t.gql.Query(ctx, doc, token, variables, out)
}

type GetProposalInput struct {
	Area  string `json:"area,omitempty"`
	Token string `json:"token"`
}

func (t *Tools) GetProposal(ctx context.Context, req *mcp.CallToolRequest, in GetProposalInput) (*mcp.CallToolResult, Proposal, error) {
	var out Proposal
	ledger, token, err := proposalLedgerFor(req, in.Area)
	if err != nil {
		return nil, out, err
	}
	var resp struct {
		Proposal proposalResponse `json:"agentProposal"`
	}
	if err = t.queryProposals(ctx, ledger, ledger.get, token, map[string]any{"token": in.Token}, &resp); err != nil {
		return nil, out, err
	}
	if resp.Proposal.Token == "" || resp.Proposal.Token != in.Token {
		return nil, out, invalidProposalInput("proposal response is unavailable or incomplete")
	}
	out = ledger.output(resp.Proposal)
	return provenanceResult(out), out, nil
}

type ListMyProposalsInput struct {
	Area       string `json:"area,omitempty"`
	PageNumber int    `json:"pageNumber,omitempty"`
	PageSize   int    `json:"pageSize,omitempty"`
	State      string `json:"state,omitempty" jsonschema:"optional proposal state"`
	Kind       string `json:"kind,omitempty" jsonschema:"optional proposal kind"`
}
type ListMyProposalsOutput struct {
	Proposals    []Proposal `json:"proposals"`
	TotalRecords int        `json:"totalRecords"`
}

func (t *Tools) ListMyProposals(ctx context.Context, req *mcp.CallToolRequest, in ListMyProposalsInput) (*mcp.CallToolResult, ListMyProposalsOutput, error) {
	out := ListMyProposalsOutput{Proposals: []Proposal{}}
	ledger, token, err := proposalLedgerFor(req, in.Area)
	if err != nil {
		return nil, out, err
	}
	criteria := map[string]any{"pageNumber": clampPageNumber(in.PageNumber), "pageSize": clampPageSize(in.PageSize)}
	if in.State != "" {
		switch in.State {
		case "PROPOSED", "EXECUTED", "REJECTED", "EXPIRED", "REFUSED", "CANCELLED", "KILLED":
			criteria["state"] = in.State
		default:
			return nil, out, invalidProposalInput("invalid proposal state")
		}
	}
	if in.Kind != "" {
		if !slices.Contains(ledger.kinds, in.Kind) {
			return nil, out, invalidProposalInput("invalid proposal kind")
		}
		criteria["kind"] = in.Kind
	}
	var resp struct {
		Proposals struct {
			Results    []proposalResponse `json:"results"`
			Pagination struct {
				TotalRecords *int `json:"totalRecords"`
			} `json:"pagination"`
		} `json:"agentProposals"`
	}
	if err = t.queryProposals(ctx, ledger, ledger.list, token, map[string]any{"criteria": criteria}, &resp); err != nil {
		return nil, out, err
	}
	// Only an explicit array and count distinguish an empty page from a missing answer.
	if resp.Proposals.Results == nil || resp.Proposals.Pagination.TotalRecords == nil {
		return nil, out, invalidProposalInput("proposal page is unavailable or incomplete")
	}
	out.TotalRecords = *resp.Proposals.Pagination.TotalRecords
	for _, p := range resp.Proposals.Results {
		out.Proposals = append(out.Proposals, ledger.output(p))
	}
	return provenanceResult(out), out, nil
}

func proposalInputSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"action", "alarmTokens", "requestId"}, "properties": map[string]any{
		"action":         map[string]any{"type": "string", "enum": []string{"ack", "clear"}},
		"alarmTokens":    map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": map[string]any{"type": "string"}},
		"requestId":      map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Caller supplied idempotency key; forwarded unchanged. Use the same key for retries."},
		"rationale":      map[string]any{"type": "string", "description": "Optional agent rationale, at most 2048 bytes."},
		"dryRun":         map[string]any{"type": "boolean"},
		"expectedDigest": map[string]any{"type": "string", "maxLength": 128, "description": "Optional digest of the dry run that was checked. When the change is no longer the same, the call is refused and nothing is stored."},
	}}
}
func proposalListSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"area":       proposalAreaSchema(),
		"pageNumber": map[string]any{"type": "integer"}, "pageSize": map[string]any{"type": "integer"},
		"state": map[string]any{"type": "string", "enum": []string{"PROPOSED", "EXECUTED", "REJECTED", "EXPIRED", "REFUSED", "CANCELLED", "KILLED"}},
		"kind":  map[string]any{"type": "string", "enum": []string{"ALARM_ACK", "ALARM_CLEAR", "BULK_CHANGE", "COMMAND_SEND", "INTENT_PUBLISH"}},
	}}
}
