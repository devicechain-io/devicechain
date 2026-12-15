// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"gorm.io/gorm"
)

// A separate manifest and floor for the snapshot writer capability. Neither
// the replay floor nor an operation's driver protocol proves this capability.
// The trusted inventory must cover ALL device-management credential holders,
// including old Pods that never advertised. Never inventory by feature label.
const snapshotWriter = "device-management-snapshot"

func snapshotRequirements() map[string]int64 { return map[string]int64{snapshotWriter: 1} }

type fleetSnapshotActivation struct {
	ledger   *rolloutfence.Ledger
	reader   *rolloutfence.Reader
	lifetime time.Duration
	observe  rolloutfence.Observe
	until    atomic.Pointer[time.Time]
}

// Kept private until the release gate admits production participation. The
// coordinator calls raise under the instance operation lease, never from a
// participant or a request. An interrupted raise leaves the reader closed.
func newFleetSnapshotActivation(db *gorm.DB, instance string, lifetime time.Duration, observe rolloutfence.Observe) (*fleetSnapshotActivation, error) {
	if observe == nil {
		return nil, errors.New("snapshot writer inventory required")
	}
	l, err := rolloutfence.NewLedger(db, instance, lifetime)
	if err != nil {
		return nil, err
	}
	return &fleetSnapshotActivation{ledger: l, reader: l.NewReader(), lifetime: lifetime, observe: snapshotInventory(observe)}, nil
}

// The capability is a ledger namespace, not a deployment selector. Always
// census the actual service, including non-advertising predecessor replicas.
func snapshotInventory(observe rolloutfence.Observe) rolloutfence.Observe {
	return func(ctx context.Context, instance string, _ []string, recorded []rolloutfence.Evidence) ([]rolloutfence.Process, error) {
		ads := snapshotEvidence(recorded)
		for i := range ads {
			ads[i].Area = "device-management"
		}
		pods, err := observe(ctx, instance, []string{"device-management"}, ads)
		if err != nil {
			return nil, err
		}
		writers := make([]rolloutfence.Process, len(pods))
		for i, p := range pods {
			if p.Area != "device-management" {
				return nil, errors.New("unexpected snapshot writer area")
			}
			p.Area = snapshotWriter
			writers[i] = p
		}
		return writers, nil
	}
}

func (a *fleetSnapshotActivation) raise(ctx context.Context) error {
	return a.ledger.Raise(ctx, snapshotRequirements(), a.observe)
}

// Register the exact startup incarnation, then renew with the current
// projected token. Only a successful heartbeat AND inspection can publish
// a lease. A refresh failure, failed renewal or shutdown withdraws it.
func (a *fleetSnapshotActivation) run(ctx context.Context, registrar *rolloutfence.Registrar, proof string, token func() string, period time.Duration, report func(error)) error {
	a.until.Store(nil)
	defer a.until.Store(nil)
	if registrar == nil || token == nil || report == nil {
		return errors.New("snapshot writer registrar and projected token required")
	}
	if err := registrar.Register(ctx, proof); err != nil {
		return err
	}
	return a.reader.RunParticipant(ctx, period, func(ctx context.Context) error {
		if err := registrar.Heartbeat(ctx, token()); err != nil {
			return err
		}
		start := time.Now()
		var writers []rolloutfence.Process
		inspection, err := a.ledger.Inspect(ctx, []string{snapshotWriter}, func(ctx context.Context, instance string, _ []string, recorded []rolloutfence.Evidence) ([]rolloutfence.Process, error) {
			var err error
			writers, err = a.observe(ctx, instance, []string{snapshotWriter}, recorded)
			return writers, err
		})
		if err != nil {
			return err
		}
		a.publish(start, inspection, writers)
		return nil
	}, func(err error) {
		a.until.Store(nil)
		report(err)
	})
}

func snapshotEvidence(all []rolloutfence.Evidence) []rolloutfence.Evidence {
	var ads []rolloutfence.Evidence
	for _, ad := range all {
		if ad.Area == snapshotWriter {
			ads = append(ads, ad)
		}
	}
	return ads
}

// Inspect's Blockers judge the NEXT floor. Judge the committed capability
// instead, against the very same database snapshot. Bound the local lease
// by the oldest heartbeat's remaining lifetime, including inventory latency.
func (a *fleetSnapshotActivation) publish(start time.Time, in rolloutfence.Inspection, writers []rolloutfence.Process) {
	a.until.Store(a.verifiedUntil(start, in, writers))
}

func (a *fleetSnapshotActivation) verifiedUntil(start time.Time, in rolloutfence.Inspection, writers []rolloutfence.Process) *time.Time {
	var until *time.Time
	required := snapshotRequirements()[snapshotWriter]
	if _, pending := in.Pending[snapshotWriter]; pending || in.Floors[snapshotWriter] != required || in.AsOfMillis <= 0 {
		return nil
	}
	ads := snapshotEvidence(in.Evidence)
	if len(rolloutfence.DepartureBlockers(writers, ads, in.AsOfMillis, a.lifetime)) != 0 {
		return nil
	}
	for _, p := range writers {
		if p.Area != snapshotWriter || p.PodName == "" {
			return nil
		}
		if p.State == rolloutfence.Departed || p.State == rolloutfence.ContainerExited {
			continue
		}
		var ad *rolloutfence.Evidence
		for i := range ads {
			if ads[i].PodUID == p.PodUID && ads[i].Incarnation == p.Incarnation {
				ad = &ads[i]
				break
			}
		}
		if ad == nil || ad.PodName != p.PodName || rolloutfence.AssessEvidence(p, ad, in.AsOfMillis, a.lifetime, required) != "" {
			return nil
		}
		expiry := start.Add(a.lifetime - time.Duration(in.AsOfMillis-ad.LastSeenMillis)*time.Millisecond)
		if until == nil || expiry.Before(*until) {
			until = &expiry
		}
	}
	return until
}

func (api *Api) snapshotActivated() bool {
	if api == nil {
		return false
	}
	// An install that opted in (fleet_snapshot_scale_preview.go) proves convergence by
	// its own census. Every other install has no census and falls through.
	if api.snapshotScale.activated() {
		return true
	}
	if api.fleetSnapshots == nil {
		return false
	}
	a := api.fleetSnapshots
	until := a.until.Load()
	return until != nil && time.Now().Before(*until) && a.reader.Allows(snapshotRequirements())
}

var errSnapshotInactive = fleetErr(FleetCodeNotActivated, "snapshot writers have not converged")

type FleetSnapshotWave = fleetSnapshotWave

// CreateFleetSnapshotOperation always reserves a v2 patch, even for a
// single configSet. Resolve the tenant's token once to bind the frozen ID.
func (api *Api) CreateFleetSnapshotOperation(ctx context.Context, token *string, req *FleetOperationCreateRequest, keys []FleetConfigSetIntent, waves []FleetSnapshotWave, actor string) (*FleetOperation, error) {
	if _, err := fleetSnapshotPlanTenant(ctx); err != nil {
		return nil, err
	}
	if token == nil || *token == "" || req == nil || req.Kind != FleetKindConfigSet || len(req.DeviceTokens) != 0 ||
		req.FacetsSet != nil || req.GroupsMembership != nil || req.DevicesSetEnabled != nil || (keys == nil) == (req.ConfigSet == nil) {
		return nil, fleetErr(FleetCodeInvalidRequest, "provide one snapshot and either configSet or snapshotKeys")
	}
	if !api.snapshotActivated() {
		return nil, errSnapshotInactive
	}
	snap, err := api.fleetSnapshotRow(ctx, *token)
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, fleetErr(FleetCodeSnapshotNotFound, "snapshot not found")
	}
	input := *req
	if input.ConfigSet != nil {
		keys = []FleetConfigSetIntent{*input.ConfigSet}
		input.ConfigSet = nil
	}
	patch := &fleetSnapshotPatch{V: ledger.SnapshotPlanContractVersion, Keys: keys, Waves: waves}
	return api.planSnapshot(ctx, api.snapshotActivated, snap.ID, &input, actor, patch, fleetSnapshotPlanHooks{})
}

func (api *Api) SnapshotCapabilities() ledger.SnapshotPlanCapabilities {
	c := FleetSnapshotCapabilities()
	if api.snapshotActivated() {
		c.StartActivated = true
		c.MaxTargets = fleetSnapshotPlanCap
	}
	return c
}
