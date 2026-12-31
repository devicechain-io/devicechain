// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/schedule"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrParquetLeaseLost = errors.New("Parquet lease lost")

// ParquetTurn is a fixed lease including assignment and commit time.
const ParquetTurn = time.Minute

// Use a system handle for discovery only. All other calls require tenant scope.
type ParquetClaims struct {
	DB             *gorm.DB
	page, capacity int // smaller bounds for storage tests
}

// Due gives the least recently served tenants first turn, with stable ties.
// TenantsWithMatching orders by token before LIMIT, starving later tenants.
func (c ParquetClaims) Due(now time.Time, limit int) ([]string, error) {
	if !core.IsSystemContext(c.DB.Statement.Context) {
		return nil, core.ErrNoTenant
	}
	if limit <= 0 {
		return nil, nil
	}
	// A stalled sweep can leave a fenced job at the head indefinitely.
	// Filter before LIMIT. Claim still checks the fence under the job lock.
	fence := c.DB.Model(&rdb.PurgedTenant{}).Select("1").
		Where("token = parquet_jobs.tenant_id AND completed_at IS NULL")
	var tenants []string
	err := c.DB.Model(&ParquetJob{}).Joins(`JOIN parquet_exports e
		ON e.tenant_id=parquet_jobs.tenant_id AND e.token=parquet_jobs.export_id
		AND e.generation=parquet_jobs.revision AND e.incarnation=parquet_jobs.incarnation
		LEFT JOIN parquet_runs r ON r.tenant_id=parquet_jobs.tenant_id AND r.state <> 'PUBLISHED'`).
		Where(`((e.delivery = 'ACTIVE' AND e.enabled) OR (e.delivery = 'DRAINING' AND NOT e.enabled))`).
		Where(`(r.run_id IS NULL AND (e.delivery = 'DRAINING' OR parquet_jobs.next_cycle <= ?))
		OR (r.state='ACTIVE' AND r.export_id=parquet_jobs.export_id AND r.revision=parquet_jobs.revision
			AND r.incarnation=parquet_jobs.incarnation AND r.destination_id=parquet_jobs.destination_id
			AND r.lease_until <= ? AND (r.next_retry IS NULL OR r.next_retry <= ?))`, now.UTC(), now.UTC(), now.UTC()).
		Where("NOT EXISTS (?)", fence).
		Order("parquet_jobs.last_turn NULLS FIRST, parquet_jobs.tenant_id").Limit(limit).
		Pluck("parquet_jobs.tenant_id", &tenants).Error
	return tenants, err
}

// All writers serialize on the job. The purge must delete it to release
// the token. Never wait on an export already locked by that sweep.
func (c ParquetClaims) locked(pin *ParquetRun, fn func(*gorm.DB, ParquetJob, *ParquetRun, time.Time) error) error {
	ctx := c.DB.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	return c.DB.Transaction(func(tx *gorm.DB) error {
		var job ParquetJob
		lock := clause.Locking{Strength: "UPDATE"}
		res := tx.Clauses(lock).Where("tenant_id = ?", tenant).Find(&job)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrParquetLeaseLost
		}
		var export ParquetExport
		res = tx.Clauses(clause.Locking{Strength: "SHARE", Options: "NOWAIT"}).
			Where("tenant_id = ? AND token = ? AND generation = ? AND incarnation = ?",
				tenant, job.ExportID, job.Revision, job.Incarnation).Find(&export)
		if res.Error != nil {
			return res.Error
		}
		draining := export.Delivery == ParquetDraining && !export.Enabled
		if !draining && !(export.Enabled && export.Delivery == ParquetActive) {
			return ErrParquetLeaseLost
		}
		fresh, _ := rdb.ObserveFreshTenantIncarnation(ctx)
		epoch, err := usageTenantEpoch(tx.WithContext(fresh), tenant)
		if err != nil {
			return err
		}
		if !epoch.Equal(job.Incarnation) {
			return ErrParquetLeaseLost
		}
		var run ParquetRun
		if err := tx.Clauses(lock).Where("tenant_id = ? AND state <> 'PUBLISHED'", tenant).Find(&run).Error; err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if run.RunID != "" && !job.ownsRun(run) {
			return ErrParquetLeaseLost
		}
		if pin != nil && (pin.State != ParquetRunActive || pin.TenantId != tenant || pin.RunID != run.RunID || pin.ExportID != job.ExportID ||
			!pin.Incarnation.Equal(job.Incarnation) || pin.Revision != job.Revision || pin.DestinationID != job.DestinationID ||
			pin.LeaseOwner != run.LeaseOwner || pin.Epoch != run.Epoch || run.State != ParquetRunActive || !now.Before(run.LeaseUntil)) {
			return ErrParquetLeaseLost
		}
		if draining && pin == nil && run.RunID == "" {
			var pending ParquetMarker
			read := tx.Where("tenant_id = ? AND export_id = ? AND assigned IS NULL", tenant, job.ExportID).
				Limit(1).Find(&pending)
			if read.Error != nil {
				return read.Error
			}
			if read.RowsAffected == 0 {
				return closeParquetDrain(tx, job)
			}
			// Bring a future cycle forward once, before the first assignment.
			if job.NextCycle.After(now) {
				job.NextCycle = now.UTC()
				if err := tx.Model(&job).UpdateColumn("next_cycle", job.NextCycle).Error; err != nil {
					return err
				}
			}
		}
		// A blocked marker update must not outlive the authority that began it.
		epochBefore, until := run.Epoch, run.LeaseUntil
		if err := fn(tx, job, &run, now.UTC()); err != nil {
			return err
		}
		if pin == nil && run.Epoch == epochBefore { // no new lease
			return nil
		}
		if pin == nil {
			until = run.LeaseUntil
		}
		end, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if !end.Before(until) {
			return ErrParquetLeaseLost
		}
		return nil
	})
}

// Claim returns nil when busy, parked, early or empty. An expired run
// changes hands in place. Only Assign may extend its first page.
func (c ParquetClaims) Claim(owner string) (*ParquetRun, error) {
	if owner == "" {
		return nil, ErrParquetLeaseLost
	}
	var claimed *ParquetRun
	err := c.locked(nil, func(tx *gorm.DB, job ParquetJob, run *ParquetRun, now time.Time) error {
		now, free, err := parquetSlot(tx)
		if err != nil || !free {
			return err
		}
		if run.RunID != "" {
			if run.State != ParquetRunActive || now.Before(run.LeaseUntil) || (run.NextRetry != nil && now.Before(*run.NextRetry)) {
				return nil
			}
			run.Epoch++
			run.LeaseOwner, run.LeaseUntil, run.NextRetry = owner, now.Add(ParquetTurn), nil
			if err := tx.Model(run).Select("epoch", "lease_owner", "lease_until", "next_retry").Updates(run).Error; err != nil {
				return err
			}
		} else {
			if now.Before(job.NextCycle) {
				return nil
			}
			*run = ParquetRun{TenantId: job.TenantId, Incarnation: job.Incarnation, ExportID: job.ExportID, Revision: job.Revision,
				DestinationID: job.DestinationID, Cycle: job.NextCycle, State: ParquetRunActive,
				LeaseOwner: owner, Epoch: 1, LeaseUntil: now.Add(ParquetTurn), CreatedAt: now}
			if _, err := c.pageInto(tx, job, run, now); err != nil {
				return err
			}
		}
		if run.RunID != "" {
			claimed = run
		}
		return tx.Model(&job).UpdateColumn("last_turn", now).Error
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// Assign commits one more page. Finish assignment before reading any
// batches. A successor can repeat this until done after a lost response.
func (c ParquetClaims) Assign(pin ParquetRun) (done bool, err error) {
	err = c.locked(&pin, func(tx *gorm.DB, job ParquetJob, run *ParquetRun, now time.Time) error {
		done, err = c.pageInto(tx, job, run, now)
		return err
	})
	if err == nil && !done {
		err = c.Renew(pin)
	}
	return done && err == nil, err
}

func (c ParquetClaims) pageInto(tx *gorm.DB, job ParquetJob, run *ParquetRun, now time.Time) (bool, error) {
	capacity, page := 100_000, 5_000
	if c.capacity > 0 {
		capacity = min(capacity, c.capacity)
	}
	if c.page > 0 {
		page = min(page, c.page)
	}
	if run.RunID != "" {
		if job.NextCycle.After(run.Cycle) {
			return true, nil
		}
		var used int64
		if err := tx.Model(&ParquetRunMarker{}).Where("tenant_id = ? AND export_id = ? AND run_id = ?", job.TenantId, job.ExportID, run.RunID).Count(&used).Error; err != nil {
			return false, err
		}
		capacity -= int(used)
		if capacity <= 0 {
			return true, nil
		}
	}
	size := min(capacity, page)
	// Start at the first pending key on every page. One extra key
	// distinguishes a full final page from another page or part.
	var ids []int64
	pending := tx.Model(&ParquetMarker{}).Where("tenant_id = ? AND export_id = ? AND assigned IS NULL", job.TenantId, job.ExportID)
	read := pending.Session(&gorm.Session{}).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
	if err := read.Order("batch_id").Limit(size+1).Pluck("batch_id", &ids).Error; err != nil {
		return false, err
	}
	if len(ids) > 0 && run.RunID == "" {
		var last ParquetRun
		prev := tx.Where("tenant_id = ? AND export_id = ? AND cycle = ?", job.TenantId, job.ExportID, run.Cycle).
			Order("part DESC").Limit(1).Find(&last)
		if prev.Error != nil {
			return false, prev.Error
		}
		if prev.RowsAffected != 0 {
			run.Part = last.Part + 1
		}
		if err := tx.Create(run).Error; err != nil {
			return false, err
		}
	}
	if len(ids) > 0 {
		batch := ids[:min(len(ids), size)]
		links := make([]ParquetRunMarker, len(batch))
		for i, id := range batch {
			links[i] = ParquetRunMarker{TenantId: job.TenantId, ExportID: job.ExportID, BatchID: id, RunID: run.RunID}
		}
		if err := rdb.CreateChunked(tx, links).Error; err != nil {
			return false, err
		}
		err := rdb.ForEachKeyBatch(batch, func(keys []int64) error {
			res := ParquetBatchKeys(pending.Session(&gorm.Session{}), keys).UpdateColumn("assigned", true)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != int64(len(keys)) {
				return ErrParquetLeaseLost
			}
			return nil
		})
		if err != nil {
			return false, err
		}
	}
	if len(ids) <= size {
		// NextCycle > Cycle seals membership across retries, even if the
		// database clock moved back between pages.
		if run.Cycle.After(now) {
			now = run.Cycle
		}
		next, err := nextParquetCycle(job.Schedule, now)
		if err != nil {
			return false, err
		}
		if err := tx.Model(&job).UpdateColumn("next_cycle", next).Error; err != nil {
			return false, err
		}
	}
	return len(ids) <= size || size == capacity, nil
}

func nextParquetCycle(kind string, now time.Time) (time.Time, error) {
	cron := map[string]string{ParquetHourly: "0 * * * *", ParquetDaily: "0 0 * * *"}[kind]
	trigger, err := schedule.New(schedule.Spec{Kind: schedule.KindCron, Zone: "UTC", Cron: cron})
	if err != nil {
		return time.Time{}, err
	}
	cycles, err := trigger.Cycles(now.Add(time.Nanosecond), now.Add(25*time.Hour))
	if err != nil {
		return time.Time{}, err
	}
	if len(cycles) == 0 {
		return time.Time{}, errors.New("missing Parquet schedule boundary")
	}
	return cycles[0].At, nil
}

// Renew checks authority without extending the turn. Resume through Due and Claim.
func (c ParquetClaims) Renew(pin ParquetRun) error {
	return c.locked(&pin, func(*gorm.DB, ParquetJob, *ParquetRun, time.Time) error {
		return nil
	})
}

// Release ends a turn that made progress. The run is due again at once,
// behind every tenant whose last turn is older.
func (c ParquetClaims) Release(pin ParquetRun) error {
	return c.locked(&pin, func(tx *gorm.DB, _ ParquetJob, run *ParquetRun, now time.Time) error {
		return tx.Model(run).Updates(map[string]any{"next_retry": nil, "error_class": "",
			"lease_owner": "", "lease_until": now}).Error
	})
}

// Transition releases the lease. ACTIVE is a scheduled retry of this same run.
func (c ParquetClaims) Transition(pin ParquetRun, state string, retry *time.Time, class string) error {
	if (state != ParquetRunHold && state != ParquetRunActive) || (state == ParquetRunActive) != (retry != nil) ||
		(class != "CONFLICT" && class != "TRANSIENT") {
		return errors.New("invalid Parquet transition")
	}
	return c.locked(&pin, func(tx *gorm.DB, _ ParquetJob, run *ParquetRun, now time.Time) error {
		return tx.Model(run).Updates(map[string]any{"state": state, "next_retry": retry, "error_class": class,
			"lease_owner": "", "lease_until": now}).Error
	})
}
