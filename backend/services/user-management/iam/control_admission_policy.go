// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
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
		current.InstanceRevision = instance.Revision
		current.InstanceRequested = instance.Requested
		next, err = appendControlAdmissionPolicy(tx, current, requested, expected, actor, reason)
		return err
	})
	return next, err
}

func (s *Store) SetInstanceControlAdmissionPolicy(ctx context.Context, requested control.Mode,
	expected int64, actor, reason string) (ControlAdmissionPolicyRevision, error) {
	if requested != control.ModeShadow {
		return ControlAdmissionPolicyRevision{}, control.ErrInvalidPolicyMode
	}
	current, err := s.InstanceControlAdmissionPolicy(ctx)
	if err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	return appendControlAdmissionPolicy(s.sys(ctx), current, requested, expected, actor, reason)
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
