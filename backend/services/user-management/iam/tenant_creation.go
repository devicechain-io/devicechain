// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrTenantCreationPending = errors.New("tenant creation awaits command delivery history")
	ErrTenantCreationToken   = errors.New("tenant token was not issued for restricted creation")
)

// TenantCreationInitializer hands a committed, restricted birth to Command Delivery.
// Success must mean CLEAN was committed under qualified writers at the bound placement
// and erasure floor. A retry must verify the same result or refuse if it has been lost.
type TenantCreationInitializer func(ctx context.Context, tenant string, incarnation uint) (rdb.EvidencePlacement, error)

// ProvisionTenant records the restriction and birth in one commit, then opens traffic
// only after Command Delivery acknowledges it. No transaction spans the handoff.
// A supplied token can only name a birth already recorded by this server.
func (s *Store) ProvisionTenant(ctx context.Context, tenant *Tenant, retry bool, initialize TenantCreationInitializer) error {
	if InSnapshot(ctx) {
		return ErrOutsideSnapshot
	}
	if initialize == nil {
		// Refuse before the first commit: an unwired build must not leave a disabled
		// row and a retired token behind.
		return fmt.Errorf("tenant %q: %w", tenant.Token, ErrTenantCreationPending)
	}
	db := s.sys(ctx)
	create := !retry
	if retry {
		var issued struct {
			ID                     uint
			ControlCreationPending bool
		}
		result := db.Select("id", "control_creation_pending").Where("token = ? AND purge_state = ? AND control_creation_pending IS NOT NULL",
			tenant.Token, PurgeActive).Limit(1).Model(&Tenant{}).Find(&issued)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			tenant.ID = issued.ID
			if !issued.ControlCreationPending {
				return nil // the reply to a completed birth may have been lost
			}
		} else {
			// A token that names a row that cannot be resumed (purging, or created
			// before the restriction) gets the same duplicate-key answer a plain
			// create gives, as before; only a token this server never issued is
			// refused as such.
			var taken int64
			if err := db.Model(&Tenant{}).Where("token = ?", tenant.Token).Count(&taken).Error; err != nil {
				return err
			}
			if taken == 0 {
				return ErrTenantCreationToken
			}
			create = true
		}
	}
	if create {
		tenant.Enabled = false
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(tenant).Error; err != nil {
				return err
			}
			result := tx.Model(tenant).UpdateColumn("control_creation_pending", true)
			if result.Error == nil && result.RowsAffected != 1 {
				return ErrTenantCreationPending
			}
			return result.Error
		}); err != nil {
			return err
		}
	}
	placement, err := initialize(ctx, tenant.Token, tenant.ID)
	if err != nil {
		return fmt.Errorf("initialize history for tenant %q: %w", tenant.Token, err)
	}

	return db.Transaction(func(tx *gorm.DB) error {
		current, err := rdb.LockPinned[Tenant](tx, tenant.ID, "UPDATE")
		if err != nil {
			return err
		}
		if current.PurgeState.Deleted() {
			return ErrTenantPurging
		}
		pending, err := tenantCreationPending(tx, current.ID)
		if err != nil {
			return err
		}
		if pending == nil {
			return ErrTenantCreationPending
		}
		if !*pending {
			return nil // a concurrent retry already finished this birth
		}
		place, err := s.activationPlacement(ctx, tx, current.Token)
		if err != nil || !placement.Known || place.EvidencePlacement != placement {
			return errors.Join(ErrTenantCreationPending, err)
		}
		return updateCatalogFields(tx, current, map[string]any{"enabled": true, "control_creation_pending": false})
	})
}

// NULL denotes unknown history, including tenants inserted by older binaries.
func tenantCreationPending(db *gorm.DB, id uint) (*bool, error) {
	var row struct{ ControlCreationPending *bool }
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
	if !census.Capable(tenant, area) {
		return placement, errActivationFenced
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
	if !fresh.Capable(tenant, area) || !bytes.Equal(fresh.CreationWriterHash(), census.CreationWriterHash()) {
		return placement, errActivationFenced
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
