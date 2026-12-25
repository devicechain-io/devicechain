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
// and commits first, which is all the receipt states. Only then, in a later statement, are the
// device's open publish tickets read. A publication that takes its ticket after that read is refused
// by the gate it checks next. A replayed close reads them again.
func (api *Api) CloseReplacedUnit(ctx context.Context, b unitswap.Binding) (unitswap.Receipt, []OpenPublication, error) {
	// Without tickets, finding none would prove nothing.
	if !api.issuers().enabled {
		return unitswap.Receipt{}, nil, unitswap.ErrUnavailable
	}
	receipt, err := api.replacementOwner().Close(ctx, b)
	if err != nil {
		return unitswap.Receipt{}, nil, err
	}
	open, err := api.openPublications(ctx, b.DeviceID)
	return receipt, open, err
}

// OpenPublication is a publish ticket whose end is not proven. Ended means that the process which
// took it has stopped: it retired itself, or a later process of the same pod did.
type OpenPublication struct {
	Ticket, PodUID string
	Ended          bool
}

func (api *Api) openPublications(ctx context.Context, device uint) ([]OpenPublication, error) {
	var work []issuerWork
	if err := api.RDB.DB(ctx).Where("work_id LIKE ? OR work_id LIKE ?",
		unitWorkPrefix(device)+"%", unitWorkPrefix(0)+"%").Order("work_id").Find(&work).Error; err != nil {
		return nil, err
	}
	open := make([]OpenPublication, len(work))
	for i, w := range work {
		var boot issuerRegistration
		if err := api.RDB.DB(ctx).Where("boot_id = ?", w.BootID).Take(&boot).Error; err != nil {
			return nil, fmt.Errorf("the process of publication %s: %w", w.WorkID, err)
		}
		open[i] = OpenPublication{w.WorkID, boot.Issuer.PodUID, boot.Retired}
	}
	return open, nil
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
