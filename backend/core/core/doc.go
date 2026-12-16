// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package core is the microservice lifecycle: configuration, readiness, tenant contexts
// and the periodic work a service runs.
//
// Pattern: run a pass over every tenant, one tenant's failure not stopping the rest
// Use: ForEachTenant, ForEachTenantN, ErrStopSweep, PassResult
// Replaces: a hand-written loop over a slice of tenant ids plucked from a table, with its own recovery, its own context per tenant and its own failure tally
// Example: backend/services/dashboard-management/processor/share_sweep.go core.ForEachTenant(ctx, tenants, ...) after RDB.TenantsWith
// Not for: work that must stop at the first error or must run under one transaction across tenants; ForEachTenant refuses a system context and an empty tenant token rather than visiting them
// Tags: tenant sweep, per-tenant pass, tenant context, outbox drain, reconciler
package core
