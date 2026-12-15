// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	coreauth "github.com/devicechain-io/dc-microservice/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type GetIntentConfigurationCountsInput struct {
	Token        string  `json:"token" jsonschema:"intent token"`
	ProfileToken *string `json:"profileToken,omitempty" jsonschema:"limit counts to members with this active device profile"`
}

type GetIntentConfigurationCountsOutput struct {
	IntentToken      string                     `json:"intentToken" prov:"id"`
	IntentVersion    *int                       `json:"intentVersion"`
	GroupToken       *string                    `json:"groupToken" prov:"id"`
	GroupVersion     *int                       `json:"groupVersion"`
	ProfileToken     *string                    `json:"profileToken" prov:"id"`
	Availability     string                     `json:"availability" prov:"platform"`
	Reason           *configurationCountReason  `json:"reason" prov:"platform"`
	Snapshot         *IntentConfigurationCounts `json:"snapshot"`
	LastGoodSnapshot *IntentConfigurationCounts `json:"lastGoodSnapshot"`
}

// configurationCountReason holds the platform's count and lifecycle codes. Only
// recognized codes may cross from the GraphQL response into the tool output.
type configurationCountReason string

func (r *configurationCountReason) UnmarshalJSON(raw []byte) error {
	var code string
	if err := json.Unmarshal(raw, &code); err != nil {
		return err
	}
	switch code {
	case "AWAITING_OBSERVATION", "DRAFT", "SUSPENDED", "RETIRED", "MALFORMED_SNAPSHOT", "PROFILE_LIMIT",
		"EXPIRED", "FEATURE_UNAVAILABLE", "TARGET_REFUSED", "SEAM_BUSY", "SEAM_TIMEOUT", "DEPENDENCY_UNAVAILABLE":
		*r = configurationCountReason(code)
		return nil
	default:
		return errors.New("automation returned an unrecognized configuration count reason")
	}
}

type IntentConfigurationCounts struct {
	ObservedAt    string                     `json:"observedAt" prov:"platform"`
	MemberCount   int                        `json:"memberCount"`
	Quiet         int                        `json:"quiet"`
	DesiredRecord IntentDesiredRecordCounts  `json:"desiredRecord"`
	Reported      IntentReportedConfigCounts `json:"reported"`
}

type IntentDesiredRecordCounts struct {
	InSync               int `json:"inSync"`
	Drifted              int `json:"drifted"`
	KeyUndeclared        int `json:"keyUndeclared"`
	DeclaredTypeMismatch int `json:"declaredTypeMismatch"`
}

type IntentReportedConfigCounts struct {
	NeverReported int `json:"neverReported"`
	Confirmed     int `json:"confirmed"`
	Rejected      int `json:"rejected"`
	Pending       int `json:"pending"`
	Unverified    int `json:"unverified"`
}

var getIntentConfigurationCountsQuery = newDocument("automation", `query GetIntentConfigurationCounts($token: String!, $profileToken: String) {
  intentConfigurationCounts(token: $token, profileToken: $profileToken) {
    intentToken intentVersion groupToken groupVersion profileToken availability reason
    snapshot { ...IntentConfigurationCountFields }
    lastGoodSnapshot { ...IntentConfigurationCountFields }
  }
}
fragment IntentConfigurationCountFields on IntentConfigurationCountSnapshot {
  observedAt memberCount quiet
  desiredRecord { inSync drifted keyUndeclared declaredTypeMismatch }
  reported { neverReported confirmed rejected pending unverified }
}`)

func (t *Tools) GetIntentConfigurationCounts(ctx context.Context, req *mcp.CallToolRequest, in GetIntentConfigurationCountsInput) (*mcp.CallToolResult, GetIntentConfigurationCountsOutput, error) {
	var zero GetIntentConfigurationCountsOutput
	_, _, err := callerToken(req)
	if err != nil {
		return nil, zero, err
	}
	if !slices.Contains(req.Extra.TokenInfo.Scopes, coreauth.ScopeIntents) {
		return nil, zero, errors.New("the intents OAuth scope is required")
	}
	claims, ok := req.Extra.TokenInfo.Extra[extraClaimsKey].(*coreauth.Claims)
	if !ok || claims == nil {
		return nil, zero, coreauth.ErrUnauthenticated
	}
	caller := coreauth.WithClaims(ctx, claims)
	if _, scoped := coreauth.ScopeFromContext(caller); scoped {
		return nil, zero, coreauth.ErrScopeUnsupported
	}
	if err := coreauth.Authorize(caller, coreauth.IntentRead); err != nil {
		return nil, zero, err
	}
	if err := coreauth.Authorize(caller, coreauth.DeviceRead); err != nil {
		return nil, zero, err
	}
	vars := map[string]any{"token": in.Token}
	if in.ProfileToken != nil {
		vars["profileToken"] = *in.ProfileToken
	}
	var resp struct {
		Counts *GetIntentConfigurationCountsOutput `json:"intentConfigurationCounts"`
	}
	if err := t.queryIntent(ctx, req, getIntentConfigurationCountsQuery, vars, &resp); err != nil {
		var upstream *graphqlResponseError
		if errors.As(err, &upstream) && upstream.validation {
			for _, e := range upstream.errors {
				if strings.HasPrefix(e.Message, `Cannot query field "intentConfigurationCounts"`) {
					return nil, zero, errors.New("intent configuration counts are unavailable on this automation version")
				}
			}
		}
		return nil, zero, err
	}
	if resp.Counts == nil || resp.Counts.Availability == "" || (resp.Counts.Availability == "AVAILABLE") != (resp.Counts.Snapshot != nil) {
		return nil, zero, errors.New("intent configuration counts response is missing or inconsistent")
	}
	return provenanceResult(*resp.Counts), *resp.Counts, nil
}
