// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// The owner step that stages an ENFORCE activation pins both closed routes to its request in
// the stage's own transaction, an abort clears the pin it set, and the commit of a SHADOW return
// releases whatever pin the tenant still holds. Only a build that closes
// routes does either; with enforcement compiled off, and for a SHADOW return, the step issues
// the statements it always did.

// routePinned reports whether this step of the owner transaction takes the route locks.
func routePinned(tx *gorm.DB, step controljournal.ReceiptKind, target control.Mode, probe bool) bool {
	return routeFenced(tx) && (step == controljournal.ReceiptStaged && target == control.ModeEnforce ||
		step == controljournal.ReceiptAborted && !probe || step == ownerCommit && target == control.ModeShadow)
}

// lockPinRoutes takes the route locks exclusively, before the owner lock, in the order every
// route change takes them (route, then owner), so a reopen racing the step waits instead of
// deadlocking.
func lockPinRoutes(tx *gorm.DB, tenant string) error {
	for _, route := range pinRoutes {
		if err := lockRoute(tx, tenant, route, true); err != nil {
			return err
		}
	}
	return nil
}

// afterPrepareRoutePin runs after the pin inside the stage's transaction. Tests make it fail to
// show that a refused PREPARE leaves no pin.
var afterPrepareRoutePin = func() error { return nil }

// pinRoutesForPrepare pins both closed routes to the request. The caller holds the route locks.
// A route that is not closed under the tenant's current placement and erasure epoch refuses the
// stage: a route reopened since the readiness scan loses.
func pinRoutesForPrepare(tx *gorm.DB, tenant, requestID string, placement rdb.EvidencePlacement, epoch int64, now time.Time) error {
	rows := make([]DeviceRouteExclusion, len(pinRoutes))
	for i, route := range pinRoutes {
		if err := deviceRouteForLock(tx, tenant, route, "UPDATE").Find(&rows[i]).Error; err != nil {
			return err
		}
	}
	b, err := readRouteBinding(tx, tenant, placement, now)
	if err != nil {
		return err
	}
	if err := pinClosedRoutes(tx, rows, b, routeBinding{tenant: tenant, placement: placement, epoch: epoch, known: true}, requestID); err != nil {
		return err
	}
	return afterPrepareRoutePin()
}

// clearRoutePins removes the pin an aborted request set. The caller holds the route locks. A
// pin of any other request stays.
func clearRoutePins(tx *gorm.DB, tenant, requestID string) error {
	return tx.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND eligibility_request_id = ?", tenant, requestID).
		Update("eligibility_request_id", nil).Error
}

// releaseRoutePins frees every pin the tenant holds. The SHADOW return that ends enforcement
// calls it in its own commit, with the route locks held: the pin guarded an ENFORCE request that
// is over, and left in place it would refuse a reopen and every later stage with a new request.
func releaseRoutePins(tx *gorm.DB, tenant string) error {
	return tx.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND eligibility_request_id IS NOT NULL", tenant).
		Update("eligibility_request_id", nil).Error
}
