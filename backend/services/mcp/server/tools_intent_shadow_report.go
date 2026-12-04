// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type GetIntentShadowReportInput struct {
	Token string  `json:"token" jsonschema:"intent token"`
	From  string  `json:"from" jsonschema:"inclusive start of the window as an RFC 3339 timestamp"`
	To    *string `json:"to,omitempty" jsonschema:"exclusive end as an RFC 3339 timestamp after from (omit to end at the time of the answer)"`
}

type IntentShadowCodeCount struct {
	Code  string `json:"code" prov:"platform"`
	Count int    `json:"count"`
}

type IntentShadowStatusTime struct {
	State   *string `json:"state" prov:"platform"`
	Code    *string `json:"code" prov:"platform"`
	Seconds float64 `json:"seconds"`
}

type GetIntentShadowReportOutput struct {
	CountBasis           string                   `json:"countBasis" prov:"platform"`
	From                 string                   `json:"from" prov:"platform"`
	To                   string                   `json:"to" prov:"platform"`
	PlansRecorded        int                      `json:"plansRecorded"`
	WouldBeBulkChanges   int                      `json:"wouldBeBulkChanges"`
	WouldBeLines         int                      `json:"wouldBeLines"`
	Refusals             []IntentShadowCodeCount  `json:"refusals"`
	StatusTimes          []IntentShadowStatusTime `json:"statusTimes"`
	OwnerStandingChanges []IntentShadowCodeCount  `json:"ownerStandingChanges"`
	ShadowDwellSeconds   *float64                 `json:"shadowDwellSeconds"`
}

var getIntentShadowReportQuery = newDocument("automation", `query GetIntentShadowReport($token: String!, $from: String!, $to: String) {
  intentShadowReport(token: $token, from: $from, to: $to) {
    from to plansRecorded wouldBeBulkChanges wouldBeLines
    refusals { code count }
    statusTimes { state code seconds }
    ownerStandingChanges { code count }
    shadowDwellSeconds
  }
}`)

const intentShadowCountBasis = "Counted from the desired record: the configuration DeviceChain holds for each device, not what the device has reported. " +
	"The would-be changes describe what the intent would have done during shadow evaluation."

func (t *Tools) GetIntentShadowReport(ctx context.Context, req *mcp.CallToolRequest, in GetIntentShadowReportInput) (*mcp.CallToolResult, GetIntentShadowReportOutput, error) {
	vars := map[string]any{"token": in.Token, "from": in.From}
	// Automation validates the window and uses its own clock when the end is omitted.
	if in.To != nil {
		vars["to"] = *in.To
	}
	var resp struct {
		Report *GetIntentShadowReportOutput `json:"intentShadowReport"`
	}
	if err := t.queryIntent(ctx, req, getIntentShadowReportQuery, vars, &resp); err != nil {
		var response *graphqlResponseError
		if errors.As(err, &response) {
			switch response.errors[0].Extensions["code"] {
			case "INVALID_WINDOW":
				err = errors.New("INVALID_WINDOW: use RFC 3339 timestamps. Set to after from, or omit to and set from before now.")
			case "WINDOW_TOO_LARGE":
				err = errors.New("WINDOW_TOO_LARGE: request a shorter window. A report can include up to 20,000 recorded status and lifecycle changes.")
			}
		}
		return nil, GetIntentShadowReportOutput{}, err
	}
	if resp.Report == nil {
		return nil, GetIntentShadowReportOutput{}, errors.New("automation returned no intent shadow report data")
	}
	out := *resp.Report
	out.CountBasis = intentShadowCountBasis
	return provenanceResult(out), out, nil
}
