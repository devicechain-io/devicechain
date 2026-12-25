// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ListIntentsInput struct {
	PageNumber int    `json:"pageNumber,omitempty" jsonschema:"1-based page number (default 1)"`
	PageSize   int    `json:"pageSize,omitempty" jsonschema:"intents per page (default 25, max 100)"`
	Lifecycle  string `json:"lifecycle,omitempty" jsonschema:"optional lifecycle filter: DRAFT, SHADOW, ACTIVE, SUSPENDED or RETIRED"`
}

type GetIntentInput struct {
	Token string `json:"token" jsonschema:"intent token"`
}

type GetIntentVersionsInput struct {
	Token      string `json:"token" jsonschema:"intent token"`
	PageNumber int    `json:"pageNumber,omitempty" jsonschema:"1-based page number (default 1)"`
	PageSize   int    `json:"pageSize,omitempty" jsonschema:"versions per page (default 25, max 100)"`
}

type IntentUntrusted struct {
	Name           *Marked `json:"name,omitempty" prov:"operator"`
	Description    *Marked `json:"description,omitempty" prov:"operator"`
	Owner          *Marked `json:"owner,omitempty" prov:"operator"`
	DraftSpec      *Marked `json:"draftSpec,omitempty" prov:"operator"`
	StateChangedBy *Marked `json:"stateChangedBy,omitempty" prov:"operator"`
}

type IntentSummary struct {
	Token            string           `json:"token" prov:"id"`
	Lifecycle        string           `json:"lifecycle" prov:"platform"`
	PublishedVersion *int             `json:"publishedVersion,omitempty"`
	CreatedAt        string           `json:"createdAt,omitempty" prov:"platform"`
	UpdatedAt        string           `json:"updatedAt,omitempty" prov:"platform"`
	Untrusted        *IntentUntrusted `json:"untrusted,omitempty"`
}

type IntentDetail struct {
	IntentSummary
	Epoch          int    `json:"epoch"`
	DraftDigest    string `json:"draftDigest,omitempty" prov:"platform"`
	ShadowSince    string `json:"shadowSince,omitempty" prov:"platform"`
	SuspendCode    string `json:"suspendCode,omitempty" prov:"platform"`
	StateChangedAt string `json:"stateChangedAt,omitempty" prov:"platform"`
}

type IntentVersionUntrusted struct {
	Spec        *Marked `json:"spec,omitempty" prov:"operator"`
	PublishedBy *Marked `json:"publishedBy,omitempty" prov:"operator"`
}

type IntentVersion struct {
	Version       int                    `json:"version"`
	SpecDigest    string                 `json:"specDigest,omitempty" prov:"platform"`
	CompilerBuild string                 `json:"compilerBuild,omitempty" prov:"platform"`
	CreatedAt     string                 `json:"createdAt,omitempty" prov:"platform"`
	Untrusted     IntentVersionUntrusted `json:"untrusted"`
}

type ListIntentsOutput struct {
	Intents      []IntentSummary `json:"intents"`
	TotalRecords int             `json:"totalRecords"`
}

type GetIntentOutput struct {
	Intent IntentDetail `json:"intent"`
}

type GetIntentVersionsOutput struct {
	Versions     []IntentVersion `json:"versions"`
	TotalRecords int             `json:"totalRecords"`
}

type intentRecord struct {
	Token            string `json:"token"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Owner            string `json:"owner"`
	Lifecycle        string `json:"lifecycle"`
	Epoch            int    `json:"epoch"`
	DraftSpec        string `json:"draftSpec"`
	DraftDigest      string `json:"draftDigest"`
	PublishedVersion *int   `json:"publishedVersion"`
	ShadowSince      string `json:"shadowSince"`
	SuspendCode      string `json:"suspendCode"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
	StateChangedBy   string `json:"stateChangedBy"`
	StateChangedAt   string `json:"stateChangedAt"`
}

func (r intentRecord) summary() IntentSummary {
	u := IntentUntrusted{
		Name:           mark(SourceOperator, r.Name),
		Description:    mark(SourceOperator, r.Description),
		Owner:          mark(SourceOperator, r.Owner),
		DraftSpec:      mark(SourceOperator, r.DraftSpec),
		StateChangedBy: mark(SourceOperator, r.StateChangedBy),
	}
	out := IntentSummary{
		Token: r.Token, Lifecycle: r.Lifecycle, PublishedVersion: r.PublishedVersion,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if u != (IntentUntrusted{}) {
		out.Untrusted = &u
	}
	return out
}

var listIntentsQuery = newDocument("automation", `query ListIntents($criteria: IntentSearchCriteria!) {
  intents(criteria: $criteria) {
    results { token name description owner lifecycle publishedVersion createdAt updatedAt }
    pagination { totalRecords }
  }
}`)

var getIntentQuery = newDocument("automation", `query GetIntent($token: String!) {
  intent(token: $token) {
    token name description owner lifecycle publishedVersion createdAt updatedAt
    epoch draftSpec draftDigest shadowSince suspendCode stateChangedBy stateChangedAt
  }
}`)

var getIntentVersionsQuery = newDocument("automation", `query GetIntentVersions($token: String!, $criteria: IntentVersionSearchCriteria!) {
  intentVersions(token: $token, criteria: $criteria) {
    results { version spec specDigest compilerBuild publishedBy createdAt }
    pagination { totalRecords }
  }
}`)

func (t *Tools) queryIntent(ctx context.Context, req *mcp.CallToolRequest, doc document, variables map[string]any, out any) error {
	token, _, err := callerToken(req)
	if err != nil {
		return err
	}
	return t.queryAutomation(ctx, doc, token, variables, out)
}

func (t *Tools) queryAutomation(ctx context.Context, doc document, token string, variables map[string]any, out any) error {
	err := t.gql.Query(ctx, doc, token, variables, out)
	// Only enabled areas have an in-cluster Service. Timeouts and GraphQL errors still
	// describe their own failure so an outage or a refusal is visible as such.
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return fmt.Errorf("the automation area is not enabled on this instance")
	}
	return err
}

func (t *Tools) ListIntents(ctx context.Context, req *mcp.CallToolRequest, in ListIntentsInput) (*mcp.CallToolResult, ListIntentsOutput, error) {
	switch in.Lifecycle {
	case "", "DRAFT", "SHADOW", "ACTIVE", "SUSPENDED", "RETIRED":
	default:
		return nil, ListIntentsOutput{}, fmt.Errorf("lifecycle must be DRAFT, SHADOW, ACTIVE, SUSPENDED or RETIRED")
	}
	criteria := map[string]any{"pageNumber": clampPageNumber(in.PageNumber), "pageSize": clampPageSize(in.PageSize)}
	putIfSet(criteria, "lifecycle", in.Lifecycle)
	var resp struct {
		Intents struct {
			Results    []intentRecord `json:"results"`
			Pagination struct {
				TotalRecords int `json:"totalRecords"`
			} `json:"pagination"`
		} `json:"intents"`
	}
	if err := t.queryIntent(ctx, req, listIntentsQuery, map[string]any{"criteria": criteria}, &resp); err != nil {
		return nil, ListIntentsOutput{}, err
	}
	out := ListIntentsOutput{Intents: []IntentSummary{}, TotalRecords: resp.Intents.Pagination.TotalRecords}
	for _, intent := range resp.Intents.Results {
		out.Intents = append(out.Intents, intent.summary())
	}
	return provenanceResult(out), out, nil
}

func (t *Tools) GetIntent(ctx context.Context, req *mcp.CallToolRequest, in GetIntentInput) (*mcp.CallToolResult, GetIntentOutput, error) {
	var resp struct {
		Intent *intentRecord `json:"intent"`
	}
	if err := t.queryIntent(ctx, req, getIntentQuery, map[string]any{"token": in.Token}, &resp); err != nil {
		return nil, GetIntentOutput{}, err
	}
	if resp.Intent == nil {
		return nil, GetIntentOutput{}, fmt.Errorf("automation returned no intent data")
	}
	r := resp.Intent
	out := GetIntentOutput{Intent: IntentDetail{
		IntentSummary: r.summary(), Epoch: r.Epoch, DraftDigest: r.DraftDigest,
		ShadowSince: r.ShadowSince, SuspendCode: r.SuspendCode, StateChangedAt: r.StateChangedAt,
	}}
	return provenanceResult(out), out, nil
}

type intentVersionRecord struct {
	Version       int    `json:"version"`
	Spec          string `json:"spec"`
	SpecDigest    string `json:"specDigest"`
	CompilerBuild string `json:"compilerBuild"`
	PublishedBy   string `json:"publishedBy"`
	CreatedAt     string `json:"createdAt"`
}

func (t *Tools) GetIntentVersions(ctx context.Context, req *mcp.CallToolRequest, in GetIntentVersionsInput) (*mcp.CallToolResult, GetIntentVersionsOutput, error) {
	criteria := map[string]any{"pageNumber": clampPageNumber(in.PageNumber), "pageSize": clampPageSize(in.PageSize)}
	var resp struct {
		Versions struct {
			Results    []intentVersionRecord `json:"results"`
			Pagination struct {
				TotalRecords int `json:"totalRecords"`
			} `json:"pagination"`
		} `json:"intentVersions"`
	}
	vars := map[string]any{"token": in.Token, "criteria": criteria}
	if err := t.queryIntent(ctx, req, getIntentVersionsQuery, vars, &resp); err != nil {
		return nil, GetIntentVersionsOutput{}, err
	}
	out := GetIntentVersionsOutput{Versions: []IntentVersion{}, TotalRecords: resp.Versions.Pagination.TotalRecords}
	for _, v := range resp.Versions.Results {
		out.Versions = append(out.Versions, IntentVersion{
			Version: v.Version, SpecDigest: v.SpecDigest, CompilerBuild: v.CompilerBuild, CreatedAt: v.CreatedAt,
			Untrusted: IntentVersionUntrusted{Spec: mark(SourceOperator, v.Spec), PublishedBy: mark(SourceOperator, v.PublishedBy)},
		})
	}
	return provenanceResult(out), out, nil
}
