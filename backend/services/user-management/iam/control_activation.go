// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	prepareActivation  = "PREPARE"
	drainActivation    = "DRAIN"
	quiesceActivation  = "QUIESCE"
	commitActivation   = "COMMIT"
	ackActivation      = "ACK"
	releaseActivation  = "RELEASE"
	completeActivation = "COMPLETE"
	abortingActivation = "ABORTING"
	abortedActivation  = "ABORTED"
	recoveryRequired   = "RECOVERY_REQUIRED"
)

var errActivationFenced = errors.New("control activation fenced")

// errOwnersNeeded refuses, inside the transaction, a step this build has no owner to finish.
var errOwnersNeeded = errors.New("control activation needs the owning services")

type activationEvent struct {
	TenantId    string
	Epoch       int64
	Step        string
	Incarnation uint
	Revision    int64
	Actor       string
	Reason      string
	CreatedAt   time.Time
}

func (activationEvent) TableName() string { return "iam_control_activation_events" }

type ControlRequest struct {
	Tenant, RequestID, Reason, Actor            string
	ExpectedRevision, ExpectedEffectiveRevision int64
	Target                                      control.Mode
	// Not hashed: the repeat that confirms is the same request.
	ConfirmRouteClosures bool `json:"-"`
}

type ControlStatus struct {
	Tenant, RequestID, Phase              string
	Target, Effective                     control.Mode
	Epoch, Revision                       int64
	Incarnation                           uint
	RevisionProvisional                   bool
	Fenced, DeviceAck, CommandAck, Active bool
	Blockers                              []cj.ReadinessBlocker

	governing int64 // the release in force when Active. A cancelled return has a later Epoch.
}

// The admin request has no fields for an epoch, census, proofs or capability.
// The build gate also covers an operation left by another binary. While it is closed nothing
// calls an owner, for either target: such a tenant is reported as RECOVERY_REQUIRED.
type Coordinator struct {
	store      *Store
	scan       claimreadiness.Scanner
	capable    claimreadiness.Capabilities
	owners     claimreadiness.Collect
	abort      claimreadiness.AbortTransport
	discovery  claimreadiness.RecoveryTransport
	registered func(context.Context, claimreadiness.Census, cj.ActivationProof) ([]cj.ShadowBoot, error)
	claims     func(context.Context, claimreadiness.Census, cj.ClaimsLook) (cj.ClaimsSeen, error)
	keys       claimreadiness.Keys
	routes     claimreadiness.RouteControls
	worker     string
	canEnforce bool

	// Each is touched by one task only, and is a pointer because liveStatus copies the Coordinator.
	renewal *renewalWatch
	losses  *lossWatch
}

type renewalWatch struct {
	slow bool   // RenewReleased's last pass was too slow, and said so
	from string // the tenant that RenewReleased starts with
}

func (s *Store) Coordinator(scan claimreadiness.Scanner, owners *claimreadiness.Owners, keys claimreadiness.Keys, worker string) *Coordinator {
	c := &Coordinator{store: s, scan: scan, keys: keys, worker: worker, canEnforce: control.Enforced, renewal: &renewalWatch{}, losses: &lossWatch{clock: time.Now}}
	if owners != nil {
		c.discovery, c.capable = owners.Abort, owners.Capabilities
		c.owners, c.registered, c.abort, c.claims, c.routes = owners.Collect, owners.Registered, owners.Abort, owners.Claims, owners.Routes
	}
	return c
}

// needsOwners reports whether the tenant's state can only move on with the owning services.
// This build's own return finishes as it is recorded, so an open request is never local.
func (r journalRequest) needsOwners(requested control.Mode) bool {
	return requested == control.ModeEnforce || r.Target == control.ModeEnforce || (r.Epoch != 0 && r.FinishedAt == nil)
}

// recovery answers a request that needs owners this build does not call. It records nothing.
func (in ControlRequest) recovery(blockers []cj.ReadinessBlocker) *ControlStatus {
	return &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: recoveryRequired, Target: in.Target, Effective: control.ModeShadow,
		Revision: in.ExpectedEffectiveRevision, Fenced: true, Blockers: blockers}
}

// shadowNoOp answers a return for a tenant that is already explicitly in SHADOW.
func (in ControlRequest) shadowNoOp() *ControlStatus {
	return &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: completeActivation, Target: control.ModeShadow,
		Effective: control.ModeShadow, Revision: in.ExpectedEffectiveRevision}
}

// current reports whether the caller read the policy revisions that are in force.
func (in ControlRequest) current(p ControlAdmissionPolicyRevision) bool {
	return p.Revision == in.ExpectedRevision && p.Revision+p.InstanceRevision == in.ExpectedEffectiveRevision
}

// armed reports whether this build may open or drive an operation that needs the owners. A
// build whose switch is on but which wires no owner could open an epoch and never finish it.
func (c *Coordinator) armed() bool {
	return c.recoveryArmed() && c.owners != nil && c.registered != nil
}

func (c *Coordinator) recoveryArmed() bool {
	// Recovery alone requires a deliberately wired owner adapter. The full
	// collector can also supply discovery without supporting decided ABORT.
	return c.canEnforce && c.capable != nil && c.discovery != nil && c.keys != nil &&
		(c.abort != nil || c.owners != nil && c.registered != nil)
}

func (r journalRequest) key() journalKey { return journalKey{r.TenantId, r.Incarnation, r.RequestID} }
func (r journalRequest) proof(hash []byte) cj.ActivationProof {
	return cj.ActivationProof{ActivationBinding: cj.ActivationBinding{
		TenantId: r.TenantId, Incarnation: r.Incarnation, PlacementGroup: r.PlacementGroup, PlacementEpoch: r.PlacementEpoch,
		Epoch: r.Epoch, Revision: r.Revision, RequestID: r.RequestID, Target: r.Target}, ProofRound: r.ProofRound, CensusHash: hash}
}
func (r journalRequest) event(tx *gorm.DB, step string, now time.Time) error {
	return tx.Create(&activationEvent{TenantId: r.TenantId, Epoch: r.Epoch, Step: step, Incarnation: r.Incarnation, Revision: r.Revision, Actor: r.Actor, Reason: r.Reason, CreatedAt: now}).Error
}

// Every barrier rechecks the tenant after network I/O. The policy table lock waits out an
// old pod inserting even the first instance revision, and READ COMMITTED makes the reads
// after it see that insert. Never inherit a savepoint.
//
// Lock order: tenant row, policy table, placement config, request row.
func (s *Store) advanceActivation(ctx context.Context, key journalKey, fn func(*gorm.DB, ControlAdmissionPolicyRevision, activationPlace) error) error {
	return s.withActivation(ctx, key, lockControlPolicies, fn)
}

// renewActivation is advanceActivation for signing a release that already governs. Its
// transactions do not exclude each other, only the policy writers, and the database refuses
// any write in them: two of them that both went on to insert a policy would deadlock.
func (s *Store) renewActivation(ctx context.Context, key journalKey, fn func(*gorm.DB, ControlAdmissionPolicyRevision, activationPlace) error) error {
	return s.withActivation(ctx, key, holdControlPolicies, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SET TRANSACTION READ ONLY").Error; err != nil {
				return err
			}
		}
		return fn(tx, p, place)
	})
}

func (s *Store) withActivation(ctx context.Context, key journalKey, lockPolicies func(*gorm.DB) error, fn func(*gorm.DB, ControlAdmissionPolicyRevision, activationPlace) error) error {
	if InSnapshot(ctx) {
		return ErrOutsideSnapshot
	}
	// key.transaction refuses a nested call, runs READ COMMITTED on PostgreSQL,
	// locks the tenant row, checks the incarnation and reads the erasure fence.
	return key.transaction(s.sys(ctx), func(tx *gorm.DB) error {
		if err := lockPolicies(tx); err != nil {
			return err
		}
		p, err := newestControlAdmissionPolicy(tx, key.tenant)
		if err != nil {
			return err
		}
		instance, err := readInstanceControlAdmissionPolicy(tx)
		if err != nil {
			return err
		}
		if p.Revision < 0 || instance.Revision < 0 || p.Revision > math.MaxInt64-instance.Revision {
			return ErrControlAdmissionPolicyRevision
		}
		if p.Requested != control.ModeEnforce {
			if _, err := control.ResolveV112Mode(p.Requested, instance.Requested); err != nil {
				return err
			}
		}
		p.InstanceRevision, p.InstanceRequested = instance.Revision, instance.Requested
		placement, err := s.activationPlacement(ctx, tx, key.tenant)
		if err != nil {
			return err
		}
		return fn(tx, p, placement)
	})
}

// UM itself is unsharded. Use the authoritative placement table, with the
// same config row lock as the mirror, rather than UM's own database group.
func (s *Store) activationPlacement(ctx context.Context, tx *gorm.DB, tenant string) (activationPlace, error) {
	if s.db.Microservice == nil {
		return activationPlace{EvidencePlacement: s.db.EvidencePlacementOf(ctx)}, nil
	}
	table, err := s.placement(context.WithValue(ctx, snapshotKey{}, tx), !InSnapshot(ctx))
	if err != nil {
		return activationPlace{}, err
	}
	vp := table.VPartition(s.db.Microservice.InstanceId, tenant)
	group := table.ShardGroup(vp)
	if group < 0 || group > math.MaxInt32 || table.Generation > math.MaxInt64 {
		return activationPlace{}, ErrPlacementInvalid
	}
	return activationPlace{EvidencePlacement: rdb.EvidencePlacement{Known: true, Group: group, Generation: table.Generation}, VPartition: vp, Routed: true}, nil
}

func (c *Coordinator) census(ctx context.Context, tenant string, revision int64) claimreadiness.Census {
	if c.scan == nil {
		return claimreadiness.Census{}
	}
	return c.scan(ctx, tenant, strconv.FormatInt(revision, 10))
}

// signerBlockers reports why this operation could not sign its first receipt. Only an armed
// build asks: while enforcement is off the answer is the same as without a signer.
func (c *Coordinator) signerBlockers(ctx context.Context) ([]cj.ReadinessBlocker, error) {
	var blockers []cj.ReadinessBlocker
	switch err := c.keys.Check(ctx); {
	case errors.Is(err, claimreadiness.ErrKeyMissing):
		blockers = append(blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "ACTIVATION_KEY_MISSING"})
	case errors.Is(err, claimreadiness.ErrKeyUnreadable):
		blockers = append(blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "ACTIVATION_KEY_UNREADABLE"})
	case err != nil:
		return nil, err
	}
	return blockers, nil
}

// Request records an operator's request. A return that needs no owner to finish
// it also reopens the routes an abandoned request for enforcement left closed;
// repeating it finishes a reopening that was cut short.
func (c *Coordinator) Request(ctx context.Context, in ControlRequest) (*ControlStatus, error) {
	out, err := c.request(ctx, in)
	if err != nil || in.Target != control.ModeShadow || out.Phase != completeActivation {
		return out, err
	}
	return out, c.reopenRoutes(ctx, in.Tenant, in.Actor, in.RequestID, in.Reason, out.Revision)
}

func (c *Coordinator) request(ctx context.Context, in ControlRequest) (*ControlStatus, error) {
	reason, err := controlAuditReason(in.Actor, in.Reason)
	if err != nil {
		return nil, err
	}
	in.Reason = reason
	if strings.TrimSpace(in.Actor) == "" || strings.TrimSpace(in.Tenant) == "" || strings.TrimSpace(in.RequestID) == "" || len(in.RequestID) > 128 ||
		in.ExpectedRevision < 0 || in.ExpectedEffectiveRevision < in.ExpectedRevision || (in.Target != control.ModeShadow && in.Target != control.ModeEnforce) {
		return nil, errActivationFenced
	}
	tenant, err := c.store.TenantByToken(ctx, in.Tenant)
	if err != nil {
		return nil, err
	}
	if tenant.PurgeState.Deleted() {
		return nil, ErrTenantPurging
	}
	key := journalKey{in.Tenant, tenant.ID, in.RequestID}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(body)
	// Retry before rechecking the original revisions. COMMIT advances them.
	if _, err := replayJournalRequest(c.store.sys(ctx), key, hash[:]); err == nil {
		return c.status(ctx, key)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if in.Target == control.ModeEnforce {
		if !c.armed() {
			latest, err := c.Status(ctx, in.Tenant)
			if err != nil {
				return nil, err
			}
			if latest != nil && latest.Phase == recoveryRequired {
				return in.recovery(latest.Blockers), nil
			}
		}
		census := c.settledCensus(ctx, in.Tenant, in.ExpectedEffectiveRevision).ForIncarnation(key.incarnation)
		blockers := census.ActivationBlockers(in.Tenant)
		if c.canEnforce {
			pending, err := tenantCreationPending(c.store.sys(ctx), key.incarnation)
			if err != nil {
				return nil, err
			}
			if pending == nil || *pending {
				blockers = append(blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "TENANT_CREATION_HISTORY_UNAVAILABLE"})
			}
		}
		if !c.armed() {
			blockers = append(blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "ENFORCEMENT_UNAVAILABLE"})
		}
		if c.armed() {
			signer, err := c.signerBlockers(ctx)
			if err != nil {
				return nil, err
			}
			blockers = append(blockers, signer...)
		}
		if c.armed() && c.routes != nil && closableBlockers(blockers) {
			waiting, err := c.closeRoutes(ctx, in, key, census, blockers)
			if err != nil || waiting != nil {
				return waiting, err
			}
			// Readiness is judged again on what the owners now report.
			census = c.settledCensus(ctx, in.Tenant, in.ExpectedEffectiveRevision).ForIncarnation(key.incarnation)
			blockers = census.ActivationBlockers(in.Tenant)
		}
		if len(blockers) > 0 {
			return &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: "BLOCKED", Target: in.Target, Effective: control.ModeShadow, Revision: in.ExpectedEffectiveRevision, Blockers: blockers}, nil
		}
	}
	errCheckWriters := errors.New("check writers outside the policy lock")
	var writers *claimreadiness.Census
	var observed *cj.ActivationProof
	scanRevision := in.ExpectedEffectiveRevision
	var unrecorded, lossRecorded bool
	var recovery []cj.ReadinessBlocker
	record := func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		// Another writer may have won this ID during preflight.
		_, err := key.replay(tx, hash[:])
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var last journalRequest
		if err := tx.Where("tenant_id = ? AND incarnation = ?", in.Tenant, key.incarnation).Order("epoch DESC").Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&last).Error; err != nil {
			return err
		}
		open := last.Epoch != 0 && last.FinishedAt == nil
		needsOwners := last.needsOwners(p.Requested)
		if observed != nil && !needsOwners {
			return errActivationFenced
		}
		if !c.armed() && needsOwners {
			recovery = last.recoveryBlockers(p)
		}
		if in.Target == control.ModeShadow && c.armed() && needsOwners {
			source := last
			if last.Phase == abortedActivation && p.Requested == control.ModeEnforce {
				source, err = governingActivation(tx, in.Tenant, key.incarnation)
				if err != nil {
					return err
				}
			}
			// A local issuer check cannot authorize an owner operation. Even
			// within one round COMMIT changes the revision the writers serve.
			proof := source.proof(nil)
			revision := source.Revision
			if source.beforeCommit() {
				revision = source.ExpectedEffectiveRevision
			}
			if writers != nil && (observed == nil || observed.ActivationBinding != proof.ActivationBinding ||
				observed.ProofRound != proof.ProofRound || scanRevision != revision) {
				return errActivationFenced
			}
			// Only the caller's current policy revisions can authorize a
			// delivery loss decision for this committed operation.
			if source.committedEnforce() && !in.current(p) {
				return ErrControlAdmissionPolicyRevision
			}
			held, err := source.deliveryFenced(tx)
			if err != nil {
				return err
			}
			if held {
				return last.queueReturn(tx, in, p, hash[:], true)
			}
			if writers == nil {
				observed, scanRevision = &proof, revision
				return errCheckWriters
			}
			if source.committedEnforce() {
				if err := c.pinCommitted(tx, source, writers); err != nil {
					return err
				}
				reason, err := deliveryLoss(*writers, source)
				if err != nil {
					return err
				}
				if reason != "" {
					if !source.onPolicy(p) {
						return ErrControlAdmissionPolicyRevision
					}
					// Commit the fence independently of queueing the return.
					lossRecorded = true
					return c.recordDeliveryLoss(tx, source, reason)
				}
			}
			if len(writers.RecoveryBlockers()) != 0 {
				return errActivationFenced
			}
		}
		if open && in.Target == control.ModeShadow {
			if last.Target == control.ModeShadow {
				return ErrControlReturnPending
			}
			return last.queueReturn(tx, in, p, hash[:], c.armed())
		}
		if recovery != nil {
			return errOwnersNeeded
		}
		if open {
			return errActivationFenced
		}
		if !in.current(p) || in.ExpectedEffectiveRevision == math.MaxInt64 {
			return ErrControlAdmissionPolicyRevision
		}
		if in.Target == control.ModeEnforce {
			if !c.armed() || in.ExpectedEffectiveRevision == 0 || p.Requested == control.ModeEnforce {
				return errActivationFenced
			}
			var current Tenant
			if err := tx.First(&current, key.incarnation).Error; err != nil {
				return err
			}
			if !current.Enabled {
				return errActivationFenced
			}
		}
		// An explicit SHADOW no-op must not supersede an audited epoch.
		local := in.Target == control.ModeShadow && !needsOwners
		if !local && (!place.Known || place.Group != 0) {
			return errActivationFenced
		}
		if local && p.Requested == control.ModeShadow {
			// The tenant is where the caller asked it to be, so this request completes whether
			// or not a receipt can be kept.
			var kept int64
			if err := tx.Model(&shadowReceipt{}).Where("tenant_id = ? AND incarnation = ? AND revision = ?",
				key.tenant, key.incarnation, in.ExpectedEffectiveRevision).Count(&kept).Error; err != nil {
				return err
			}
			if kept >= maxShadowReceipts {
				unrecorded = true
				return nil
			}
			if writers == nil {
				return errCheckWriters
			}
			if len(writers.IssuerBlockers()) != 0 {
				unrecorded = true
				return nil
			}
			return tx.Create(&shadowReceipt{TenantId: key.tenant, Incarnation: key.incarnation,
				RequestID: key.id, RequestHash: hash[:], Revision: in.ExpectedEffectiveRevision}).Error
		}
		var event activationEvent
		if err := tx.Where("tenant_id = ?", in.Tenant).Order("epoch DESC").Limit(1).Find(&event).Error; err != nil {
			return err
		}
		epoch := max(event.Epoch, last.Epoch)
		if epoch == math.MaxInt64 {
			return errActivationFenced
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		row := journalRequest{TenantId: in.Tenant, Incarnation: key.incarnation, RequestID: in.RequestID, RequestHash: hash[:],
			Actor: in.Actor, Reason: reason, Target: in.Target, ExpectedRevision: p.Revision, ExpectedEffectiveRevision: in.ExpectedEffectiveRevision,
			Revision: in.ExpectedEffectiveRevision + 1, Epoch: epoch + 1, ProofRound: 1, Phase: prepareActivation, CreatedAt: now, UpdatedAt: now,
			PlacementGroup: int32(place.Group), PlacementEpoch: int64(place.Generation)}
		if local {
			// INHERIT -> explicit SHADOW is an ordinary audited policy write.
			if _, err := appendControlAdmissionPolicy(tx, p, control.ModeShadow, p.Revision, in.Actor, reason); err != nil {
				return err
			}
			row.Phase, row.FinishedAt = completeActivation, &now
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if local {
			return nil
		}
		// After the request row: the interval writes follow it in the activation lock order.
		if err := protectInterval(tx, row, place); err != nil {
			return err
		}
		return row.event(tx, prepareActivation, now)
	}
	err = c.store.advanceActivation(ctx, key, record)
	if errors.Is(err, errCheckWriters) {
		// Execution needs all writers. A local no-op needs only current
		// issuers to reserve its ID. Recheck the entire decision under lock.
		scan := c.census(ctx, in.Tenant, scanRevision)
		writers = &scan
		err = c.store.advanceActivation(ctx, key, record)
	}
	if err == nil && lossRecorded {
		err = c.store.advanceActivation(ctx, key, record)
	}
	if errors.Is(err, errOwnersNeeded) {
		return in.recovery(recovery), nil
	}
	if err != nil {
		return nil, err
	}
	if unrecorded {
		return in.shadowNoOp(), nil
	}
	return c.status(ctx, key)
}
