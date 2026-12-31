// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	gql "github.com/graph-gophers/graphql-go"
)

// ScimDirectoryResolver resolves the ScimDirectory type.
type ScimDirectoryResolver struct{ d identity.ScimDirectoryDetail }

func wrapScim(d *identity.ScimDirectoryDetail, err error) (*ScimDirectoryResolver, error) {
	if err != nil {
		return nil, err
	}
	return &ScimDirectoryResolver{d: *d}, nil
}

func (r *ScimDirectoryResolver) Id() gql.ID           { return scimID(r.d.Directory.ID) }
func (r *ScimDirectoryResolver) Connection() string   { return r.d.Connection }
func (r *ScimDirectoryResolver) Tenant() string       { return r.d.Directory.TenantId }
func (r *ScimDirectoryResolver) Endpoint() *string    { return optional(r.d.Endpoint) }
func (r *ScimDirectoryResolver) GrantsFromScim() bool { return r.d.Directory.GrantsFromScim }
func (r *ScimDirectoryResolver) UserCount() int32     { return int32(r.d.Users) }
func (r *ScimDirectoryResolver) GroupCount() int32    { return int32(r.d.Groups) }
func (r *ScimDirectoryResolver) CreatedAt() *string {
	return gqlcore.FormatTime(r.d.Directory.CreatedAt)
}

func (r *ScimDirectoryResolver) Tokens() []*ScimTokenResolver {
	out := make([]*ScimTokenResolver, 0, len(r.d.Tokens))
	for _, t := range r.d.Tokens {
		out = append(out, &ScimTokenResolver{t: t})
	}
	return out
}

// ScimTokenResolver resolves the ScimToken type.
type ScimTokenResolver struct{ t iam.ScimToken }

func (r *ScimTokenResolver) Id() gql.ID         { return scimID(r.t.ID) }
func (r *ScimTokenResolver) CreatedAt() *string { return gqlcore.FormatTime(r.t.CreatedAt) }
func (r *ScimTokenResolver) CreatedBy() string  { return r.t.CreatedBy }
func (r *ScimTokenResolver) ExpiresAt() *string { return gqlcore.FormatTime(r.t.ExpiresAt) }
func (r *ScimTokenResolver) RevokedAt() *string { return timeOrNull(r.t.RevokedAt) }

// IssuedScimTokenResolver resolves the IssuedScimToken type.
type IssuedScimTokenResolver struct {
	id    uint
	value string
}

func (r *IssuedScimTokenResolver) Id() gql.ID    { return scimID(r.id) }
func (r *IssuedScimTokenResolver) Value() string { return r.value }

func scimID(id uint) gql.ID { return gql.ID(strconv.FormatUint(uint64(id), 10)) }

// parseScimID is 0, which nothing has, for what was never an ID.
func parseScimID(id gql.ID) uint {
	n, err := strconv.ParseUint(string(id), 10, 63)
	if err != nil {
		return 0
	}
	return uint(n)
}

// SsoPreviewsResolver resolves the SsoPreviews type.
type SsoPreviewsResolver struct{ saml, scim bool }

func (r *SsoPreviewsResolver) Saml() bool { return r.saml }
func (r *SsoPreviewsResolver) Scim() bool { return r.scim }

// SsoPreviews says what the operator switched on, so that a page can explain what it cannot
// offer instead of offering it (requires user:read).
func (r *AdminResolver) SsoPreviews(ctx context.Context) (*SsoPreviewsResolver, error) {
	if err := auth.Authorize(ctx, auth.UserRead); err != nil {
		return nil, err
	}
	m := r.sso(ctx)
	return &SsoPreviewsResolver{saml: m.SamlPreview(), scim: m.ScimPreview()}, nil
}

// ScimDirectory returns a connection's directory or null (requires user:read).
func (r *AdminResolver) ScimDirectory(ctx context.Context, args struct{ Token string }) (*ScimDirectoryResolver, error) {
	if err := auth.Authorize(ctx, auth.UserRead); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).ScimDirectory(ctx, args.Token)
	if errors.Is(err, identity.ErrIdpNotFound) || errors.Is(err, iam.ErrScimNoDirectory) {
		return nil, nil
	}
	return wrapScim(d, err)
}

// authorizeScim is asked of whoever opens access: user:write, and every authority the connection
// grants, because whoever writes the directory says who gets them.
func (r *AdminResolver) authorizeScim(ctx context.Context, token string) error {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return err
	}
	return r.getAdminService(ctx).CheckAdminConnectionGrants(ctx, token)
}

// CreateScimDirectory gives a connection a directory (requires user:write and what it grants).
func (r *AdminResolver) CreateScimDirectory(ctx context.Context, args struct{ Token string }) (*ScimDirectoryResolver, error) {
	if err := r.authorizeScim(ctx, args.Token); err != nil {
		return nil, err
	}
	return wrapScim(r.sso(ctx).CreateScimDirectory(ctx, args.Token))
}

// IssueScimToken returns a new token's value once (requires user:write and what the connection grants).
func (r *AdminResolver) IssueScimToken(ctx context.Context, args struct {
	Token         string
	Directory     gql.ID
	ExpiresInDays int32
}) (*IssuedScimTokenResolver, error) {
	if err := r.authorizeScim(ctx, args.Token); err != nil {
		return nil, err
	}
	id, value, err := r.sso(ctx).IssueScimToken(ctx, args.Token, parseScimID(args.Directory), args.ExpiresInDays)
	if err != nil {
		return nil, err
	}
	return &IssuedScimTokenResolver{id: id, value: value}, nil
}

// SetScimGrants says who decides the roles (requires user:write and what the connection grants).
func (r *AdminResolver) SetScimGrants(ctx context.Context, args struct {
	Token     string
	Directory gql.ID
	Enabled   bool
}) (*ScimDirectoryResolver, error) {
	if err := r.authorizeScim(ctx, args.Token); err != nil {
		return nil, err
	}
	return wrapScim(r.sso(ctx).SetScimGrants(ctx, args.Token, parseScimID(args.Directory), args.Enabled))
}

// RevokeScimToken ends a token (requires user:write).
func (r *AdminResolver) RevokeScimToken(ctx context.Context, args struct {
	Token   string
	TokenId gql.ID
}) (bool, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return false, err
	}
	return r.sso(ctx).RevokeScimToken(ctx, args.Token, parseScimID(args.TokenId))
}

// DeleteScimDirectory deletes a connection's directory (requires user:write and what the connection
// grants: like switching the grants off, it can hand the roles back to the sign-ins, also those of
// people the directory had removed).
func (r *AdminResolver) DeleteScimDirectory(ctx context.Context, args struct {
	Token     string
	Directory gql.ID
	Confirm   string
}) (bool, error) {
	if err := r.authorizeScim(ctx, args.Token); err != nil {
		return false, err
	}
	return r.sso(ctx).DeleteScimDirectory(ctx, args.Token, parseScimID(args.Directory), args.Confirm)
}
