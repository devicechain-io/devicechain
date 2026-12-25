// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-update-management/model"
)

// ControlAdmissionReadinessEvidence answers user-management's readiness census with this
// store's one route: firmware updates.
func (r *SchemaResolver) ControlAdmissionReadinessEvidence(ctx context.Context, args struct{ ProbeOnly bool }) (*controljournal.ReadinessEvidenceResolver, error) {
	tenant, err := controljournal.AuthorizeReadinessEvidence(ctx, controljournal.UpdateManagement)
	if err != nil {
		return nil, err
	}
	out := controljournal.ReadinessProbe(tenant)
	out.CanEnforce = control.Enforced
	if !args.ProbeOnly {
		api, err := r.GetApi(ctx)
		if err != nil {
			return nil, err
		}
		route, err := api.ReadFirmwareRoute(ctx)
		if err != nil {
			return nil, err
		}
		out.Routes = []controljournal.RouteEvidence{{Route: "OTA", Excluded: route.Closed != nil}}
		if route.Closed != nil {
			out.RouteComponents = []controljournal.RouteComponentEvidence{*route.Closed}
			out.Floor = strconv.FormatInt(route.Floor, 10)
		}
	}
	return &controljournal.ReadinessEvidenceResolver{Evidence: out}, nil
}

type firmwareRouteResolver struct {
	route model.FirmwareRoute
	note  string
}

func (r *firmwareRouteResolver) State() string { return r.route.State }
func (r *firmwareRouteResolver) Note() string  { return r.note }
func (r *firmwareRouteResolver) Since() string {
	if r.route.Since.IsZero() {
		return ""
	}
	return r.route.Since.Format(time.RFC3339Nano)
}

// ControlFirmwareRoute reports, closes or reopens firmware updates for the tenant of a
// request signed for this pod by user-management's readiness issuer.
func (r *SchemaResolver) ControlFirmwareRoute(ctx context.Context, args struct{ Verb, Actor, Reason string }) (*firmwareRouteResolver, error) {
	if _, err := controljournal.AuthorizeReadinessEvidence(ctx, controljournal.UpdateManagement); err != nil {
		return nil, err
	}
	api, err := r.GetApi(ctx)
	if err != nil {
		return nil, err
	}
	route, note, err := api.ControlFirmwareRoute(ctx, args.Verb, args.Actor, args.Reason)
	if err != nil {
		return nil, err
	}
	return &firmwareRouteResolver{route, note}, nil
}
