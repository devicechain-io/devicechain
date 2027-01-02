// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/edgerules"
	"github.com/devicechain-io/dc-microservice/auth"
)

func (r *SchemaResolver) ExplainEdgeRules(ctx context.Context, args struct{ RequestJson string }) (string, error) {
	tenant, err := deviceManagementTenant(ctx)
	if err != nil {
		return "", err
	}
	in, err := contract.DecodeEdge[contract.EdgeRequest](args.RequestJson)
	if err != nil || len(in.Pairs) == 0 || len(in.Pairs) > contract.MaxEdgePairs || in.Profiles == nil || len(in.Profiles) > len(in.Pairs) {
		return "", errors.New("invalid local alarm selection")
	}
	for _, profile := range in.Profiles {
		if profile.Tenant != tenant {
			return "", auth.ErrForbidden
		}
	}
	run, release := solutionBudget(ctx, tenant)
	if release == nil {
		return "", errors.New("local alarm compiler busy")
	}
	defer release()
	selection := edgerules.Explain(tenant, in.Pairs, in.Profiles, r.EvaluationLateness)
	if err := run.Err(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(contract.EdgeAnswer{Tenant: tenant, EdgeSelection: selection})
	return string(raw), err
}
