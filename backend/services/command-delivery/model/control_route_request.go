// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// requestedCommandRoutes are the routes a claims request closes and reopens here.
var requestedCommandRoutes = []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull}

// SampleRoutesLeftClosed is the scrape of the routes left closed.
func (api *Api) SampleRoutesLeftClosed() []core.GaugeSample {
	return cj.RoutesLeftClosed(api.RDB.Database, &CommandRouteExclusion{}, &httpPullExclusion{})
}

// AnswerRoutes serves user-management's check, closure and reopening of this
// service's command routes.
func (api *Api) AnswerRoutes(ctx context.Context, process *cj.OwnerProcess, request []byte) ([]byte, error) {
	if !api.checksControl() {
		return nil, errControlDeferred
	}
	return process.AnswerRoutes(request, func(q cj.RouteControl) ([]cj.RouteState, error) {
		return api.controlRoutes(core.WithTenant(ctx, q.Tenant), q)
	})
}

func (api *Api) controlRoutes(ctx context.Context, q cj.RouteControl) ([]cj.RouteState, error) {
	var history string
	var sent int64
	consistent := false
	err := api.commandRouteTransaction(ctx, []string{RouteMarkCommandSent}, false, func(tx *gorm.DB, _ time.Time, key dispatchTenantEpoch) (err error) {
		if history, err = externalHistoryState(tx, key); err != nil {
			return err
		}
		if consistent, err = lorawanHistoryConsistent(tx, key.tenant); err != nil {
			return err
		}
		return tx.Model(&Command{}).Where("tenant_id = ? AND status = ?", key.tenant, CommandSent.String()).Count(&sent).Error
	})
	if err != nil {
		return nil, err
	}
	// Closing cannot help a tenant an outside transport may already hold commands for.
	refusal := ""
	if history != externalClean || !consistent {
		refusal = "this tenant's command history does not show that no outside transport holds a command"
	}
	out := make([]cj.RouteState, 0, len(requestedCommandRoutes))
	for _, route := range requestedCommandRoutes {
		var row CommandRouteExclusion
		refused, note := refusal, ""
		switch {
		case q.Verb == cj.RouteOpen:
			// Only what a request for enforcement closed is its to reopen.
			if row, err = api.routeChange(ctx, route, false, func(*gorm.DB, *CommandRouteExclusion, time.Time, dispatchTenantEpoch) error { return nil }); err == nil && strings.HasPrefix(row.Reason, cj.RouteRequestReason) {
				row, err = api.ReopenCommandRoute(ctx, route, q.Actor, q.Reason)
			}
		case q.Verb == cj.RouteClose && refusal == "":
			if row, err = api.CloseCommandRoute(ctx, route, q.Actor, q.Reason); err == nil {
				var settled CommandRouteExclusion
				var draining *RouteDrainingError
				var pulling *PullDrainingError
				switch settled, err = api.SettleCommandRoute(ctx, route); {
				case err == nil:
					row = settled
				case errors.As(err, &draining):
					err = nil
				case errors.As(err, &pulling):
					note, err = err.Error(), nil
				}
			} else if errors.Is(err, ErrCommandRouteFenced) {
				refused, err = cj.RouteFencedRefusal, nil
			}
		default:
			row, err = api.routeChange(ctx, route, false, func(*gorm.DB, *CommandRouteExclusion, time.Time, dispatchTenantEpoch) error { return nil })
		}
		if err != nil {
			return nil, err
		}
		state := cj.RouteState{Route: route, State: row.State, Refusal: refused, Note: note}
		if state.State == "" {
			state.State = RouteOpen
		}
		if route != RouteHTTPPull && state.State != RouteClosed && q.Verb != cj.RouteOpen && sent > 0 {
			state.Total, state.Note = sent, fmt.Sprintf("closes once no command is SENT; %d are now, which can take long on a busy tenant", sent)
		}
		if state.State != RouteOpen {
			state.Since = row.ClosingAt.UTC()
		}
		out = append(out, state)
	}
	return out, nil
}
