// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var ErrTenantCreationPending = errors.New("tenant creation awaits command delivery history")

// TenantCreationInitializer hands a committed, restricted birth to Command Delivery.
// Success must mean CLEAN was committed under qualified writers at the bound placement
// and erasure floor. A retry must verify the same result or refuse if it has been lost.
type TenantCreationInitializer func(ctx context.Context, tenant string, incarnation uint) error

// ProvisionTenant records the restriction and birth in one commit, then opens traffic
// only after Command Delivery acknowledges it. No transaction spans the handoff.
// The caller supplies the same server-allocated token on retry.
func (s *Store) ProvisionTenant(ctx context.Context, tenant *Tenant, initialize TenantCreationInitializer) error {
	if InSnapshot(ctx) {
		return ErrOutsideSnapshot
	}
	if initialize == nil {
		// Refuse before the first commit: an unwired build must not leave a disabled
		// row and a retired token behind.
		return fmt.Errorf("tenant %q: %w", tenant.Token, ErrTenantCreationPending)
	}
	db := s.sys(ctx)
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
	if err != nil {
		if !conflict.Is(err) {
			return err
		}
		// Resume only a committed restricted birth. A pre-upgrade or normally
		// created tenant with the same token still gets its original conflict.
		var pending Tenant
		result := db.Select("id").Where("token = ? AND purge_state = ? AND control_creation_pending IS TRUE",
			tenant.Token, PurgeActive).Limit(1).Find(&pending)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return err
		}
		tenant.ID = pending.ID
	}
	if err := initialize(ctx, tenant.Token, tenant.ID); err != nil {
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
		return updateCatalogFields(tx, current, map[string]any{"enabled": true, "control_creation_pending": false})
	})
}

// NULL denotes unknown history, including tenants inserted by older binaries.
func tenantCreationPending(db *gorm.DB, id uint) (*bool, error) {
	var row struct{ ControlCreationPending *bool }
	err := db.Model(&Tenant{}).Select("control_creation_pending").Where("id = ?", id).Take(&row).Error
	return row.ControlCreationPending, err
}
