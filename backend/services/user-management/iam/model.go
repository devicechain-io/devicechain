// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package iam holds the multi-tenant identity model (ADR-033): a global,
// email-keyed Identity that can hold N per-tenant Memberships, and a global Role
// catalog whose entries are scoped system (assigned to identities, gate the
// instance/admin API) or tenant (assigned to memberships, gate the data plane).
//
// It replaced the legacy tenant-bound user/role model (now removed, ADR-033). The
// tables are prefixed `iam_` — originally to coexist with the legacy
// `users`/`roles`/`user_roles` tables during the cutover, retained as a clear
// namespace now that those are gone.
//
// Like the SigningKey, these entities are instance-global — they are NOT
// rdb.TenantScoped, so the fail-closed tenant callback does not filter them; the
// store reaches them through the system context (see store.go).
package iam

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// PurgeState is where a tenant sits in the ADR-077 deletion lifecycle.
//
// It is deliberately not a boolean, because "deleted" has to mean two different things
// to two different readers: access is cut the moment an operator asks, while the
// tenant's rows across eleven other areas are reclaimed asynchronously afterwards — so
// a tenant nobody can reach may still hold data, and the difference is exactly what an
// erasure record has to be able to state.
//
// There are only two states, and the missing third one is the design. A "purged" state
// would have to live on a row that survives its own purge, and that row cannot survive:
// it holds the unique index on the token, so keeping it would reserve the token
// forever. ADR-077 amendment 2 releases the token once every area acks, which means
// completion will REMOVE the tenant row and write the deletion record — keyed by (token,
// epoch) — into its own table. The deletion record will BE the purged state, leaving
// nothing here to label. The hard delete this ADR exists to fix therefore comes back,
// but only after reclamation, which is the whole difference: the defect was never the
// delete, it was the delete BEFORE reclamation.
//
// That completion path now exists: the purge coordinator erases the tenant across every
// store and calls CompleteTenantPurge, which stamps the record and removes this row. The
// state SET was settled before any of it was built, because an unreachable state is worse
// than a missing one: shipping `purged` would have put a value in this type that nothing
// can ever write and every reader still has to handle.
//
// A purge still does not complete on today's build, and for a stated reason rather than a
// missing one — the stores that hold telemetry, retained broker messages, cached
// key-value entries and uploaded objects report on every pass that they are still holding
// the tenant's data, so the coordinator declines to claim an erasure. Each one is a line
// in the deletion record's ledger saying so. Building them is what lets a token be
// released, and nothing about this type changes when they land.
type PurgeState string

const (
	// PurgeActive is an ordinary live tenant.
	PurgeActive PurgeState = "active"
	// PurgePurging means access is cut and reclamation is in progress or pending. No
	// token can be minted for it and no tenant can be created at its token. It is the
	// only non-active state a row is ever observed in — see the type comment.
	PurgePurging PurgeState = "purging"
)

// Deleted reports whether the tenant has been through the delete door.
//
// It reads as a predicate over the lifecycle rather than `== PurgePurging` at each
// caller on purpose: every gate in the platform asks "may anyone still enter?", which
// is a question about the lifecycle, not about one state's name. Should a state ever be
// added between the cut and reclamation, it is added here once instead of being missed
// at whichever call site the author did not think of.
//
// 🔴 Anything-but-active reads DELETED, including the empty string — so a zero-value
// Tenant is refused. That is deliberate and it is the OPPOSITE of how core/governance
// reads the same empty value on the wire (governance.lifecycleDeleted treats it as
// active). The two are not inconsistent; they sit on different sides of the same trade.
// Here we are the authority holding the row, and refusing a tenant we failed to load
// costs one caller an error. There the answer gates the device plane for the whole
// instance, and reading a broken response as "deleted" would refuse every connect,
// ingest and command everywhere. Same edge, opposite blast radius, opposite default.
// (Persisted rows cannot be empty — NOT NULL DEFAULT 'active' — so this only ever bites
// an in-memory struct that was never loaded.)
func (p PurgeState) Deleted() bool { return p != PurgeActive }

// RoleScope decides where a role may be assigned and which token tier carries
// its authorities (ADR-033): system roles attach to an Identity and ride the
// identity token (admin API); tenant roles attach to a Membership and ride the
// tenant token (data plane). The scope is what keeps the two assignment surfaces
// from leaking into each other.
type RoleScope string

const (
	ScopeSystem RoleScope = "system"
	ScopeTenant RoleScope = "tenant"
)

// Valid reports whether s is a known scope.
func (s RoleScope) Valid() bool { return s == ScopeSystem || s == ScopeTenant }

// SuperuserRoleToken is the well-known system role seeded with the instance: it
// grants the super-authority (auth.AuthorityAll) and lets its holder enter the
// admin console and act in any tenant. Its authorities are set at seed time
// (Phase 2) so this package need not import the authority vocabulary.
const SuperuserRoleToken = "superuser"

// TenantAdminRoleToken is the well-known tenant role granting full authority
// within a tenant — seeded for the superuser's scaffold membership.
const TenantAdminRoleToken = "tenant-admin"

// ViewerRoleToken is the well-known tenant role carrying the read-only baseline every
// enabled tenant member receives by default (see identity.viewerAuthorities). It is kept
// in the catalog so that access is visible and assignable in the admin console.
//
// 🔴 NOT "read access to all domain objects", which is what this said. Several reads are
// deliberately outside the baseline — location:read most pointedly, so that knowing where
// a vehicle or a person is can be granted separately — along with notification:read,
// connector:read and audit:read. Reading a device CREDENTIAL is outside it too, by a
// different route: those queries are gated on device:write, because for an access token
// the readable credential id IS the bearer. The list is the definition; this sentence
// cannot be, which is why it now points at the list instead of restating it.
const ViewerRoleToken = "viewer"

// Role is a named bundle of authorities. Authorities is a JSON-encoded set of
// auth.Authority strings, validated against the code vocabulary on write.
//
// A role is either part of the operator's CATALOGUE (TenantID nil: defined once per
// instance and assignable in every tenant) or OWNED by one tenant (TenantID set to that
// tenant's token: defined by its own administrators and visible and assignable there
// only, ADR-081). Uniqueness is (scope, token) among catalogue roles and (scope, tenant,
// token) among a tenant's own — two partial unique indexes rather than one, because a
// NULL tenant is distinct from every other NULL in a plain unique index, which would let
// the catalogue hold "viewer" twice.
//
// 🔴 EVERY LOOKUP OF A ROLE BY TOKEN MUST SAY WHICH OF THE TWO IT MEANS. A query on
// (scope, token) alone now matches one tenant's "operator" for another tenant, or for the
// catalogue — and a gorm struct condition (Where(Role{Scope:…, Token:…})) is exactly that
// query, because it skips the nil TenantID. The store's lookups each name their side:
// CatalogueRole* for the operator plane, AssignableRoles* / TenantOwnedRole for a tenant.
type Role struct {
	gorm.Model
	rdb.NamedEntity

	Scope RoleScope `gorm:"uniqueIndex:idx_iam_roles_catalogue_token,where:tenant_id IS NULL;uniqueIndex:idx_iam_roles_owned_token,where:tenant_id IS NOT NULL;not null;size:16"`
	// TenantID is the owning tenant's TOKEN (as iam_memberships.tenant_id), or nil for a
	// catalogue role. It is written only by the tenant plane, which stamps the caller's
	// own tenant by construction — never from the request.
	TenantID    *string  `gorm:"uniqueIndex:idx_iam_roles_owned_token,where:tenant_id IS NOT NULL;size:128"`
	Token       string   `gorm:"uniqueIndex:idx_iam_roles_catalogue_token,where:tenant_id IS NULL;uniqueIndex:idx_iam_roles_owned_token,where:tenant_id IS NOT NULL;not null;size:128"`
	Authorities []string `gorm:"serializer:json"`
}

// IsCatalogue reports whether the role belongs to the operator's catalogue rather than to
// one tenant.
func (r Role) IsCatalogue() bool { return r.TenantID == nil }

func (Role) TableName() string { return "iam_roles" }

// Identity is a global principal keyed by email — the person, independent of any
// tenant. It holds N Memberships (one per tenant it can act in) and zero or more
// system roles (instance-level capabilities, e.g. superuser). The bcrypt hash is
// never exposed through the API.
type Identity struct {
	gorm.Model

	Email string `gorm:"uniqueIndex;not null;size:256"`
	// FirstName / LastName are nullable display text: NULL when the identity has no name,
	// never the empty string. The columns have always allowed NULL; the model now spells
	// it, so a cleared name is NULL rather than ''.
	FirstName sql.NullString `gorm:"size:128"`
	LastName  sql.NullString `gorm:"size:128"`
	// Enabled carries NO gorm `default`: gorm omits a bool's zero value from a Create so the
	// column DEFAULT wins, which turned an explicit false into true (createIdentity(enabled: false)
	// made an enabled identity). Every creator states it. The baseline column keeps its DEFAULT true
	// for a raw INSERT; the model just never leans on it.
	Enabled      bool   `gorm:"not null"`
	PasswordHash string `gorm:"not null;size:256" json:"-"`
	// SessionEpoch is the identity's current session value, embedded as the "sep"
	// claim in every refresh and identity token minted for it. A token whose epoch
	// no longer matches this column cannot be exchanged for anything (see
	// identity.Manager.sessionIdentity), so changing it ends every session at once.
	// It is changed by the store methods that change a credential — SetPasswordHash
	// and SetIdentityEnabled(false) — and assigned fresh on every insert by
	// BeforeCreate, so a re-created identity never inherits the old one's sessions.
	// See session_epoch.go.
	//
	// The column DEFAULT is the empty string so an insert that omits it (a pod from before this
	// column during a rolling upgrade, a raw INSERT) still succeeds; such a row
	// cannot be signed into until an admin resets its password, because an empty
	// epoch is refused both at the mint and at every redemption.
	SessionEpoch string `gorm:"not null;size:64;default:''" json:"-"`

	// PasswordFromInvitation is true while the password was set by redeeming a tenant
	// invitation code (identity.Manager.AcceptInvitation). Such a password proves only that
	// whoever set it held a code a tenant administrator issued, and that administrator holds
	// it too, so it admits a password sign-in only to the memberships whose tenant vouched
	// for it (Membership.AdmitsInvitedPassword). Every other way a password is set (by the
	// operator) clears it. The column defaults to false, so an older pod's insert is unscoped.
	PasswordFromInvitation bool `gorm:"not null;default:false" json:"-"`

	// System (instance-scoped) roles, e.g. superuser. Their authorities ride the
	// identity token and gate the admin API.
	SystemRoles []Role `gorm:"many2many:iam_identity_system_roles;"`
	// The tenants this identity can act in, with per-tenant roles.
	Memberships []Membership
}

func (Identity) TableName() string { return "iam_identities" }

// Membership binds an Identity to a single tenant with a set of tenant-scoped
// roles (ADR-033). A person holds at most one membership per tenant. TenantId is
// a plain reference column, not rdb.TenantScoped: memberships are control-plane
// data the admin manages across tenants, reached through the system context.
type Membership struct {
	gorm.Model

	IdentityID uint   `gorm:"uniqueIndex:idx_iam_membership_identity_tenant;not null"`
	TenantId   string `gorm:"uniqueIndex:idx_iam_membership_identity_tenant;not null;size:128"`
	Enabled    bool   `gorm:"not null"`
	// GrantGeneration is managed by the database, including when an older pod
	// changes the membership.
	GrantGeneration int64 `gorm:"->;not null;default:1" json:"-"`

	// ManagedBy is the id of the IdP connection that manages this membership, or nil for a
	// manual one. A managed membership's roles follow the connection; a manual one is never
	// touched by it. There is deliberately NO foreign key: deleting a connection DISABLES
	// its managed memberships and keeps this value, because deleting them or clearing it
	// would silently turn IdP-granted roles into manual grants nobody reviews.
	ManagedBy *uint `gorm:"index:idx_iam_memberships_managed_by"`

	// Scope bounds what this membership sees inside its tenant (ADR-081): the anchors,
	// "customer:<token>" (and, later, "group:<token>"), at most auth.MaxScopeAnchors. NIL
	// is the whole tenant, as every membership was before scopes existed; a non-empty
	// list rides the tenant access token as the "scp" claim. It is never stored empty —
	// the writers fold an empty list to nil — so "scoped to nothing" is not a state a
	// membership can be in.
	Scope []string `gorm:"type:jsonb;serializer:json"`

	// AdmitsInvitedPassword is true when this tenant vouched for whoever set the identity's
	// invitation password: its own invitation code set it, or one of its codes was accepted by
	// signing in with it. It matters only while Identity.PasswordFromInvitation is true: a
	// password sign-in of such an identity enters only the memberships that carry it.
	AdmitsInvitedPassword bool `gorm:"not null;default:false"`

	// Tenant (data-plane) roles for this identity in this tenant. Their
	// authorities ride the tenant token and gate the data services.
	TenantRoles []Role `gorm:"many2many:iam_membership_tenant_roles;"`
}

func (Membership) TableName() string { return "iam_memberships" }

// IsScoped reports whether the membership is limited to part of its tenant.
func (m *Membership) IsScoped() bool { return len(m.Scope) > 0 }

// Invitation is a one-time link a tenant administrator issues to bring a person into the
// tenant (ADR-081). The membership it names is created DISABLED and is enabled only when
// the link is accepted. The link carries a secret; the row carries only its SHA-256
// digest, so a database read cannot be turned back into a working link.
//
// Instance-global like the rest of this package (reached through the system context), and
// filtered by tenant in the store. It carries the tenant column so the tenant purge sweeps
// it with no list to maintain.
type Invitation struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time

	TenantId     string `gorm:"not null;size:128;index:idx_iam_invitations_tenant"`
	MembershipID uint   `gorm:"not null;index:idx_iam_invitations_membership"`
	// Membership is here for the foreign key only: a membership's invitations go with it.
	Membership  *Membership `gorm:"constraint:OnDelete:CASCADE" json:"-"`
	TokenDigest []byte      `gorm:"not null;uniqueIndex:idx_iam_invitations_digest"`
	// InvitedBy is the inviting identity, kept for the record; it is cleared, not
	// refused, when that identity is deleted.
	InvitedBy  *uint     `gorm:"index:idx_iam_invitations_invited_by"`
	Inviter    *Identity `gorm:"foreignKey:InvitedBy;constraint:OnDelete:SET NULL" json:"-"`
	ExpiresAt  time.Time `gorm:"not null"`
	AcceptedAt *time.Time
	RevokedAt  *time.Time
}

func (Invitation) TableName() string { return "iam_invitations" }

// InvitationState is where an invitation sits in its life.
type InvitationState string

const (
	InvitationPending  InvitationState = "PENDING"
	InvitationAccepted InvitationState = "ACCEPTED"
	InvitationExpired  InvitationState = "EXPIRED"
	InvitationRevoked  InvitationState = "REVOKED"
)

// State reports the invitation's state at now. Accepted and revoked are final; an
// unaccepted, unrevoked invitation is pending until it expires.
func (i *Invitation) State(now time.Time) InvitationState {
	switch {
	case i.AcceptedAt != nil:
		return InvitationAccepted
	case i.RevokedAt != nil:
		return InvitationRevoked
	case !now.Before(i.ExpiresAt):
		return InvitationExpired
	default:
		return InvitationPending
	}
}

// Well-known seeded tenant tiers (ADR-065 decision 4). The vocabulary ships
// pre-populated but is operator-editable — what "bronze includes" is a product
// decision that changes, so packaging is data, not a code deploy. These constants
// name the seeds the migration installs; nothing in the code may assume they still
// exist or still mean what they meant at seed time. No fourth "best-effort" tier is
// seeded: there is no unset state for it to name (decision 3).
const (
	TierGoldToken   = "gold"
	TierSilverToken = "silver"
	TierBronzeToken = "bronze"
)

// TenantTier is the operator-defined packaging entity: the one durable answer to
// "what kind of customer is this?" (ADR-065). Subsystems READ it and each owns its
// own interpretation — ADR-063 maps it to shed order, ADR-056 to the set of AI
// models offered, ADR-023 to default ceilings — but none of them redefines it. It
// exists because those three axes were converging on ADR-063's priority int, which
// is an OPERATIONAL dial wearing COMMERCIAL names: a shed dial is tuned, a tier is
// sold, and one field cannot be both.
//
// Config is the embedded settings blob. It is deliberately unstructured HERE and
// validated at the WRITE path against a key registry (ADR-065 decision 8, the
// ADR-061 FacetKey pattern), so a typo in a key is rejected rather than silently
// doing nothing — an unvalidated blob fails OPEN, which ADR-023 forbids. That
// registry lands with the first consuming key; until then the blob carries no keys,
// because a key no validator knows about is exactly the fail-open shape.
//
// Like the rest of this package the tier is instance-global (not rdb.TenantScoped)
// — it is control-plane packaging an operator defines across tenants, reached
// through the system context.
type TenantTier struct {
	gorm.Model
	rdb.NamedEntity

	Token  string         `gorm:"uniqueIndex;not null;size:128"`
	Config map[string]any `gorm:"serializer:json"`

	// PRESENTATION ONLY (ADR-065 S5c). Neither is ever read to make a decision — they
	// exist so the console can list tiers the way an operator arranged them and show a
	// colored pill beside a tenant. Added by NewTierPresentationSchema.
	//
	// DisplayOrder is the operator's chosen listing order, low to high, ties broken by
	// token. It is NOT a rank and does NOT imply nesting: a higher-placed tier does not
	// "contain" a lower one. ADR-065 rejected a tier ORDINAL for exactly this reason —
	// packaging does not nest, two tiers can offer almost the same set arranged
	// differently, and neither contains the other. ADR-063's shed priority is a separate
	// field with its own meaning; do not conflate them, and do not read this one for
	// anything but sort order.
	DisplayOrder int `gorm:"not null;default:0"`
	// Color is a token into the named palette (see tier_color.go), or NULL for no pill.
	// Validated against ValidTierColor on write; never a raw hex value. The column was
	// NOT NULL with an empty-string default until NewTierColorNullableMigration.
	Color sql.NullString `gorm:"size:32"`
}

func (TenantTier) TableName() string { return "iam_tenant_tiers" }

// Tenant is the control-plane record of a tenant (ADR-033). The data plane scopes
// purely by the tenant id string (the JWT claim, the rows' TenantId, the NATS
// subject), so a tenant is a registry entry + per-tenant config, NOT a
// provisioned resource — this replaces the former DeviceChainTenant CRD, whose
// reconciler only maintained an (empty) ConfigMap that nothing read. Token is the
// tenant id used everywhere. Config is freeform JSON; structured concerns graduate
// out of it into their own columns or FK tables — the governance overrides below
// did, and TierID is the latest (ADR-065 lifted "what kind of customer is this?"
// out of exactly this blob, where it had been living as an ad-hoc `{"tier":"gold"}`
// convention that nothing read and nothing validated).
type Tenant struct {
	gorm.Model
	rdb.NamedEntity

	Token   string         `gorm:"uniqueIndex;not null;size:128"`
	Enabled bool           `gorm:"not null"`
	Config  map[string]any `gorm:"serializer:json"`

	// SsoEnforced says the tenant's people must sign in through single sign-on: a session
	// that began with a password is refused entry (identity.Manager.admitTenant, at every
	// place a tenant grant is minted). A superuser is exempt, so an identity-provider
	// outage never locks the operator out of a tenant, and every such entry is audited.
	// Written only by Store.SetTenantSsoEnforced, never through the tenant update path.
	SsoEnforced bool `gorm:"not null;default:false"`

	// MfaRequired says the tenant's people must have signed in with a second factor: a password
	// session without one is refused entry. Together with the tier's mfaRequired floor it forms
	// the effective requirement (MfaEffectivelyRequired); the tenant can add to the floor and
	// never subtract from it. Written only by Store.SetTenantMfaRequired, never through the
	// tenant update path.
	MfaRequired bool `gorm:"not null;default:false"`

	// The ADR-077 lifecycle. A tenant is not deleted on the spot, it is PURGED: the row
	// survives FOR AS LONG AS THE PURGE RUNS so its token stays taken, because the token
	// is the isolation key every other area stores and a successor at a reused token
	// would inherit the predecessor's data. Reclamation releases the token by removing
	// this row (see PurgeState) — the reservation is bounded by the purge, not permanent.
	//
	// PurgeEpoch dates the cut, and releasing the token is what makes it load-bearing
	// rather than defensive: a token really can be reused, so a fence or a deletion
	// record keyed by the token alone is ambiguous by construction. Bounded by the epoch,
	// a fence suppresses the purged tenant's stragglers without also suppressing a future
	// successor's legitimate writes.
	PurgeState PurgeState `gorm:"not null;default:'active';size:16;index"`
	PurgeEpoch *time.Time

	// The tier this tenant is packaged at (ADR-065 decision 3). REQUIRED — a NOT
	// NULL FK, which is the point: there is no unset state, so the "what does an
	// un-tiered tenant get?" fail-safe-default question is deleted rather than
	// answered. The FK is RESTRICT on delete, so a tier in use cannot be removed out
	// from under its tenants (ADR-044: validate invariants sync); the store's
	// CountTenantsAtTier check exists to turn that into a legible refusal rather
	// than the database's (answered on the wire as a neutral REFERENCE_VIOLATION
	// sentence that names no tenant), not to replace it.
	TierID uint        `gorm:"not null;index"`
	Tier   *TenantTier `gorm:"foreignKey:TierID;constraint:OnDelete:RESTRICT"`

	// Per-tenant governance overrides (ADR-023). A nil field means "inherit the
	// platform default"; a set value raises or lowers the ceiling for this tenant
	// only. Fail-safe by construction: the enforcing service treats a nil (or
	// absent) limit as the platform default, never as unlimited, so a tenant with
	// no override is still metered. These are the first of a family of governance
	// knobs (retention windows, API limits) that will land alongside them.
	IngestReadingsPerSecond *float64
	IngestBurst             *int

	// Per-tenant OUTBOUND governance overrides (ADR-060 SD-3): the egress rate for
	// REACT-driven outbound connector actions (httpCall/publish), enforced by the
	// outbound-connectors service. A distinct dimension from ingest — a tenant may
	// ingest heavily yet fan out few outbound calls, or the reverse — with the same
	// fail-safe semantics: nil means "inherit the platform default", never
	// unlimited, and a set value must be positive.
	OutboundCallsPerSecond *float64
	OutboundBurst          *int

	// Per-tenant white-labeling overrides (ADR-038 Phase 2). Each is a nullable
	// override on the same cascading-column pattern as the governance knobs above:
	// a nil field means "inherit" — the operator's `branding.default` system
	// setting, then the code default, then (for a color/logo still nil at every
	// tier) the console's built-in look. Branding is never in the JWT (ADR-038 §1);
	// it is resolved onto the self-scoped `tenant` query. Colors are hex #rrggbb;
	// BrandingLogo is an https URL or a bounded raster data: URI (validated in the
	// branding package). BrandingLogoMaxHeight caps the chip/sidebar render in px.
	BrandingTitle         *string
	BrandingLogo          *string
	BrandingLogoMaxHeight *int
	BrandingPrimary       *string
	BrandingBackground    *string
	BrandingForeground    *string
	BrandingAccent        *string

	// Per-tenant BASEMAP override (ADR-079). Same cascading-column pattern as the
	// branding block above — nil means "inherit the operator's `basemap.default`
	// setting" — and resolved onto the same self-scoped `tenant` query.
	//
	// 🔴 The two halves of the TILE SOURCE do not inherit independently. A tenant that
	// sets BasemapTileURL and leaves BasemapAttribution null does NOT pick up the
	// operator's credit line; it resolves to no attribution, and the write path
	// refuses that combination up front. Crediting provider A for provider B's tiles
	// is a licence violation, not a cosmetic mismatch — see basemap.Merge, which owns
	// the rule.
	//
	// The camera fields are a FALLBACK view, used only when a surface has nothing of
	// its own to fit to (the fence editor fits an existing ring's bounds; the map
	// widget fits its markers). They are never an override on a real fit.
	BasemapTileURL     *string
	BasemapAttribution *string
	BasemapCenterLat   *float64
	BasemapCenterLon   *float64
	BasemapZoom        *float64

	// The tenant's DEFAULT LOCALE (ADR-066 sub-workstream d): the language its console
	// opens in for a user who has not picked one. Same cascading-column pattern as the
	// branding and basemap blocks above — nil means "inherit the operator's
	// `locale.default` setting" — and resolved onto the same self-scoped `tenant` query.
	//
	// 🔴 It is a DEFAULT, not a setting, and the console's precedence is where that
	// distinction lives: an explicit user choice beats it, it beats the browser's
	// advertised languages, and `en` catches whatever falls through. So this never
	// takes a language away from a user who has chosen one — it only answers the
	// question for the user who has not, which used to be answered by whatever their
	// browser happened to advertise.
	//
	// A BCP-47 tag ("en", "es", "pt-BR"), validated by the locale package at the mint
	// point. It is deliberately NOT checked against the console's shipped catalogs —
	// that list lives with the catalogs; see the locale package for why mirroring it
	// here would be the wrong direction to fail in.
	Locale *string

	// Per-tenant external-AI consent (ADR-056 §6, an ADR-023 governance flag). Gates
	// whether THIS tenant's data — NL rule-authoring prompts + the device schema they
	// carry — may be routed to an EXTERNAL frontier model by the ai-inference service.
	// nil/false means NOT opted in, and it is fail-closed by construction: absent
	// explicit consent only in-boundary paths run, and at GA there are none, so NL
	// authoring is simply unavailable for the tenant. The ai-inference service reads
	// it over a service token via the TenantGovernance query — the same seam
	// outbound-connectors reads the outbound rate through — never from the JWT.
	AiExternalEnabled *bool

	// Per-tenant AI-inference governance overrides (ADR-056 §6 / ADR-023): how fast
	// THIS tenant may spend inference budget, enforced by the ai-inference service at
	// the one place external routing is authorized. A distinct dimension from the
	// consent flag above — consent decides WHETHER the tenant's data may leave the
	// boundary, this decides HOW OFTEN — and distinct from ingest/outbound, which
	// govern device traffic rather than a paid external call.
	//
	// The rate is declared per MINUTE (not per second like the traffic dimensions):
	// drafting is a human-paced authoring action, so a legible ceiling is "30 drafts
	// a minute", not "0.5 a second". Same fail-safe semantics as every other knob:
	// nil means "inherit the platform default", never unlimited, and a set value must
	// be positive.
	AiInferenceRequestsPerMinute *float64
	AiInferenceBurst             *int

	// Per-tenant SELF-REGISTRATION (provisioning) governance overrides: how fast THIS
	// tenant's devices may register themselves through device-management's HTTPS
	// provisioning endpoint, charged once a request has authenticated. A distinct
	// dimension from ingest — a fleet may stream heavily yet register rarely, or a
	// factory may register a whole batch at once — with the same fail-safe semantics as
	// every other knob: nil means "inherit" (the tier, then the platform default), never
	// unlimited, and a set value must be positive. Declared per second.
	ProvisioningRegistrationsPerSecond *float64
	ProvisioningBurst                  *int

	// Per-tenant ADR-063 shed-priority override — the stored int 1–100 that decision 1
	// preserves as "this ADR's own operational override" over the tier-derived
	// shed-priority default. A SCALAR, deliberately NOT a rate+burst governance
	// dimension: it is a contention PREFERENCE (who degrades last), not a consumption
	// ceiling (how much), so it carries no burst and no rate unit and does not ride the
	// Dimension machinery. nil means "inherit" — the tenant's tier decides, and failing
	// that the platform fail-safe (governance.DefaultShedPriority, a bronze-band value,
	// never gold). The band (80–100 gold · 50–79 silver · 20–49 bronze · 1–19
	// best-effort) is read at admission by event-sources over the TenantGovernance
	// query; nothing durable is keyed on it (ADR-063 invariant), so a change converges
	// on core/governance's 60s TTL like every other cascade value.
	ShedPriority *int

	// Per-tenant ceiling on how many commands may sit in the HELD state — the
	// command-delivery lifecycle state meaning "the platform is deliberately
	// withholding dispatch because the device is known absent". An offline fleet's
	// backlog accumulates there and can sit for days, so it needs a bound, and how
	// large a bound a tenant gets is a packaging question (ADR-023 governance,
	// ADR-065 tier).
	//
	// A SCALAR, like ShedPriority and unlike the rate+burst dimensions above: a
	// backlog has no burst and no per-second unit. But it is a CEILING (how much),
	// not a preference (who degrades first) — so any positive whole number means
	// something and larger is simply more, where a shed priority outside 1–100 names
	// no band at all.
	//
	// nil means "inherit" — the tenant's tier decides, and failing that the enforcing
	// service's own configured default. It NEVER means unlimited, and there is no
	// value that does: a HELD backlog drains only when the devices come back, so for a
	// fleet that stays offline an unbounded one is tenant-triggered, operator-invisible
	// growth in durable storage.
	HeldCommandCeiling *int

	// Per-tenant geofence caps (ADR-023 governance, ADR-065 tier). THREE of them, because a
	// tenant's geofence footprint has three independent costs and no one number bounds all
	// three: GeoFencePositionCeiling bounds ONE fence's position count, which is what a
	// quadratic compile is paid on; GeoFenceCeiling bounds how many fences the tenant holds,
	// which is what the fence-set manifest's wire size is paid on; and GeoFencePositionBudget
	// bounds the position count across the tenant's WHOLE current fence set, which is what
	// footprint in event-processing's geometry cache is paid on.
	//
	// 🔴 THE THIRD IS THE ONE THAT SPENDS SOMEBODY ELSE'S RESOURCE. A held-command backlog or
	// a stored fence is the tenant's own durable storage; a compiled fence set lives in a
	// DETECT process shared by every tenant on the instance, so an over-large budget is not a
	// tenant overprovisioned but an instance degraded. That is why these keys, alone among the
	// tier settings, carry semantic MAXIMA (governance.Max*) enforced at both write doors.
	//
	// Each is nullable and cascades INDEPENDENTLY: nil means "inherit" — the tenant's tier
	// decides, and failing that the platform default. None of them ever means unlimited.
	GeoFencePositionCeiling *int
	GeoFenceCeiling         *int
	GeoFencePositionBudget  *int
}

func (Tenant) TableName() string { return "iam_tenants" }

// OAuthClient is a registered OAuth 2.1 client the Authorization Server validates
// the authorization-code flow against (ADR-047). Instance-global control-plane
// data (like the role/tenant catalog), reached through the system context — an
// OAuth client is a platform-level registration, not tenant-scoped; the tenant is
// chosen per-grant at the authorize step. A client is PUBLIC by default
// (token_endpoint_auth_method=none) and proves possession via PKCE — the MCP case.
// A CONFIDENTIAL client (e.g. a server-side web app like Grafana) additionally
// authenticates to the token endpoint with a secret: SecretHash holds the bcrypt
// hash of that secret (empty ⇔ public). The AS only ever VERIFIES a presented
// secret against this hash; the cleartext is shown once at mint/rotate and never
// stored, so — unlike connector/AI secrets (ADR-059's reversible store) — there is
// nothing to decrypt back. PKCE stays mandatory for both types. RedirectURIs is
// the exact-match allowlist the authorize endpoint checks; Scopes is the set of
// scopes this client may request (each a member of auth.SupportedScopes).
type OAuthClient struct {
	gorm.Model
	rdb.NamedEntity

	ClientId     string   `gorm:"uniqueIndex;not null;size:128"`
	RedirectURIs []string `gorm:"serializer:json"`
	Scopes       []string `gorm:"serializer:json"`
	Enabled      bool     `gorm:"not null"`
	// SecretHash is the bcrypt hash of a confidential client's secret; empty for a
	// public PKCE client. bcrypt output is 60 bytes — size:100 leaves headroom.
	SecretHash string `gorm:"size:100"`
}

func (OAuthClient) TableName() string { return "iam_oauth_clients" }

// IsConfidential reports whether this client authenticates to the token endpoint
// with a client secret (a bcrypt SecretHash is registered). A public PKCE client
// returns false.
func (c OAuthClient) IsConfidential() bool { return c.SecretHash != "" }

// AuditLabel implements rdb.AuditLabeler: label an audited iam row with its
// human-facing identifier — a role/tenant token, a client_id, or an identity's
// email — so an audit view can show "iam_roles operator" rather than "#3".
// (Membership has no single natural label and is left to fall back to its pk.)
//
// 🔴 THE IDENTITY'S LABEL IS AN EMAIL, so this is not the "non-sensitive" set the
// comment used to call it. It is the most direct of the journal's two personal-data
// channels, and it is why the ADR-077 purge empties entity_label rather than
// retaining the journal whole.
func (r Role) AuditLabel() string        { return r.Token }
func (t Tenant) AuditLabel() string      { return t.Token }
func (t TenantTier) AuditLabel() string  { return t.Token }
func (c OAuthClient) AuditLabel() string { return c.ClientId }
func (i Identity) AuditLabel() string    { return i.Email }

// SystemAuthorities is the deduped union of the identity's system roles'
// authorities — the authorities carried on its identity token. Pure: it reads
// the already-loaded SystemRoles.
func (i *Identity) SystemAuthorities() []string { return unionAuthorities(i.SystemRoles) }

// TenantAuthorities is the deduped union of the membership's tenant roles'
// authorities — the authorities carried on the tenant token minted for it.
func (m *Membership) TenantAuthorities() []string { return unionAuthorities(m.TenantRoles) }

// unionAuthorities flattens roles' authorities into a deduped, order-preserving
// slice.
func unionAuthorities(roles []Role) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, r := range roles {
		for _, a := range r.Authorities {
			if _, ok := seen[a]; ok {
				continue
			}
			seen[a] = struct{}{}
			out = append(out, a)
		}
	}
	return out
}
