// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrDestination = errors.New("Parquet destination refused")

type ParquetDestinations struct {
	DB    *gorm.DB // tenant handle
	Store secrets.SecretStore
	Hosts []string // exact HTTPS authorities, including port if explicit
}

type ParquetTarget struct {
	Endpoint string
	Region   string
	Bucket   string
}

type ParquetDestination struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	Incarnation      time.Time
	DestinationID    string
	ParquetTarget    `gorm:"embedded"`
	Prefix           string
	Generation       int64
	CredentialRef    string
	ProbedGeneration int64
	ProbedAt         *time.Time
}

func (d ParquetDestination) AuditLabel() string {
	action := "SAVE"
	if d.ProbedGeneration == d.Generation {
		action = "TEST"
	}
	return fmt.Sprintf("%s generation=%d tested=%d", action, d.Generation, d.ProbedGeneration)
}

func (s ParquetDestinations) allowed(target ParquetTarget) bool {
	u, err := url.Parse(target.Endpoint)
	return err == nil && u.Hostname() != "" && target.Endpoint == "https://"+u.Host &&
		slices.Contains(s.Hosts, u.Host) && target.Region != "" && target.Bucket != ""
}

func parquetPrefix(destinationID string) string { return "exports/" + destinationID + "/" }

// Restore removes the secret and advances generation, leaving a stale handle.
func (d ParquetDestination) credentialName() string {
	return fmt.Sprintf("parquet/%s/%d", d.DestinationID, d.Generation)
}

func (d ParquetDestination) ref() secrets.SecretRef {
	return secrets.SecretRef{Scope: secrets.ScopeTenant, Tenant: d.TenantId, Name: d.CredentialRef}
}

// Resolve is server-only. The store trusts its reference's tenant, so check
// ownership before handing it the saved handle.
func (s ParquetDestinations) Resolve(d ParquetDestination) ([]byte, error) {
	ctx := s.DB.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || tenant != d.TenantId || !s.allowed(d.ParquetTarget) || d.CredentialRef != d.credentialName() {
		return nil, ErrDestination
	}
	value, err := s.Store.Resolve(ctx, d.ref())
	if err != nil {
		return nil, ErrDestination
	}
	return value, nil
}

// SaveDestination takes generation zero for creation. The generation never
// resets on retarget. Append the export token to Prefix for each enrollment.
func (s ParquetDestinations) SaveDestination(incarnation time.Time, generation int64, target ParquetTarget, credential []byte) (ParquetDestination, error) {
	ctx := s.DB.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || !s.allowed(target) || len(credential) == 0 {
		return ParquetDestination{}, ErrDestination
	}
	var d ParquetDestination
	var current int64
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		if err := parquetLockTimeout(tx); err != nil {
			return err
		}
		lock := clause.Locking{Strength: "UPDATE"}
		var export ParquetExport
		if err := tx.Clauses(lock).Where("tenant_id = ?", tenant).Find(&export).Error; err != nil {
			return err
		}
		var job ParquetJob
		if err := tx.Clauses(lock).Where("tenant_id = ?", tenant).Find(&job).Error; err != nil {
			return err
		}
		res := tx.Clauses(lock).Where("tenant_id = ?", tenant).Find(&d)
		if res.Error != nil {
			return res.Error
		}
		fresh, _ := rdb.ObserveFreshTenantIncarnation(ctx)
		epoch, err := usageTenantEpoch(tx.WithContext(fresh), tenant)
		if err != nil {
			return err
		}
		if !epoch.Equal(incarnation) || (res.RowsAffected != 0 && !d.Incarnation.Equal(epoch)) {
			return ErrParquetRevision
		}
		if generation != d.Generation {
			current = d.Generation
			return ErrParquetRevision
		}
		old := d.ref()
		if export.TenantId != "" {
			if !export.Incarnation.Equal(epoch) {
				return ErrParquetRevision
			}
			if export.Enabled || export.Delivery != ParquetClosed {
				if d.ParquetTarget != target || job.DestinationID != d.DestinationID || job.ExportID != export.Token {
					return ErrDestination
				}
			}
			if err := tx.Model(&export).UpdateColumn("revision", export.Revision+1).Error; err != nil {
				return err
			}
		}
		if d.ParquetTarget != target {
			// On first enrollment there may have been no export or job to
			// lock. Recheck the pin after waiting for the destination.
			var pin ParquetJob
			check := tx.Where("tenant_id = ?", tenant).Find(&pin)
			if check.Error != nil {
				return check.Error
			}
			if check.RowsAffected != 0 {
				return ErrDestination
			}
			var run ParquetRun
			open := tx.Where("tenant_id = ? AND state <> ?", tenant, ParquetRunPublished).Limit(1).Find(&run)
			if open.Error != nil {
				return open.Error
			}
			if open.RowsAffected > 0 {
				return ErrDestination
			}
			d = ParquetDestination{TenantId: tenant, Incarnation: epoch, ParquetTarget: target,
				DestinationID: core.RandomHexToken() + core.RandomHexToken()}
			d.Prefix = parquetPrefix(d.DestinationID)
		}
		d.Generation = generation + 1
		d.CredentialRef = d.credentialName()
		store, err := secrets.BindTx(s.Store, tx)
		if err != nil {
			return err
		}
		if err := store.Put(ctx, d.ref(), credential); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return tx.Create(&d).Error
		}
		// Like PAUSE, fence the current owner under the job lock. A successor
		// can reclaim the same ACTIVE run with the new credential immediately.
		if err := tx.Model(&ParquetRun{}).Where("tenant_id = ? AND destination_id = ? AND state = ?", tenant, d.DestinationID, ParquetRunActive).
			Updates(map[string]any{"epoch": gorm.Expr("epoch + 1"), "lease_owner": "", "lease_until": time.Unix(0, 0).UTC()}).Error; err != nil {
			return err
		}
		if err := store.Delete(ctx, old); err != nil {
			return err
		}
		updated := tx.Model(&d).Select("*").Updates(&d)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrDestination
		}
		return nil
	})
	if err != nil {
		if rdb.IsLockNotAvailable(err) {
			return ParquetDestination{}, err
		}
		if errors.Is(err, ErrParquetRevision) {
			return ParquetDestination{Generation: current}, ErrParquetRevision
		}
		return ParquetDestination{}, ErrDestination
	}
	return d, nil
}

// RecordProbe accepts the snapshot used for a successful probe. Keep the
// previous success for display across rotation, but require exact equality
// of ProbedGeneration and Generation for admission.
func (s ParquetDestinations) RecordProbe(pin ParquetDestination) error {
	ctx := s.DB.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || tenant != pin.TenantId || !s.allowed(pin.ParquetTarget) {
		return ErrDestination
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		if err := parquetLockTimeout(tx); err != nil {
			return err
		}
		var d ParquetDestination
		res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", tenant).Find(&d)
		if res.Error != nil {
			return res.Error
		}
		fresh, _ := rdb.ObserveFreshTenantIncarnation(ctx)
		epoch, err := usageTenantEpoch(tx.WithContext(fresh), tenant)
		if err != nil {
			return err
		}
		if res.RowsAffected != 1 || !epoch.Equal(pin.Incarnation) || !d.Incarnation.Equal(epoch) ||
			d.DestinationID != pin.DestinationID || d.Generation != pin.Generation || d.CredentialRef != d.credentialName() {
			return ErrParquetRevision
		}
		if err := tx.Model(&d).Updates(map[string]any{
			"probed_generation": pin.Generation, "probed_at": rdb.WallNowExpr(tx, time.Now),
		}).Error; err != nil {
			return err
		}
		return nil
	})
}
