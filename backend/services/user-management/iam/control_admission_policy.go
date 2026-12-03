// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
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
}

func (ControlAdmissionPolicyRevision) TableName() string {
	return "iam_control_admission_policy_revisions"
}

func newestControlAdmissionPolicy(tx *gorm.DB, tenant string) (ControlAdmissionPolicyRevision, error) {
	var row ControlAdmissionPolicyRevision
	err := tx.Where("tenant_id = ?", tenant).Order("revision DESC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ControlAdmissionPolicyRevision{TenantId: tenant, Requested: control.ModeInherit}, nil
	}
	return row, err
}

func (s *Store) ControlAdmissionPolicy(ctx context.Context, tenant string) (ControlAdmissionPolicyRevision, error) {
	current, err := s.TenantByToken(ctx, tenant)
	if err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	if current.PurgeState.Deleted() {
		return ControlAdmissionPolicyRevision{}, ErrTenantPurging
	}
	return newestControlAdmissionPolicy(s.sys(ctx), tenant)
}

func (s *Store) SetControlAdmissionPolicy(ctx context.Context, tenant string, requested control.Mode,
	expected int64, actor, reason string) (ControlAdmissionPolicyRevision, error) {
	if _, err := control.ResolveV112Mode(requested, control.ModeShadow); err != nil {
		return ControlAdmissionPolicyRevision{}, err
	}
	reason = strings.TrimSpace(reason)
	if actor == "" || len(actor) > 256 || reason == "" || len(reason) > 1024 {
		return ControlAdmissionPolicyRevision{}, errors.New("control admission policy requires an actor and a reason of at most 1024 bytes")
	}
	var next ControlAdmissionPolicyRevision
	err := s.sys(ctx).Transaction(func(tx *gorm.DB) error {
		var row Tenant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token = ?", tenant).First(&row).Error; err != nil {
			return err
		}
		if row.PurgeState.Deleted() {
			return ErrTenantPurging
		}
		current, err := newestControlAdmissionPolicy(tx, tenant)
		if err != nil {
			return err
		}
		if current.Revision != expected || current.Revision == math.MaxInt64 {
			return ErrControlAdmissionPolicyRevision
		}
		next = ControlAdmissionPolicyRevision{TenantId: tenant, Revision: current.Revision + 1,
			Requested: requested, Actor: actor, Reason: reason}
		return tx.Create(&next).Error
	})
	return next, err
}
