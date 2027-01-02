// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ruleverify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
)

const edgeQuery = `query($request: String!) {
  explainEdgeRules(requestJson: $request)
}`

// EdgeRefusal preserves every assessment, including repeated requests.
type EdgeRefusal struct{ contract.EdgeSelection }

func (r *EdgeRefusal) Error() string {
	return fmt.Sprintf("local alarm selection refused (%s): %v", r.Reason, r.Pairs)
}

var errEdgeAnswer = errors.New("invalid local alarm compiler answer")

func (v *Validator) CompileEdgeRules(ctx context.Context, pairs []contract.EdgePair, profiles map[string]contract.EdgeProfile) ([]json.RawMessage, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	req := contract.EdgeRequest{Pairs: pairs, Profiles: profiles}
	raw, err := json.Marshal(req)
	if err != nil || len(raw) > contract.MaxEdgeRequestBytes {
		return nil, errors.New("invalid or oversized local alarm request")
	}
	var out struct{ ExplainEdgeRules string }
	ctx, cancel := context.WithTimeout(ctx, v.client.QueryTimeout())
	defer cancel()
	if err := v.client.Query(ctx, v.url, tenant, edgeQuery, map[string]any{"request": string(raw)}, &out); err != nil {
		return nil, err
	}
	answer, err := contract.DecodeEdge[contract.EdgeAnswer](out.ExplainEdgeRules)
	if err != nil || answer.Tenant != tenant || len(pairs) == 0 || len(answer.Pairs) != len(pairs) {
		return nil, errEdgeAnswer
	}
	for i, assessment := range answer.Pairs {
		if assessment.EdgePair != pairs[i] {
			return nil, errEdgeAnswer
		}
	}
	if answer.Reason != "" {
		return nil, &EdgeRefusal{answer.EdgeSelection}
	}
	if len(answer.Definitions) != len(pairs) {
		return nil, errEdgeAnswer
	}
	defs := make([]json.RawMessage, len(pairs))
	for i, pair := range pairs {
		p := profiles[pair.Child]
		d := answer.Definitions[i]
		if answer.Pairs[i].Reason != "" || d.Tenant != tenant || d.Device != pair.Child || d.RuleToken != pair.Rule ||
			d.Semantics != contract.EdgeSemanticsV1 || d.Lateness < 0 || d.Lateness != answer.Definitions[0].Lateness ||
			p.Tenant != tenant || p.ProfileVersionToken == "" || d.ProfileVersionToken != p.ProfileVersionToken ||
			d.RuleJSON == "" || d.RuleJSON != p.Rules[pair.Rule].Definition {
			return nil, errEdgeAnswer
		}
		defs[i], err = json.Marshal(d)
		if err != nil {
			return nil, err
		}
	}
	return defs, ctx.Err()
}
