// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"sync"
)

// ErrStopSweep counts the current tenant as failed and stops visiting tenants.
var ErrStopSweep = errors.New("stop the sweep")

// TenantSweep records the number of tenants attempted and failed.
type TenantSweep struct{ Visited, Failed int }

// ForEachTenant visits tenants in order under their own tenant contexts, checking
// cancellation before each visit. Errors are counted and isolated to one tenant,
// unless they wrap ErrStopSweep. Empty tokens fail closed without calling fn.
// System contexts are refused before any visit.
// The completed tally is classified by PassResult. It does not log.
func ForEachTenant(ctx context.Context, tenants []string, fn func(context.Context, string) error) (TenantSweep, error) {
	var sweep TenantSweep
	if IsSystemContext(ctx) {
		return sweep, errors.New("ForEachTenant refuses a system context")
	}
	var lastErr error
	for _, tenant := range tenants {
		if err := ctx.Err(); err != nil {
			return sweep, err
		}
		sweep.Visited++
		err := visitTenant(ctx, tenant, fn)
		if err != nil {
			sweep.Failed++
			lastErr = err
			if errors.Is(err, ErrStopSweep) {
				return sweep, err
			}
		}
	}
	return sweep, PassResult(sweep.Visited, sweep.Failed, lastErr)
}

func visitTenant(ctx context.Context, tenant string, visit func(context.Context, string) error) error {
	if tenant == "" {
		return ErrNoTenant
	}
	return visit(WithTenant(ctx, tenant), tenant)
}

// ForEachTenantN admits tenants in input order to at most workers concurrent
// visits. Cancellation or ErrStopSweep stops admission and waits for in-flight
// visits. Unlike ForEachTenant, it joins all visit errors and any cancellation
// without classifying the pass. The caller owns per-tenant budgets.
func ForEachTenantN(ctx context.Context, tenants []string, workers int, visit func(context.Context, string) error) (TenantSweep, error) {
	var sweep TenantSweep
	if IsSystemContext(ctx) {
		return sweep, errors.New("ForEachTenantN refuses a system context")
	}
	if workers < 1 {
		return sweep, errors.New("ForEachTenantN requires at least one worker")
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var stopped bool
	// Each worker owns the error slot for the index it claimed.
	errs := make([]error, len(tenants)+1)
	for range min(workers, len(tenants)) {
		wg.Go(func() {
			for {
				mu.Lock()
				if stopped || ctx.Err() != nil || sweep.Visited == len(tenants) {
					mu.Unlock()
					return
				}
				i := sweep.Visited
				sweep.Visited++
				mu.Unlock()

				errs[i] = visitTenant(ctx, tenants[i], visit)
				if errors.Is(errs[i], ErrStopSweep) {
					mu.Lock()
					stopped = true
					mu.Unlock()
					return
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			sweep.Failed++
		}
	}
	errs[len(tenants)] = ctx.Err()
	return sweep, errors.Join(errs...)
}
