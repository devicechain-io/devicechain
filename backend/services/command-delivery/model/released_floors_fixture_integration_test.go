// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

// The released owner of several tenants at once, for the floor and verdict passes.
// An enforcing build stores a floor or a verdict only with its tenant's owner; the
// switched-off build needs none, and these helpers then change nothing.
package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
)

// floorOwner is one owner process that binds the steps of any tenant.
type floorOwner struct {
	mu    sync.Mutex // Bind keeps the last deadline, and floors are read two at a time.
	owner *ownerqual.Owner
}

func newFloorOwner(t *testing.T) *floorOwner {
	t.Helper()
	o := ownerqual.New(t, commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond)).Boot)
	o.Table.Generation = 0
	return &floorOwner{owner: o}
}

func (o *floorOwner) bind(t *testing.T, ctx context.Context, tenant, request string) context.Context {
	o.mu.Lock()
	defer o.mu.Unlock()
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	op.TenantId, op.Epoch, op.Revision, op.RequestID = tenant, 17, 3, request
	return o.owner.Bind(t, ctx, &op)
}

// releasedFloorReader signs what a plain floor reader answers as the tenant's released owner.
type releasedFloorReader struct {
	ControlEvidenceReader
	plain controlFloorReader
	t     *testing.T
	owner *floorOwner
}

func releasedFloors(t *testing.T, plain interface {
	ControlEvidenceReader
	controlFloorReader
}) ControlEvidenceReader {
	t.Helper()
	if !control.Enforced {
		return plain
	}
	return releasedFloorReader{ControlEvidenceReader: plain, plain: plain, t: t, owner: newFloorOwner(t)}
}

func (r releasedFloorReader) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	return r.plain.ReadControlFloor(ctx)
}

func (r releasedFloorReader) ReadControlFloorWithContinuity(ctx context.Context) (control.ClaimFloor, context.Context, error) {
	fact, err := r.plain.ReadControlFloor(ctx)
	if err != nil {
		return fact, nil, err
	}
	tenant, _ := core.TenantFromContext(ctx)
	fact.Placement = r.owner.owner.Table.Generation
	return fact, r.owner.bind(r.t, ctx, tenant, "17"), nil
}

// releaseTenants gives every replica one transport holding the release of each tenant.
// acme's request is the one installReleasedCommandOwner writes; the other tenants'
// is the one enforceVerdictReplicas writes.
func releaseTenants(t *testing.T, replicas []*Api, tenants ...string) {
	t.Helper()
	if !control.Enforced {
		return
	}
	for _, api := range replicas {
		owner := newFloorOwner(t)
		tr := controljournal.NewOwnerTransport(owner.owner.OwnerProcess, api)
		tr.OwnerServerForTest(t, owner.owner.Table)
		install := func() {
			for _, tenant := range tenants {
				request := "a"
				if tenant == "acme" {
					request = "17"
				}
				tr.InstallReleaseForTest(t, owner.bind(t, core.WithTenant(context.Background(), tenant), tenant, request))
			}
		}
		install()
		keepReleased(t, install)
		api.OwnerTransport, api.PlacementMirror = tr, tr.Mirror
	}
}

// keepReleased renews, as a running owner does. A release lapses with its statement,
// and a pass over hundreds of tenants can outlast one on a slow database.
func keepReleased(t *testing.T, renew func()) {
	stop := make(chan struct{})
	var done sync.WaitGroup
	done.Go(func() {
		tick := time.NewTicker(controljournal.ContinuityLifetime / 3)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				renew()
			}
		}
	})
	t.Cleanup(func() { close(stop); done.Wait() })
}

// releaseReader makes the lapse fixture's signed statements those of the owner process,
// which holds the same signing key.
func (f *lapseFixture) releaseReader(t *testing.T) {
	t.Helper()
	if !control.Enforced {
		return
	}
	owner := ownerqual.New(t, f.ownerBoot())
	f.reader.evidence = func(ctx context.Context, tenant string) context.Context {
		return owner.WithPlacement(ctx, owner.Boot, func() partition.Table { return f.reader.mirrors[tenant] }, f.reader.proofs[tenant])
	}
}

// release installs the tenant's current statement as its released owner, which a broker
// fact is judged by.
func (f *lapseFixture) release(t *testing.T, tenant string) {
	t.Helper()
	if !control.Enforced {
		return
	}
	owner := ownerqual.New(t, f.ownerBoot())
	table := f.reader.mirrors[tenant]
	tr := controljournal.NewOwnerTransport(owner.OwnerProcess, f.api)
	tr.OwnerServerForTest(t, table)
	tr.InstallReleaseForTest(t, owner.WithPlacement(core.WithTenant(context.Background(), tenant), owner.Boot,
		func() partition.Table { return table }, f.reader.proofs[tenant]))
	f.api.OwnerTransport, f.api.PlacementMirror = tr, tr.Mirror
}

func (f *lapseFixture) ownerBoot() controljournal.OwnerBoot {
	boot := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond)).Boot
	boot.Instance = "instance"
	return boot
}
