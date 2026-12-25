// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	inspect  func(context.Context, []string, rolloutfence.Observe) (rolloutfence.Inspection, error)
	until    snapshotLeaseCell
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
	return &fleetSnapshotActivation{ledger: l, reader: l.NewReader(), inspect: l.Inspect, lifetime: lifetime, observe: snapshotInventory(observe)}, nil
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
		inspection, err := a.inspect(ctx, []string{snapshotWriter}, func(ctx context.Context, instance string, _ []string, recorded []rolloutfence.Evidence) ([]rolloutfence.Process, error) {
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

func (a *fleetSnapshotActivation) snapshotLease() (snapshotLease, bool) {
	if !a.reader.Allows(snapshotRequirements()) {
		return snapshotLease{}, false
	}
	cur := a.until.current(time.Now())
	return *cur, cur.open
}

func (a *fleetSnapshotActivation) holdsSnapshotLease(l snapshotLease) bool {
	return a.reader.Allows(snapshotRequirements()) && a.until.holds(l, time.Now())
}

func (api *Api) snapshotActivated() bool {
	_, _, ok := api.snapshotLease()
	return ok
}

// Pin the transaction to the lease observed before BEGIN. A renewal must
// never extend a write already waiting on a lock, and the returned check
// fails once that lease closes, even if a later one has opened since.
func (api *Api) snapshotDeadline(ctx context.Context) (context.Context, context.CancelFunc, func() bool, error) {
	src, l, ok := api.snapshotLease()
	if !ok {
		return nil, nil, nil, errSnapshotInactive
	}
	bounded, cancel := context.WithDeadline(ctx, l.until)
	return bounded, cancel, func() bool { return src.holdsSnapshotLease(l) }, nil
}

func (api *Api) snapshotWriteTx(db *gorm.DB, guarded bool, write func(*gorm.DB) error, opts ...*sql.TxOptions) error {
	if !guarded {
		return db.Transaction(write, opts...)
	}
	ctx, cancel, holds, err := api.snapshotDeadline(db.Statement.Context)
	if err != nil {
		return err
	}
	defer cancel()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := write(tx); err != nil {
			return err
		}
		if !holds() {
			return errSnapshotInactive
		}
		return ctx.Err()
	}, opts...)
}

var errSnapshotInactive = fleetErr(FleetCodeNotActivated, "snapshot writers have not converged")

type FleetSnapshotWave = fleetSnapshotWave

// CreateFleetSnapshotOperation always reserves a v2 patch, even for a
// single configSet. Resolve the tenant's token once to bind the frozen ID.
func (api *Api) CreateFleetSnapshotOperation(ctx context.Context, token *string, req *FleetOperationCreateRequest, keys []FleetConfigSetIntent, waves []FleetSnapshotWave, actor string) (*FleetOperation, error) {
	tenant, err := fleetSnapshotPlanTenant(ctx)
	if err != nil {
		return nil, err
	}
	if token == nil || *token == "" || req == nil || req.Kind != FleetKindConfigSet || len(req.DeviceTokens) != 0 ||
		req.OTAAssign != nil || req.FacetsSet != nil || req.GroupsMembership != nil || req.DevicesSetEnabled != nil || (keys == nil) == (req.ConfigSet == nil) {
		return nil, fleetErr(FleetCodeInvalidRequest, "provide one snapshot and either configSet or snapshotKeys")
	}
	if !api.snapshotActivated() {
		return nil, errSnapshotInactive
	}
	input := *req
	if input.ConfigSet != nil {
		keys = []FleetConfigSetIntent{*input.ConfigSet}
		input.ConfigSet = nil
	}
	patch := &fleetSnapshotPatch{V: ledger.SnapshotPlanContractVersion, Keys: keys, Waves: waves}
	existing, err := api.fleetOperationByToken(ctx, input.Token)
	if err != nil {
		return nil, err
	}
	var snap *FleetTargetSnapshot
	if existing != nil {
		if !fleetSnapshotV2(existing) || existing.SnapshotId.Int64 <= 0 {
			return nil, fleetErr(FleetCodeConflict, "operation token is already used")
		}
		if existing.Dispatch != FleetDispatchPlanning {
			return api.replaySnapshot(ctx, existing, tenant, *token, &input, actor, patch)
		}
		// An interrupted copy still needs its original source, never a
		// replacement that happens to have the submitted token.
		snap, err = fleetSnapshotForPlan(api.RDB.DB(ctx), uint(existing.SnapshotId.Int64))
	} else {
		snap, err = api.fleetSnapshotRow(ctx, *token)
	}
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, fleetErr(FleetCodeSnapshotNotFound, "snapshot not found")
	}
	if snap.Token != *token {
		return nil, fleetErr(FleetCodeConflict, "snapshot token differs from the reservation")
	}
	// Both input forms are now a patch. A new reservation checks the original
	// spellings before normalization can round them into a different value. An
	// existing one (a sealed replay above, or an interrupted copy resuming here)
	// is held to the request it was admitted under: the planner compares its
	// digest and planning spec, exactly as explicit lists treat a reservation.
	if existing == nil {
		for i := range keys {
			if err := validateNewConfigSet(&keys[i]); err != nil {
				return nil, fleetErr(FleetCodeInvalidRequest, "snapshot key %d: %s", i+1, err)
			}
		}
	}
	return api.planSnapshot(ctx, api.snapshotActivated, snap.ID, &input, actor, patch, fleetSnapshotPlanHooks{})
}

// A sealed replay spends no quota. Normalize against the original approved
// rate, independent of today's tier, and compare both digests. The source
// token is part of the contract, while the request binds the numeric ID.
func (api *Api) replaySnapshot(ctx context.Context, op *FleetOperation, tenant, token string, req *FleetOperationCreateRequest, actor string, patch *fleetSnapshotPatch) (*FleetOperation, error) {
	var contract FleetOperationContract
	if err := api.RDB.DB(ctx).Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).First(&contract).Error; err != nil {
		return nil, err
	}
	var body fleetSnapshotReview
	if json.Unmarshal([]byte(contract.Body), &body) != nil {
		return nil, errFleetSnapshotReviewChanged
	}
	digest, err := ledger.Digest(body)
	if err != nil || digest != op.ContractDigest || contract.Digest != digest || body.OperationID != op.ID || body.Token != req.Token {
		return nil, errFleetSnapshotReviewChanged
	}
	safety, err := normalizeFleetSafetyWithLimit(req.Safety, int(op.MaxPostsPerSecond))
	if err != nil {
		return nil, err
	}
	input := fleetSnapshotPlanRequest{V: 2, Tenant: tenant, SnapshotID: uint(op.SnapshotId.Int64),
		Name: req.Name, Actor: actor, Kind: req.Kind, Patch: patch, Safety: safety}
	if _, err := input.normalizeIntent(); err != nil {
		return nil, err
	}
	request, err := ledger.Digest(input)
	sealed, sealErr := ledger.Digest(body.fleetSnapshotPlanRequest)
	if err != nil || sealErr != nil || request != sealed || request != op.RequestDigest || token != body.SnapshotToken {
		return nil, fleetErr(FleetCodeConflict, "operation token is already used by a different request")
	}
	return op, nil
}

func (api *Api) SnapshotCapabilities() ledger.SnapshotPlanCapabilities {
	c := FleetSnapshotCapabilities()
	if api.snapshotActivated() {
		c.StartActivated = true
		c.MaxTargets = fleetSnapshotPlanCap
	}
	return c
}
