// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/controljournal"
)

func (r *SchemaResolver) ControlAdmissionReadinessEvidence(ctx context.Context, args struct{ ProbeOnly bool }) (*controljournal.ReadinessEvidenceResolver, error) {
	tenant, err := controljournal.AuthorizeReadinessEvidence(ctx, controljournal.CommandDelivery)
	if err != nil {
		return nil, err
	}
	if args.ProbeOnly {
		return &controljournal.ReadinessEvidenceResolver{Evidence: model.ReadinessProbe(tenant)}, nil
	}
	evidence, err := r.GetApi(ctx).ControlReadiness(ctx, tenant)
	return &controljournal.ReadinessEvidenceResolver{Evidence: evidence}, err
}
