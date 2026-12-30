// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"

	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/devicechain-io/dc-microservice/solutionwire"
)

type packageArgs struct{ RequestJson string }

func (r *SchemaResolver) ExportPackageSnapshot(ctx context.Context, args packageArgs) (string, error) {
	var out solutionwire.ExportAnswer
	return packageSnapshot(ctx, &out, &out.Refusal, func(ctx context.Context) {
		in, refusal := solutionwire.DecodePackage[solutionwire.ExportRequest](args.RequestJson)
		out.Refusal = refusal
		if refusal == "" {
			out = solution.ExportPackage(in)
		}
	})
}

func (r *SchemaResolver) PlanPackageSnapshot(ctx context.Context, args packageArgs) (string, error) {
	var out solutionwire.PlanAnswer
	return packageSnapshot(ctx, &out, &out.Refusal, func(ctx context.Context) {
		in, refusal := solutionwire.DecodePackage[solutionwire.PlanRequest](args.RequestJson)
		out.Refusal = refusal
		if refusal == "" {
			out = solution.PlanPackage(ctx, in, r.EvaluationLateness)
		}
	})
}

func packageSnapshot[T any](ctx context.Context, out *T, refusal *solutionwire.Refusal, run func(context.Context)) (string, error) {
	var empty T
	tenant, err := deviceManagementTenant(ctx)
	if err != nil {
		return "", err
	}
	runCtx, release := solutionBudget(ctx, tenant)
	if release == nil {
		*refusal = refusalBusy
	} else {
		defer release()
		if runCtx.Err() == nil {
			run(runCtx)
		}
		if runCtx.Err() != nil {
			*out = empty
			*refusal = "CHECK_UNAVAILABLE"
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	if len(data) > solutionwire.MaxBytes {
		*out = empty
		*refusal = "TOO_LARGE"
		data, err = json.Marshal(out)
	}
	return string(data), err
}
