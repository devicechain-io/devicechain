// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The routes device-management reports in readiness. Each hands a device something no claim
// covers: a pulled command, a LoRaWAN downlink, an LwM2M or Sparkplug command, an update, an
// MQTT 5 downlink, or a desired configuration document. Excluding one for a tenant means
// refusing every write that opens it for that tenant, and showing that nothing it already
// opened is left.
const (
	RouteHTTPPull             = "HTTP_PULL"
	RouteLoRaWAN              = "LORAWAN"
	RouteLwM2M                = "LWM2M"
	RouteSparkplug            = "SPARKPLUG"
	RouteOTA                  = "OTA"
	RouteMQTT5                = "MQTT5"
	RouteDesiredConfiguration = "DESIRED_CONFIGURATION"

	RouteOpen    = "OPEN"
	RouteClosing = "CLOSING"
	RouteClosed  = "CLOSED"
)

// closableRoute names the routes this release can close: those whose every opener passes a
// fence here. MQTT5 is one: a listener that can enforce writes no downlink, queued or live,
// without a SHADOW answer from DownlinkMode, and DownlinkMode takes the fence (see
// mqtt5RouteDrainWait for what settling it waits for). The others cannot be, because what hands
// the device something is not in this store or not behind a write this service fences:
//   - OTA: assignments, grants and download capabilities live in update-management.
//   - LWM2M and SPARKPLUG: admission reads the active published profile version, not the draft
//     definitions, and a device whose published vocabulary is empty accepts any command key,
//     an lwm2m. or sparkplug. one included. No count of definitions shows the route shut.
//   - LORAWAN: a downlink goes out through a connector outbound-connectors publishes, keyed by
//     the source a device already reported through; deleting the inbound integration leaves it.
//
// Their readiness entries name what opens them and never report them excluded.
func closableRoute(route string) bool {
	switch route {
	case RouteHTTPPull, RouteDesiredConfiguration, RouteMQTT5:
		return true
	}
	return false
}

// routeExclusionEnabled is whether this build closes device routes. It is the enforcement
// constant: a build that cannot enforce never writes a closure and never takes the fence, so
// every write that could open a route issues exactly the statements it did before route
// records existed. Tests set it.
var routeExclusionEnabled = control.Enforced

// ErrDeviceRouteClosureUnavailable refuses a closure in a build that does not fence the route:
// a closure must never exist without its fence.
var ErrDeviceRouteClosureUnavailable = errors.New("this build does not close device routes")

// ErrDeviceRouteBusy is a write that could not read the route's record within
// routeFenceTimeout. It wrote nothing.
var ErrDeviceRouteBusy = errors.New("the device route's record could not be read in time")

// routeFenceTimeout bounds a write's wait for the route lock and the record.
const routeFenceTimeout = "500ms"

// ErrDeviceRouteExcluded refuses a write that would open a route closed for its tenant.
var ErrDeviceRouteExcluded = errors.New("this device route is closed for the tenant")

// ErrDeviceRouteFenced refuses to reopen a route while eligibility or activation relies on it.
var ErrDeviceRouteFenced = errors.New("the device route stays closed until the tenant has returned to SHADOW")

// ErrDeviceRouteNotClosable refuses to close a route whose evidence this service does not hold.
var ErrDeviceRouteNotClosable = errors.New("this release cannot close the device route: its evidence lives in another service")

// mqtt5RouteDrainWait is how long after a closure began the MQTT5 route may settle. Every SHADOW
// answer a listener holds was read before the closure took the route's lock, so it was asked
// before ClosingAt. The listener acts on one for at most messaging.MQTT5DownlinkPolicyLease from
// the moment it asked, and ends a socket write by then too. A downlink dequeued behind a PUBACK
// may still use an answer the listener has cached, until that same expiry, and is refused after
// it. Nothing else holds an MQTT 5 downlink: the Preview's queues carry uplinks only.
//
// 🔴 THE BOUND IS CONDITIONAL. Settling compares two readings of the database's wall clock; the
// listener's lease runs on its own monotonic clock. A forward step of the database clock during
// the wait ends it early. MQTT5DoorClockSkew is a request-deadline allowance, added here only
// as a margin; it does not bound that. ACTIVATION_CONTRACT.md lists the condition before a CLOSED MQTT5 record counts as proof.
const mqtt5RouteDrainWait = messaging.MQTT5DownlinkPolicyLease + messaging.MQTT5DoorClockSkew

// RouteLeaseDrainingError says the closure cannot settle before Until: an answer given before
// it began may still be in use.
type RouteLeaseDrainingError struct {
	Route string
	Until time.Time
}

func (e *RouteLeaseDrainingError) Error() string {
	return fmt.Sprintf("the %s route is closing: answers given before it may be used until %s",
		e.Route, e.Until.UTC().Format(time.RFC3339Nano))
}

// RouteDrainingError says how many rows still open the route, so the closure cannot be settled.
type RouteDrainingError struct {
	Route string
	Open  int64
}

func (e *RouteDrainingError) Error() string {
	return fmt.Sprintf("the %s route is closing: %d rows still open it", e.Route, e.Open)
}

// DeviceRouteExclusion is the owner's durable record of one route for one tenant. A row that
// is not OPEN fences the route. Only a CLOSED row bound to the tenant's current placement and
// erasure epoch is evidence that it was drained; a purge or a move needs a new closure.
type DeviceRouteExclusion struct {
	TenantId             string `gorm:"primaryKey;size:128"`
	Route                string `gorm:"primaryKey;size:64"`
	State                string `gorm:"size:16;not null"`
	Generation           int64  `gorm:"not null"`
	PlacementGroup       int64  `gorm:"not null"`
	PlacementEpoch       int64  `gorm:"not null"`
	ErasureEpoch         int64  `gorm:"not null"`
	ClosingAt            time.Time
	ClosedAt             *time.Time
	ReopenedAt           *time.Time
	EvidenceDigest       []byte
	Actor                string  `gorm:"size:256;not null"`
	Reason               string  `gorm:"size:1024;not null"`
	EligibilityRequestID *string `gorm:"column:eligibility_request_id;size:128"`
}

func (DeviceRouteExclusion) TableName() string { return "control_route_exclusions" }
func (DeviceRouteExclusion) AuditExempt() bool { return true }

// ErrDeviceRouteEvidenceInvalid is a CLOSED record that no longer matches its digest.
// Readiness ignores it; closing the route again restarts it at a new generation.
var ErrDeviceRouteEvidenceInvalid = errors.New("the route's closure record does not match its evidence digest; close the route again")

// verifyClosed is the one judgement of a CLOSED record, for a repeated settle and for readiness
// alike. It reads only what the record holds, never the clock.
func (e DeviceRouteExclusion) verifyClosed() error {
	digest, err := e.closureDigest()
	if err != nil || string(digest) != string(e.EvidenceDigest) {
		return ErrDeviceRouteEvidenceInvalid
	}
	if e.Route == RouteMQTT5 && e.ClosedAt.Before(e.ClosingAt.Add(mqtt5RouteDrainWait)) {
		return fmt.Errorf("it closed before the answers given earlier ran out: %w", ErrDeviceRouteEvidenceInvalid)
	}
	return nil
}

// routeBinding is the tenant's placement and erasure epoch as one read saw them.
type routeBinding struct {
	tenant    string
	placement rdb.EvidencePlacement
	epoch     int64
	known     bool
}

func readRouteBinding(tx *gorm.DB, tenant string, placement rdb.EvidencePlacement, now time.Time) (routeBinding, error) {
	inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
	if err != nil {
		return routeBinding{}, err
	}
	return bindingOf(tenant, placement, inc), nil
}

func bindingOf(tenant string, placement rdb.EvidencePlacement, inc rdb.TenantIncarnation) routeBinding {
	b := routeBinding{tenant: tenant, placement: placement, known: inc.Known && placement.Known}
	if !inc.Epoch.IsZero() {
		b.epoch = inc.Epoch.UnixMicro()
	}
	return b
}

func (e DeviceRouteExclusion) boundTo(b routeBinding) bool {
	return b.known && e.TenantId == b.tenant &&
		e.PlacementGroup == int64(b.placement.Group) && e.PlacementEpoch == int64(b.placement.Generation) &&
		e.ErasureEpoch == b.epoch
}

// closureDigest is what a CLOSED row attests: the route, its generation and binding, when the
// refusal began, and when nothing was left open.
func (e DeviceRouteExclusion) closureDigest() ([]byte, error) {
	if e.ClosedAt == nil {
		return nil, errControlDeferred
	}
	body, err := json.Marshal(struct {
		Tenant, Route                                     string
		Generation, PlacementGroup, PlacementEpoch, Erase int64
		ClosingAt, ClosedAt                               string
		Open                                              int64
	}{e.TenantId, e.Route, e.Generation, e.PlacementGroup, e.PlacementEpoch, e.ErasureEpoch,
		e.ClosingAt.UTC().Format(time.RFC3339Nano), e.ClosedAt.UTC().Format(time.RFC3339Nano), 0})
	if e.Route == RouteDesiredConfiguration {
		body = append([]byte("desired-closure-v2:"), body...)
	}
	sum := sha256.Sum256(body)
	return sum[:], err
}

// routeOpeners selects the tenant's rows readiness names for a counted route. Only HTTP_PULL's
// also gates a settlement; the other routes it names cannot be closed (closableRoute).
// DESIRED_CONFIGURATION has none, because every delivery passes the fence at the moment it is
// sent; a stored revision is only sent through it.
func routeOpeners(tx *gorm.DB, route, tenant string) *gorm.DB {
	switch route {
	case RouteHTTPPull:
		return tx.Model(&DeviceType{}).Where("tenant_id = ? AND command_channel = ?", tenant, CommandChannelHTTPPull)
	case RouteLwM2M:
		return tx.Model(&CommandDefinition{}).Where("tenant_id = ? AND command_key LIKE ?", tenant, "lwm2m.%")
	case RouteSparkplug:
		return tx.Model(&CommandDefinition{}).Where("tenant_id = ? AND command_key LIKE ?", tenant, "sparkplug.%")
	case RouteLoRaWAN:
		return tx.Model(&Integration{}).Where("tenant_id = ?", tenant)
	}
	return nil
}

// routeLock is taken shared by each write that opens the route and exclusively by every change
// to the route's record. It comes before the owner lock in both orders.
//
// 🔴 THE WRITE MUST READ THE RECORD IN A LATER STATEMENT THAN THE LOCK, UNDER READ COMMITTED.
// That statement's snapshot then postdates the lock grant, which postdates any CLOSING commit
// it waited for. Under a snapshot taken before the wait, the write would read the route as
// open and commit after the closure counted.
const (
	routeLockShared    = `SELECT current_setting('transaction_isolation') FROM (SELECT pg_advisory_xact_lock_shared(hashtextextended(? || chr(31) || ?, 20270413000100))) l`
	routeLockExclusive = `SELECT current_setting('transaction_isolation') FROM (SELECT pg_advisory_xact_lock(hashtextextended(? || chr(31) || ?, 20270413000100))) l`
)

func lockRoute(tx *gorm.DB, tenant, route string, exclusive bool) error {
	var isolation string
	query := tx.Raw(routeLockShared, tenant, route)
	if exclusive {
		query = tx.Raw(routeLockExclusive, tenant, route)
	}
	if err := query.Row().Scan(&isolation); err != nil {
		return err
	}
	if isolation != "read committed" {
		return fmt.Errorf("device route fence needs read committed, not %q: %w", isolation, errControlDeferred)
	}
	return nil
}

// The advisory key serializes the missing-row case. Both admission and eligibility also
// lock the existing row, with a single read of the state after any wait.
func deviceRouteForLock(tx *gorm.DB, tenant, route, strength string) *gorm.DB {
	return tx.Clauses(clause.Locking{Strength: strength}).Where("tenant_id = ? AND route = ?", tenant, route).Limit(1)
}

// routeFenced reports whether a write on db takes the route fence: only in a build that closes
// routes, and only on PostgreSQL (SQLite has no record).
func routeFenced(db *gorm.DB) bool {
	return routeExclusionEnabled && db.Dialector.Name() == "postgres"
}

// routeTxOptions is what a transaction that fences a route asks for. A build that does not
// fence keeps the transaction's options as they were.
func routeTxOptions(db *gorm.DB) []*sql.TxOptions {
	if !routeFenced(db) {
		return nil
	}
	return []*sql.TxOptions{{Isolation: sql.LevelReadCommitted}}
}

// fencedTxOptions is what a write that may take the route fence, and reads activation when
// readsActivation, asks for: READ COMMITTED if either needs it, else the defaults.
func fencedTxOptions(db *gorm.DB, readsActivation bool) []*sql.TxOptions {
	if opts := routeTxOptions(db); opts != nil {
		return opts
	}
	return attributeActivationTx(db, readsActivation)
}

// fenceDeviceRoute is the write's side, inside its transaction and before the write. It issues
// nothing in a build that does not close routes. The lock and the read wait at most
// routeFenceTimeout; the write itself then waits as it always did.
func fenceDeviceRoute(tx *gorm.DB, route string) error {
	if !routeFenced(tx) {
		return nil
	}
	ctx := tx.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || !closableRoute(route) {
		return errControlDeferred
	}
	db := tx.WithContext(controlFactContext(ctx))
	var previous string
	if err := db.Raw(routeFenceTimeoutSet, routeFenceTimeout).Row().Scan(&previous, new(string)); err != nil {
		return err
	}
	if err := lockRoute(db, tenant, route, false); err != nil {
		return routeFenceError(err)
	}
	var state string
	if err := db.Raw(routeFenceRead, tenant, route, RouteOpen, previous).Row().Scan(&state, new(string)); err != nil {
		return routeFenceError(err)
	}
	if state != RouteOpen {
		return ErrDeviceRouteExcluded
	}
	return nil
}

// The fence bounds its own waits, then puts the transaction's setting back before the write.
// Each statement reads its CTE before it changes the setting, so the first returns the old
// value and the second still waits for the row under the fence's bound.
const (
	routeFenceTimeoutSet = `WITH previous AS MATERIALIZED (SELECT current_setting('lock_timeout') AS bound)
SELECT bound, set_config('lock_timeout', ?, true) FROM previous`
	routeFenceRead = `WITH record AS MATERIALIZED (
 SELECT state FROM control_route_exclusions WHERE tenant_id = ? AND route = ? FOR SHARE)
SELECT COALESCE(record.state, ?), set_config('lock_timeout', ?, true) FROM (SELECT 1) one LEFT JOIN record ON true`
)

func routeFenceError(err error) error {
	if rdb.IsLockNotAvailable(err) {
		return errors.Join(ErrDeviceRouteBusy, err)
	}
	return err
}

// routeChange runs fn under the route's exclusive lock, and the owner lock too when asked, on
// the database clock and against the tenant's current binding.
func (api *Api) routeChange(ctx context.Context, route string, owner bool,
	fn func(tx *gorm.DB, row *DeviceRouteExclusion, now time.Time, b routeBinding) error) (DeviceRouteExclusion, error) {
	var row DeviceRouteExclusion
	err := api.changeRoutes(ctx, []string{route}, owner, func(tx *gorm.DB, rows []DeviceRouteExclusion, now time.Time, b routeBinding) error {
		err := fn(tx, &rows[0], now, b)
		row = rows[0]
		return err
	})
	return row, err
}

// changeRoutes takes the route keys in caller-supplied sorted order, then the owner and
// purge locks, then the rows in route order. It returns only after the writes commit.
func (api *Api) changeRoutes(ctx context.Context, routes []string, owner bool,
	fn func(*gorm.DB, []DeviceRouteExclusion, time.Time, routeBinding) error) error {
	// Off, nothing here may touch the record: a build that does not fence its writers must
	// not mark a closing route closed, nor lift one, while those writers bypass the lock.
	if !routeExclusionEnabled {
		return ErrDeviceRouteClosureUnavailable
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return errControlDeferred
	}
	for _, route := range routes {
		if !closableRoute(route) {
			return ErrDeviceRouteNotClosable
		}
	}
	db := api.RDB.DB(controlFactContext(ctx))
	// The record is only evidence once committed, and the route protocol needs its own read
	// committed transaction.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested || db.Dialector.Name() != "postgres" {
		return errControlDeferred
	}
	placement := api.RDB.EvidencePlacementOf(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, routeFenceTimeout); err != nil {
			return err
		}
		for _, route := range routes {
			if err := lockRoute(tx, tenant, route, true); err != nil {
				return err
			}
		}
		if owner {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Error; err != nil {
				return err
			}
		}
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		if err := schema.CheckControlRouteExclusions(tx); err != nil {
			return errors.Join(errControlDeferred, err)
		}
		rows := make([]DeviceRouteExclusion, len(routes))
		for i, route := range routes {
			if err := deviceRouteForLock(tx, tenant, route, "UPDATE").Find(&rows[i]).Error; err != nil {
				return err
			}
		}
		now, err := controlClaimNow(tx)
		if err != nil {
			return err
		}
		b, err := readRouteBinding(tx, tenant, placement, now)
		if err != nil {
			return err
		}
		if !b.known {
			return errControlDeferred
		}
		return fn(tx, rows, now.UTC().Truncate(time.Microsecond), b)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err == nil && api.RDB.EvidencePlacementOf(ctx) != placement {
		err = controljournal.ErrStoreUnavailable
	}
	return err
}

// pinDeviceRoutesForEligibility is the first authoritative HTTP/MQTT5 eligibility check.
// Its caller must authenticate the activation request and supply its expected local binding.
// Both closures stay pinned across restarts. Only authenticated activation recovery may
// clear them; the expiry of an individual request or receipt releases nothing.
func (api *Api) pinDeviceRoutesForEligibility(ctx context.Context, requestID string, expected routeBinding) ([]DeviceRouteExclusion, error) {
	if !validRouteNote(requestID, 128) {
		return nil, errControlDeferred
	}
	var pinned []DeviceRouteExclusion
	err := api.changeRoutes(ctx, pinRoutes, false, func(tx *gorm.DB, rows []DeviceRouteExclusion, _ time.Time, b routeBinding) error {
		pinned = rows
		return pinClosedRoutes(tx, rows, b, expected, requestID)
	})
	if err != nil {
		return nil, err
	}
	return pinned, nil
}

// pinRoutes are the routes an activation request pins, in lock order.
var pinRoutes = []string{RouteHTTPPull, RouteMQTT5}

// pinClosedRoutes pins both closed routes, rows read under their row lock, to the request, inside
// the caller's transaction: a pin commits or rolls back with whatever the caller writes beside it.
func pinClosedRoutes(tx *gorm.DB, rows []DeviceRouteExclusion, b, expected routeBinding, requestID string) error {
	if b != expected {
		return errControlDeferred
	}
	for _, row := range rows {
		if !row.boundTo(b) || row.State != RouteClosed {
			return errControlDeferred
		}
		if row.EligibilityRequestID != nil && *row.EligibilityRequestID != requestID {
			return ErrDeviceRouteFenced
		}
		if err := row.verifyClosed(); err != nil {
			return err
		}
	}
	if err := checkHTTPPullTypes(tx, b.tenant); err != nil {
		return err
	}
	httpPinned := rows[0].EligibilityRequestID != nil
	mqttPinned := rows[1].EligibilityRequestID != nil
	if httpPinned != mqttPinned {
		return errControlDeferred
	}
	if httpPinned {
		return nil
	}
	result := tx.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route IN ?", b.tenant, pinRoutes).
		Update("eligibility_request_id", requestID)
	if result.Error != nil || result.RowsAffected != int64(len(pinRoutes)) {
		return errors.Join(errControlDeferred, result.Error)
	}
	for i := range rows {
		rows[i].EligibilityRequestID = &requestID
	}
	return nil
}

// CloseDeviceRoute starts refusing the route for the context's tenant. When it returns, every
// write that opened the route has committed, and no later one can; a failed desired publish
// may still reach the broker. A record already closing or closed
// under the current binding is returned as it is. An unpinned record left by an earlier
// placement or incarnation is restarted at a new generation. The refusal never lapses.
// While an activation relies on the record it cannot be replaced. The owner lock keeps
// that true between an activation's own read of it and its commit. Only a replacement
// takes that lock: every claims write of the tenant would wait on it.
func (api *Api) CloseDeviceRoute(ctx context.Context, route, actor, reason string) (DeviceRouteExclusion, error) {
	if !routeExclusionEnabled {
		return DeviceRouteExclusion{}, ErrDeviceRouteClosureUnavailable
	}
	if !validRouteNote(actor, 256) || !validRouteNote(reason, 1024) {
		return DeviceRouteExclusion{}, errControlDeferred
	}
	row, err := api.routeChange(ctx, route, false, closeDeviceRoute(route, actor, reason, false))
	if errors.Is(err, errRouteReplaced) {
		return api.routeChange(ctx, route, true, closeDeviceRoute(route, actor, reason, true))
	}
	return row, err
}

// errRouteReplaced says a close has to replace a record, which needs the owner lock.
var errRouteReplaced = errors.New("closing again replaces the route's record")

func closeDeviceRoute(route, actor, reason string, owned bool) func(*gorm.DB, *DeviceRouteExclusion, time.Time, routeBinding) error {
	return func(tx *gorm.DB, row *DeviceRouteExclusion, now time.Time, b routeBinding) error {
		// Only a CLOSED record that still matches its digest stands; a corrupted one restarts
		// at a new generation, CLOSING, so the refusal holds while it is settled again.
		if row.TenantId != "" && row.State != RouteOpen && row.boundTo(b) &&
			(row.State != RouteClosed || row.verifyClosed() == nil) {
			return nil
		}
		if row.EligibilityRequestID != nil {
			return ErrDeviceRouteFenced
		}
		if row.TenantId != "" && row.State != RouteOpen {
			if !owned {
				return errRouteReplaced
			}
			if fenced, err := routeReopenFenced(tx, b.tenant); err != nil {
				return err
			} else if fenced {
				return ErrDeviceRouteFenced
			}
		}
		next := DeviceRouteExclusion{TenantId: b.tenant, Route: route, State: RouteClosing,
			Generation: row.Generation + 1, PlacementGroup: int64(b.placement.Group),
			PlacementEpoch: int64(b.placement.Generation), ErasureEpoch: b.epoch,
			ClosingAt: now, Actor: actor, Reason: reason}
		if row.TenantId == "" {
			*row = next
			return tx.Create(row).Error
		}
		result := tx.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ? AND generation = ?",
			b.tenant, route, row.Generation).Select("*").Updates(&next)
		if result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(errControlDeferred, result.Error)
		}
		*row = next
		return nil
	}
}

// SettleDeviceRoute finishes a closure once no row of the tenant opens the route. The refusal
// keeps any new one from being written by this release; the operator moves the rest off
// HTTP_PULL. A pod of the previous release ignores the record and can add one meanwhile, so
// the count need not fall while one runs; the closure then stays CLOSING, which proves
// nothing. For DESIRED_CONFIGURATION a pending attempt from any boot vetoes settlement.
//
// A document already handed to the broker may still arrive. Neither this record nor anything
// else in this service can recall it; activation reports it as earlier deliveries that may
// still arrive.
func (api *Api) SettleDeviceRoute(ctx context.Context, route string) (DeviceRouteExclusion, error) {
	return api.routeChange(ctx, route, false, func(tx *gorm.DB, row *DeviceRouteExclusion, now time.Time, b routeBinding) error {
		if row.TenantId == "" || row.State == RouteOpen || !row.boundTo(b) {
			return errControlDeferred
		}
		if row.State == RouteClosed {
			// A record that no longer matches its digest is no evidence; say so rather than
			// report a settled closure readiness will refuse.
			if err := row.verifyClosed(); err != nil {
				return err
			}
		}
		if route == RouteDesiredConfiguration {
			pending, err := listPendingDesiredPublishObligations(tx, b.tenant, "", 1)
			if err != nil {
				return err
			}
			if len(pending) != 0 {
				return errControlDeferred
			}
		}
		// Only a closure still under way waits on the clock. A settled one records that it waited
		// (verifyClosed), and must not be reopened to doubt by a clock that has since moved back:
		// readiness reads the same record and reports it excluded.
		if route == RouteMQTT5 && row.State == RouteClosing {
			if until := row.ClosingAt.Add(mqtt5RouteDrainWait); now.Before(until) {
				return &RouteLeaseDrainingError{Route: route, Until: until}
			}
		}
		// Counted again on a settled closure too: a pod of the previous release may have put a
		// row back on the route since, and readiness then refuses it, so a repeated settle must
		// not report it settled.
		if route == RouteHTTPPull {
			if err := checkHTTPPullTypes(tx, b.tenant); err != nil {
				return err
			}
		}
		if row.State == RouteClosed {
			return nil
		}
		next := *row
		next.State, next.ClosedAt = RouteClosed, &now
		digest, err := next.closureDigest()
		if err != nil {
			return err
		}
		next.EvidenceDigest = digest
		result := tx.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ? AND generation = ? AND state = ?",
			b.tenant, route, row.Generation, RouteClosing).
			Updates(map[string]any{"state": RouteClosed, "closed_at": now, "evidence_digest": digest})
		if result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(errControlDeferred, result.Error)
		}
		*row = next
		return nil
	})
}

func checkHTTPPullTypes(tx *gorm.DB, tenant string) error {
	var open int64
	if err := routeOpeners(tx, RouteHTTPPull, tenant).Count(&open).Error; err != nil {
		return err
	}
	if open != 0 {
		return &RouteDrainingError{Route: RouteHTTPPull, Open: open}
	}
	return nil
}

// routeReopenFenced checks the owner state after the route's eligibility pin is checked.
// Only a tenant in SHADOW, with no stage, no hold and its identity released to SHADOW, may reopen.
func routeReopenFenced(tx *gorm.DB, tenant string) (bool, error) {
	for _, q := range []*gorm.DB{
		tx.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant),
		// A returned hold is kept as history; only one still outstanding fences.
		tx.Model(&controljournal.DeliveryHold{}).Where("tenant_id = ? AND returned_epoch IS NULL", tenant),
		tx.Model(&controljournal.Policy{}).Where("tenant_id = ? AND (effective <> ? OR activation_epoch IS NOT NULL)", tenant, control.ModeShadow),
		tx.Model(&controlOwner{}).Where("tenant_id = ? AND (state <> ? OR target <> ?)", tenant, controljournal.OwnerReleased, control.ModeShadow),
	} {
		var n int64
		if err := q.Count(&n).Error; err != nil || n != 0 {
			return true, err
		}
	}
	return false, nil
}

// ReopenDeviceRoute lifts the refusal. It keeps the record, so the next closure starts at a new
// generation and a reader can tell the two apart.
func (api *Api) ReopenDeviceRoute(ctx context.Context, route, actor, reason string) (DeviceRouteExclusion, error) {
	if !validRouteNote(actor, 256) || !validRouteNote(reason, 1024) {
		return DeviceRouteExclusion{}, errControlDeferred
	}
	return api.routeChange(ctx, route, true, func(tx *gorm.DB, row *DeviceRouteExclusion, now time.Time, b routeBinding) error {
		if row.EligibilityRequestID != nil {
			return ErrDeviceRouteFenced
		}
		if row.TenantId == "" || row.State == RouteOpen {
			return nil
		}
		fenced, err := routeReopenFenced(tx, b.tenant)
		if err != nil {
			return err
		}
		if fenced {
			return ErrDeviceRouteFenced
		}
		result := tx.Model(&DeviceRouteExclusion{}).Where("tenant_id = ? AND route = ? AND generation = ? AND state = ?",
			b.tenant, route, row.Generation, row.State).
			Updates(map[string]any{"state": RouteOpen, "reopened_at": now, "actor": actor, "reason": reason})
		if result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(errControlDeferred, result.Error)
		}
		row.State, row.ReopenedAt, row.Actor, row.Reason = RouteOpen, &now, actor, reason
		return nil
	})
}

func validRouteNote(s string, limit int) bool {
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			return len(s) <= limit
		}
	}
	return false
}

// excludedDeviceRoutes reads the CLOSED records bound to b. Only these can clear a route in
// readiness; CLOSING and stale records leave its blocker in place.
func excludedDeviceRoutes(tx *gorm.DB, b routeBinding) (map[string]DeviceRouteExclusion, error) {
	out := map[string]DeviceRouteExclusion{}
	// A build that cannot close a route has no record to read.
	if !routeExclusionEnabled || (tx.Dialector.Name() != "postgres" && !tx.Migrator().HasTable(&DeviceRouteExclusion{})) {
		return out, nil
	}
	var rows []DeviceRouteExclusion
	if err := tx.Where("tenant_id = ? AND state = ?", b.tenant, RouteClosed).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if !closableRoute(r.Route) || !r.boundTo(b) || r.verifyClosed() != nil {
			continue
		}
		out[r.Route] = r
	}
	if len(out) != 0 && tx.Dialector.Name() == "postgres" {
		if err := schema.CheckControlRouteExclusions(tx); err != nil {
			return nil, errors.Join(errControlDeferred, err)
		}
	}
	return out, nil
}
