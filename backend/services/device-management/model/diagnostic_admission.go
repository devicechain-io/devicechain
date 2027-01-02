// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// DiagnosticIdentity pins server identities across body IO. Never populate
// it from the device's declaration.
type DiagnosticIdentity struct {
	TenantId       string
	TenantEpoch    time.Time
	DeviceID       uint
	UnitGeneration uint
	CredentialID   uint
}

// AdmitCrash runs the SQL effect under the admission locks. Pass nil only for
// the initial offer. Present the bearer again at PUT and at publication and
// compare with the identity saved by the server. Keep body and store IO outside.
func (api *Api) AdmitCrash(ctx context.Context, tenant, token, bearer string, expected *DiagnosticIdentity,
	accept func(*gorm.DB, DiagnosticIdentity) error) error {
	if accept == nil {
		return auth.ErrForbidden
	}
	return api.admitCrash(ctx, tenant, token, bearer, expected, func(tx *gorm.DB, id DiagnosticIdentity, _ *DiagnosticQuota, _ time.Time) error {
		return accept(tx, id)
	})
}

func (api *Api) admitCrash(ctx context.Context, tenant, token, bearer string, expected *DiagnosticIdentity,
	accept func(*gorm.DB, DiagnosticIdentity, *DiagnosticQuota, time.Time) error) error {
	owner, ok := core.TenantFromContext(ctx)
	if !api.DiagnosticsPreview.CrashFiles || !ok || owner != tenant || tenant == "" || core.IsSystemContext(ctx) ||
		token == "" || bearer == "" {
		return auth.ErrForbidden
	}
	db := api.RDB.DB(ctx)
	epoch, err := diagnosticEpoch(ctx, db)
	if err != nil {
		return err
	}
	cred, device, err := api.authenticateCredential(ctx, &PresentedCredential{
		CredentialType: string(CredentialAccessToken), CredentialId: bearer,
	}, time.Now())
	if err != nil {
		if IsCredentialRefusal(err) {
			return auth.ErrForbidden
		}
		return err
	}
	if device == nil || cred == nil || device.ID == 0 || cred.ID == 0 || device.Token != token || device.TenantId != tenant {
		return auth.ErrForbidden
	}
	return diagnosticTx(db, epoch, device.ID, func(tx *gorm.DB, q *DiagnosticQuota, _ time.Time) error {
		// diagnosticTx holds the device SHARE lock. Pin the credential
		// next and refuse a move, edit or withdrawal since authentication.
		var d Device
		if err := tx.First(&d, device.ID).Error; err != nil {
			return err
		}
		if d.IsDisabled() || d.Token != token || d.TenantId != tenant {
			return auth.ErrForbidden
		}
		c, err := rdb.LockPinned[DeviceCredential](tx, cred.ID, "SHARE")
		if err != nil {
			return err
		}
		if !c.Enabled || c.DeviceId != d.ID || c.CredentialId != cred.CredentialId || c.CredentialType != cred.CredentialType {
			return auth.ErrForbidden
		}
		d.ConnectCredentialID = c.ID
		generation, err := resolveConnectUnit(tx, &d)
		if err != nil {
			return err
		}
		if !d.ConnectUnit.Bound {
			return auth.ErrForbidden
		}
		if err := admitLockedUnit(tx, d.ID, generation); err != nil {
			return err
		}
		id := DiagnosticIdentity{tenant, epoch, d.ID, generation, c.ID}
		if expected != nil && (expected.TenantId != tenant || !expected.TenantEpoch.Equal(epoch) ||
			expected.DeviceID != d.ID || expected.UnitGeneration != generation || expected.CredentialID != c.ID) {
			return auth.ErrForbidden
		}
		for _, scope := range []DiagnosticConsent{
			{TenantEpoch: epoch},
			{TenantEpoch: epoch, DeviceID: d.ID, UnitGeneration: generation},
		} {
			allowed, err := scope.allowed(tx)
			if err != nil {
				return err
			}
			if !allowed {
				return auth.ErrForbidden
			}
		}
		now, err := rdb.WallNow(tx, tx.NowFunc)
		if err != nil {
			return err
		}
		if err := checkExpiry(c, now); err != nil {
			return err
		}
		return accept(tx, id, q, now.UTC())
	})
}
