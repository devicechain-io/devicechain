// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/model"
	"gorm.io/gorm"
)

// Restore is offline, against both restored snapshots before serving.
// Check every sealed value first. Retire the old signing authority, void
// outstanding enrollments and invalidate every old grant and session epoch.
// The cluster UID and request receipt make a lost commit reply replayable.
func (p ProviderOperator) Restore(ctx context.Context, request string, restoreFleet func() error) error {
	if request == "" || restoreFleet == nil {
		return errRealm
	}
	return p.transaction(ctx, true, func(tx *gorm.DB, store *iam.Store) error {
		r, err := p.realm(tx)
		if err != nil {
			return err
		}
		if err = p.verifyKey(ctx, tx); err != nil {
			return err
		}
		bound, err := secrets.BindTx(p.Store, tx)
		if err != nil {
			return err
		}
		var factors []iam.MfaFactor
		if err = tx.Find(&factors).Error; err != nil {
			return err
		}
		for _, factor := range factors {
			seed, err := bound.Resolve(ctx, iam.MfaSeedRef(factor.ID))
			if err != nil || len(seed) == 0 {
				return errRealm
			}
			zero(seed)
		}
		if r.Cluster == p.Cluster {
			var a providerAction
			if tx.Where("request = ? AND operation = ? AND principal = ?", request, "restore", p.Cluster).Take(&a).Error != nil {
				return errRealm
			}
			return restoreFleet()
		}
		// Match the order used by Finalize (UM, then Fleet). Quarantine
		// commits first so an interruption can only leave access closed.
		// Retry the same request if the subsequent UM commit fails.
		if err = restoreFleet(); err != nil {
			return err
		}
		if err = tx.Create(&providerAction{Request: request, Operator: p.Operator, Operation: "restore", Principal: p.Cluster}).Error; err != nil {
			return err
		}
		if _, err = (&Manager{}).rotateSigningKeyInTx(ctx, tx, bound, 0); err != nil {
			return err
		}
		if err = tx.Unscoped().Where("active = ?", false).Delete(&model.SigningKey{}).Error; err != nil {
			return err
		}
		if err := endProviderSessions(ctx, tx, store); err != nil {
			return err
		}
		return tx.Model(&r).Update("cluster", p.Cluster).Error
	})
}

func endProviderSessions(ctx context.Context, tx *gorm.DB, store *iam.Store) error {
	var ids []iam.Identity
	if err := tx.Order("id").Find(&ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		live, err := rdb.LockPinned[iam.Identity](tx, id.ID, "UPDATE")
		if err != nil {
			return err
		}
		if err = store.RotateSessionEpoch(ctx, live); err != nil {
			return err
		}
	}
	if err := tx.Where("identity_id > 0").Delete(&providerEnrollment{}).Error; err != nil {
		return err
	}
	return nil
}
