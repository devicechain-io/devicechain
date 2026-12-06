// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ListIntentEventsInput struct {
	Token    string  `json:"token" jsonschema:"intent token"`
	After    *string `json:"after,omitempty" jsonschema:"opaque cursor from a previous page or event"`
	PageSize *int    `json:"pageSize,omitempty" jsonschema:"events per page (default 25, range 1 to 100)"`
}

type IntentEventsPage struct {
	Edges        []IntentEventEdge `json:"edges"`
	NextCursor   string            `json:"nextCursor" prov:"platform"`
	HasMore      bool              `json:"hasMore"`
	CoverageFrom string            `json:"coverageFrom" prov:"platform"`
	ExpiresAt    string            `json:"expiresAt" prov:"platform"`
}

type IntentEventEdge struct {
	Cursor string             `json:"cursor" prov:"platform"`
	Event  IntentJournalEvent `json:"event"`
}

type IntentJournalEvent struct {
	ID           string                   `json:"id" prov:"id"`
	Token        string                   `json:"token" prov:"id"`
	Kind         string                   `json:"kind" prov:"platform"`
	At           string                   `json:"at" prov:"platform"`
	Epoch        string                   `json:"epoch" prov:"platform"`
	Version      *int                     `json:"version"`
	Code         *string                  `json:"code" prov:"platform"`
	StatusChange *IntentEventStatusChange `json:"statusChange"`
}

type IntentEventStatusChange struct {
	State   *string `json:"state" prov:"platform"`
	Code    *string `json:"code" prov:"platform"`
	Cleared bool    `json:"cleared"`
}

var intentEventsQuery = newDocument("automation", `query ListIntentEvents($token: String!, $after: String, $first: Int!) {
  intentEvents(token: $token, after: $after, first: $first) {
    edges { cursor event { id token kind at epoch version code statusChange { state code cleared } } }
    nextCursor hasMore coverageFrom expiresAt
  }
}`)

func (t *Tools) ListIntentEvents(ctx context.Context, req *mcp.CallToolRequest, in ListIntentEventsInput) (*mcp.CallToolResult, IntentEventsPage, error) {
	first := 25
	if in.PageSize != nil {
		first = *in.PageSize
	}
	if first < 1 || first > 100 {
		return nil, IntentEventsPage{}, fmt.Errorf("pageSize must be between 1 and 100")
	}
	vars := map[string]any{"token": in.Token, "first": first}
	if in.After != nil {
		vars["after"] = *in.After
	}
	var resp struct {
		Page *IntentEventsPage `json:"intentEvents"`
	}
	if err := t.queryIntent(ctx, req, intentEventsQuery, vars, &resp); err != nil {
		if isGraphQLValidationError(err) {
			return nil, IntentEventsPage{}, fmt.Errorf("the intent event feed is unavailable on this automation pod; retry after upgrading")
		}
		return nil, IntentEventsPage{}, err
	}
	if resp.Page == nil || resp.Page.NextCursor == "" || resp.Page.Edges == nil {
		return nil, IntentEventsPage{}, fmt.Errorf("automation returned an incomplete intent event page")
	}
	return provenanceResult(*resp.Page), *resp.Page, nil
}
