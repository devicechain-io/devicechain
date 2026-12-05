// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-dashboard-management/model"
	gql "github.com/graph-gophers/graphql-go"
)

type dashboardShareLinkResolver struct{ link *model.DashboardShareLink }

func (r *dashboardShareLinkResolver) ID() gql.ID { return gql.ID(r.link.ID) }

func (r *dashboardShareLinkResolver) CustomerToken() string { return r.link.CustomerToken }

func (r *dashboardShareLinkResolver) Version() int32 { return r.link.Version }

func (r *dashboardShareLinkResolver) CreatedAt() string {
	return r.link.CreatedAt.Format(time.RFC3339Nano)
}

func (r *dashboardShareLinkResolver) ExpiresAt() string {
	return r.link.ExpiresAt.Format(time.RFC3339Nano)
}

func (r *dashboardShareLinkResolver) RevokedAt() *string {
	if r.link.RevokedAt == nil {
		return nil
	}
	text := r.link.RevokedAt.Format(time.RFC3339Nano)
	return &text
}

type createdDashboardShareLinkResolver struct {
	link *dashboardShareLinkResolver
	url  string
}

func (r *createdDashboardShareLinkResolver) Link() *dashboardShareLinkResolver { return r.link }

func (r *createdDashboardShareLinkResolver) URL() string { return r.url }

func (r *SchemaResolver) DashboardShareLinks(ctx context.Context, args struct {
	DashboardToken string
	Offset         *int32
}) ([]*dashboardShareLinkResolver, error) {
	var offset int32
	if args.Offset != nil {
		offset = *args.Offset
	}
	links, err := r.GetApi(ctx).DashboardShareLinks(ctx, args.DashboardToken, offset)
	if err != nil {
		return nil, err
	}
	result := make([]*dashboardShareLinkResolver, 0, len(links))
	for i := range links {
		result = append(result, &dashboardShareLinkResolver{link: &links[i]})
	}
	return result, nil
}

func (r *SchemaResolver) CreateDashboardShareLink(ctx context.Context, args struct {
	DashboardToken string
	CustomerToken  string
	Version        int32
	TTLSeconds     *int32
}) (*createdDashboardShareLinkResolver, error) {
	link, url, err := r.GetApi(ctx).CreateDashboardShareLink(ctx, args.DashboardToken, args.CustomerToken, args.Version, args.TTLSeconds)
	if err != nil {
		return nil, err
	}
	return &createdDashboardShareLinkResolver{link: &dashboardShareLinkResolver{link: link}, url: url}, nil
}

func (r *SchemaResolver) RevokeDashboardShareLink(ctx context.Context, args struct {
	ID gql.ID
}) (*dashboardShareLinkResolver, error) {
	link, err := r.GetApi(ctx).RevokeDashboardShareLink(ctx, string(args.ID))
	if err != nil {
		return nil, err
	}
	return &dashboardShareLinkResolver{link: link}, nil
}
