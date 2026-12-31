// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
)

// SamlConnectionResolver resolves the SamlConnection type.
type SamlConnectionResolver struct {
	d        iam.SamlDetail
	domains  []iam.IdpConnectionDomain
	mappings []identity.IdpRoleMappingDetail
}

// wrapSaml reads what an administrator sees beside the connection.
func (r *AdminResolver) wrapSaml(ctx context.Context, d *iam.SamlDetail, err error) (*SamlConnectionResolver, error) {
	if err != nil {
		return nil, err
	}
	out := &SamlConnectionResolver{d: *d}
	if out.domains, err = r.sso(ctx).SamlDomains(ctx, d.Connection.ID); err != nil {
		return nil, err
	}
	out.mappings, err = r.sso(ctx).SamlRoleMappings(ctx, d.Connection.ID)
	return out, err
}

// settings is the connection's own settings, or empty ones once its tenant is gone.
func (r *SamlConnectionResolver) settings() iam.SamlConnection {
	if r.d.Settings == nil {
		return iam.SamlConnection{}
	}
	return *r.d.Settings
}

func timeOrNull(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return gqlcore.FormatTime(*t)
}

func (r *SamlConnectionResolver) Token() string    { return r.d.Connection.Token }
func (r *SamlConnectionResolver) Name() string     { return r.d.Connection.Name }
func (r *SamlConnectionResolver) Tenant() *string  { return optional(r.settings().TenantId) }
func (r *SamlConnectionResolver) EntityId() string { return r.d.Connection.Issuer }
func (r *SamlConnectionResolver) SsoUrl() *string  { return optional(r.settings().SsoURL) }
func (r *SamlConnectionResolver) SsoUrlApprovedBy() *string {
	return optional(r.settings().SsoURLApprovedBy)
}
func (r *SamlConnectionResolver) SsoUrlApprovedAt() *string {
	return timeOrNull(r.settings().SsoURLApprovedAt)
}
func (r *SamlConnectionResolver) PendingSsoUrl() *string { return optional(r.settings().PendingSsoURL) }
func (r *SamlConnectionResolver) TrustRevision() int32   { return int32(r.settings().TrustRevision) }
func (r *SamlConnectionResolver) Enabled() bool          { return r.settings().Enabled }
func (r *SamlConnectionResolver) AuthnContexts() []string {
	return nonNil(r.settings().AllowedAuthnContexts)
}
func (r *SamlConnectionResolver) CreatedAt() *string {
	return gqlcore.FormatTime(r.d.Connection.CreatedAt)
}

// Domains are the domains whose people are sent here.
func (r *SamlConnectionResolver) Domains() []*IdpDomainResolver {
	out := make([]*IdpDomainResolver, 0, len(r.domains))
	for _, d := range r.domains {
		out = append(out, &IdpDomainResolver{d: d})
	}
	return out
}

// RoleMappings are the roles the directory's groups grant.
func (r *SamlConnectionResolver) RoleMappings() []*IdpRoleMappingResolver {
	out := make([]*IdpRoleMappingResolver, 0, len(r.mappings))
	for _, d := range r.mappings {
		out = append(out, &IdpRoleMappingResolver{d: d})
	}
	return out
}

func (r *SamlConnectionResolver) Certificates() ([]*SamlCertificateResolver, error) {
	trusted := map[string]bool{}
	for _, c := range r.d.Trusted() {
		trusted[c.Fingerprint] = true
	}
	out := make([]*SamlCertificateResolver, 0, len(r.d.Certificates))
	for _, c := range r.d.Certificates {
		_, parsed, err := x509trust.ParseCertificates(c.Certificate)
		if err != nil {
			return nil, err
		}
		if len(parsed) != 1 {
			return nil, errors.New("a stored SAML certificate could not be read")
		}
		out = append(out, &SamlCertificateResolver{c: c, subject: parsed[0].Subject.String(), trusted: trusted[c.Fingerprint]})
	}
	return out, nil
}

// SamlCertificateResolver resolves the SamlCertificate type.
type SamlCertificateResolver struct {
	c       iam.SamlCertificate
	subject string
	trusted bool
}

func (r *SamlCertificateResolver) FingerprintSha256() string { return r.c.Fingerprint }
func (r *SamlCertificateResolver) Subject() string           { return r.subject }
func (r *SamlCertificateResolver) NotBefore() string         { return *gqlcore.FormatTime(r.c.NotBefore) }
func (r *SamlCertificateResolver) NotAfter() string          { return *gqlcore.FormatTime(r.c.NotAfter) }
func (r *SamlCertificateResolver) State() string             { return string(r.c.State) }
func (r *SamlCertificateResolver) Trusted() bool             { return r.trusted }
func (r *SamlCertificateResolver) StagedBy() string          { return r.c.StagedBy }
func (r *SamlCertificateResolver) StagedAt() *string         { return gqlcore.FormatTime(r.c.StagedAt) }
func (r *SamlCertificateResolver) ConfirmedBy() *string      { return optional(r.c.ConfirmedBy) }
func (r *SamlCertificateResolver) ConfirmedAt() *string      { return timeOrNull(r.c.ConfirmedAt) }
func (r *SamlCertificateResolver) RetiredBy() *string        { return optional(r.c.RetiredBy) }
func (r *SamlCertificateResolver) RetiredAt() *string        { return timeOrNull(r.c.RetiredAt) }

// SamlConnections lists the SAML connections (requires user:read).
func (r *AdminResolver) SamlConnections(ctx context.Context) ([]*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserRead); err != nil {
		return nil, err
	}
	details, err := r.sso(ctx).SamlConnections(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*SamlConnectionResolver, 0, len(details))
	for i := range details {
		one, err := r.wrapSaml(ctx, &details[i], nil)
		if err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, nil
}

// SamlConnection returns one SAML connection or null (requires user:read).
func (r *AdminResolver) SamlConnection(ctx context.Context, args struct{ Token string }) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserRead); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).SamlConnection(ctx, args.Token)
	if errors.Is(err, identity.ErrIdpNotFound) {
		return nil, nil
	}
	return r.wrapSaml(ctx, d, err)
}

// SamlServiceProviderResolver resolves the SamlServiceProvider type.
type SamlServiceProviderResolver struct{ sp *identity.SamlServiceProvider }

func (r *SamlServiceProviderResolver) EntityId() string { return r.sp.EntityID }
func (r *SamlServiceProviderResolver) AcsUrl() string   { return r.sp.AcsURL }
func (r *SamlServiceProviderResolver) Metadata() string { return r.sp.Metadata }

// SamlServiceProvider returns what a connection's provider has to know (requires user:read).
func (r *AdminResolver) SamlServiceProvider(ctx context.Context, args struct{ Token string }) (*SamlServiceProviderResolver, error) {
	if err := auth.Authorize(ctx, auth.UserRead); err != nil {
		return nil, err
	}
	sp, err := r.sso(ctx).SamlServiceProvider(ctx, args.Token)
	if errors.Is(err, identity.ErrIdpNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &SamlServiceProviderResolver{sp: sp}, nil
}

// CreateSamlConnection creates a connection that trusts nothing yet (requires user:write).
func (r *AdminResolver) CreateSamlConnection(ctx context.Context, args struct {
	Request struct{ Token, Name, Tenant, Metadata string }
}) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).CreateSamlConnection(ctx, identity.SamlConnectionInput(args.Request))
	return r.wrapSaml(ctx, d, err)
}

// ImportSamlMetadata stages what new metadata proposes (requires user:write).
func (r *AdminResolver) ImportSamlMetadata(ctx context.Context, args struct{ Token, Metadata string }) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).ImportSamlMetadata(ctx, args.Token, args.Metadata)
	return r.wrapSaml(ctx, d, err)
}

// ApproveSamlEndpoint approves the reviewed sign-in address (requires user:write).
func (r *AdminResolver) ApproveSamlEndpoint(ctx context.Context, args struct {
	Token, SsoUrl string
	TrustRevision int32
}) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	if err := r.getAdminService(ctx).CheckAdminConnectionGrants(ctx, args.Token); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).ApproveSamlEndpoint(ctx, args.Token, args.SsoUrl, int64(args.TrustRevision))
	return r.wrapSaml(ctx, d, err)
}

// ConfirmSamlCertificate trusts a staged certificate (requires user:write, and every authority
// the connection grants: whoever is trusted here says who signs in with them).
func (r *AdminResolver) ConfirmSamlCertificate(ctx context.Context, args struct {
	Token, FingerprintSha256 string
	TrustRevision            int32
}) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	if err := r.getAdminService(ctx).CheckAdminConnectionGrants(ctx, args.Token); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).ConfirmSamlCertificate(ctx, args.Token, args.FingerprintSha256, int64(args.TrustRevision))
	return r.wrapSaml(ctx, d, err)
}

// RetireSamlCertificate withdraws a certificate for good (requires user:write).
func (r *AdminResolver) RetireSamlCertificate(ctx context.Context, args struct{ Token, FingerprintSha256 string }) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).RetireSamlCertificate(ctx, args.Token, args.FingerprintSha256)
	return r.wrapSaml(ctx, d, err)
}

// SetSamlAuthnContexts sets which ways of authenticating count (requires user:write).
func (r *AdminResolver) SetSamlAuthnContexts(ctx context.Context, args struct {
	Token         string
	AuthnContexts []string
	TrustRevision int32
}) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	if err := r.getAdminService(ctx).CheckAdminConnectionGrants(ctx, args.Token); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).SetSamlAuthnContexts(ctx, args.Token, args.AuthnContexts, int64(args.TrustRevision))
	return r.wrapSaml(ctx, d, err)
}

// EnableSamlConnection switches a connection on (requires user:write).
func (r *AdminResolver) EnableSamlConnection(ctx context.Context, args struct {
	Token         string
	TrustRevision int32
}) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	if err := r.getAdminService(ctx).CheckAdminConnectionGrants(ctx, args.Token); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).EnableSamlConnection(ctx, args.Token, int64(args.TrustRevision))
	return r.wrapSaml(ctx, d, err)
}

// DisableSamlConnection switches a connection off (requires user:write).
func (r *AdminResolver) DisableSamlConnection(ctx context.Context, args struct{ Token string }) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).DisableSamlConnection(ctx, args.Token)
	return r.wrapSaml(ctx, d, err)
}

// DeleteSamlConnection deletes a SAML connection (requires user:write).
func (r *AdminResolver) DeleteSamlConnection(ctx context.Context, args struct{ Token string }) (bool, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return false, err
	}
	return r.sso(ctx).DeleteSamlConnection(ctx, args.Token)
}

// AddSamlDomain sends a domain's people to a connection (requires user:write).
func (r *AdminResolver) AddSamlDomain(ctx context.Context, args struct{ Token, Domain string }) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).AddSamlDomain(ctx, args.Token, args.Domain)
	return r.wrapSaml(ctx, d, err)
}

// RemoveSamlDomain stops that (requires user:write).
func (r *AdminResolver) RemoveSamlDomain(ctx context.Context, args struct{ Token, Domain string }) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	d, err := r.sso(ctx).RemoveSamlDomain(ctx, args.Token, args.Domain)
	return r.wrapSaml(ctx, d, err)
}

// SetSamlRoleMappings replaces what the directory's groups grant (requires user:write, and every
// authority granted before and after).
func (r *AdminResolver) SetSamlRoleMappings(ctx context.Context, args struct {
	Token                    string
	Mappings                 []idpRoleMappingInput
	AcknowledgeFullAuthority *bool
}) (*SamlConnectionResolver, error) {
	if err := auth.Authorize(ctx, auth.UserWrite); err != nil {
		return nil, err
	}
	in := make([]identity.RoleMappingInput, 0, len(args.Mappings))
	tokens := make([]string, 0, len(args.Mappings))
	for _, m := range args.Mappings {
		in = append(in, identity.RoleMappingInput{Group: m.Group, Role: m.Role})
		tokens = append(tokens, m.Role)
	}
	d, err := r.sso(ctx).SamlConnection(ctx, args.Token)
	if err != nil {
		return nil, err
	}
	if d.Settings != nil {
		if err := r.getAdminService(ctx).CheckAdminIdpRoleMappings(ctx, args.Token, d.Settings.TenantId, tokens); err != nil {
			return nil, err
		}
	}
	ack := args.AcknowledgeFullAuthority != nil && *args.AcknowledgeFullAuthority
	d, err = r.sso(ctx).SetSamlRoleMappings(ctx, args.Token, in, ack)
	return r.wrapSaml(ctx, d, err)
}
