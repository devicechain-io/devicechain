// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ListIntentPlansInput struct {
	Token      string `json:"token" jsonschema:"intent token"`
	PageNumber int    `json:"pageNumber,omitempty" jsonschema:"1-based page number (default 1)"`
	PageSize   int    `json:"pageSize,omitempty" jsonschema:"plans per page (default 25, max 100)"`
}

// IntentPlan is one recorded evaluation of an intent. Every field is a platform value:
// codes come from a closed vocabulary and the counts are computed, so nothing here is
// text a person or a device wrote. A count is null, never zero, when no device was read
// or there was no earlier evaluation to compare with.
type IntentPlan struct {
	Version                   int     `json:"version"`
	Epoch                     int     `json:"epoch"`
	Shadow                    bool    `json:"shadow"`
	EvaluatedAt               string  `json:"evaluatedAt" prov:"platform"`
	TargetRejectedCode        *string `json:"targetRejectedCode" prov:"platform"`
	CeilingExceeded           bool    `json:"ceilingExceeded"`
	MemberCount               *int    `json:"memberCount"`
	InSyncCount               *int    `json:"inSyncCount"`
	DriftedCount              *int    `json:"driftedCount"`
	KeyUndeclaredCount        *int    `json:"keyUndeclaredCount"`
	DeclaredTypeMismatchCount *int    `json:"declaredTypeMismatchCount"`
	PlannedLines              *int    `json:"plannedLines"`
	JoinedCount               *int    `json:"joinedCount"`
	LeftCount                 *int    `json:"leftCount"`
	BacklogReconciles         *int    `json:"backlogReconciles"`
	BulkChangeReady           *bool   `json:"bulkChangeReady"`
}

type ListIntentPlansOutput struct {
	CountBasis   string       `json:"countBasis" prov:"platform"`
	Plans        []IntentPlan `json:"plans"`
	TotalRecords int          `json:"totalRecords"`
}

var listIntentPlansQuery = newDocument("automation", `query ListIntentPlans($token: String!, $criteria: IntentPlanSearchCriteria!) {
  intentPlans(token: $token, criteria: $criteria) {
    results {
      version epoch shadow evaluatedAt targetRejectedCode ceilingExceeded memberCount inSyncCount driftedCount
      keyUndeclaredCount declaredTypeMismatchCount plannedLines joinedCount leftCount backlogReconciles bulkChangeReady
    }
    pagination { totalRecords }
  }
}`)

const intentPlansCountBasis = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported. " +
	"Each plan is what the intent would have done when it was evaluated; nothing was changed on a device. Null counts were not read and are unknown, never zero."

func (t *Tools) ListIntentPlans(ctx context.Context, req *mcp.CallToolRequest, in ListIntentPlansInput) (*mcp.CallToolResult, ListIntentPlansOutput, error) {
	criteria := map[string]any{"pageNumber": clampPageNumber(in.PageNumber), "pageSize": clampPageSize(in.PageSize)}
	var resp struct {
		Plans *struct {
			Results    []IntentPlan `json:"results"`
			Pagination struct {
				TotalRecords int `json:"totalRecords"`
			} `json:"pagination"`
		} `json:"intentPlans"`
	}
	vars := map[string]any{"token": in.Token, "criteria": criteria}
	if err := t.queryIntent(ctx, req, listIntentPlansQuery, vars, &resp); err != nil {
		return nil, ListIntentPlansOutput{}, err
	}
	if resp.Plans == nil {
		return nil, ListIntentPlansOutput{}, errors.New("automation returned no intent plan data")
	}
	out := ListIntentPlansOutput{CountBasis: intentPlansCountBasis, Plans: []IntentPlan{}, TotalRecords: resp.Plans.Pagination.TotalRecords}
	out.Plans = append(out.Plans, resp.Plans.Results...)
	return provenanceResult(out), out, nil
}
