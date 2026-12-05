// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/sharelink"
)

var errShareThrottled = errors.New("share link request limit exceeded")

// A single atomic upsert serializes the bucket across replicas. The DB clock
// picks the window, and an older window can never reset a newer one.
func (api *Api) chargeShareBudget(ctx context.Context, bucket string, cost, limit int) error {
	db := api.RDB.DB(ctx)
	if cost < 1 || cost > limit {
		return errShareThrottled
	}
	clock := "CAST(floor(extract(epoch FROM statement_timestamp()) / 60) AS bigint)"
	if db.Dialector.Name() == "sqlite" {
		clock = "unixepoch() / 60"
	}
	var rows []struct {
		Allowed bool
	}
	err := db.Raw(`
		INSERT INTO dashboard_share_budgets (bucket, window_minute, spent, admitted, throttled, allowed)
		VALUES (?, `+clock+`, ?, 1, 0, true)
		ON CONFLICT (bucket) DO UPDATE SET
			window_minute = CASE WHEN excluded.window_minute > dashboard_share_budgets.window_minute
				THEN excluded.window_minute ELSE dashboard_share_budgets.window_minute END,
			spent = CASE
				WHEN excluded.window_minute > dashboard_share_budgets.window_minute THEN excluded.spent
				WHEN dashboard_share_budgets.spent <= ? - excluded.spent
					THEN dashboard_share_budgets.spent + excluded.spent
				ELSE dashboard_share_budgets.spent END,
			admitted = dashboard_share_budgets.admitted + CASE
				WHEN excluded.window_minute > dashboard_share_budgets.window_minute
					OR dashboard_share_budgets.spent <= ? - excluded.spent THEN 1 ELSE 0 END,
			throttled = dashboard_share_budgets.throttled + CASE
				WHEN excluded.window_minute <= dashboard_share_budgets.window_minute
					AND dashboard_share_budgets.spent > ? - excluded.spent THEN 1 ELSE 0 END,
			allowed = excluded.window_minute > dashboard_share_budgets.window_minute
				OR dashboard_share_budgets.spent <= ? - excluded.spent
		RETURNING allowed
	`, bucket, cost, limit, limit, limit, limit).Scan(&rows).Error
	if err != nil {
		return err
	}
	if len(rows) != 1 || !rows[0].Allowed {
		return errShareThrottled
	}
	return nil
}

// ShareBudgetSweep prunes inactive counters. A concurrent request that has
// refreshed the window is protected by the delete's window predicate.
func (api *Api) ShareBudgetSweep(ctx context.Context) error {
	if api.ShareLinkPolicy == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sharelink.PeerTimeout)
	defer cancel()
	return api.RDB.DB(ctx).Exec("DELETE FROM dashboard_share_budgets WHERE window_minute < ?",
		time.Now().Add(-7*24*time.Hour).Unix()/60).Error
}
