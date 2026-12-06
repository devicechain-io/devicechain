// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"
)

// errShareThrottled is a request over a link's or a tenant's budget.
var errShareThrottled = errors.New("share link request limit exceeded")

// Budgets after a link has been opened, per minute, shared by every replica. A link's holder
// can spread requests over replicas; these are what hold them to one budget.
const (
	shareLinkBudget   = 300
	shareTenantBudget = 1200
)

// shareBudgetCharge charges one fixed-window bucket atomically, and returns a row only when the
// charge was admitted: a first charge inserts, a charge in a newer window starts the spend
// over, and a charge that fits the current window adds to it. A charge that does not fit
// matches the conflict's WHERE false, updates nothing and returns nothing. An older window (a
// replica whose clock is behind) never resets a newer one; its charge is weighed in the newer.
// One statement, so concurrent replicas serialize on the row.
const shareBudgetCharge = `INSERT INTO dashboard_share_budgets (bucket, window_minute, spent, admitted, throttled)
VALUES (?, ?, ?, 1, 0)
ON CONFLICT (bucket) DO UPDATE SET
	window_minute = CASE WHEN excluded.window_minute > dashboard_share_budgets.window_minute
		THEN excluded.window_minute ELSE dashboard_share_budgets.window_minute END,
	spent = CASE WHEN excluded.window_minute > dashboard_share_budgets.window_minute
		THEN excluded.spent ELSE dashboard_share_budgets.spent + excluded.spent END,
	admitted = dashboard_share_budgets.admitted + 1
WHERE excluded.window_minute > dashboard_share_budgets.window_minute
	OR dashboard_share_budgets.spent + excluded.spent <= ?
RETURNING spent`

// shareBudgetRefused counts a refused charge on its bucket.
const shareBudgetRefused = `UPDATE dashboard_share_budgets SET throttled = throttled + 1 WHERE bucket = ?`

// chargeShareBudget charges cost to bucket in now's minute against limit.
//
// dashboard_share_budgets has no tenant column (see DashboardShareBudget), so these statements
// read and write no tenant's rows.
func (api *Api) chargeShareBudget(ctx context.Context, bucket string, cost, limit int, now time.Time) error {
	if cost < 1 || cost > limit {
		return errShareThrottled
	}
	var admitted []struct{ Spent int }
	if err := api.RDB.DB(ctx).Raw(shareBudgetCharge, bucket, now.Unix()/60, cost, limit).Scan(&admitted).Error; err != nil {
		return err
	}
	if len(admitted) == 1 {
		return nil
	}
	_ = api.RDB.DB(ctx).Exec(shareBudgetRefused, bucket).Error
	return errShareThrottled
}
