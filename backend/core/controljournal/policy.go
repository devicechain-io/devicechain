// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const policyRefreshInterval = 30 * time.Second

type PolicySource func(context.Context, string) (Policy, error)

func PolicySourceFromPeers(peers *svcclient.Peers) PolicySource {
	seam, err := peers.UserManagement(auth.TenantRead)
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
			}
		}
		const query = `query { tenantControlAdmissionPolicy { tenant requestedMode effectiveMode activationRevision } }`
		if queryErr := seam.Client.Query(ctx, seam.URL, tenant, query, nil, &out); queryErr != nil {
			return Policy{}, queryErr
		}
		answer := out.TenantControlAdmissionPolicy
		if answer == nil || answer.Tenant != tenant {
			return Policy{}, control.ErrInvalidPolicyMode
		}
		revision, parseErr := strconv.ParseInt(answer.ActivationRevision, 10, 64)
		if parseErr != nil || revision < 0 {
			return Policy{}, control.ErrInvalidPolicyMode
		}
		return Policy{TenantId: tenant, Requested: answer.RequestedMode, Effective: answer.EffectiveMode, Revision: revision}, nil
	}
}

// refreshPolicy is called by the evidence worker only. A replica may race to
// refresh a tenant's projection, but a stale answer cannot lower its revision.
func (j *Journal) refreshPolicy(ctx context.Context, tenant string) error {
	if j.source == nil {
		return nil
	}
	refreshCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	db := j.db.DB(refreshCtx)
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
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"requested", "effective", "revision", "synced_at"}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "control_admission_policies.revision <= excluded.revision"}}},
	}).Create(&next).Error
}
