// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

const OrphanSweepInterval = 10 * time.Minute
const orphanPageSize = 500

// LiveDevice is device-management's identity for a token, independent of the projection.
type LiveDevice struct {
	Token     string
	ID        int64
	CreatedAt time.Time
	Owners    model.Owners
}

type OrphanSource interface {
	Tenants(context.Context) ([]string, error)
	Devices(context.Context, string, []string) (map[string]LiveDevice, error)
}

type OrphanSweep struct {
	Api              *model.Api
	Source           OrphanSource
	Deleted, Stamped prometheus.Counter
}

// orphanSweepLockName names the sweep's advisory lock. Its key is shared by old and
// new replicas during a rolling upgrade, so the name must never change.
const orphanSweepLockName = "device-state-orphan-sweep"

// Run permits one replica to reconcile at a time. All projection access is tenant scoped.
func (s *OrphanSweep) Run(ctx context.Context) error {
	if s.Api.AffinityMutationsEnabled() {
		return s.Sweep(ctx)
	}
	return s.Api.RDB.SingletonPass(ctx, orphanSweepLockName, func() error { return s.Sweep(ctx) })
}

// Sweep lists tenants through the authority, then isolates failures to their tenant.
func (s *OrphanSweep) Sweep(ctx context.Context) error {
	tenants, err := s.Source.Tenants(ctx)
	if err != nil {
		return err
	}
	var deleted, stamped, pending int
	var texts int64
	var failed int
	var lastErr error
	for _, tenant := range tenants {
		tctx := core.WithTenant(ctx, tenant)
		d, st, e := s.sweepTenant(tctx, tenant)
		deleted += d
		stamped += st
		if e == nil {
			// Siblings a pre-sibling pod left behind when it deleted their device have
			// no parent row for the pages above to find (see ReconcileUnreferencedTexts).
			var n int64
			n, e = s.Api.ReconcileUnreferencedTexts(tctx)
			texts += n
		}
		if e == nil {
			// A device whose first report a writer of the previous release folded during a
			// rolling upgrade has a live view that never took over its pending ownership.
			var n int
			n, e = s.Api.SettlePendingOwnership(tctx)
			pending += n
		}
		if e != nil {
			failed++
			lastErr = e
			log.Warn().Err(e).Str("tenant", tenant).Msg("Orphan sweep skipped remaining tenant pages")
		}
	}
	if deleted > 0 || stamped > 0 || texts > 0 || pending > 0 {
		log.Info().Int("deleted", deleted).Int("stamped", stamped).Int64("texts", texts).Int("pending", pending).
			Msg("Orphan sweep reconciled device states")
	}
	if s.Deleted != nil {
		s.Deleted.Add(float64(deleted))
	}
	if s.Stamped != nil {
		s.Stamped.Add(float64(stamped))
	}
	return core.PassResult(len(tenants), failed, lastErr)
}

func (s *OrphanSweep) sweepTenant(ctx context.Context, tenant string) (deleted, stamped int, err error) {
	var after uint
	for {
		rows, e := s.Api.OrphanPage(ctx, after, orphanPageSize)
		if e != nil {
			return deleted, stamped, e
		}
		if len(rows) == 0 {
			break
		}
		tokens := make([]string, len(rows))
		for i := range rows {
			tokens[i] = rows[i].DeviceToken
		}
		live, e := s.Source.Devices(ctx, tenant, tokens)
		if e != nil {
			return deleted, stamped, e
		}
		// A nil response is not an authoritative empty list.
		if live == nil {
			return deleted, stamped, fmt.Errorf("device-management returned no answer")
		}
		for _, row := range rows {
			device, exists := live[row.DeviceToken]
			if exists && (device.ID <= 0 || device.CreatedAt.IsZero()) {
				return deleted, stamped, fmt.Errorf("invalid device identity for %q", row.DeviceToken)
			}
		}
		for _, row := range rows {
			device := live[row.DeviceToken]
			d, st, e := s.Api.ReconcileDeviceStateAndOwners(ctx, row, device.ID, device.CreatedAt, device.Owners)
			if errors.Is(e, model.ErrAffinityBucketUnowned) {
				continue
			}
			if e != nil {
				return deleted, stamped, e
			}
			if d {
				deleted++
			}
			if st {
				stamped++
			}
		}
		after = rows[len(rows)-1].ID
		if len(rows) < orphanPageSize {
			break
		}
	}
	// A pending ownership fact whose device was deleted before it ever reported has no live
	// view for the pages above to find, and one for an incarnation that will never report can
	// sit beside a live view forever. Ask the authority about every one.
	var pendingAfter uint
	for {
		page, e := s.Api.PendingPage(ctx, pendingAfter, orphanPageSize)
		if e != nil || len(page) == 0 {
			return deleted, stamped, e
		}
		tokens := make([]string, len(page))
		for i := range page {
			tokens[i] = page[i].DeviceToken
		}
		slices.Sort(tokens) // a token has one fact per incarnation; ask about it once
		tokens = slices.Compact(tokens)
		live, e := s.Source.Devices(ctx, tenant, tokens)
		if e != nil {
			return deleted, stamped, e
		}
		if live == nil {
			return deleted, stamped, fmt.Errorf("device-management returned no answer")
		}
		for _, p := range page {
			device, exists := live[p.DeviceToken]
			if exists && device.ID <= 0 {
				return deleted, stamped, fmt.Errorf("invalid device identity for %q", p.DeviceToken)
			}
			d, e := s.Api.DropOrphanedPendingOwnership(ctx, p, device.ID)
			if errors.Is(e, model.ErrAffinityBucketUnowned) {
				continue // its owner's sweep drops it
			}
			if e != nil {
				return deleted, stamped, e
			}
			if d {
				deleted++
			}
		}
		pendingAfter = page[len(page)-1].ID
		if len(page) < orphanPageSize {
			return deleted, stamped, nil
		}
	}
}
