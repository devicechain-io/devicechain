// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package automationreview

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

type StandingClient struct {
	client *svcclient.Client
	url    string
}

func NewStandingClient(client *svcclient.Client, url string) *StandingClient {
	return &StandingClient{client: client, url: url}
}

var _ model.PrincipalStandingChecker = (*StandingClient)(nil)

const principalStandingQuery = `query($principals:[String!]!,$authorities:[String!]!){
 principalStanding(principals:$principals, authorities:$authorities){ principal qualifies }
}`

func (c *StandingClient) PrincipalStanding(ctx context.Context, principals, authorities []string) (map[string]bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, fmt.Errorf("principal standing requires a tenant")
	}
	var out struct {
		PrincipalStanding *[]struct {
			Principal string `json:"principal"`
			Qualifies *bool  `json:"qualifies"`
		} `json:"principalStanding"`
	}
	if err := c.client.Query(ctx, c.url, tenant, principalStandingQuery, map[string]any{"principals": principals, "authorities": authorities}, &out); err != nil {
		return nil, err
	}
	if out.PrincipalStanding == nil {
		return nil, fmt.Errorf("principal standing answer is missing")
	}
	expected := map[string]bool{}
	for _, sub := range principals {
		expected[sub] = true
	}
	result := map[string]bool{}
	for _, row := range *out.PrincipalStanding {
		if !expected[row.Principal] || row.Qualifies == nil {
			return nil, fmt.Errorf("principal standing answer is malformed")
		}
		if _, seen := result[row.Principal]; seen {
			return nil, fmt.Errorf("principal standing answer contains a duplicate principal")
		}
		result[row.Principal] = *row.Qualifies
	}
	if len(result) != len(expected) {
		return nil, fmt.Errorf("principal standing answer is incomplete")
	}
	return result, nil
}

var _ model.PrincipalSessionStandingChecker = (*StandingClient)(nil)

const principalSessionStandingQuery = `query($sessions:[PrincipalSessionInput!]!,$authorities:[String!]!){
 principalSessionStanding(sessions:$sessions, authorities:$authorities){ principal sid qualifies }
}`

// PrincipalSessionStanding asks user-management whether each sign-in is still open and its
// person still qualifies. The answer must name every pair asked exactly once, or it is an error.
func (c *StandingClient) PrincipalSessionStanding(ctx context.Context, sessions []model.PrincipalSession, authorities []string) (map[model.PrincipalSession]bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, fmt.Errorf("principal session standing requires a tenant")
	}
	vars := make([]map[string]string, len(sessions))
	expected := map[model.PrincipalSession]bool{}
	for i, s := range sessions {
		vars[i] = map[string]string{"principal": s.Principal, "sid": s.Sid}
		expected[s] = true
	}
	var out struct {
		PrincipalSessionStanding *[]struct {
			Principal string `json:"principal"`
			Sid       string `json:"sid"`
			Qualifies *bool  `json:"qualifies"`
		} `json:"principalSessionStanding"`
	}
	if err := c.client.Query(ctx, c.url, tenant, principalSessionStandingQuery, map[string]any{"sessions": vars, "authorities": authorities}, &out); err != nil {
		return nil, err
	}
	if out.PrincipalSessionStanding == nil {
		return nil, fmt.Errorf("principal session standing answer is missing")
	}
	result := map[model.PrincipalSession]bool{}
	for _, row := range *out.PrincipalSessionStanding {
		key := model.PrincipalSession{Principal: row.Principal, Sid: row.Sid}
		if !expected[key] || row.Qualifies == nil {
			return nil, fmt.Errorf("principal session standing answer is malformed")
		}
		if _, seen := result[key]; seen {
			return nil, fmt.Errorf("principal session standing answer contains a duplicate sign-in")
		}
		result[key] = *row.Qualifies
	}
	if len(result) != len(expected) {
		return nil, fmt.Errorf("principal session standing answer is incomplete")
	}
	return result, nil
}

var _ model.ReviewStandingChecker = (*StandingClient)(nil)

// approverIncarnationQuery is principalSessionStanding asking also for the incarnation. A
// user-management that does not serve the field refuses the document, and the approval is
// refused as unavailable: it is never recorded without its binding.
const approverIncarnationQuery = `query($sessions:[PrincipalSessionInput!]!,$authorities:[String!]!){
 principalSessionStanding(sessions:$sessions, authorities:$authorities){ principal sid qualifies incarnation }
}`

// ApproverIncarnation asks whether the sign-in an approval is made through qualifies, and returns
// the incarnation of the identity holding it; "" means it does not qualify. An answer that
// qualifies without an incarnation, or names one without qualifying, is malformed.
func (c *StandingClient) ApproverIncarnation(ctx context.Context, who model.PrincipalSession, authorities []string) (string, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return "", fmt.Errorf("approver incarnation requires a tenant")
	}
	var out struct {
		PrincipalSessionStanding *[]struct {
			Principal   string  `json:"principal"`
			Sid         string  `json:"sid"`
			Qualifies   *bool   `json:"qualifies"`
			Incarnation *string `json:"incarnation"`
		} `json:"principalSessionStanding"`
	}
	vars := map[string]any{"sessions": []map[string]string{{"principal": who.Principal, "sid": who.Sid}}, "authorities": authorities}
	if err := c.client.Query(ctx, c.url, tenant, approverIncarnationQuery, vars, &out); err != nil {
		return "", err
	}
	if out.PrincipalSessionStanding == nil || len(*out.PrincipalSessionStanding) != 1 {
		return "", fmt.Errorf("approver incarnation answer is missing or incomplete")
	}
	row := (*out.PrincipalSessionStanding)[0]
	if row.Principal != who.Principal || row.Sid != who.Sid || row.Qualifies == nil {
		return "", fmt.Errorf("approver incarnation answer is malformed")
	}
	incarnation := ""
	if row.Incarnation != nil {
		incarnation = *row.Incarnation
	}
	if *row.Qualifies != (incarnation != "") {
		return "", fmt.Errorf("approver incarnation answer is malformed")
	}
	return incarnation, nil
}

const principalIncarnationStandingQuery = `query($incarnations:[PrincipalIncarnationInput!]!,$authorities:[String!]!){
 principalIncarnationStanding(incarnations:$incarnations, authorities:$authorities){ principal incarnation qualifies }
}`

// PrincipalIncarnationStanding asks whether each recorded identity incarnation still qualifies.
// The answer must name every pair asked exactly once, or it is an error.
func (c *StandingClient) PrincipalIncarnationStanding(ctx context.Context, pairs []model.PrincipalIncarnation, authorities []string) (map[model.PrincipalIncarnation]bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, fmt.Errorf("principal incarnation standing requires a tenant")
	}
	vars := make([]map[string]string, len(pairs))
	expected := map[model.PrincipalIncarnation]bool{}
	for i, p := range pairs {
		vars[i] = map[string]string{"principal": p.Principal, "incarnation": p.Incarnation}
		expected[p] = true
	}
	var out struct {
		PrincipalIncarnationStanding *[]struct {
			Principal   string `json:"principal"`
			Incarnation string `json:"incarnation"`
			Qualifies   *bool  `json:"qualifies"`
		} `json:"principalIncarnationStanding"`
	}
	if err := c.client.Query(ctx, c.url, tenant, principalIncarnationStandingQuery, map[string]any{"incarnations": vars, "authorities": authorities}, &out); err != nil {
		return nil, err
	}
	if out.PrincipalIncarnationStanding == nil {
		return nil, fmt.Errorf("principal incarnation standing answer is missing")
	}
	result := map[model.PrincipalIncarnation]bool{}
	for _, row := range *out.PrincipalIncarnationStanding {
		key := model.PrincipalIncarnation{Principal: row.Principal, Incarnation: row.Incarnation}
		if !expected[key] || row.Qualifies == nil {
			return nil, fmt.Errorf("principal incarnation standing answer is malformed")
		}
		if _, seen := result[key]; seen {
			return nil, fmt.Errorf("principal incarnation standing answer contains a duplicate")
		}
		result[key] = *row.Qualifies
	}
	if len(result) != len(expected) {
		return nil, fmt.Errorf("principal incarnation standing answer is incomplete")
	}
	return result, nil
}

const controlHoldAccessQuery = `query($principal:String!,$anchors:[String!]!){controlHoldAccess(principal:$principal,anchors:$anchors)}`

// ControlHoldAccess never interprets an old server, null or a transport error
// as a negative answer.
func (c *StandingClient) ControlHoldAccess(ctx context.Context, principal string, anchors []string) (bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return false, core.ErrNoTenant
	}
	var out struct{ ControlHoldAccess *bool }
	if anchors == nil {
		anchors = []string{}
	}
	err := c.client.Query(ctx, c.url, tenant, controlHoldAccessQuery, map[string]any{"principal": principal, "anchors": anchors}, &out)
	if err != nil {
		return false, err
	}
	if out.ControlHoldAccess == nil {
		return false, fmt.Errorf("missing control holder access answer")
	}
	return *out.ControlHoldAccess, nil
}
