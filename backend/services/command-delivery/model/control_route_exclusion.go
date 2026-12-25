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

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The command routes command-delivery owns. A caller holding command:claim takes a
// command (markCommandSent) or confirms a published one (confirmCommandDispatch) and sends
// it itself, so no count in this service can show it has arrived. Excluding such a route
// for a tenant means refusing the operation for that tenant, and showing that every
// command it handed out before the refusal has settled.
const (
	RouteHTTPPull               = "HTTP_PULL"
	RouteMarkCommandSent        = "MARK_COMMAND_SENT"
	RouteConfirmCommandDispatch = "CONFIRM_COMMAND_DISPATCH"

	RouteOpen    = "OPEN"
	RouteClosing = "CLOSING"
	RouteClosed  = "CLOSED"
)

func commandRoute(route string) bool {
	return route == RouteHTTPPull || route == RouteMarkCommandSent || route == RouteConfirmCommandDispatch
}

// HTTP_PULL has the same lifecycle in its own table. The original table
// and its catalog check admit exactly the first two command routes.
//
// The columns repeat CommandRouteExclusion's (and must stay identical) rather
// than alias the type: the tenant-table scan reads field names, and an alias
// has none. The route code converts between the two.
type httpPullExclusion struct {
	TenantId       string `gorm:"primaryKey;size:128"`
	Route          string `gorm:"primaryKey;size:64"`
	State          string `gorm:"size:16;not null"`
	Generation     int64  `gorm:"not null"`
	PlacementGroup int64  `gorm:"not null"`
	PlacementEpoch int64  `gorm:"not null"`
	ErasureEpoch   int64  `gorm:"not null"`
	ClosingAt      time.Time
	ClosedAt       *time.Time
	ReopenedAt     *time.Time
	EvidenceDigest []byte
	Actor          string `gorm:"size:256;not null"`
	Reason         string `gorm:"size:1024;not null"`
}

func (httpPullExclusion) TableName() string { return "control_http_pull_exclusions" }
func (httpPullExclusion) AuditExempt() bool { return true }

func routeRecords(tx *gorm.DB, route string) *gorm.DB {
	if route == RouteHTTPPull {
		return tx.Model(&httpPullExclusion{})
	}
	return tx.Model(&CommandRouteExclusion{})
}

// routeExclusionEnabled is whether this build closes command routes. It is the enforcement
// constant: a build that cannot enforce never writes a closure and never takes the fence, so
// a legacy claim issues exactly the statements it did before route records existed. Tests
// set it.
var routeExclusionEnabled = control.Enforced

// ErrCommandRouteClosureUnavailable refuses a closure in a build that does not fence the
// route: a closure must never exist without its fence.
var ErrCommandRouteClosureUnavailable = errors.New("this build does not close command routes")

// ErrCommandRouteBusy is a legacy claim that could not read the route's record within
// routeFenceTimeout. The claim took nothing; the caller must not send.
var ErrCommandRouteBusy = errors.New("the command route's record could not be read in time")

// routeFenceTimeout bounds the claim's wait for the route lock and the record. A claim is a
// transport's request: it fails closed rather than holding a connection behind maintenance.
const routeFenceTimeout = "500ms"

// ErrCommandRouteExcluded refuses a legacy claim on a route closed for its tenant. The
// caller must not send: it holds nothing.
var ErrCommandRouteExcluded = errors.New("this command route is closed for the tenant")

// ErrCommandRouteFenced refuses to reopen a route while an activation could rely on it
// being closed: a stage, an enforcing policy, a delivery hold or an unreleased identity.
var ErrCommandRouteFenced = errors.New("the command route stays closed until the tenant has returned to SHADOW")

// RouteDrainingError says how many commands are still SENT. Each may be in the hands of a
// caller that took it through the route, so the closure cannot be settled yet.
type RouteDrainingError struct{ Sent int64 }

func (e *RouteDrainingError) Error() string {
	return fmt.Sprintf("the command route is closing: %d commands are still SENT", e.Sent)
}

// CommandRouteExclusion is the owner's durable record of one route for one tenant. A row
// that is not OPEN fences the route. Only a CLOSED row bound to the tenant's current
// placement and erasure epoch is evidence that it was drained; a purge or a move needs a
// new closure.
type CommandRouteExclusion struct {
	TenantId       string `gorm:"primaryKey;size:128"`
	Route          string `gorm:"primaryKey;size:64"`
	State          string `gorm:"size:16;not null"`
	Generation     int64  `gorm:"not null"`
	PlacementGroup int64  `gorm:"not null"`
	PlacementEpoch int64  `gorm:"not null"`
	ErasureEpoch   int64  `gorm:"not null"`
	ClosingAt      time.Time
	ClosedAt       *time.Time
	ReopenedAt     *time.Time
	EvidenceDigest []byte
	Actor          string `gorm:"size:256;not null"`
	Reason         string `gorm:"size:1024;not null"`
}

func (CommandRouteExclusion) TableName() string { return "control_route_exclusions" }
func (CommandRouteExclusion) AuditExempt() bool { return true }

func (e CommandRouteExclusion) boundTo(key dispatchTenantEpoch) bool {
	return key.known && key.placement.Known && e.TenantId == key.tenant &&
		e.PlacementGroup == int64(key.placement.Group) && e.PlacementEpoch == int64(key.placement.Generation) &&
		e.ErasureEpoch == key.epoch
}

// closureDigest is what a CLOSED row attests: the route, its generation and binding, when
// the refusal began, and when no command was left SENT.
func (e CommandRouteExclusion) closureDigest() ([]byte, error) {
	if e.ClosedAt == nil {
		return nil, errControlDeferred
	}
	body, err := json.Marshal(struct {
		Tenant, Route                                     string
		Generation, PlacementGroup, PlacementEpoch, Erase int64
		ClosingAt, ClosedAt                               string
		Sent                                              int64
	}{e.TenantId, e.Route, e.Generation, e.PlacementGroup, e.PlacementEpoch, e.ErasureEpoch,
		e.ClosingAt.UTC().Format(time.RFC3339Nano), e.ClosedAt.UTC().Format(time.RFC3339Nano), 0})
	sum := sha256.Sum256(body)
	return sum[:], err
}

// ErrCommandRouteEvidenceInvalid is a CLOSED record that no longer matches its digest.
// Readiness ignores it; closing the route again restarts it at a new generation.
var ErrCommandRouteEvidenceInvalid = errors.New("the route's closure record does not match its evidence digest; close the route again")

func (e CommandRouteExclusion) verifyClosed() error {
	digest, err := e.closureDigest()
	if err != nil || string(digest) != string(e.EvidenceDigest) {
		return ErrCommandRouteEvidenceInvalid
	}
	return nil
}

// component identifies the closure by its generation and digest. Callers verified it.
func (e CommandRouteExclusion) component(part string) controljournal.RouteComponentEvidence {
	return controljournal.RouteComponentEvidence{Route: e.Route, Part: part, Generation: e.Generation, Digest: e.EvidenceDigest}
}

type legacyRouteKey struct{}

// withLegacyRoute marks a claim as taken through one of the routes above, so applyDispatch
// fences it. A reserved handoff never carries it.
func withLegacyRoute(ctx context.Context, route string) context.Context {
	return context.WithValue(ctx, legacyRouteKey{}, route)
}

func legacyRouteOf(ctx context.Context) string {
	route, _ := ctx.Value(legacyRouteKey{}).(string)
	return route
}

// routeLock is taken shared by each legacy claim and exclusively by every change to the
// route's record. It comes before the owner lock in both orders.
//
// 🔴 THE CLAIM MUST READ THE RECORD IN A LATER STATEMENT THAN THE LOCK, UNDER READ
// COMMITTED. That statement's snapshot then postdates the lock grant, which postdates any
// CLOSING commit it waited for. Under a transaction snapshot taken before the wait, the claim
// would read the route as open and commit after the closure counted its SENT rows.
const (
	routeLockShared    = `SELECT current_setting('transaction_isolation') FROM (SELECT pg_advisory_xact_lock_shared(hashtextextended(? || chr(31) || ?, 20270413000051))) l`
	routeLockExclusive = `SELECT current_setting('transaction_isolation') FROM (SELECT pg_advisory_xact_lock(hashtextextended(? || chr(31) || ?, 20270413000051))) l`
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
		return fmt.Errorf("command route fence needs read committed, not %q: %w", isolation, errControlDeferred)
	}
	return nil
}

// fenceLegacyRoute is the claim's side, inside its transaction and before its UPDATE. The lock
// and the read wait at most routeFenceTimeout; the claim's own UPDATE then waits as it always
// did.
func fenceLegacyRoute(tx *gorm.DB, route string, generation *int64) error {
	return underRouteLock(tx, route, func(tenant string) error { return readOpenRoute(tx, tenant, route, generation) })
}

func underRouteLock(tx *gorm.DB, route string, read func(tenant string) error) error {
	tenant, ok := core.TenantFromContext(tx.Statement.Context)
	if !ok || tenant == "" || core.IsSystemContext(tx.Statement.Context) || !commandRoute(route) {
		return errControlDeferred
	}
	if tx.Dialector.Name() == "postgres" {
		var previous string
		if err := tx.Raw(routeFenceTimeoutRead).Row().Scan(&previous); err != nil {
			return err
		}
		if err := tx.Exec(routeFenceTimeoutSet, routeFenceTimeout).Error; err != nil {
			return err
		}
		if err := lockRoute(tx, tenant, route, false); err != nil {
			return routeFenceError(err)
		}
		if err := read(tenant); err != nil {
			return routeFenceError(err)
		}
		return tx.Exec(routeFenceTimeoutRestore, previous).Error
	}
	// Single-connection SQLite fixtures exercise the read, never lock semantics.
	return read(tenant)
}

func readOpenRoute(tx *gorm.DB, tenant, route string, generation *int64) error {
	var row CommandRouteExclusion
	result := routeRecords(tx, route).Where("tenant_id = ? AND route = ?", tenant, route).Limit(1).Find(&row)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 0 && (row.State != RouteOpen || row.Generation <= 0) {
		return ErrCommandRouteExcluded
	}
	*generation = row.Generation
	return nil
}

// The fence bounds its own waits, then puts the transaction's setting back before the UPDATE.
const (
	routeFenceTimeoutRead    = `SELECT current_setting('lock_timeout')`
	routeFenceTimeoutSet     = `SELECT set_config('lock_timeout', ?, true)`
	routeFenceTimeoutRestore = routeFenceTimeoutSet
)

func routeFenceError(err error) error {
	if rdb.IsLockNotAvailable(err) {
		return errors.Join(ErrCommandRouteBusy, err)
	}
	return err
}

// routeChange runs fn under the route's exclusive lock, and the owner lock too when
// asked, on the database clock and against the tenant's current binding.
func (api *Api) routeChange(ctx context.Context, route string, owner bool,
	fn func(tx *gorm.DB, row *CommandRouteExclusion, now time.Time, key dispatchTenantEpoch) error) (CommandRouteExclusion, error) {
	var row CommandRouteExclusion
	if !routeExclusionEnabled {
		return row, ErrCommandRouteClosureUnavailable
	}
	if !commandRoute(route) {
		return row, errControlDeferred
	}
	err := api.commandRouteTransaction(ctx, []string{route}, owner, func(tx *gorm.DB, now time.Time, key dispatchTenantEpoch) error {
		if err := lockCommandRouteRecord(tx, key, route, &row); err != nil {
			return err
		}
		return fn(tx, &row, now, key)
	})
	return row, err
}

func lockCommandRouteRecord(tx *gorm.DB, key dispatchTenantEpoch, route string, row *CommandRouteExclusion) error {
	return routeRecords(tx, route).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND route = ?", key.tenant, route).Limit(1).Find(row).Error
}

// All routes in a call must use the same closure table. Take their locks before the owner
// lock, as legacy claims and single-route transitions do.
func (api *Api) commandRouteTransaction(ctx context.Context, routes []string, owner bool,
	fn func(*gorm.DB, time.Time, dispatchTenantEpoch) error) error {
	if !routeExclusionEnabled {
		return ErrCommandRouteClosureUnavailable
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return errControlDeferred
	}
	db := api.RDB.DB(ctx)
	// The record is only evidence once committed, and the route protocol needs its own
	// read committed transaction.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested || db.Dialector.Name() != "postgres" {
		return errControlDeferred
	}
	placement := api.RDB.EvidencePlacementOf(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
			return err
		}
		for _, route := range routes {
			if err := lockRoute(tx, tenant, route, true); err != nil {
				return err
			}
		}
		if owner {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error; err != nil {
				return err
			}
		}
		// Protect the absence of a purge row: plant and lift both write this table.
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		check := CheckControlRouteExclusions
		if routes[0] == RouteHTTPPull {
			check = checkHTTPPullExclusions
		}
		if err := check(tx); err != nil {
			return errors.Join(errControlDeferred, err)
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, now)
		if err != nil {
			return err
		}
		key := dispatchEpoch(tenant, placement, inc)
		if !key.historyKnown() {
			return errControlDeferred
		}
		return fn(tx, now.UTC().Truncate(time.Microsecond), key)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err == nil && api.RDB.EvidencePlacementOf(ctx) != placement {
		err = controljournal.ErrStoreUnavailable
	}
	return err
}

// CloseCommandRoute starts refusing the route for the context's tenant. When it returns,
// every claim that took the route has committed, and no later one can. A record already
// closing or closed under the current binding is returned as it is. One left by an earlier
// placement or incarnation is restarted at a new generation: the refusal never lapses.
// While an activation relies on the record it cannot be replaced. The owner lock keeps
// that true between an activation's own read of it and its commit. Only a replacement
// takes that lock: cancellations and new commands would wait on it.
func (api *Api) CloseCommandRoute(ctx context.Context, route, actor, reason string) (CommandRouteExclusion, error) {
	if !routeExclusionEnabled {
		return CommandRouteExclusion{}, ErrCommandRouteClosureUnavailable
	}
	if !validRouteNote(actor, 256) || !validRouteNote(reason, 1024) {
		return CommandRouteExclusion{}, errControlDeferred
	}
	row, err := api.routeChange(ctx, route, false, closeCommandRoute(route, actor, reason, false))
	if errors.Is(err, errRouteReplaced) {
		return api.routeChange(ctx, route, true, closeCommandRoute(route, actor, reason, true))
	}
	return row, err
}

// errRouteReplaced says a close has to replace a record, which needs the owner lock.
var errRouteReplaced = errors.New("closing again replaces the route's record")

func closeCommandRoute(route, actor, reason string, owned bool) func(*gorm.DB, *CommandRouteExclusion, time.Time, dispatchTenantEpoch) error {
	return func(tx *gorm.DB, row *CommandRouteExclusion, now time.Time, key dispatchTenantEpoch) error {
		// Only a CLOSED record that still matches its digest stands; a corrupted one restarts
		// at a new generation, CLOSING, so the refusal holds while it is settled again.
		if row.TenantId != "" && row.State != RouteOpen && row.boundTo(key) &&
			(row.State != RouteClosed || row.verifyClosed() == nil) {
			return nil
		}
		if row.TenantId != "" && row.State != RouteOpen {
			if !owned {
				return errRouteReplaced
			}
			if fenced, err := routeReopenFenced(tx, key.tenant); err != nil {
				return err
			} else if fenced {
				return ErrCommandRouteFenced
			}
		}
		next := CommandRouteExclusion{TenantId: key.tenant, Route: route, State: RouteClosing,
			Generation: row.Generation + 1, PlacementGroup: int64(key.placement.Group),
			PlacementEpoch: int64(key.placement.Generation), ErasureEpoch: key.epoch,
			ClosingAt: now, Actor: actor, Reason: reason}
		if row.TenantId == "" {
			*row = next
			return routeRecords(tx, route).Create(row).Error
		}
		result := routeRecords(tx, route).Where("tenant_id = ? AND route = ? AND generation = ?",
			key.tenant, route, row.Generation).Select("*").Updates(&next)
		if result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(errControlDeferred, result.Error)
		}
		*row = next
		return nil
	}
}

// SettleCommandRoute finishes HTTP_PULL once no visible pull attempts
// remain on SENT commands. For the other routes it needs no SENT command. A caller
// that took a command through the route holds it while it is SENT, and the refusal keeps
// any new one from being taken through it. The count is tenant-wide, though: the broker and
// HTTP pull keep sending, and nothing here can tell their SENT commands from the route's,
// so it need not fall. A tenant whose commands keep flowing can stay CLOSING; that refuses
// the route and proves nothing, so it fails closed. Settlement needs a moment with nothing
// SENT: every command answered, cancelled or reconciled by the stranded-command pass, and
// none sent meanwhile (no new commands enqueued for the tenant, or its devices quiet).
//
// A caller may still hold a command that has since been answered, expired or cancelled.
// Neither this record nor anything else in this service can recall that; activation
// reports it as earlier deliveries that may still arrive.
func (api *Api) SettleCommandRoute(ctx context.Context, route string) (CommandRouteExclusion, error) {
	return api.routeChange(ctx, route, false, settleCommandRoute(route))
}

func settleCommandRoute(route string) func(*gorm.DB, *CommandRouteExclusion, time.Time, dispatchTenantEpoch) error {
	return func(tx *gorm.DB, row *CommandRouteExclusion, now time.Time, key dispatchTenantEpoch) error {
		if row.TenantId == "" || row.State == RouteOpen || !row.boundTo(key) {
			return errControlDeferred
		}
		if route == RouteHTTPPull {
			n, err := outstandingPullAttempts(tx, key.tenant)
			if err != nil {
				return err
			}
			if n != 0 {
				return &PullDrainingError{Attempts: n}
			}
		}
		if row.State == RouteClosed {
			// A record that no longer matches its digest is no evidence; say so rather than
			// report a settled closure readiness will refuse.
			return row.verifyClosed()
		}
		if route != RouteHTTPPull {
			var sent int64
			if err := tx.Model(&Command{}).Where("tenant_id = ? AND status = ?", key.tenant, CommandSent.String()).
				Count(&sent).Error; err != nil {
				return err
			}
			if sent != 0 {
				return &RouteDrainingError{Sent: sent}
			}
		}
		next := *row
		next.State, next.ClosedAt = RouteClosed, &now
		digest, err := next.closureDigest()
		if err != nil {
			return err
		}
		next.EvidenceDigest = digest
		result := routeRecords(tx, route).Where("tenant_id = ? AND route = ? AND generation = ? AND state = ?",
			key.tenant, route, row.Generation, RouteClosing).
			Updates(map[string]any{"state": RouteClosed, "closed_at": now, "evidence_digest": digest})
		if result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(errControlDeferred, result.Error)
		}
		*row = next
		return nil
	}
}

// routeReopenFenced reports whether an activation could still rely on the closure:
// readiness was read before the stage, and nothing rereads the route before release.
// Only a tenant back in SHADOW, with no stage, no hold and every identity released to
// SHADOW, may reopen.
func routeReopenFenced(tx *gorm.DB, tenant string) (bool, error) {
	for _, q := range []*gorm.DB{
		tx.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant),
		// A returned hold is kept as history; only one still outstanding fences.
		tx.Model(&controljournal.DeliveryHold{}).Where("tenant_id = ? AND returned_epoch IS NULL", tenant),
		tx.Model(&controljournal.Policy{}).Where("tenant_id = ? AND (effective <> ? OR activation_epoch IS NOT NULL)", tenant, control.ModeShadow),
		tx.Model(&commandIdentity{}).Where("tenant_id = ? AND (state <> ? OR target <> ?)", tenant, controljournal.OwnerReleased, control.ModeShadow),
	} {
		var n int64
		if err := q.Count(&n).Error; err != nil || n != 0 {
			return true, err
		}
	}
	return false, nil
}

// ReopenCommandRoute lifts the refusal. It keeps the record, so the next closure starts at
// a new generation and a reader can tell the two apart.
func (api *Api) ReopenCommandRoute(ctx context.Context, route, actor, reason string) (CommandRouteExclusion, error) {
	if !validRouteNote(actor, 256) || !validRouteNote(reason, 1024) {
		return CommandRouteExclusion{}, errControlDeferred
	}
	return api.routeChange(ctx, route, true, func(tx *gorm.DB, row *CommandRouteExclusion, now time.Time, key dispatchTenantEpoch) error {
		if row.TenantId == "" || row.State == RouteOpen {
			return nil
		}
		fenced, err := routeReopenFenced(tx, key.tenant)
		if err != nil {
			return err
		}
		if fenced {
			return ErrCommandRouteFenced
		}
		result := routeRecords(tx, route).Where("tenant_id = ? AND route = ? AND generation = ? AND state = ?",
			key.tenant, route, row.Generation, row.State).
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

// excludedCommandRoutes reads the CLOSED records bound to key. Only these clear a route
// in readiness; CLOSING and stale records leave its blocker in place.
func excludedCommandRoutes(tx *gorm.DB, key dispatchTenantEpoch) (map[string]CommandRouteExclusion, error) {
	out := map[string]CommandRouteExclusion{}
	// A build that cannot close a route has no record to read.
	if !routeExclusionEnabled || (tx.Dialector.Name() != "postgres" && !tx.Migrator().HasTable(&CommandRouteExclusion{})) {
		return out, nil
	}
	var rows []CommandRouteExclusion
	if err := tx.Where("tenant_id = ? AND state = ?", key.tenant, RouteClosed).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		digest, err := r.closureDigest()
		if err != nil || !r.boundTo(key) || string(digest) != string(r.EvidenceDigest) {
			continue
		}
		out[r.Route] = r
	}
	if len(out) != 0 && tx.Dialector.Name() == "postgres" {
		if err := CheckControlRouteExclusions(tx); err != nil {
			return nil, errors.Join(errControlDeferred, err)
		}
	}
	return out, nil
}
