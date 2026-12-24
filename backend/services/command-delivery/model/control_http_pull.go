// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type pullSelectionKey struct{}

type pullSelection struct {
	key        dispatchTenantEpoch
	generation int64
}

// Each page holds the shared fence through selection. Release it before
// invoking any callback (the draft reservation path can make an RPC).
// Each direct claim reselects under its own lock in applyDispatch.
func (api *Api) selectPullPage(q *gorm.DB, rows *[]*Command, pin *pullSelection) error {
	return q.Transaction(func(page *gorm.DB) error {
		tx := page.Session(&gorm.Session{NewDB: true})
		var generation int64
		if err := fenceLegacyRoute(tx, RouteHTTPPull, &generation); err != nil {
			return err
		}
		if err := api.checkPullSelection(tx, generation, pin); err != nil {
			return err
		}
		return page.Find(rows).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// Reject a stale page even across close/reopen or a complete purge that
// removed the closure. Never carry the old poll into a new incarnation.
func (api *Api) checkPullSelection(tx *gorm.DB, generation int64, pin *pullSelection) error {
	ctx := tx.Statement.Context
	tenant, _ := core.TenantFromContext(ctx)
	if err := controljournal.LockCaptureFence(tx); err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
	if err != nil {
		return err
	}
	current := pullSelection{dispatchEpoch(tenant, api.RDB.EvidencePlacementOf(ctx), inc), generation}
	if !current.key.historyKnown() || (pin.key.known && *pin != current) {
		return ErrCommandRouteExcluded
	}
	*pin = current
	return nil
}

// PullDrainingError counts every attempt on still-SENT pull commands.
// A reclaim does not establish that the earlier response was discarded.
type PullDrainingError struct{ Attempts int64 }

func (e *PullDrainingError) Error() string {
	return fmt.Sprintf("HTTP_PULL is closing with %d outstanding attempts", e.Attempts)
}

func outstandingPullAttempts(tx *gorm.DB, tenant string) (int64, error) {
	var count struct {
		Attempts int64
		Invalid  int64
	}
	err := tx.Unscoped().Model(&Command{}).Where("tenant_id = ? AND status = ? AND delivery_attempts IS NOT NULL", tenant, CommandSent.String()).
		Select("COALESCE(SUM(delivery_attempts),0) AS attempts, COUNT(CASE WHEN delivery_attempts <= 0 THEN 1 END) AS invalid").Scan(&count).Error
	if err != nil {
		return 0, err
	}
	if count.Invalid != 0 {
		return 0, ErrCommandRouteEvidenceInvalid
	}
	return count.Attempts, nil
}

// This is a local claim fence only. In particular a terminal command
// can still be in an HTTP response. Without response receipts no state,
// even a verified CLOSED, can set Excluded. The closure is returned once it is
// settled with nothing outstanding: it proves the claims part alone.
func httpPullEvidence(tx *gorm.DB, key dispatchTenantEpoch) (controljournal.RouteEvidence, *CommandRouteExclusion, error) {
	out := controljournal.RouteEvidence{Route: RouteHTTPPull, Subject: "UNKNOWN"}
	if !key.historyKnown() {
		return out, nil, nil
	}
	if tx.Dialector.Name() == "postgres" {
		if err := checkHTTPPullExclusions(tx); err != nil {
			return out, nil, err
		}
	}
	var row CommandRouteExclusion
	res := routeRecords(tx, RouteHTTPPull).Where("tenant_id = ?", key.tenant).Limit(1).Find(&row)
	if res.Error != nil {
		return out, nil, res.Error
	}
	if res.RowsAffected == 0 {
		out.Subject = RouteOpen
		return out, nil, nil
	}
	if row.Route != RouteHTTPPull || row.Generation <= 0 || !row.boundTo(key) {
		return out, nil, nil
	}
	switch row.State {
	case RouteOpen:
		out.Subject = RouteOpen
	case RouteClosing, RouteClosed:
		n, err := outstandingPullAttempts(tx, key.tenant)
		if err != nil {
			return out, nil, err
		}
		if row.State == RouteClosed && row.verifyClosed() != nil {
			return out, nil, nil
		}
		if row.State == RouteClosed && n == 0 {
			out.Subject = RouteClosed
			return out, &row, nil
		} else {
			out.Subject = fmt.Sprintf("CLOSING (%d outstanding attempts)", n)
		}
	}
	return out, nil, nil
}
