// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-dashboard-management/model"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
)

// DashboardShareLinkResolver serves one public share link's metadata. It never serves the
// credential's digest, the issuer's grant, the payload or the manifest.
type DashboardShareLinkResolver struct{ M model.DashboardShareLink }

func (r *DashboardShareLinkResolver) ID() gql.ID             { return gql.ID(r.M.ID) }
func (r *DashboardShareLinkResolver) DashboardToken() string { return r.M.DashboardToken }
func (r *DashboardShareLinkResolver) Version() int32         { return r.M.Version }
func (r *DashboardShareLinkResolver) CustomerToken() string  { return r.M.CustomerToken }
func (r *DashboardShareLinkResolver) Issuer() string         { return r.M.Issuer }
func (r *DashboardShareLinkResolver) CreatedAt() string      { return *util.FormatTime(r.M.CreatedAt) }
func (r *DashboardShareLinkResolver) ExpiresAt() string      { return *util.FormatTime(r.M.ExpiresAt) }
func (r *DashboardShareLinkResolver) RevokedReason() *string { return r.M.RevokedReason }
func (r *DashboardShareLinkResolver) RevokedAt() *string {
	if r.M.RevokedAt == nil {
		return nil
	}
	return util.FormatTime(*r.M.RevokedAt)
}

// DashboardShareLinkIssueResolver is a created link and its one-time credential.
type DashboardShareLinkIssueResolver struct {
	link       model.DashboardShareLink
	credential string
}

func (r *DashboardShareLinkIssueResolver) Link() *DashboardShareLinkResolver {
	return &DashboardShareLinkResolver{M: r.link}
}
func (r *DashboardShareLinkIssueResolver) Credential() string { return r.credential }

// DashboardShareLinks lists a dashboard's links. The model enforces who may.
func (r *SchemaResolver) DashboardShareLinks(ctx context.Context, args struct {
	Token  string
	Offset *int32
}) ([]*DashboardShareLinkResolver, error) {
	offset := int32(0)
	if args.Offset != nil {
		offset = *args.Offset
	}
	links, err := r.GetApi(ctx).DashboardShareLinks(ctx, args.Token, offset)
	if err != nil {
		return nil, err
	}
	out := make([]*DashboardShareLinkResolver, 0, len(links))
	for i := range links {
		out = append(out, &DashboardShareLinkResolver{M: links[i]})
	}
	return out, nil
}

// CreateDashboardShareLink issues a link. The model enforces who may.
func (r *SchemaResolver) CreateDashboardShareLink(ctx context.Context, args struct {
	Input struct {
		DashboardToken   string
		CustomerToken    string
		Version          int32
		ExpiresInSeconds *int32
	}
}) (*DashboardShareLinkIssueResolver, error) {
	var ttl *time.Duration
	if args.Input.ExpiresInSeconds != nil {
		d := time.Duration(*args.Input.ExpiresInSeconds) * time.Second
		ttl = &d
	}
	link, credential, err := r.GetApi(ctx).CreateDashboardShareLink(ctx, args.Input.DashboardToken,
		args.Input.CustomerToken, args.Input.Version, ttl)
	if err != nil {
		return nil, err
	}
	return &DashboardShareLinkIssueResolver{link: *link, credential: credential}, nil
}

// RevokeDashboardShareLink revokes one link. The model enforces who may.
func (r *SchemaResolver) RevokeDashboardShareLink(ctx context.Context, args struct{ Id gql.ID }) (*DashboardShareLinkResolver, error) {
	link, err := r.GetApi(ctx).RevokeDashboardShareLink(ctx, string(args.Id))
	if err != nil {
		return nil, err
	}
	return &DashboardShareLinkResolver{M: *link}, nil
}

// RevokeDashboardShareLinks revokes every live link of a dashboard. The model enforces who may.
func (r *SchemaResolver) RevokeDashboardShareLinks(ctx context.Context, args struct{ Token string }) (int32, error) {
	n, err := r.GetApi(ctx).RevokeDashboardShareLinks(ctx, args.Token)
	return int32(n), err
}
