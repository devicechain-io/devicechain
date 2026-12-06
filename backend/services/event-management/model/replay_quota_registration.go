// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"

	"github.com/devicechain-io/dc-microservice/readingquota"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ReplayQuotaRegistration struct {
	TenantId string `gorm:"primaryKey;size:128"`
	Holder   string `gorm:"primaryKey;size:200"`
	Scope    string `gorm:"primaryKey;size:64"`
}

func (ReplayQuotaRegistration) AuditExempt() bool { return true }

func (api *Api) RegisterReplayQuotaSource(ctx context.Context, source readingquota.Source) error {
	if source.Incarnation == "" {
		return ErrReplayQuotaNotOwner
	}
	return api.RDB.DB(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&ReplayQuotaRegistration{
		TenantId: source.Tenant, Holder: source.ReservationHolder(), Scope: source.Scope,
	}).Error
}

func requireReplayQuotaRegistration(db *gorm.DB, holder, scope string) error {
	var registration ReplayQuotaRegistration
	found := db.Where("holder = ? AND scope = ?", holder, scope).Limit(1).Find(&registration)
	if found.Error != nil {
		return found.Error
	}
	if found.RowsAffected == 0 {
		return ErrReplayQuotaNotOwner
	}
	return nil
}

func (api *Api) ProbeReplayQuotaSource(ctx context.Context, source readingquota.Source, ceiling ReplayQuotaCeiling) (readingquota.Policy, error) {
	var policy readingquota.Policy
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		if err := requireReplayQuotaRegistration(tx.WithContext(ctx), source.ReservationHolder(), source.Scope); err != nil {
			return err
		}
		account, _, err := lockReplayQuota(ctx, tx, ceiling)
		if err != nil {
			return err
		}
		_, burst := account.effective()
		policy = readingquota.Policy{Generation: uint64(account.Generation), Burst: int(burst)}
		return saveReplayQuota(ctx, tx, account)
	})
	return policy, err
}
