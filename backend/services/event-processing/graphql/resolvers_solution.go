// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"

	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/devicechain-io/dc-microservice/auth"
	core "github.com/devicechain-io/dc-microservice/core"
)

// CompileSolution turns a recipe into the exact device bundle a person can approve, and tests every
// alarm in it. It reads and writes nothing: creating what it returns is device-management's
// stageSolutionDevices, under the person's own token.
func (r *SchemaResolver) CompileSolution(ctx context.Context, args struct{ RecipeJson string }) (*SolutionPlanResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	compiled, diags := solution.Compile(args.RecipeJson)
	if len(diags) > 0 {
		return &SolutionPlanResolver{diags: diags}, nil
	}
	// The checks run the detection core, so they share the previews' and evaluations' allowance.
	runCtx, release := solutionBudget(ctx, tenant)
	if release == nil {
		return &SolutionPlanResolver{diags: []solution.Diagnostic{{Code: refusalBusy}}}, nil
	}
	defer release()
	checks, err := compiled.RunChecks(runCtx, tenant, r.EvaluationLateness)
	if err != nil {
		return nil, err
	}
	bundle, err := json.Marshal(compiled.Bundle)
	if err != nil {
		return nil, err
	}
	return &SolutionPlanResolver{bundle: string(bundle), checks: checks}, nil
}

func solutionBudget(ctx context.Context, tenant string) (context.Context, func()) {
	if globalPreviewGate.tryAcquire(tenant) != previewAdmitted {
		return nil, nil
	}
	if !acquireEvaluationSlot() {
		globalPreviewGate.release(tenant)
		return nil, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, previewBudget(ctx))
	return runCtx, func() {
		cancel()
		releaseEvaluationSlot()
		globalPreviewGate.release(tenant)
	}
}

// DraftSolutionFromText asks the tenant's model to fill in a recipe from a description. Like the
// rule draft it persists nothing and needs device:write, because it spends the tenant's allowance.
func (r *SchemaResolver) DraftSolutionFromText(ctx context.Context, args struct{ Text string }) (*SolutionDraftResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return nil, core.ErrNoTenant
	}
	if r.SolutionDrafter == nil {
		return &SolutionDraftResolver{solution.Draft{Status: solution.DraftUnavailable}}, nil
	}
	return &SolutionDraftResolver{r.SolutionDrafter.Draft(ctx, tenant, args.Text)}, nil
}

// SolutionDraftResolver resolves the outcome of a draft.
type SolutionDraftResolver struct{ d solution.Draft }

func (r *SolutionDraftResolver) Status() string      { return string(r.d.Status) }
func (r *SolutionDraftResolver) RecipeJson() *string { return nilIfEmpty(r.d.RecipeJSON) }
func (r *SolutionDraftResolver) Question() *string   { return nilIfEmpty(r.d.Question) }
func (r *SolutionDraftResolver) Attempts() int32     { return int32(r.d.Attempts) }
func (r *SolutionDraftResolver) Model() *string      { return nilIfEmpty(r.d.Model) }
func (r *SolutionDraftResolver) Provider() *string   { return nilIfEmpty(r.d.Provider) }
func (r *SolutionDraftResolver) Diagnostics() []*SolutionDiagnosticResolver {
	return solutionDiagnostics(r.d.Diagnostics)
}

// SolutionPlanResolver resolves a compiled recipe, or the reasons it was refused.
type SolutionPlanResolver struct {
	bundle string
	checks []solution.Check
	diags  []solution.Diagnostic
}

func (r *SolutionPlanResolver) DeviceBundleJson() *string { return nilIfEmpty(r.bundle) }

func (r *SolutionPlanResolver) Checks() []*SolutionCheckResolver {
	out := make([]*SolutionCheckResolver, 0, len(r.checks))
	for _, c := range r.checks {
		out = append(out, &SolutionCheckResolver{c})
	}
	return out
}

func (r *SolutionPlanResolver) Diagnostics() []*SolutionDiagnosticResolver {
	return solutionDiagnostics(r.diags)
}

func solutionDiagnostics(diags []solution.Diagnostic) []*SolutionDiagnosticResolver {
	out := make([]*SolutionDiagnosticResolver, 0, len(diags))
	for _, d := range diags {
		out = append(out, &SolutionDiagnosticResolver{d})
	}
	return out
}

// SolutionCheckResolver resolves one tested expectation.
type SolutionCheckResolver struct{ c solution.Check }

func (r *SolutionCheckResolver) AlarmKey() string { return r.c.AlarmKey }
func (r *SolutionCheckResolver) Expect() string   { return r.c.Expect }
func (r *SolutionCheckResolver) Value() float64   { return r.c.Value }
func (r *SolutionCheckResolver) Seconds() int32   { return int32(r.c.Seconds) }
func (r *SolutionCheckResolver) Passed() bool     { return r.c.Passed }

// SolutionDiagnosticResolver resolves one reason a recipe was refused.
type SolutionDiagnosticResolver struct{ d solution.Diagnostic }

func (r *SolutionDiagnosticResolver) Path() string { return r.d.Path }
func (r *SolutionDiagnosticResolver) Code() string { return r.d.Code }
