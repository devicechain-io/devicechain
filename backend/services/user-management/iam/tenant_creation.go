// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrTenantCreationPending = errors.New("tenant creation awaits command delivery history")
	// ErrTenantCreationUnfinished refuses enabling a tenant whose creation has not finished.
	ErrTenantCreationUnfinished = fmt.Errorf("%w: let creation finish, or delete the tenant", ErrTenantCreationPending)
	// errCreationWriters is what a creation meets while a writer is not yet on this release.
	errCreationWriters = fmt.Errorf("%w: a user-management or command-delivery pod is not yet verified on this "+
		"release; try again once the upgrade has finished", errActivationFenced)
)

// TenantCreationInitializer hands a committed, restricted birth to Command Delivery.
// Success must mean CLEAN was committed under qualified writers at the bound placement
// and erasure floor. A retry must verify the same result or refuse if it has been lost.
type TenantCreationInitializer func(ctx context.Context, tenant string, incarnation uint) (rdb.EvidencePlacement, error)

type tenantBirth struct {
	Tenant
	ControlCreationPending *bool
}

func (b *tenantBirth) pending() bool {
	return b.ControlCreationPending != nil && *b.ControlCreationPending
}

// PurgeCreationPending is a wire lifecycle state. The persisted purge state
// stays active so administrators can manage or delete the restricted tenant.
const PurgeCreationPending PurgeState = "creation_pending"

// TenantForTraffic reads the tenant, tier and lifecycle from one row snapshot.
func (s *Store) TenantForTraffic(ctx context.Context, token string) (*Tenant, bool, error) {
	if !control.Enforced {
		t, err := s.TenantByToken(ctx, token)
		return t, false, err
	}
	var birth tenantBirth
	if err := s.sys(ctx).Joins("Tier").Where("iam_tenants.token = ?", token).First(&birth).Error; err != nil {
		return nil, false, err
	}
	return &birth.Tenant, birth.pending(), nil
}

// ProvisionTenant commits a restricted birth before the handoff. A nil match is
// a token this server generated. A non-nil match is one the caller chose: with no
// row and no deletion record it is born the same way, and otherwise the call
// resumes only a restricted birth whose stored settings match the request.
func (s *Store) ProvisionTenant(ctx context.Context, tenant *Tenant, match func(*Tenant) bool, initialize TenantCreationInitializer) (err error) {
	if InSnapshot(ctx) {
		return ErrOutsideSnapshot
	}
	db := s.sys(ctx)
	defer func() {
		if err != nil {
			err = fmt.Errorf("tenant ID %q: %w", tenant.Token, err)
		}
	}()
	create := match == nil
	if !create {
		// The purge ledger survives the row, so it is asked too. The database
		// guard refuses every other retired token at the insert.
		var rows, purges int64
		if err := db.Model(&Tenant{}).Where("token = ?", tenant.Token).Count(&rows).Error; err != nil {
			return err
		}
		if err := db.Model(&TenantPurge{}).Where("token = ?", tenant.Token).Count(&purges).Error; err != nil {
			return err
		}
		create = rows == 0 && purges == 0
	}
	born := false
	if create {
		if initialize == nil {
			// Refuse before the first commit: an unwired build must not leave a
			// disabled row and a retired token behind.
			return ErrTenantCreationPending
		}
		tenant.Enabled = false
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(tenant).Error; err != nil {
				return err
			}
			result := tx.Model(tenant).UpdateColumn("control_creation_pending", true)
			if result.Error == nil && result.RowsAffected != 1 {
				return ErrTenantCreationPending
			}
			return result.Error
		})
		// The unique index decides between two creates of one chosen token.
		// The loser carries on as a retry of the winner's birth.
		if born = err == nil; !born && (match == nil || !conflict.Is(err)) {
			return err
		}
	}

	var birth tenantBirth
	// Wait for a purge already cutting this row. The coordinator checks
	// again under the journal lock before signing, outside this statement.
	read := db.Clauses(clause.Locking{Strength: "SHARE"}).Where("token = ?", tenant.Token)
	if born {
		read = read.Where("id = ?", tenant.ID)
	}
	err = read.Take(&birth).Error
	if err := creationRowError(&birth, err); err != nil {
		return err
	}
	// A row with no creation record predates restricted creation: it exists, and
	// nothing shows it came from this request.
	if birth.ControlCreationPending == nil || !born && !match(&birth.Tenant) {
		return conflict.New("tenant ID already exists with different creation settings")
	}
	tenant.ID = birth.ID
	if !birth.pending() {
		return nil // the reply to a completed birth may have been lost
	}
	if initialize == nil {
		return ErrTenantCreationPending
	}
	placement, err := initialize(ctx, tenant.Token, tenant.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var current tenantBirth
			check := db.Select("purge_state").First(&current, birth.ID).Error
			if err := creationRowError(&current, check); err != nil {
				return err
			}
		}
		return err
	}

	return db.Transaction(func(tx *gorm.DB) error {
		// Same order as SetTenantEnabledAndBumpGeneration. The initial
		// restriction has generation zero. A newer fence stays closed.
		head, err := lockAgentPolicyHead(tx, tenant.Token)
		if err != nil {
			return err
		}
		current, err := rdb.LockPinned[tenantBirth](tx, tenant.ID, "UPDATE")
		if err := creationRowError(current, err); err != nil {
			return err
		}
		if current.ControlCreationPending == nil {
			return ErrTenantCreationPending
		}
		if !current.pending() {
			return nil // a concurrent retry already finished this birth
		}
		place, err := s.activationPlacement(ctx, tx, current.Token)
		if err != nil || !placement.Known || place.EvidencePlacement != placement {
			return errors.Join(ErrTenantCreationPending, err)
		}
		return updateCatalogFields(tx, &current.Tenant, map[string]any{
			"enabled": head.ActuationGeneration == 0, "control_creation_pending": false,
		})
	})
}

func creationRowError(row *tenantBirth, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && row.PurgeState.Deleted()) {
		return ErrTenantPurging
	}
	return err
}

// NULL denotes unknown history, including tenants inserted by older binaries.
func tenantCreationPending(db *gorm.DB, id uint) (*bool, error) {
	var row tenantBirth
	err := db.Model(&Tenant{}).Select("control_creation_pending").Where("id = ?", id).Take(&row).Error
	return row.ControlCreationPending, err
}

// InitializeTenantCreation uses the enrolled CD owner and the same signed RPC
// as activation, without opening an activation epoch. Only a locked pending
// birth can issue this action. The receipt authorizes opening that placement.
func (c *Coordinator) InitializeTenantCreation(ctx context.Context, tenant string, incarnation uint) (rdb.EvidencePlacement, error) {
	var placement rdb.EvidencePlacement
	if !c.canEnforce || c.capable == nil || c.abort == nil || c.keys == nil {
		return placement, errOwnersNeeded
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	area := cj.CommandDelivery
	census := c.capable(ctx, tenant, area)
	if !census.CreationCapable(tenant) {
		return placement, errCreationWriters
	}
	proof := cj.ActivationProof{ActivationBinding: cj.ActivationBinding{
		TenantId: tenant, Incarnation: incarnation, RequestID: tenant, Epoch: 1, Revision: 1, Target: control.ModeShadow,
	}, ProofRound: 1, CensusHash: census.CreationWriterHash()}
	var deadline time.Time
	statement, err := c.issueContinuity(ctx, cj.PurposeContinuity, func(sign signPayload) error {
		return (journalKey{tenant: tenant, incarnation: incarnation}).transaction(c.store.sys(ctx), func(tx *gorm.DB) error {
			pending, err := tenantCreationPending(tx, incarnation)
			if err != nil || pending == nil || !*pending {
				return errors.Join(ErrTenantCreationPending, err)
			}
			place, err := c.store.activationPlacement(ctx, tx, tenant)
			if err != nil || !place.Known || !place.Routed || place.Group != 0 {
				return errors.Join(errActivationFenced, err)
			}
			placement = place.EvidencePlacement
			proof.PlacementEpoch = int64(place.Generation)
			now, err := rdb.WallNow(tx, time.Now)
			if err != nil {
				return err
			}
			at := now.UTC().Truncate(time.Microsecond)
			deadline = at.Add(cj.ContinuityLifetime)
			return sign((cj.Continuity{ActivationProof: proof, Instance: c.store.db.Microservice.InstanceId,
				FirstEpoch: 1, FromGeneration: proof.PlacementEpoch, Generation: place.Generation, VPartition: place.VPartition,
				IssuedAt: at, Deadline: deadline, Floors: &cj.ErasureFloors{}}).Encode())
		})
	})
	if err != nil {
		return placement, err
	}
	target, err := c.resolveOwner(ctx, census, proof, area)
	if err != nil {
		return placement, err
	}
	op := cj.OwnerOperation{ActivationProof: proof, Owner: area, Subject: cj.StoreSubject, Action: cj.ReceiptCreationClean,
		Boot: target.Boot, Deadline: deadline, Continuity: statement, CreationChallenge: uuid.NewString()}
	op.ErasureEpoch = new(int64)
	payload, err := op.Encode()
	if err != nil {
		return placement, err
	}
	request, err := c.keys.Sign(ctx, cj.PurposeActivationBinding, payload)
	if err != nil {
		return placement, err
	}
	answer, err := c.abort.Send(ctx, target.Boot, request)
	if err != nil {
		return placement, err
	}
	fresh := c.capable(ctx, tenant, area)
	if !fresh.CreationCapable(tenant) || !bytes.Equal(fresh.CreationWriterHash(), census.CreationWriterHash()) {
		return placement, errCreationWriters
	}
	live, err := c.resolveOwner(ctx, fresh, proof, area)
	if err != nil || live.Boot != target.Boot {
		return placement, errors.Join(errActivationFenced, err)
	}
	db := c.store.sys(ctx)
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return placement, err
	}
	_, err = op.VerifyReceipt(request, answer, c.keys.CollectorKeys(db), now)
	return placement, err
}
