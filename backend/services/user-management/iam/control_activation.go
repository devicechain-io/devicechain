// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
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
)

const (
	prepareActivation  = "PREPARE"
	drainActivation    = "DRAIN"
	quiesceActivation  = "QUIESCE"
	commitActivation   = "COMMIT"
	ackActivation      = "ACK"
	releaseActivation  = "RELEASE"
	completeActivation = "COMPLETE"
)

var errActivationFenced = errors.New("control activation fenced")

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
}

type ControlStatus struct {
	Tenant, RequestID, Phase              string
	Target, Effective                     control.Mode
	Epoch, Revision                       int64
	Fenced, DeviceAck, CommandAck, Active bool
	Blockers                              []cj.ReadinessBlocker
}

// The admin request has no fields for an epoch, census, proofs or capability.
// The build gate also applies to resuming an operation left by another binary.
type Coordinator struct {
	store      *Store
	scan       claimreadiness.Scanner
	owners     claimreadiness.Collect
	keys       claimreadiness.Keys
	worker     string
	canEnforce bool
}

func (s *Store) Coordinator(scan claimreadiness.Scanner, owners claimreadiness.Collect, keys claimreadiness.Keys, worker string) *Coordinator {
	return &Coordinator{store: s, scan: scan, owners: owners, keys: keys, worker: worker, canEnforce: control.Enforced}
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

// Every barrier rechecks the tenant after network I/O. The table lock waits
// out an old pod inserting even the first instance revision. READ COMMITTED
// makes the following policy reads see that insert. Never inherit a savepoint.
func (s *Store) advanceActivation(ctx context.Context, key journalKey, fn func(*gorm.DB, ControlAdmissionPolicyRevision, rdb.EvidencePlacement) error) error {
	if InSnapshot(ctx) {
		return ErrOutsideSnapshot
	}
	// key.transaction refuses a nested call, runs READ COMMITTED on PostgreSQL,
	// locks the tenant row, checks the incarnation and reads the erasure fence.
	return key.transaction(s.sys(ctx), func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE iam_control_admission_policy_revisions IN SHARE MODE").Error; err != nil {
				return err
			}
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
func (s *Store) activationPlacement(ctx context.Context, tx *gorm.DB, tenant string) (rdb.EvidencePlacement, error) {
	if s.db.Microservice == nil {
		return s.db.EvidencePlacementOf(ctx), nil
	}
	table, err := s.Placement(context.WithValue(ctx, snapshotKey{}, tx))
	if err != nil {
		return rdb.EvidencePlacement{}, err
	}
	group := table.ShardGroup(table.VPartition(s.db.Microservice.InstanceId, tenant))
	if group < 0 || group > math.MaxInt32 || table.Generation > math.MaxInt64 {
		return rdb.EvidencePlacement{}, ErrPlacementInvalid
	}
	return rdb.EvidencePlacement{Known: true, Group: group, Generation: table.Generation}, nil
}

func (c *Coordinator) census(ctx context.Context, tenant string, revision int64) claimreadiness.Census {
	if c.scan == nil {
		return claimreadiness.Census{}
	}
	return c.scan(ctx, tenant, strconv.FormatInt(revision, 10))
}

func (c *Coordinator) Request(ctx context.Context, in ControlRequest) (*ControlStatus, error) {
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
		census := c.census(ctx, in.Tenant, in.ExpectedEffectiveRevision)
		blockers := census.ActivationBlockers()
		if !c.canEnforce {
			blockers = append(blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "ENFORCEMENT_UNAVAILABLE"})
		}
		if len(blockers) > 0 {
			return &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: "BLOCKED", Target: in.Target, Effective: control.ModeShadow, Revision: in.ExpectedEffectiveRevision, Blockers: blockers}, nil
		}
	}
	err = c.store.advanceActivation(ctx, key, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place rdb.EvidencePlacement) error {
		var prior journalRequest
		err := key.request(tx).Take(&prior).Error
		if err == nil {
			if !bytes.Equal(hash[:], prior.RequestHash) {
				return errActivationFenced
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var last journalRequest
		if err := tx.Where("tenant_id = ? AND incarnation = ?", in.Tenant, key.incarnation).Order("epoch DESC").Limit(1).Find(&last).Error; err != nil {
			return err
		}
		if last.Epoch != 0 && last.FinishedAt == nil {
			if in.Target == control.ModeShadow {
				key.id = ""
				if last.Target == control.ModeShadow {
					return nil
				}
				return last.queueReturn(tx, in, hash[:])
			}
			return errActivationFenced
		}
		if p.Revision != in.ExpectedRevision || p.Revision+p.InstanceRevision != in.ExpectedEffectiveRevision || in.ExpectedEffectiveRevision == math.MaxInt64 {
			return ErrControlAdmissionPolicyRevision
		}
		if in.Target == control.ModeEnforce {
			if !c.canEnforce || in.ExpectedEffectiveRevision == 0 || p.Requested == control.ModeEnforce {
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
		// An already explicit SHADOW is a no-op. No remote stage exists to
		// release on an untouched tenant. Preserve its first audited return.
		local := in.Target == control.ModeShadow && p.Requested != control.ModeEnforce && last.Target != control.ModeEnforce
		if local && p.Requested == control.ModeShadow {
			key.id = ""
			return nil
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
		return row.event(tx, prepareActivation, now)
	})
	if err != nil {
		return nil, err
	}
	status, err := c.status(ctx, key)
	if err == nil && status == nil {
		return &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: completeActivation, Target: control.ModeShadow, Effective: control.ModeShadow, Revision: in.ExpectedEffectiveRevision}, nil
	}
	return status, err
}
