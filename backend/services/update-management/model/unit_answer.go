// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
)

// replacementOwner is the update store's owner gate. A unit whose work cannot be closed refuses the
// close, so no receipt is given for it.
func (api *Api) replacementOwner() unitswap.Owner {
	return unitswap.Owner{Store: api.RDB, CloseWork: func(tx *gorm.DB, b unitswap.Binding) error {
		result, err := api.CloseUnit(tx, b.DeviceID, b.Expected)
		if err == nil && result == UnitStillPending {
			return unitswap.ErrBlocked
		}
		return err
	}}
}

// CloseReplacedUnit is the close step of device-management's replacement exchange. The gate closes
// and commits first; only then, in a later statement, are the device's open publish tickets read, and
// while there is one no receipt is given. A publication that takes its ticket after that read is
// refused by the gate it checks next. A replayed close reads them again.
func (api *Api) CloseReplacedUnit(ctx context.Context, b unitswap.Binding) (unitswap.Receipt, error) {
	// Without tickets, finding none would prove nothing.
	if !api.issuers().enabled {
		return unitswap.Receipt{}, unitswap.ErrUnavailable
	}
	receipt, err := api.replacementOwner().Close(ctx, b)
	if err != nil {
		return unitswap.Receipt{}, err
	}
	var open int64
	if err := api.RDB.DB(ctx).Model(&issuerWork{}).Where("work_id LIKE ? OR work_id LIKE ?",
		unitWorkPrefix(b.DeviceID)+"%", unitWorkPrefix(0)+"%").Count(&open).Error; err != nil {
		return unitswap.Receipt{}, err
	}
	if open != 0 {
		return unitswap.Receipt{}, fmt.Errorf("%w: %d publications to the device are not settled", unitswap.ErrBlocked, open)
	}
	return receipt, nil
}

// ReleaseReplacedUnit admits the incoming unit after the swap has committed.
func (api *Api) ReleaseReplacedUnit(ctx context.Context, b unitswap.Binding) (unitswap.Receipt, error) {
	return api.replacementOwner().Release(ctx, b, b.Next)
}

// unitWorkPrefix names the device in a publish ticket's ID. Zero is a publication whose assignment
// records no device, which counts against every replacement in the tenant.
func unitWorkPrefix(device uint) string { return fmt.Sprintf("unit:%d:", device) }

// EnableIssuerForTest issues tickets while enforcement is compiled off.
func (api *Api) EnableIssuerForTest() { api.issuerEnabledForTest = true }

// admitResolvedUnit asks the local gate for a resolved unit. A peer's service token names no tenant of its
// own, the request does, so the gate is given that tenant.
func admitResolvedUnit(tx *gorm.DB, unit unitswap.ResolvedUnit) error {
	ctx := tx.Statement.Context
	if claims, ok := auth.ClaimsFromContext(ctx); ok && claims.TokenType == auth.TokenTypeService && claims.Tenant == "" {
		bound := *claims
		bound.Tenant, _ = core.TenantFromContext(ctx)
		tx = tx.WithContext(auth.WithClaims(ctx, &bound))
	}
	return unitswap.AdmitResolved(tx, unit)
}
