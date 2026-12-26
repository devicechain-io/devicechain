// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

// RecoverAllReplacements runs RecoverReplacements for every tenant with an owner request still
// unacknowledged. One tenant's failure does not stop the others. A build without the boundary
// recovers nothing: its first successful pass says so if a qualified replacement exists.
func (api *Api) RecoverAllReplacements(ctx context.Context) error {
	if api.Replacement == nil {
		return api.reportUnwiredReplacements(ctx)
	}
	var tenants []string
	if err := api.RDB.DB(core.WithSystemContext(ctx)).Model(&UnitReplacement{}).
		Where("commands_closed IS NULL OR updates_closed IS NULL OR (generation IS NOT NULL AND (commands_released IS NULL OR updates_released IS NULL))").
		Distinct("tenant_id").Order("tenant_id").Pluck("tenant_id", &tenants).Error; err != nil {
		return err
	}
	var failures error
	for _, tenant := range tenants {
		failures = errors.Join(failures, api.RecoverReplacements(core.WithTenant(ctx, tenant)))
	}
	return failures
}

func (api *Api) reportUnwiredReplacements(ctx context.Context) error {
	if api.unwiredReported.Load() {
		return nil
	}
	var qualified int64
	if err := api.RDB.DB(core.WithSystemContext(ctx)).Model(&UnitReplacement{}).
		Where("generation IS NOT NULL").Limit(1).Count(&qualified).Error; err != nil {
		return fmt.Errorf("checking for qualified device replacements: %w", err)
	}
	api.unwiredReported.Store(true)
	if qualified != 0 {
		log.Error().Msg("A device replacement has been qualified in this database, and this build cannot honour it: run a build with device replacement enabled.")
	}
	return nil
}
