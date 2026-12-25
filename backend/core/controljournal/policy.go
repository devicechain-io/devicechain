// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const policyRefreshInterval = 30 * time.Second

const (
	revisionDecision = "DECISION"
	revisionFlush    = "FLUSH"
)

// capturePolicy records the revision consulted at the boundary, including
// revision zero for verified inheritance. A later projection is observational.
func (row *Row) capturePolicy(active control.Activation) {
	row.PolicyRevision, row.PolicyRevisionSource = 0, ""
	if !active.Verified || active.Tenant == "" || active.Tenant != row.TenantId {
		return
	}
	switch active.Mode {
	case control.ModeShadow:
		if active.Revision < 0 || active.Epoch != 0 {
			return
		}
	case control.ModeEnforce:
		if active.Revision <= 0 || active.Epoch <= 0 {
			return
		}
	default:
		return
	}
	row.PolicyRevision, row.PolicyRevisionSource = active.Revision, revisionDecision
}

type PolicySource func(context.Context, string) (Policy, error)

type policyCapture struct {
	tenant      string
	placement   rdb.EvidencePlacement
	incarnation rdb.TenantIncarnation
}

// PolicySourceFromSeam reads a tenant's control admission policy from user-management
// through seam. The caller mints the seam (peers.UserManagement(auth.TenantRead)) in its
// own service so the service-token ceiling guard attributes the mint to that service; a
// mint error is returned by every read.
func PolicySourceFromSeam(seam svcclient.Seam, err error) PolicySource {
	return func(ctx context.Context, tenant string) (Policy, error) {
		if err != nil {
			return Policy{}, err
		}
		var out struct {
			TenantControlAdmissionPolicy *struct {
				Tenant             string
				RequestedMode      control.Mode
				EffectiveMode      control.Mode
				ActivationRevision string
				EffectiveRevision  string
			}
		}
		const query = `query { tenantControlAdmissionPolicy { tenant requestedMode effectiveMode activationRevision effectiveRevision } }`
		if queryErr := seam.Client.Query(ctx, seam.URL, tenant, query, nil, &out); queryErr != nil {
			return Policy{}, queryErr
		}
		answer := out.TenantControlAdmissionPolicy
		if answer == nil || answer.Tenant != tenant {
			return Policy{}, control.ErrInvalidPolicyMode
		}
		revisionText := answer.EffectiveRevision
		if revisionText == "" {
			revisionText = answer.ActivationRevision
		}
		revision, parseErr := strconv.ParseInt(revisionText, 10, 64)
		if parseErr != nil || revision < 0 {
			return Policy{}, control.ErrInvalidPolicyMode
		}
		return Policy{TenantId: tenant, Requested: answer.RequestedMode, Effective: answer.EffectiveMode, Revision: revision}, nil
	}
}

// refreshPolicy is called by the evidence worker only. A replica may race to
// refresh a tenant's projection, but a stale answer cannot lower its revision.
func (j *Journal) refreshPolicy(ctx context.Context, tenant string) error {
	return j.refreshPolicyFor(ctx, Row{TenantId: tenant})
}

func (j *Journal) schedulePolicy(ctx context.Context, row Row) {
	if j.source == nil || row.CapturedAt.IsZero() {
		return
	}
	now := time.Now()
	key := policyCapture{row.TenantId, row.Placement, row.Incarnation}
	j.policyMu.Lock()
	defer j.policyMu.Unlock()
	if now.Before(j.policyNext[key]) {
		return
	}
	if len(j.policyNext) >= queueSize {
		for tenant, next := range j.policyNext {
			if !now.Before(next) {
				delete(j.policyNext, tenant)
			}
		}
		if len(j.policyNext) >= queueSize {
			return
		}
	}
	select {
	case j.policySlots <- struct{}{}:
	default:
		return
	}
	j.policyNext[key] = now.Add(policyRefreshInterval)
	j.policyWG.Add(1)
	go func() {
		defer j.policyWG.Done()
		defer func() { <-j.policySlots }()
		if err := j.refreshPolicyFor(ctx, row); err != nil {
			j.metrics.modeError(row.Stage)
		}
	}()
}

// refreshIdlePolicy renews the copy for a readiness read. Journal traffic renews it
// otherwise, and a tenant being activated can have none left. A failure leaves the
// old stamp, which readiness reports as stale. Only an owner replaces an ENFORCE copy.
func (j *Journal) refreshIdlePolicy(ctx context.Context, db *gorm.DB, tenant string) {
	if j.source == nil {
		return
	}
	// Leave the evidence read most of its budget.
	ctx, cancel := context.WithTimeout(ctx, readinessBudget/2)
	defer cancel()
	var enforcing int64
	if err := db.WithContext(ctx).Model(&Policy{}).Where("tenant_id = ? AND effective = ?", tenant, control.ModeEnforce).
		Count(&enforcing).Error; err != nil || enforcing != 0 {
		return
	}
	if err := j.refreshPolicyFor(ctx, Row{TenantId: tenant, CapturedAt: time.Now()}); err != nil {
		log.Debug().Err(err).Str("tenant", tenant).Msg("Could not refresh the control policy copy for a readiness read.")
	}
}

func (j *Journal) refreshPolicyFor(ctx context.Context, row Row) error {
	if j.source == nil {
		return nil
	}
	refreshCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	tenant := row.TenantId
	db := j.EvidenceDB(refreshCtx, row.Placement)
	if db == nil {
		return ErrStoreUnavailable
	}
	var current Policy
	err := db.Where("tenant_id = ?", tenant).Take(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if age := time.Since(current.SyncedAt); age >= 0 && age < policyRefreshInterval {
		return nil
	}
	next, err := j.source(refreshCtx, tenant)
	if err != nil {
		return err
	}
	if next.TenantId != tenant || next.Requested == "" || next.Revision < 0 {
		return control.ErrInvalidPolicyMode
	}
	if _, err := control.ResolveV112Mode(next.Requested, next.Effective); err != nil {
		return err
	}
	next.SyncedAt = time.Now().UTC()
	db = j.EvidenceDB(refreshCtx, row.Placement)
	if db == nil {
		return ErrStoreUnavailable
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Serialize with the owner's PREPARE through RELEASE/ABORT. A
		// delayed SHADOW observation of UM's COMMIT must never advance the
		// projection ahead of the owner's ACK. Read after the lock wait.
		if tx.Dialector.Name() == "postgres" {
			if j.live == nil || j.live.Microservice == nil {
				return ErrStoreUnavailable
			}
			var lock *gorm.DB
			switch j.live.Microservice.FunctionalArea {
			case DeviceManagement:
				lock = tx.Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended('dm:control:' || ?, 0))", tenant)
			case CommandDelivery:
				lock = tx.Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended(?, 20270405000106))", tenant)
			default:
				return ErrStoreUnavailable
			}
			if lock.Error != nil {
				return lock.Error
			}
		}
		var staged int64
		if err := tx.Model(&ActivationStage{}).Where("tenant_id = ?", tenant).Count(&staged).Error; err != nil {
			return err
		}
		if !row.CapturedAt.IsZero() {
			if time.Since(row.CapturedAt) >= receiptLifetime {
				return nil
			}
			latest, err := captureFence(tx, tenant)
			if err != nil || !captureSurvives(latest, row.CapturedAt, row.Incarnation) {
				return err
			}
		}
		if staged != 0 {
			// The stage fences the copy's content. Confirming the same revision changes
			// none of it, and activation needs it recent until COMMIT.
			return tx.Model(&Policy{}).Where("tenant_id = ? AND requested = ? AND effective = ? AND revision = ?",
				tenant, next.Requested, next.Effective, next.Revision).Update("synced_at", next.SyncedAt).Error
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"requested", "effective", "revision", "synced_at"}),
			Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "control_admission_policies.revision <= excluded.revision"}}},
		}).Create(&next).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}
