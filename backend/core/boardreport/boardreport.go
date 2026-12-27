// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package boardreport is the wire between notification-management, which will send a published
// dashboard by email on a schedule (Preview), and user-management, which decides whose rights a
// report is read with.
//
// A report is read as its OWNER, the member who made it. When it is made, the owner's own live
// access token is presented once and user-management records a report permission: no credential
// is stored. When it is sent, notification-management asks for a token against that permission
// and gets a short-lived, read-only one carrying what the owner may see at that moment, or a
// Refusal.
//
// 🔴 A REFUSAL IS AN ANSWER, NOT AN ERROR. An HTTP error (an outage, or 404 from a
// user-management pod that predates this package) means "not now": the caller retries and sends
// nothing. A Refusal means the owner may not be read for, and says why.
//
// Off unless the operator names tenants (TenantsEnv). Off, user-management has no such routes. On,
// recording a permission and asking for a token are refused for a tenant that is not named, and
// revoking works for every tenant: taking a right away never depends on the feature being on.
//
// Pattern-exempt: a wire contract between two services, not a general helper.
package boardreport

import (
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/google/uuid"
)

const (
	// TenantsEnv is the variable, on user-management and notification-management, that lists the
	// tenants board reports are on for (core.ParseTenantList). Each refuses for itself. It is not
	// a key of the instance document, which a pod of the previous release parses and would refuse.
	TenantsEnv = "DC_BOARD_REPORT_TENANTS"

	// Subject is the only service-token subject user-management answers. It is a bound service
	// caller: its tokens come only from a credential of its own, never from the shared secret.
	Subject = auth.BoardReportCaller
	// ClientID is the client_id of every token issued for a report.
	ClientID = "board-report"

	// The three operations, on user-management's internal listener only.
	CreatePath = "/internal/board-report/permission"
	TokenPath  = "/internal/board-report/token"
	RevokePath = "/internal/board-report/revoke"

	// The only documents the operations accept, matched literally and never executed as GraphQL.
	CreateDocument = "mutation CreateReportPermission($input: CreateReportPermissionInput!) { permission(input: $input) }"
	TokenDocument  = "query ReportToken($input: ReportTokenInput!) { token(input: $input) }"
	RevokeDocument = "mutation RevokeReportPermission($input: ReportPermissionInput!) { revoked(input: $input) }"

	// PermissionTTL is how long a permission lasts before its owner must confirm it again. It
	// bounds the one departure user-management cannot see: a person removed only at an external
	// identity provider.
	PermissionTTL = 180 * 24 * time.Hour

	// MaxRecipients is the most people one report is sent to.
	MaxRecipients = 20
)

// Refusal is why a permission was not recorded or a token not issued. Empty means it was.
type Refusal string

const (
	// RefusalNotEnabled: the operator has not turned board reports on for this tenant. Nothing was
	// read or changed. A permission made earlier stays as it was: it can be revoked, and works
	// again only if the tenant is named again.
	RefusalNotEnabled Refusal = "NOT_ENABLED"
	// RefusalCaller: the presented token is not a person's own signed-in session in this tenant
	// (a service account, an agent, an operator acting in the tenant, or an ended sign-in).
	RefusalCaller Refusal = "NOT_A_PERSON_SESSION"
	// RefusalNotFound: no such permission in this tenant. One goes with its membership.
	RefusalNotFound Refusal = "NOT_FOUND"
	RefusalRevoked  Refusal = "REVOKED"
	RefusalExpired  Refusal = "EXPIRED"
	// RefusalTenant: the tenant is disabled or being deleted.
	RefusalTenant Refusal = "TENANT_UNAVAILABLE"
	// RefusalOwner: the owner or their membership is disabled.
	RefusalOwner Refusal = "OWNER_UNAVAILABLE"
	// RefusalSignIn: the owner's sign-ins were ended (password or second factor changed, signed
	// out everywhere), or the way they signed in may no longer enter the tenant.
	RefusalSignIn Refusal = "SIGN_IN_CHANGED"
	// RefusalRights: the owner's roles no longer grant report:write.
	RefusalRights Refusal = "RIGHTS_LOST"
	// RefusalScope: the owner's customer or group limit is not the one the report was made under.
	RefusalScope Refusal = "SCOPE_CHANGED"
)

// CreateInput presents the owner's own live access token, once.
type CreateInput struct {
	OwnerToken string `json:"ownerToken"`
}

// Valid bounds the request before the token is verified.
func (c CreateInput) Valid() bool { return c.OwnerToken != "" }

// PermissionInput names a permission.
type PermissionInput struct {
	ID string `json:"id"`
}

// Valid accepts only the canonical form user-management issues.
func (p PermissionInput) Valid() bool {
	id, err := uuid.Parse(p.ID)
	return err == nil && id.String() == p.ID
}

// TokenInput asks for a token against a permission, and which of the report's recipients may get
// what is read with it. Recipients may be empty: nobody may then.
type TokenInput struct {
	ID         string   `json:"id"`
	Recipients []string `json:"recipients,omitempty"`
}

// Valid bounds the list as well as the permission's form.
func (t TokenInput) Valid() bool {
	return PermissionInput{ID: t.ID}.Valid() && len(t.Recipients) <= MaxRecipients
}

// Permission answers CreateInput.
type Permission struct {
	ID        string    `json:"id,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	Refusal   Refusal   `json:"refusal,omitempty"`
}

// Token answers a token request. Exactly one of Token and Refusal is set.
type Token struct {
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	// Recipients are those of the request who may receive the report: the address, exactly as it
	// was asked about, of an enabled member who sees the whole tenant. Judged in the same snapshot
	// as the owner. 🔴 ANYBODY NOT LISTED GETS NOTHING.
	Recipients []string `json:"recipients,omitempty"`
	Refusal    Refusal  `json:"refusal,omitempty"`
}

// Revoked answers a revocation. Revoking twice, or an unknown permission, is not an error.
type Revoked struct {
	Revoked bool `json:"revoked"`
}

// Admits is the caller rule of all three operations: a service token of the
// board-report caller that names report:token itself. A wildcard does not count.
func Admits(claims *auth.Claims) bool {
	return claims != nil && claims.TokenType == auth.TokenTypeService && claims.Subject == Subject &&
		slices.Contains(claims.Authorities, string(auth.ReportToken))
}
