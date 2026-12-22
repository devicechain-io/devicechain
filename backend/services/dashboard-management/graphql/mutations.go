// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strings"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
)

// CreateDashboard creates a new dashboard.
func (r *SchemaResolver) CreateDashboard(ctx context.Context, args struct {
	Request model.DashboardCreateRequest
}) (*DashboardResolver, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	created, err := api.CreateDashboard(ctx, &args.Request)
	if err != nil {
		return nil, err
	}
	return &DashboardResolver{M: *created, S: r, C: ctx}, nil
}

// UpdateDashboard applies a partial update to the dashboard (draft) with the given
// token: an omitted field is left alone, a sent one is written, an explicit null clears
// it (definition refuses one). The token argument is the only thing that names the row —
// DashboardUpdateRequest carries none. expectedUpdatedAt, when supplied, is an
// optimistic-concurrency precondition.
func (r *SchemaResolver) UpdateDashboard(ctx context.Context, args struct {
	Token             string
	Request           model.DashboardUpdateRequest
	ExpectedUpdatedAt *string
	ClearSettings     *[]model.DashboardSetting
}) (*DashboardResolver, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	var clears []model.DashboardSetting
	if args.ClearSettings != nil {
		clears = *args.ClearSettings
	}
	updated, err := api.UpdateDashboard(ctx, args.Token, &args.Request, args.ExpectedUpdatedAt, clears...)
	if err != nil {
		return nil, err
	}
	return &DashboardResolver{M: *updated, S: r, C: ctx}, nil
}

// PublishDashboard freezes the current draft into a new immutable version.
func (r *SchemaResolver) PublishDashboard(ctx context.Context, args struct {
	Token             string
	Label             *string
	Description       *string
	ExpectedUpdatedAt *string
}) (*DashboardPublicationResolver, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	version, dash, err := api.PublishDashboard(ctx, args.Token, args.Label, args.Description, publisher(ctx), args.ExpectedUpdatedAt)
	if err != nil {
		return nil, err
	}
	return &DashboardPublicationResolver{V: *version, D: *dash, S: r, C: ctx}, nil
}

// ActivateDashboardVersion makes an existing version the one viewers are served, leaving
// the draft untouched.
func (r *SchemaResolver) ActivateDashboardVersion(ctx context.Context, args struct {
	Token   string
	Version int32
}) (*DashboardSummaryResolver, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return nil, err
	}

	dash, err := r.GetApi(ctx).ActivateDashboardVersion(ctx, args.Token, args.Version)
	if err != nil {
		return nil, err
	}
	return &DashboardSummaryResolver{M: *dash, S: r, C: ctx}, nil
}

// RollbackDashboard re-drafts a published version into the dashboard. expectedUpdatedAt,
// when supplied, is the optimistic-concurrency precondition UpdateDashboard offers.
func (r *SchemaResolver) RollbackDashboard(ctx context.Context, args struct {
	Token             string
	Version           int32
	ExpectedUpdatedAt *string
}) (*DashboardResolver, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	updated, err := api.RollbackDashboard(ctx, args.Token, args.Version, args.ExpectedUpdatedAt)
	if err != nil {
		return nil, err
	}
	return &DashboardResolver{M: *updated, S: r, C: ctx}, nil
}

// publisher is the identity string recorded on a published version: the caller's
// username, falling back to email (identity tokens carry email, tenant tokens a
// username). Empty when unauthenticated (the resolver is already auth-gated).
func publisher(ctx context.Context) string {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return ""
	}
	if claims.Username != "" {
		return claims.Username
	}
	return claims.Email
}

// ShareDashboard replaces the customers and groups the dashboard is shared with (ADR-081). It is an
// author's decision about who may see a dashboard, so it is dashboard:write and refused to a
// member limited to part of the tenant: a customer's user does not decide what other
// customers see.
func (r *SchemaResolver) ShareDashboard(ctx context.Context, args struct {
	Token   string
	Anchors []struct {
		Kind  string
		Token string
	}
}) (*DashboardResolver, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return nil, err
	}
	anchors := make([]string, 0, len(args.Anchors))
	for _, a := range args.Anchors {
		anchors = append(anchors, strings.ToLower(a.Kind)+":"+a.Token)
	}
	dash, err := r.GetApi(ctx).ShareDashboard(ctx, args.Token, anchors)
	if err != nil {
		return nil, err
	}
	return &DashboardResolver{M: *dash, S: r, C: ctx}, nil
}

// DeleteDashboard deletes the dashboard with the given token.
func (r *SchemaResolver) DeleteDashboard(ctx context.Context, args struct {
	Token string
}) (bool, error) {
	if err := auth.Authorize(ctx, auth.DashboardWrite); err != nil {
		return false, err
	}

	api := r.GetApi(ctx)
	return api.DeleteDashboard(ctx, args.Token)
}
