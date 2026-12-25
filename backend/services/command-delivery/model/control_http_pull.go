// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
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

// pullAckLimits bounds each wait of an acknowledgement, and how long a replica that
// stops inside one can keep the route lock from a closure. The device retries.
const pullAckLimits = `SELECT set_config('lock_timeout', '500ms', true), set_config('statement_timeout', '2s', true),
 set_config('idle_in_transaction_session_timeout', '5s', true)`

// withPullAck also tells work whether the route is CLOSED, under the route's shared lock:
// an acknowledgement commits before the closure settles or sees it. The lock comes before
// the unit's gate, as in applyDispatch. A build that closes no route takes neither.
func (api *Api) withPullAck(ctx context.Context, work func(*gorm.DB, *unitswap.ResolvedUnit, bool) error) error {
	if !routeExclusionEnabled {
		return api.withPullUnit(ctx, func(db *gorm.DB, unit *unitswap.ResolvedUnit) error { return work(db, unit, false) })
	}
	unit := api.pullUnit(ctx)
	if api.Replacement != nil && unit == nil {
		return unitswap.ErrBlocked
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec(pullAckLimits).Error; err != nil {
				return err
			}
		}
		var row CommandRouteExclusion
		if err := underRouteLock(tx, RouteHTTPPull, func(tenant string) error {
			return routeRecords(tx, RouteHTTPPull).Where("tenant_id = ?", tenant).Limit(1).Find(&row).Error
		}); err != nil {
			return err
		}
		if unit != nil {
			if err := unitswap.AdmitResolved(tx, *unit); err != nil {
				return err
			}
		}
		return work(tx, unit, row.State == RouteClosed)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// PullAckRefusedReason is the fixed sentence written to a ONEWAY command whose device
// acknowledged it again after the route closed, and so was told not to act.
const PullAckRefusedReason = "OUTCOME_UNKNOWN: the device acknowledged the command, then asked again after the " +
	"HTTP pull route had closed and was refused. It is not known whether it carried the command out."

// refuseClosedAck answers an acknowledgement on a CLOSED route: always no. A device acts
// only on an accepted acknowledgement, so this is what stops a copy of a command that was
// still in some response when the route closed, however late it arrives. No pulled
// command was live at the closure, so none loses a delivery that still counts. A ONEWAY one was
// recorded as done by its first acknowledgement alone. A device asking again either never saw
// that answer or repeats itself, so the record says UNKNOWN, once, which no retry repeats
// unasked. Batch and campaign totals are counted from the commands, so they follow.
func refuseClosedAck(tx *gorm.DB, found *Command) error {
	if found.DeliveryMode.String != DeliveryModeOneway {
		return nil
	}
	return tx.Model(&Command{Model: gorm.Model{ID: found.ID}}).
		Where("id = ? AND status = ? AND dispatch_nonce = ?", found.ID, CommandSuccessful.String(), found.DispatchNonce).
		Updates(terminalUpdate(CommandFailed, OutcomeUnknown, map[string]any{
			"error": sql.NullString{String: PullAckRefusedReason, Valid: true},
		})).Error
}

// PullDrainingError counts every attempt on pull commands the device may still answer.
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
	err := tx.Unscoped().Model(&Command{}).Where("tenant_id = ? AND status IN ? AND delivery_attempts IS NOT NULL", tenant, answerableStatusStrings()).
		Select("COALESCE(SUM(delivery_attempts),0) AS attempts, COUNT(CASE WHEN delivery_attempts <= 0 THEN 1 END) AS invalid").Scan(&count).Error
	if err != nil {
		return 0, err
	}
	if count.Invalid != 0 {
		return 0, ErrCommandRouteEvidenceInvalid
	}
	return count.Attempts, nil
}

// The closure is returned once it is settled with nothing outstanding. It proves both
// parts: no claim can start, and a command still in an HTTP response is one the device
// may not act on, because AcknowledgeDelivery refuses it from CLOSED on. Whether
// the device types left the channel is device-management's to say, so no state here,
// even a verified CLOSED, sets Excluded.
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
