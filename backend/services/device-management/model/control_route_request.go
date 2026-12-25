// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// requestedDeviceRoutes are the routes a claims request closes and reopens here.
var requestedDeviceRoutes = []string{RouteHTTPPull, RouteDesiredConfiguration, RouteMQTT5}

// routeUsersListed bounds the users a check names.
const routeUsersListed = 20

// SampleRoutesLeftClosed is the scrape of the routes left closed.
func (api *Api) SampleRoutesLeftClosed() []core.GaugeSample {
	return cj.RoutesLeftClosed(api.RDB.Database, &DeviceRouteExclusion{})
}

// AnswerRoutes serves user-management's check, closure and reopening of this
// service's command routes.
func (api *Api) AnswerRoutes(ctx context.Context, process *cj.OwnerProcess, request []byte) ([]byte, error) {
	if !attributeClaimsEnabled {
		return nil, errControlDeferred
	}
	return process.AnswerRoutes(request, func(q cj.RouteControl) ([]cj.RouteState, error) {
		return api.controlRoutes(core.WithTenant(ctx, q.Tenant), q)
	})
}

// routeUsers names what would lose the route. MQTT 5 sessions are not stored
// here, so that route says so instead of naming an incomplete list.
func (api *Api) routeUsers(ctx context.Context, tenant string) (map[string]cj.RouteState, error) {
	out := map[string]cj.RouteState{
		RouteMQTT5: {Note: "every MQTT 5 connection of the tenant stops; the devices using MQTT 5 cannot be listed"},
	}
	db := api.RDB.DB(ctx)
	revisions := db.Model(&DeviceConfigurationRevision{}).Select("device_id").Where("tenant_id = ?", tenant)
	for route, query := range map[string]func() *gorm.DB{
		RouteHTTPPull: func() *gorm.DB { return routeOpeners(db, RouteHTTPPull, tenant) },
		RouteDesiredConfiguration: func() *gorm.DB {
			return db.Model(&Device{}).Where("id IN (?) AND tenant_id = ?", revisions, tenant)
		},
	} {
		var state cj.RouteState
		if err := query().Count(&state.Total).Error; err != nil {
			return nil, err
		}
		if err := query().Order("token").Limit(routeUsersListed).Pluck("token", &state.Users).Error; err != nil {
			return nil, err
		}
		if route == RouteHTTPPull && state.Total > 0 {
			state.Refusal = "these device types still use the HTTP_PULL command channel; move them to PUBLISH first"
		}
		out[route] = state
	}
	return out, nil
}

func (api *Api) controlRoutes(ctx context.Context, q cj.RouteControl) ([]cj.RouteState, error) {
	users, err := api.routeUsers(ctx, q.Tenant)
	if err != nil {
		return nil, err
	}
	// A device type on HTTP_PULL refuses the closure of every route here, not only its own.
	closing := q.Verb == cj.RouteClose && users[RouteHTTPPull].Refusal == ""
	out := make([]cj.RouteState, 0, len(requestedDeviceRoutes))
	redeliver := false
	for _, route := range requestedDeviceRoutes {
		var row DeviceRouteExclusion
		var note, fenced string
		switch {
		case q.Verb == cj.RouteOpen:
			// Only what a request for enforcement closed is its to reopen.
			if row, err = api.routeChange(ctx, route, false, func(*gorm.DB, *DeviceRouteExclusion, time.Time, routeBinding) error { return nil }); err == nil && strings.HasPrefix(row.Reason, cj.RouteRequestReason) {
				redeliver = redeliver || route == RouteDesiredConfiguration && row.State != RouteOpen
				row, err = api.ReopenDeviceRoute(ctx, route, q.Actor, q.Reason)
			}
		case closing:
			if row, err = api.CloseDeviceRoute(ctx, route, q.Actor, q.Reason); err == nil {
				var settled DeviceRouteExclusion
				var draining *RouteDrainingError
				var leased *RouteLeaseDrainingError
				switch settled, err = api.SettleDeviceRoute(ctx, route); {
				case err == nil:
					row = settled
				case errors.As(err, &draining) || errors.As(err, &leased):
					note, err = err.Error(), nil
				case errors.Is(err, errControlDeferred):
					note, err = "waiting for unfinished deliveries", nil
				}
			} else if errors.Is(err, ErrDeviceRouteFenced) {
				fenced, err = cj.RouteFencedRefusal, nil
			}
		default:
			row, err = api.routeChange(ctx, route, false, func(*gorm.DB, *DeviceRouteExclusion, time.Time, routeBinding) error { return nil })
		}
		if err != nil {
			return nil, err
		}
		state := cj.RouteState{Route: route, State: row.State}
		if state.State == "" {
			state.State = RouteOpen
		}
		if q.Verb != cj.RouteOpen {
			u := users[route]
			state.Users, state.Total, state.Refusal, state.Note = u.Users, u.Total, u.Refusal, u.Note
			if note != "" {
				state.Note = note
			}
			if fenced != "" {
				state.Refusal = fenced
			}
		}
		if state.State != RouteOpen {
			state.Since = row.ClosingAt.UTC()
		}
		out = append(out, state)
	}
	// After the loop, so that MQTT 5 devices can connect again too.
	if redeliver {
		api.redeliverConfiguration(ctx)
	}
	return out, nil
}
