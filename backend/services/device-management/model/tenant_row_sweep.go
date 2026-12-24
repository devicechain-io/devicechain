// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const tenantSweepPageSize = 100

// sweepTenantRows discovers tenants, then reads and commits one page at a time
// inside each tenant. Each update must recheck eligibility and own its commit.
func (api *Api) sweepTenantRows(ctx context.Context, model rdb.Sortable, filter func(*gorm.DB) *gorm.DB,
	update func(context.Context, string, []uint) (int64, error),
) (int64, error) {
	tenants, err := api.RDB.TenantsWithMatching(ctx, model, filter)
	if err != nil {
		return 0, err
	}
	// Internal callers may supply a system context. Drop its bypass for every page.
	ctx = core.WithoutSystemContext(ctx)
	var committed int64
	_, err = core.ForEachTenant(ctx, tenants, func(tctx context.Context, tenant string) error {
		page := rdb.KeysetPage{PageSize: tenantSweepPageSize}
		for {
			// IDs are immutable. Walking down from the first page also keeps
			// concurrent inserts with newer IDs from extending this visit.
			rows, pagination, next, err := rdb.FindKeysetPage(tctx, api.RDB, model,
				func(db *gorm.DB) *gorm.DB { return filter(db).Select("id").Order("id DESC") }, page,
				func(row struct{ ID uint }) uint { return row.ID },
				func(db *gorm.DB, id uint) *gorm.DB { return db.Where("id < ?", id) },
			)
			if err != nil {
				return fmt.Errorf("read tenant %q: %w", tenant, err)
			}
			if len(rows) == 0 {
				return nil
			}
			ids := make([]uint, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			n, err := update(tctx, tenant, ids)
			if err != nil {
				return fmt.Errorf("update tenant %q: %w", tenant, err)
			}
			committed += n
			if !*pagination.HasMore {
				return nil
			}
			page.After = *next
		}
	})
	return committed, err
}
