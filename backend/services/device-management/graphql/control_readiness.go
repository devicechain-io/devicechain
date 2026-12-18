// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
)

func (r *SchemaResolver) ControlAdmissionReadinessEvidence(ctx context.Context, args struct{ ProbeOnly bool }) (*controljournal.ReadinessEvidenceResolver, error) {
	tenant, err := controljournal.AuthorizeReadinessEvidence(ctx, controljournal.DeviceManagement)
	if err != nil {
		return nil, err
	}
	if args.ProbeOnly {
		probe := controljournal.ReadinessProbe(tenant)
		probe.WriterProtocol, probe.CanEnforce = controljournal.DeviceWriterProtocol, control.Enforced
		return &controljournal.ReadinessEvidenceResolver{Evidence: probe}, nil
	}
	evidence, err := r.GetApi(ctx).ControlReadiness(ctx, tenant)
	return &controljournal.ReadinessEvidenceResolver{Evidence: evidence}, err
}
