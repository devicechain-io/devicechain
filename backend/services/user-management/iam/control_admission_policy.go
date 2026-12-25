// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrControlAdmissionPolicyRevision = errors.New("control admission policy revision has changed")

// ControlAdmissionPolicyRevision is the requested policy and the audit record
// of the operator's change. Revisions are appended under the tenant row lock.
type ControlAdmissionPolicyRevision struct {
	TenantId  string `gorm:"primaryKey;size:128"`
	Revision  int64  `gorm:"primaryKey;autoIncrement:false"`
	Requested control.Mode
	Actor     string
	Reason    string
	CreatedAt time.Time
	// InstanceRevision is read with a tenant policy and projects the two revision streams
	// into one increasing revision in each owning store.
	InstanceRevision  int64        `gorm:"-"`
	InstanceRequested control.Mode `gorm:"-"`
}

func (ControlAdmissionPolicyRevision) TableName() string {
	return "iam_control_admission_policy_revisions"
}

func newestControlAdmissionPolicy(tx *gorm.DB, tenant string) (ControlAdmissionPolicyRevision, error) {
	var row ControlAdmissionPolicyRevision
	err := tx.Where("tenant_id = ?", tenant).Order("revision DESC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if tenant == "" {
			return ControlAdmissionPolicyRevision{Requested: control.ModeShadow}, nil
		}
		return ControlAdmissionPolicyRevision{TenantId: tenant, Requested: control.ModeInherit}, nil
	}
	return row, err
}

// InstanceControlAdmissionPolicy reads the instance default. The empty tenant key
// is reserved for instance-level audit entries and survives any tenant purge.
func (s *Store) InstanceControlAdmissionPolicy(ctx context.Context) (ControlAdmissionPolicyRevision, error) {
	return readInstanceControlAdmissionPolicy(s.sys(ctx))
}

func readInstanceControlAdmissionPolicy(db *gorm.DB) (ControlAdmissionPolicyRevision, error) {
	policy, err := newestControlAdmissionPolicy(db, "")
	if err == nil && policy.Requested != control.ModeShadow {
		return ControlAdmissionPolicyRevision{}, fmt.Errorf("%w: instance requested mode %q", control.ErrInvalidPolicyMode, policy.Requested)
	}
	return policy, err
}

func (s *Store) ControlAdmissionPolicy(ctx context.Context, tenant string) (ControlAdmissionPolicyRevision, error) {
	current, err := s.TenantByToken(ctx, tenant)
	if err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	if current.PurgeState.Deleted() {
		return ControlAdmissionPolicyRevision{}, ErrTenantPurging
	}
	policy, err := newestControlAdmissionPolicy(s.sys(ctx), tenant)
	if err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	instance, err := s.InstanceControlAdmissionPolicy(ctx)
	policy.InstanceRevision = instance.Revision
	policy.InstanceRequested = instance.Requested
	return policy, err
}

// Both setters request a fresh statement snapshot after lock waits, even
// if the session default is stricter. This avoids retrying a stale snapshot.
func (s *Store) SetControlAdmissionPolicy(ctx context.Context, tenant string, requested control.Mode,
	expected int64, actor, reason string) (ControlAdmissionPolicyRevision, error) {
	if _, err := control.ResolveV112Mode(requested, control.ModeShadow); err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	var next ControlAdmissionPolicyRevision
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := lockControlTenant(tx, tenant); err != nil {
			return err
		}
		current, err := newestControlAdmissionPolicy(tx, tenant)
		if err != nil {
			return err
		}
		instance, err := readInstanceControlAdmissionPolicy(tx)
		if err != nil {
			return err
		}
		if current.Requested == control.ModeEnforce {
			return errActivationFenced
		}
		if err := policyUnfenced(tx, tenant); err != nil {
			return err
		}
		current.InstanceRevision = instance.Revision
		current.InstanceRequested = instance.Requested
		next, err = appendControlAdmissionPolicy(tx, current, requested, expected, actor, reason)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return next, err
}

func (s *Store) SetInstanceControlAdmissionPolicy(ctx context.Context, requested control.Mode,
	expected int64, actor, reason string) (ControlAdmissionPolicyRevision, error) {
	if requested != control.ModeShadow {
		return ControlAdmissionPolicyRevision{}, control.ErrInvalidPolicyMode
	}
	var next ControlAdmissionPolicyRevision
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		// Wait for in-flight admissions before testing for pending epochs.
		if err := lockControlPolicies(tx); err != nil {
			return err
		}
		current, err := readInstanceControlAdmissionPolicy(tx)
		if err != nil {
			return err
		}
		if err := policyUnfenced(tx, ""); err != nil {
			return err
		}
		next, err = appendControlAdmissionPolicy(tx, current, requested, expected, actor, reason)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return next, err
}

// An instance revision changes every effective stamp. Freeze it while
// any tenant has an open request or a latest ENFORCE policy.
func policyUnfenced(tx *gorm.DB, tenant string) error {
	var count int64
	q := tx.Model(&journalRequest{}).Where("finished_at IS NULL")
	if tenant != "" {
		q = q.Where("tenant_id = ?", tenant)
	}
	if err := q.Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return errActivationFenced
	}
	if tenant == "" {
		latest := tx.Model(&ControlAdmissionPolicyRevision{}).Select("tenant_id, MAX(revision)").Group("tenant_id")
		if err := tx.Model(&ControlAdmissionPolicyRevision{}).Where("requested = ? AND (tenant_id, revision) IN (?)", control.ModeEnforce, latest).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errActivationFenced
		}
	}
	return nil
}

// lockControlPolicies takes the policy table before a transaction reads the revisions it will
// append to. The instance default may have no row yet and v1.18 appends to it without any other
// lock, so only a table lock can wait that insert out.
//
// SHARE ROW EXCLUSIVE, not SHARE: it conflicts with itself. Two holders of SHARE each wait for
// the other when they come to insert. A tenant row, when needed, is locked before this.
func lockControlPolicies(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("LOCK TABLE iam_control_admission_policy_revisions IN SHARE ROW EXCLUSIVE MODE").Error
}

// holdControlPolicies also waits out every insert, but its holders do not exclude each other.
// Only a transaction that never inserts a revision may use it. A renewal of every released
// tenant would otherwise sign one tenant at a time across all replicas.
func holdControlPolicies(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	return tx.Exec("LOCK TABLE iam_control_admission_policy_revisions IN SHARE MODE").Error
}

func lockControlTenant(tx *gorm.DB, tenant string) (uint, error) {
	var row Tenant
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", tenant).First(&row).Error; err != nil {
		return 0, err
	}
	if row.PurgeState.Deleted() {
		return 0, ErrTenantPurging
	}
	return row.ID, nil
}

func controlAuditReason(actor, reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if actor == "" || len(actor) > 256 || reason == "" || len(reason) > 1024 {
		return "", errors.New("control admission policy requires an actor and a reason of at most 1024 bytes")
	}
	return reason, nil
}

func appendControlAdmissionPolicy(db *gorm.DB, current ControlAdmissionPolicyRevision, requested control.Mode,
	expected int64, actor, reason string) (ControlAdmissionPolicyRevision, error) {
	reason, err := controlAuditReason(actor, reason)
	if err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	if current.Revision != expected || current.Revision == math.MaxInt64 {
		return ControlAdmissionPolicyRevision{}, ErrControlAdmissionPolicyRevision
	}
	next := ControlAdmissionPolicyRevision{TenantId: current.TenantId, Revision: current.Revision + 1,
		Requested: requested, Actor: actor, Reason: reason,
		InstanceRevision: current.InstanceRevision, InstanceRequested: current.InstanceRequested}
	// Concurrent instance writers with the same expected revision contend on this
	// primary key, including when neither has an existing row to lock.
	out := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&next)
	if out.Error != nil {
		return ControlAdmissionPolicyRevision{}, out.Error
	}
	if out.RowsAffected == 0 {
		return ControlAdmissionPolicyRevision{}, ErrControlAdmissionPolicyRevision
	}
	return next, nil
}
