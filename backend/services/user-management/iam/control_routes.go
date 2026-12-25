// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The routes a request for enforcement closes itself, with what closing each
// costs the tenant for as long as it enforces. Every other route blocks.
var routeCosts = map[string]string{
	"MARK_COMMAND_SENT":        "transports that take commands with markCommandSent are refused",
	"CONFIRM_COMMAND_DISPATCH": "transports that confirm a send with confirmCommandDispatch are refused",
	"HTTP_PULL":                "devices can no longer pull commands over HTTP, and their acknowledgements are refused",
	"DESIRED_CONFIGURATION":    "desired configuration is no longer pushed to devices",
	"MQTT5":                    "MQTT 5 device connections stop",
	"OTA":                      "firmware updates and downloads are refused",
}

const (
	confirmRouteClosures = "CONFIRM_ROUTE_CLOSURES"
	closingRoutes        = "CLOSING_ROUTES"
	routesClosed         = "ROUTES_CLOSED"
	routeCallTimeout     = 5 * time.Second
)

// censusRetry outlasts the least time an owner leaves between two evidence reads.
var censusRetry = cj.ReadinessSpacing + 100*time.Millisecond

// Device-management first: it holds the one hard refusal.
var routeOwners = []string{cj.DeviceManagement, cj.CommandDelivery, cj.UpdateManagement}

type ownedRoute struct {
	owner string
	cj.RouteState
}

// closableBlockers reports whether closing routes could clear every blocker.
// The adapter routes are proven only once both command routes are closed, so
// their blockers count as cleared by those closures and not otherwise.
func closableBlockers(blockers []cj.ReadinessBlocker) bool {
	closable, adapters, commandRoutes := false, false, false
	for _, b := range blockers {
		route, ok := strings.CutSuffix(b.Code, "_EXCLUSION_UNPROVEN")
		switch {
		case !ok:
			return false
		case route == "LORAWAN" || route == "LWM2M" || route == "SPARKPLUG":
			adapters = true
		case routeCosts[route] == "":
			return false
		default:
			closable = true
			commandRoutes = commandRoutes || route == "MARK_COMMAND_SENT" || route == "CONFIRM_COMMAND_DISPATCH"
		}
	}
	return closable && (!adapters || commandRoutes)
}

// settledCensus reads the census for a request for enforcement. An owner allows
// one evidence read a second, so a read that came too soon after another is
// taken once more instead of refusing the request.
func (c *Coordinator) settledCensus(ctx context.Context, tenant string, revision int64) claimreadiness.Census {
	census := c.census(ctx, tenant, revision)
	if !slices.ContainsFunc(census.Blockers, func(b cj.ReadinessBlocker) bool { return b.Code == "STORE_EVIDENCE_UNAVAILABLE" }) {
		return census
	}
	select {
	case <-ctx.Done():
		return census
	case <-time.After(censusRetry):
		return c.census(ctx, tenant, revision)
	}
}

// askRoutes asks every owner in the census. It reads only who the owners are,
// so the caller passes a census it already has.
func (c *Coordinator) askRoutes(ctx context.Context, census claimreadiness.Census, tenant, verb, actor, requestID, reason string) ([]ownedRoute, error) {
	// The marker is how reopening tells a request's closures from any other.
	note := cj.RouteRequestReason + requestID + ": " + reason
	note = strings.ToValidUTF8(note[:min(len(note), 1024)], "")
	var out []ownedRoute
	var failed error
	for _, area := range routeOwners {
		call, cancel := context.WithTimeout(ctx, routeCallTimeout)
		states, err := c.routes(call, census, area, cj.RouteControl{Verb: verb, Tenant: tenant, RequestID: requestID, Actor: actor, Reason: note})
		cancel()
		if err != nil {
			// Reopening still tries the other owner.
			failed = errors.Join(failed, fmt.Errorf("%s routes: %w", area, err))
			if verb != cj.RouteOpen {
				return nil, failed
			}
			continue
		}
		for _, s := range states {
			out = append(out, ownedRoute{area, s})
		}
	}
	return out, failed
}

// reopenRoutes lifts what a request for enforcement closed for the tenant. The
// owners refuse while anything could still rely on a closure. It is repeatable,
// and quick when nothing is closed.
func (c *Coordinator) reopenRoutes(ctx context.Context, tenant, actor, requestID, reason string, revision int64) error {
	if c.routes == nil || !c.armed() {
		return nil
	}
	_, err := c.askRoutes(ctx, c.census(ctx, tenant, revision), tenant, cj.RouteOpen, actor, requestID, reason)
	return err
}

// requestable reports whether a new enforcement request could be recorded now.
// Nothing is closed for a request that would be refused.
func (c *Coordinator) requestable(ctx context.Context, in ControlRequest, key journalKey) error {
	return c.store.advanceActivation(ctx, key, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ activationPlace) error {
		var last journalRequest
		if err := tx.Where("tenant_id = ? AND incarnation = ?", in.Tenant, key.incarnation).Order("epoch DESC").
			Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&last).Error; err != nil {
			return err
		}
		var tenant Tenant
		if err := tx.First(&tenant, key.incarnation).Error; err != nil {
			return err
		}
		if !in.current(p) || in.ExpectedEffectiveRevision == 0 {
			return ErrControlAdmissionPolicyRevision
		}
		if !tenant.Enabled || p.Requested == control.ModeEnforce || last.Epoch != 0 && last.FinishedAt == nil {
			return errActivationFenced
		}
		return nil
	})
}

// closeRoutes closes what stands between the tenant and enforcement, once the
// operator has seen what that costs. A nil status with no error says every
// route is closed and the request can go on.
func (c *Coordinator) closeRoutes(ctx context.Context, in ControlRequest, key journalKey, census claimreadiness.Census, blockers []cj.ReadinessBlocker) (*ControlStatus, error) {
	if err := c.requestable(ctx, in, key); err != nil {
		return nil, err
	}
	status := func(phase string, found []cj.ReadinessBlocker) *ControlStatus {
		return &ControlStatus{Tenant: in.Tenant, RequestID: in.RequestID, Phase: phase, Target: in.Target,
			Effective: control.ModeShadow, Revision: in.ExpectedEffectiveRevision, Blockers: found}
	}
	ask := func(verb string) ([]ownedRoute, error) {
		return c.askRoutes(ctx, census, in.Tenant, verb, in.Actor, in.RequestID, in.Reason)
	}
	routes, err := ask(cj.RouteCheck)
	if err != nil {
		return nil, err
	}
	var refused, will []cj.ReadinessBlocker
	for _, r := range routes {
		if r.Refusal != "" {
			refused = append(refused, cj.ReadinessBlocker{Area: r.owner, Code: "ROUTE_CLOSURE_REFUSED", Subject: describeRoute(r, r.Refusal)})
		} else if r.State != "CLOSED" {
			will = append(will, cj.ReadinessBlocker{Area: r.owner, Code: "ROUTE_WILL_CLOSE", Subject: describeRoute(r, routeCosts[r.Route])})
		}
	}
	if len(refused) > 0 {
		return status("BLOCKED", append(blockers, refused...)), nil
	}
	if len(will) == 0 {
		return nil, nil
	}
	if !in.ConfirmRouteClosures {
		return status(confirmRouteClosures, will), nil
	}
	if routes, err = ask(cj.RouteClose); err != nil {
		return nil, err
	}
	var waiting []cj.ReadinessBlocker
	for _, r := range routes {
		// An owner can refuse at the close what its check could not see.
		if r.Refusal != "" {
			refused = append(refused, cj.ReadinessBlocker{Area: r.owner, Code: "ROUTE_CLOSURE_REFUSED", Subject: describeRoute(r, r.Refusal)})
		} else if r.State != "CLOSED" {
			waiting = append(waiting, cj.ReadinessBlocker{Area: r.owner, Code: "ROUTE_CLOSING", Subject: describeRoute(r, r.Note)})
		}
	}
	if len(refused) > 0 {
		return status("BLOCKED", append(blockers, refused...)), nil
	}
	if len(waiting) > 0 {
		return status(closingRoutes, waiting), nil
	}
	return nil, nil
}

func describeRoute(r ownedRoute, text string) string {
	out := r.Route + ": " + text
	if r.Total > 0 && len(r.Users) > 0 {
		out += fmt.Sprintf(" (%d: %s)", r.Total, strings.Join(r.Users, ", "))
	}
	if !r.Since.IsZero() {
		out += " since " + r.Since.Format(time.RFC3339)
	}
	if r.Note != "" && r.Note != text {
		out += "; " + r.Note
	}
	return out
}

// ClosedRoute is one route an owner does not have open.
type ClosedRoute struct {
	Area, Route, State, Cost string
	Since                    time.Time
}

// ClosedRoutes asks both owners what they do not have open for the tenant. A
// build that cannot close a route has none.
func (c *Coordinator) ClosedRoutes(ctx context.Context, tenant string) ([]ClosedRoute, error) {
	if c.routes == nil || !c.armed() {
		return nil, nil
	}
	row, err := c.Status(ctx, tenant)
	if err != nil {
		return nil, err
	}
	var revision int64
	if row != nil {
		revision = row.Revision
	}
	routes, err := c.askRoutes(ctx, c.census(ctx, tenant, revision), tenant, cj.RouteCheck, "status", "status", "read")
	var out []ClosedRoute
	for _, r := range routes {
		if r.State != "OPEN" {
			out = append(out, ClosedRoute{r.owner, r.Route, r.State, routeCosts[r.Route], r.Since})
		}
	}
	return out, err
}

// StatusWithRoutes is Status, naming every route still closed when no
// enforcement is under way, so a closure that was left behind is found.
func (c *Coordinator) StatusWithRoutes(ctx context.Context, tenant string) (*ControlStatus, error) {
	out, err := c.Status(ctx, tenant)
	if err != nil || c.routes == nil || !c.armed() || out != nil && (out.Target != control.ModeShadow || out.Phase != completeActivation && out.Phase != abortedActivation) {
		return out, err
	}
	var revision int64
	if out != nil {
		revision = out.Revision
	}
	routes, failed := c.askRoutes(ctx, c.census(ctx, tenant, revision), tenant, cj.RouteCheck, "status", "status", "read")
	var left []cj.ReadinessBlocker
	for _, r := range routes {
		if r.State != "OPEN" {
			left = append(left, cj.ReadinessBlocker{Area: r.owner, Code: "ROUTE_" + r.State, Subject: describeRoute(r, routeCosts[r.Route])})
		}
	}
	if failed != nil {
		left = append(left, cj.ReadinessBlocker{Area: cj.UserManagement, Code: "ROUTE_STATE_UNAVAILABLE"})
	}
	if len(left) == 0 {
		return out, nil
	}
	if out == nil {
		out = &ControlStatus{Tenant: tenant, Phase: routesClosed, Target: control.ModeShadow, Effective: control.ModeShadow, Revision: revision}
	}
	out.Blockers = append(out.Blockers, left...)
	return out, nil
}
