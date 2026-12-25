// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// Role-catalog and tenant errors (ADR-033). Sentinels for the resolver layer.
//
// ErrTenantHasMemberships and ErrTierInUse carry REFERENCE_VIOLATION on the wire: the
// tier refusal is the one the tenants' foreign key gets if the database refuses the
// delete instead, so a client sees one code for both. The memberships refusal is a
// policy refusal rather than a foreign key (deleting a tenant is a soft purge, and
// removing the memberships is what revokes access), but it is still "removes a record
// other records still refer to", so it carries the same code.
var (
	ErrRoleNotFound         = rdb.NewNotFound("role not found")
	ErrProtectedRole        = errors.New("the superuser system role cannot be deleted")
	ErrTenantHasMemberships = integrity.NewRefusal(integrity.ClassReference, "tenant still has memberships; remove them first")
	ErrRoleInUseByMapping   = integrity.NewRefusal(integrity.ClassReference, "role is still mapped from an identity provider group; remove the mapping first")
	ErrTierNotFound         = rdb.NewNotFound("tenant tier not found")
	ErrTierInUse            = integrity.NewRefusal(integrity.ClassReference, "tenant tier still has tenants; move them to another tier first")
	ErrUnknownTierColor     = errors.New("unknown tier color (must be a palette token or empty)")

	// ErrTenantDeleted refuses a write against a tenant that has been through the delete
	// door — it exists only to hold its token, and nothing may be attached to it.
	ErrTenantDeleted = errors.New("that tenant has been deleted and no longer accepts changes")

	// The row reserves the token during deletion and the journal retains it forever.
	// 🔴 IT MUST NEVER BE A conflict.Error. dcctl's sim flow tolerates a createTenant
	// refusal carrying extensions.code CONFLICT (backend/cli/sim/admin.go) so that a
	// re-create is idempotent. If this refusal carried that code, the caller most likely
	// to hit it would report success and carry on — minting an identity and a membership
	// against a tenant it cannot actually enter, then failing with nothing pointing back
	// here. (It is not a disclosure: resolveTenantGrant refuses a deleted tenant, so the
	// layer below still holds. It is a silent, misattributed break.)
	// TestTenantTokenReservedIsNotAConflict pins that. Its wording also stays clear of
	// "already exists", "duplicate" and "unique", which a dcctl from before the code
	// existed matched on instead.
	// Return directly so even v1.18 dcctl can render its fixed TENANT_DELETED message.
	ErrTenantTokenReserved = refuse("TENANT_DELETED", "this token is permanently reserved because it was used by a deleted tenant. "+
		"Choose another token for the new tenant. The display name can stay the same")
	errTenantTokenCaseMismatch = refuse("TENANT_TOKEN_CASE_MISMATCH", "A tenant uses this token with different capitalization. Choose another token.")
)

// RoleInput is the data to create a role (ADR-008 RBAC / ADR-033). Scope is
// "system" or "tenant"; every authority must name a known capability.
type RoleInput struct {
	Scope       string
	Token       string
	Name        string
	Description string
	Authorities []string
}

// RoleUpdateRequest is the data to update a role: its identity (scope, token) is
// fixed and carried by the mutation's own arguments, so it is not representable here.
//
// Every field carries the platform's three update states — absent leaves the stored
// value alone, an explicit null clears it, a value sets it. It replaces a
// RoleMutableInput of plain strings and a plain slice, which had only two states and
// therefore erased any field the caller did not restate.
type RoleUpdateRequest struct {
	Name        dcgraphql.OptionalString
	Description dcgraphql.OptionalString
	// Authorities REPLACES the role's authority set wholesale when sent; an explicit
	// null and an empty list both empty it, which for a list are one request spelled
	// two ways (see dcgraphql.OptionalStringList).
	//
	// 🔴 EMPTYING IT IS DELIBERATELY ALLOWED, and the reason is that the create path
	// allows it: `createRole(request: {scope:"tenant", token:"observer", authorities: []})`
	// has always been legal, and a role granting nothing is a real thing an operator
	// builds — a placeholder a membership can hold while its capabilities are decided.
	// Refusing it on update only would make a role reachable by creation and
	// uncorrectable afterwards, which is the shape a partial update exists to remove.
	// Contrast an OAuth client's scopes and redirect URIs, which the create path
	// REQUIRES and which UpdateOAuthClient therefore refuses to empty.
	Authorities dcgraphql.OptionalStringList
}

// TenantRoleAuthorities is the tenant-owned role checklist. The operator's
// catalogue continues to use the ordinary vocabulary at both scopes.
func (s *Service) TenantRoleAuthorities() []string {
	out := auth.AuthoritiesForScope(auth.TierTenant)
	if s.delegatedAlarmAck {
		out = append(out, string(auth.AlarmDelegatedAckPropose), string(auth.AlarmDelegatedAckReview))
		slices.Sort(out)
	}
	return out
}

// ListRoles returns the role catalog, optionally filtered to a scope.
func (s *Service) ListRoles(ctx context.Context, scope *iam.RoleScope) ([]iam.Role, error) {
	return s.iam.ListCatalogueRoles(ctx, scope)
}

// CreateRole creates a role after validating its scope and authorities.
func (s *Service) CreateRole(ctx context.Context, in RoleInput) (*iam.Role, error) {
	scope, err := parseScope(in.Scope)
	if err != nil {
		return nil, err
	}
	if in.Token == "" {
		return nil, fmt.Errorf("token is required")
	}
	if err := validateAuthorities(scope, in.Authorities); err != nil {
		return nil, err
	}
	// A catalogue role at a token some tenant already uses for its own would make that
	// token mean two roles in that tenant (ADR-081). Checked here, and the tenant plane
	// checks the other direction.
	if scope == iam.ScopeTenant {
		taken, err := s.iam.OwnedRoleTokenTaken(ctx, in.Token)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, ErrRoleTokenTaken
		}
	}
	r := &iam.Role{
		Scope: scope, Token: in.Token, Authorities: in.Authorities,
		NamedEntity: rdb.NamedEntity{Name: rdb.NullStrOf(&in.Name), Description: rdb.NullStrOf(&in.Description)},
	}
	if err := s.iam.CreateRole(ctx, r); err != nil {
		return nil, err
	}
	return s.iam.CatalogueRoleByScopeToken(ctx, scope, in.Token)
}

// UpdateRole applies a partial update to the role named by (scope, token).
//
// 🔴 scope AND token TOGETHER NAME THE ROW, and neither is representable in the
// request — roles are scoped, so "operator" at system scope and "operator" at tenant
// scope are two different roles with two different authority vocabularies. The
// conversion must not change which one is addressed: both still come from the
// mutation's own arguments, and loadRole still looks the row up by the pair.
//
// The authority check runs on the RESULTING set rather than on what the caller sent,
// because under a partial update those are not the same list: a request that renames
// the role and says nothing about authorities must still leave a valid role behind.
// Validating first, then mutating, then writing is what makes an unknown authority
// refuse the whole update rather than half-apply it.
func (s *Service) UpdateRole(ctx context.Context, scope, token string, request *RoleUpdateRequest, expectedUpdatedAt *string) (*iam.Role, error) {
	rs, err := parseScope(scope)
	if err != nil {
		return nil, err
	}
	r, err := s.loadRole(ctx, rs, token)
	if err != nil {
		return nil, err
	}
	if err := rdb.RefuseIfMoved(r.UpdatedAt, expectedUpdatedAt, iam.ErrRoleConflict); err != nil {
		return nil, err
	}
	authorities := request.Authorities.ApplyTo(r.Authorities)
	if err := validateAuthorities(rs, authorities); err != nil {
		return nil, err
	}
	r.Name = request.Name.ApplyToNullString(r.Name)
	r.Description = request.Description.ApplyToNullString(r.Description)
	r.Authorities = authorities
	if expectedUpdatedAt != nil {
		err = s.iam.SaveRoleIfUnmoved(ctx, r)
	} else {
		err = s.iam.UpdateRole(ctx, r)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Deleted between this call's read and its write: the same not-found the read gives.
		return nil, ErrRoleNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.iam.CatalogueRoleByScopeToken(ctx, rs, token)
}

// DeleteRole removes a role and clears its assignments. Idempotent: a missing
// role returns (false, nil). The seeded superuser system role is protected so the
// instance cannot be locked out of its own admin plane.
func (s *Service) DeleteRole(ctx context.Context, scope, token string) (bool, error) {
	rs, err := parseScope(scope)
	if err != nil {
		return false, err
	}
	if rs == iam.ScopeSystem && token == iam.SuperuserRoleToken {
		return false, ErrProtectedRole
	}
	r, err := s.iam.CatalogueRoleByScopeToken(ctx, rs, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	deleted := false
	err = s.iam.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *iam.Store) error {
		// Conflict with the default writer's SHARE lock while allowing foreign-key
		// KEY SHARE checks until the existing join cleanup and hard delete.
		current, err := tx.LockCatalogueRole(ctx, *r, "NO KEY UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// The mapping FK is the backstop. The count names an actionable reason.
		n, err := tx.CountIdpRoleMappingsForRole(ctx, current.ID)
		if err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w (%d mapping(s) name %q)", ErrRoleInUseByMapping, n, token)
		}
		if current.Scope == iam.ScopeTenant {
			d, err := tx.CountConnectionsDefaultingToRole(ctx, token)
			if err != nil {
				return err
			}
			if d > 0 {
				return fmt.Errorf("%w (%d connection(s) grant %q to everyone who signs in)", ErrRoleInUseByMapping, d, token)
			}
		}
		if err := tx.DeleteRole(ctx, current); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	return deleted && err == nil, err
}

// TenantInput is the data to create a tenant. Config is freeform JSON (ADR-033).
// The Ingest* / Outbound* governance overrides are nil to inherit the platform
// default.
// GovernanceOverrides carries every per-tenant ADR-023 rate ceiling an admin may
// declare. Each is nullable: nil means "inherit the platform default", never
// unlimited. Grouped in one struct — and embedded in both tenant inputs — so a new
// dimension is added once here rather than threaded through two input structs and a
// validator's positional argument list (which, at six interchangeable numeric
// pointers, is a swap waiting to happen).
type GovernanceOverrides struct {
	IngestReadingsPerSecond *float64
	IngestBurst             *int
	OutboundCallsPerSecond  *float64
	OutboundBurst           *int
	// AI-inference rate (ADR-056 §6). Declared per MINUTE, unlike the per-second
	// device-traffic dimensions above: drafting is a human-paced authoring action.
	AiInferenceRequestsPerMinute *float64
	AiInferenceBurst             *int
	// Self-registration (provisioning) rate: how fast the tenant's devices may register
	// themselves. Per second, like the device-traffic dimensions.
	ProvisioningRegistrationsPerSecond *float64
	ProvisioningBurst                  *int
	// ShedPriority is the per-tenant ADR-063 shed-priority override (1–100) — NOT a
	// ceiling like the fields above but a contention PREFERENCE (who degrades last). A
	// scalar with its own band scale, carried here only because it is the same kind of
	// per-tenant override an admin declares once and it embeds in both tenant inputs.
	// nil means "inherit" — the tier's shedPriority, then the platform fail-safe.
	ShedPriority *int
	// HeldCommandCeiling is the per-tenant ceiling on how many commands may sit in the
	// HELD state — dispatch deliberately withheld because the device is known absent.
	// A genuine ceiling like the rate fields above (how much), not a preference like
	// ShedPriority (who degrades last) — but a standalone SCALAR, with no burst and no
	// rate unit, which is why it is not a governance dimension. nil means "inherit" —
	// the tier's heldCommandCeiling, then the enforcing service's own default. It never
	// means unlimited, and nothing downstream can read it that way.
	HeldCommandCeiling *int
	// The three per-tenant geofence caps (ADR-023 governance, ADR-065 tier). Ceilings like
	// the rate fields (how much), standalone scalars like HeldCommandCeiling (no burst, no
	// per-second unit) — and unlike either, each carries a platform MAXIMUM as well as a floor.
	// The three maxima bound three DIFFERENT costs — a quadratic compile, a broker message, and
	// a shared cache — and core/governance states which is which beside each constant; do not
	// collapse them into one reason here, as this comment once did. nil means "inherit" — the
	// tier's key, then the platform default — and never unlimited. Each cascades independently;
	// there is no all-or-nothing group.
	GeoFencePositionCeiling *int
	GeoFenceCeiling         *int
	GeoFencePositionBudget  *int
}

// validate rejects a non-positive override on any governance dimension. A nil field
// means "inherit the platform default"; a provided value must be positive — a zero
// or negative ceiling is never a valid override (the platform default, itself always
// positive, is the fail-safe floor), so callers clear an override by omitting it,
// not by setting it to zero. Field names match the GraphQL input so the error points
// at what the caller actually sent.
func (g GovernanceOverrides) validate() error {
	for _, r := range []struct {
		field string
		value *float64
	}{
		{"ingestReadingsPerSecond", g.IngestReadingsPerSecond},
		{"outboundCallsPerSecond", g.OutboundCallsPerSecond},
		{"aiInferenceRequestsPerMinute", g.AiInferenceRequestsPerMinute},
		{"provisioningRegistrationsPerSecond", g.ProvisioningRegistrationsPerSecond},
	} {
		if err := validateRateOverride(r.field, r.value); err != nil {
			return err
		}
	}
	for _, b := range []struct {
		field string
		value *int
	}{
		{"ingestBurst", g.IngestBurst},
		{"outboundBurst", g.OutboundBurst},
		{"aiInferenceBurst", g.AiInferenceBurst},
		{"provisioningBurst", g.ProvisioningBurst},
	} {
		if err := validateBurstOverride(b.field, b.value); err != nil {
			return err
		}
	}
	if err := validateShedPriorityOverride("shedPriority", g.ShedPriority); err != nil {
		return err
	}
	// A ceiling, so it goes through the same positive-or-inherit rule as a burst rather
	// than the shed priority's band check beside it: any positive whole number is a
	// meaningful backlog bound, and capping it at 100 would make every realistic fleet
	// unconfigurable.
	if err := validateBurstOverride("heldCommandCeiling", g.HeldCommandCeiling); err != nil {
		return err
	}
	// 🔴 THE GEOFENCE CAPS GO THROUGH A BOUNDED CHECK, NOT validateBurstOverride, AND THIS IS
	// THE DOOR THAT WOULD OTHERWISE BE LEFT OPEN. iam.ValidateTierConfig enforces these maxima
	// on a TIER write, but it is called only from the two tier mutations — a per-tenant
	// override never passes through it, and reaches the database through this function alone.
	// Bounding them here is what makes the maximum a property of the platform rather than of
	// one of the two ways to set a cap.
	for _, c := range []struct {
		field   string
		value   *int
		max     int
		because string
	}{
		{iam.GeoFencePositionCeilingConfigKey, g.GeoFencePositionCeiling,
			governance.MaxGeoFencePositionCeiling, governance.GeoFencePositionCeilingBecause},
		{iam.GeoFenceCeilingConfigKey, g.GeoFenceCeiling,
			governance.MaxGeoFenceCeiling, governance.GeoFenceCeilingBecause},
		{iam.GeoFencePositionBudgetConfigKey, g.GeoFencePositionBudget,
			governance.MaxTenantGeometryPositions, governance.GeoFencePositionBudgetBecause},
	} {
		if err := validateBoundedOverride(c.field, c.value, c.max, c.because); err != nil {
			return err
		}
	}
	return nil
}

// applyTo populates the model for creation or a selective update. On update
// only the columns named by the request are persisted.
func (g GovernanceOverrides) applyTo(t *iam.Tenant) {
	t.IngestReadingsPerSecond = g.IngestReadingsPerSecond
	t.IngestBurst = g.IngestBurst
	t.OutboundCallsPerSecond = g.OutboundCallsPerSecond
	t.OutboundBurst = g.OutboundBurst
	t.AiInferenceRequestsPerMinute = g.AiInferenceRequestsPerMinute
	t.AiInferenceBurst = g.AiInferenceBurst
	t.ProvisioningRegistrationsPerSecond = g.ProvisioningRegistrationsPerSecond
	t.ProvisioningBurst = g.ProvisioningBurst
	t.ShedPriority = g.ShedPriority
	t.HeldCommandCeiling = g.HeldCommandCeiling
	t.GeoFencePositionCeiling = g.GeoFencePositionCeiling
	t.GeoFenceCeiling = g.GeoFenceCeiling
	t.GeoFencePositionBudget = g.GeoFencePositionBudget
}

// TenantInput is the data to create a tenant.
type TenantInput struct {
	Token *string
	Name  string
	// TierToken names the tier this tenant is packaged at (ADR-065 decision 3).
	// REQUIRED: every tenant has a tier, so there is no unset state and nothing to
	// default. It names the tier rather than carrying its id so the API is stable
	// against reseeding and legible in an audit row.
	TierToken string
	Config    map[string]any
	GovernanceOverrides
	// AiExternalEnabled is the per-tenant external-AI consent (ADR-056 §6):
	// nil/false = not opted in (fail-closed), true = the operator has recorded this
	// tenant's consent to route its data to an external frontier model. Distinct from
	// the governance ceilings above: it gates WHETHER the tenant's data may leave the
	// boundary, not how often.
	AiExternalEnabled *bool
}

// TenantUpdateRequest is the data to update a tenant: its token is fixed and carried
// by the mutation's own argument.
//
// # 🔴 THE GOVERNANCE OVERRIDES ARE FLATTENED HERE RATHER THAN EMBEDDED, AND nil NO
// LONGER MEANS TWO THINGS
//
// GovernanceOverrides (which TenantInput still embeds, because a create has nothing to
// preserve) carries thirteen *float64 / *int fields where nil already means something
// load-bearing: "this tenant declares no override — fall back to its tier, then to the
// platform default, and NEVER to unlimited" (ADR-023). Under the full-replace shape
// that pointer had to carry ABSENT and CLEARED at once, so it could not distinguish
// "say nothing about the ingest ceiling" from "remove the ingest ceiling override" —
// which meant every update that did not restate an override removed it.
//
// Each is an Optional* here, so all three states survive to storage:
//
//	omitted        leave the tenant's override exactly as it is, set or absent
//	explicit null  REMOVE the override, so the tenant falls back to its tier then the
//	               platform default — never to zero, and never to unlimited
//	a value        set the override to it
//
// The thirteen are flattened rather than held in an embedded struct because the
// exhaustiveness guard and the graphql-go input packer both walk the request type's
// exported fields, and an embedded struct is one field to each of them: the packer
// would have nowhere to put `ingestBurst`, and the guard would report the embedded
// struct as a field that cannot tell absent from null. governanceFor below is what
// keeps the shared GovernanceOverrides validate/applyTo pair as the single place the
// rules live.
type TenantUpdateRequest struct {
	ExpectedRevision dcgraphql.OptionalString

	Name dcgraphql.OptionalString
	// TierToken re-packages the tenant, which is a legitimate live operation (ADR-065
	// decision 14: settings-only — nothing durable is keyed on the tier, so it needs no
	// flush or drain and converges on core/governance's 60s TTL).
	//
	// It is OPTIONAL and folded with ApplyToRequired: omitted keeps the tenant at its
	// current tier, a token re-tiers it, and an explicit null is REFUSED because the FK
	// is NOT NULL and there is no un-tiered tenant. It used to be a required `String!`,
	// on the reasoning that "an omitted tier would be indistinguishable from clear it" —
	// which was true only of the full-replace shape this replaces. Under three states
	// they are distinguishable, so the reasoning dissolves and the requirement with it:
	// forcing every rename to restate the tier is how a console that has not loaded the
	// tier list re-tiers a tenant by accident.
	TierToken dcgraphql.OptionalString
	// Config is the freeform JSON object, as a string. Absent leaves it alone; a null
	// (or an empty string, which is the same request a form sends) clears it; an object
	// replaces it wholesale. Under the full-replace shape an omitted config CLEARED it,
	// so renaming a tenant dropped its config.
	Config dcgraphql.OptionalString

	IngestReadingsPerSecond dcgraphql.OptionalFloat64
	IngestBurst             dcgraphql.OptionalInt32
	OutboundCallsPerSecond  dcgraphql.OptionalFloat64
	OutboundBurst           dcgraphql.OptionalInt32
	// AiExternalEnabled is the per-tenant external-AI consent (ADR-056 §6), a nullable
	// column where null and false both mean "not opted in" (fail-closed). Clearable,
	// unlike the required booleans elsewhere on the platform: null is a state the column
	// genuinely holds and the read path renders.
	AiExternalEnabled                  dcgraphql.OptionalBool
	AiInferenceRequestsPerMinute       dcgraphql.OptionalFloat64
	AiInferenceBurst                   dcgraphql.OptionalInt32
	ProvisioningRegistrationsPerSecond dcgraphql.OptionalFloat64
	ProvisioningBurst                  dcgraphql.OptionalInt32
	ShedPriority                       dcgraphql.OptionalInt32
	HeldCommandCeiling                 dcgraphql.OptionalInt32
	GeoFencePositionCeiling            dcgraphql.OptionalInt32
	GeoFenceCeiling                    dcgraphql.OptionalInt32
	GeoFencePositionBudget             dcgraphql.OptionalInt32
}

// columns selects only supplied fields, including explicit nulls. The snapshot
// used to validate the combined overrides may already be stale at write time.
func (r *TenantUpdateRequest) columns() []string {
	var columns []string
	add := func(set bool, column string) {
		if set {
			columns = append(columns, column)
		}
	}
	add(r.Name.Set, "Name")
	add(r.TierToken.Set, "TierID")
	add(r.Config.Set, "Config")
	add(r.IngestReadingsPerSecond.Set, "IngestReadingsPerSecond")
	add(r.IngestBurst.Set, "IngestBurst")
	add(r.OutboundCallsPerSecond.Set, "OutboundCallsPerSecond")
	add(r.OutboundBurst.Set, "OutboundBurst")
	add(r.AiExternalEnabled.Set, "AiExternalEnabled")
	add(r.AiInferenceRequestsPerMinute.Set, "AiInferenceRequestsPerMinute")
	add(r.AiInferenceBurst.Set, "AiInferenceBurst")
	add(r.ProvisioningRegistrationsPerSecond.Set, "ProvisioningRegistrationsPerSecond")
	add(r.ProvisioningBurst.Set, "ProvisioningBurst")
	add(r.ShedPriority.Set, "ShedPriority")
	add(r.HeldCommandCeiling.Set, "HeldCommandCeiling")
	add(r.GeoFencePositionCeiling.Set, "GeoFencePositionCeiling")
	add(r.GeoFenceCeiling.Set, "GeoFenceCeiling")
	add(r.GeoFencePositionBudget.Set, "GeoFencePositionBudget")
	return columns
}

// governanceFor folds the request onto the loaded values for validation.
func (r *TenantUpdateRequest) governanceFor(t *iam.Tenant) GovernanceOverrides {
	return GovernanceOverrides{
		IngestReadingsPerSecond:            r.IngestReadingsPerSecond.ApplyTo(t.IngestReadingsPerSecond),
		IngestBurst:                        r.IngestBurst.ApplyToIntPtr(t.IngestBurst),
		OutboundCallsPerSecond:             r.OutboundCallsPerSecond.ApplyTo(t.OutboundCallsPerSecond),
		OutboundBurst:                      r.OutboundBurst.ApplyToIntPtr(t.OutboundBurst),
		AiInferenceRequestsPerMinute:       r.AiInferenceRequestsPerMinute.ApplyTo(t.AiInferenceRequestsPerMinute),
		AiInferenceBurst:                   r.AiInferenceBurst.ApplyToIntPtr(t.AiInferenceBurst),
		ProvisioningRegistrationsPerSecond: r.ProvisioningRegistrationsPerSecond.ApplyTo(t.ProvisioningRegistrationsPerSecond),
		ProvisioningBurst:                  r.ProvisioningBurst.ApplyToIntPtr(t.ProvisioningBurst),
		ShedPriority:                       r.ShedPriority.ApplyToIntPtr(t.ShedPriority),
		HeldCommandCeiling:                 r.HeldCommandCeiling.ApplyToIntPtr(t.HeldCommandCeiling),
		GeoFencePositionCeiling:            r.GeoFencePositionCeiling.ApplyToIntPtr(t.GeoFencePositionCeiling),
		GeoFenceCeiling:                    r.GeoFenceCeiling.ApplyToIntPtr(t.GeoFenceCeiling),
		GeoFencePositionBudget:             r.GeoFencePositionBudget.ApplyToIntPtr(t.GeoFencePositionBudget),
	}
}

func validateRateOverride(field string, v *float64) error {
	if v != nil && *v <= 0 {
		return fmt.Errorf("%s override must be positive (got %v); omit it to inherit the platform default", field, *v)
	}
	return nil
}

func validateBurstOverride(field string, v *int) error {
	if v != nil && *v <= 0 {
		return fmt.Errorf("%s override must be positive (got %d); omit it to inherit the platform default", field, *v)
	}
	return nil
}

// validateShedPriorityOverride bounds a per-tenant ADR-063 shed-priority override to
// the 1–100 band scale (ADR-063 decision 1). Unlike a ceiling, it is not "positive or
// inherit": it names a point on a fixed scale, so a value outside [1,100] names no
// band and is rejected. nil is inherit.
func validateShedPriorityOverride(field string, v *int) error {
	if v != nil && (*v < 1 || *v > 100) {
		return fmt.Errorf("%s override must be between 1 and 100 (got %d); omit it to inherit the platform default", field, *v)
	}
	return nil
}

// validateBoundedOverride is validateBurstOverride plus a platform MAXIMUM: positive, and no
// larger than max. nil is inherit.
//
// It exists because the geofence caps are the first per-tenant overrides whose over-large value
// is not a tenant overprovisioned but an instance degraded. Both the NUMBER and the REASON come
// from core/governance — the same two constants iam's tier validator reads — so the two doors
// cannot disagree about where the wall is or about why it is there.
//
// 🔴 THE REASON IS A PARAMETER BECAUSE THE THREE CAPS DO NOT SHARE ONE. This function used to
// state a single rationale for all of them — "it bounds a resource shared by every tenant on the
// instance" — which is true of the whole-fence-set budget and false of the fence count, whose
// maximum is a broker message size. An error that explains a limit with the wrong cost sends an
// operator to change the wrong thing.
func validateBoundedOverride(field string, v *int, max int, because string) error {
	if err := validateBurstOverride(field, v); err != nil {
		return err
	}
	if v != nil && *v > max {
		return fmt.Errorf("%s override must be at most %d (got %d); %s", field, max, *v, because)
	}
	return nil
}

// CreateTenant registers a new tenant (enabled by default) at the named tier.
func (s *Service) CreateTenant(ctx context.Context, in TenantInput) (*iam.Tenant, error) {
	var token string
	if in.Token == nil {
		token = uuid.NewString()
	} else {
		token = *in.Token
	}
	if token == "" {
		return nil, fmt.Errorf("token is required")
	}
	if err := in.validate(); err != nil {
		return nil, err
	}

	// The token reservation (ADR-077). Checked explicitly rather than left to the unique
	// index: the index's violation is answered as CONFLICT, which reads as "already
	// exists" to every tolerant client, and would let a caller conclude the tenant it just
	// tried to create is the one it now holds.
	//
	// An ACTIVE tenant at this token still falls through to the create below and its
	// duplicate-key error, which is deliberate — that IS an already-exists: the unique
	// index's violation is answered as CONFLICT at the GraphQL boundary, which is what
	// makes a re-create idempotent for dcctl.
	existing, lookupErr := s.iam.TenantByToken(ctx, token)
	switch {
	case lookupErr == nil && existing.PurgeState.Deleted():
		return nil, ErrTenantTokenReserved
	case lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound):
		return nil, lookupErr
	}

	tier, err := s.resolveTier(ctx, in.TierToken)
	if err != nil {
		return nil, err
	}
	t := &iam.Tenant{
		Token: token, Enabled: true, Config: in.Config, TierID: tier.ID,
		NamedEntity:       rdb.NamedEntity{Name: rdb.NullStrOf(&in.Name)},
		AiExternalEnabled: in.AiExternalEnabled,
	}
	in.applyTo(t)
	if s.restrictCreation {
		var match func(*iam.Tenant) bool
		if in.Token != nil {
			match = func(row *iam.Tenant) bool {
				return row.TierID == t.TierID && row.Name == t.Name &&
					reflect.DeepEqual(row.Config, t.Config) &&
					reflect.DeepEqual(row.AiExternalEnabled, t.AiExternalEnabled) &&
					reflect.DeepEqual((&TenantUpdateRequest{}).governanceFor(row), in.GovernanceOverrides)
			}
		}
		err = s.iam.ProvisionTenant(ctx, t, match, s.initializeTenant)
	} else {
		err = s.iam.CreateTenant(ctx, t)
	}
	if err != nil {
		// A chosen token whose tenant has been deleted answers as it does with
		// enforcement off.
		if rdb.SQLState(err) == schema.TenantTokenRetiredState || in.Token != nil && errors.Is(err, iam.ErrTenantPurging) {
			return nil, ErrTenantTokenReserved
		}
		// The existing trigger raises the case collision with the default RAISE
		// EXCEPTION state, so only its primary message names it; other trigger
		// refusals keep their meaning.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Message == errTenantTokenCaseMismatch.Error() {
			return nil, errTenantTokenCaseMismatch
		}
		// A deletion that landed between the lookup above and this insert leaves the
		// reserved row to collide with, and that collision must not read as an
		// already-exists either: re-read, and answer the reservation.
		if conflict.Is(err) {
			if again, lerr := s.iam.TenantByToken(ctx, token); lerr == nil && again.PurgeState.Deleted() {
				return nil, ErrTenantTokenReserved
			}
		}
		return nil, err
	}
	created, err := s.iam.TenantByToken(ctx, token)
	if s.restrictCreation {
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (created.ID != t.ID || created.PurgeState.Deleted())) {
			err = iam.ErrTenantPurging
		}
		if err != nil {
			return nil, fmt.Errorf("tenant ID %q: %w", token, err)
		}
	}
	return created, err
}

// resolveTier maps a tier token to its row, rejecting an empty or unknown tier.
// This is where ADR-065 decision 3's "required at creation" is enforced in terms a
// caller can read: the NOT NULL FK behind it would refuse the write anyway, but as
// a constraint violation naming a column, not a mistake naming a tier.
func (s *Service) resolveTier(ctx context.Context, token string) (*iam.TenantTier, error) {
	if token == "" {
		return nil, fmt.Errorf("tierToken is required: every tenant is packaged at a tier")
	}
	tier, err := s.iam.TenantTierByToken(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("%w: %q", ErrTierNotFound, token)
	}
	return tier, err
}

// UpdateTenant applies a partial update to a tenant: an omitted field leaves the stored
// value alone, an explicit null clears it, a value sets it.
//
// 🔴 EVERY DECISION IS MADE BEFORE THE FIRST ASSIGNMENT, so a refused request writes
// nothing. A tenant is where the platform's ceilings live, and half-applying an update
// that then failed on an unknown tier would leave a tenant metered at limits nobody
// chose, with a caller who was told the update failed.
//
// The governance overrides are validated as the RESULTING set (see governanceFor), not
// as what the caller sent: under a partial update those differ, and it is the resulting
// row that has to be a legal one.
func (s *Service) UpdateTenant(ctx context.Context, token string, request *TenantUpdateRequest) (*iam.Tenant, error) {
	t, err := s.loadTenant(ctx, token)
	if err != nil {
		return nil, err
	}

	overrides := request.governanceFor(t)
	if err := overrides.validate(); err != nil {
		return nil, err
	}

	// An omitted tierToken must never reassert the tier from our snapshot.
	tierID := t.TierID
	if request.TierToken.Set {
		tierToken, err := request.TierToken.ApplyToRequired("tierToken", "")
		if err != nil {
			return nil, err
		}
		tier, err := s.resolveTier(ctx, tierToken)
		if err != nil {
			return nil, err
		}
		tierID = tier.ID
	} else if t.Tier == nil || t.Tier.Token == "" {
		return nil, fmt.Errorf("tenant %q: %w", token, ErrTierNotFound)
	}

	config := t.Config
	if request.Config.Set {
		if config, err = ParseConfigJSON(request.Config.Value); err != nil {
			return nil, err
		}
	}

	t.Name = request.Name.ApplyToNullString(t.Name)
	t.TierID = tierID
	t.Config = config
	t.AiExternalEnabled = request.AiExternalEnabled.ApplyTo(t.AiExternalEnabled)
	overrides.applyTo(t)
	if err := s.iam.UpdateTenant(ctx, t, request.columns(), request.ExpectedRevision.Value); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTenantNotFound // deleted between this call's read and its write
		}
		return nil, err
	}
	return s.iam.TenantByToken(ctx, token)
}

// ParseConfigJSON decodes an optional JSON object string into a config map, the one way
// this service reads a `config:` field on either the create or the update path.
//
// A nil pointer, an empty string and "{}" all yield a NIL map — the three spellings of
// "this record declares no config" a caller can send, folded to one so the column holds
// NULL rather than an empty document in some of them and NULL in others. A non-object or
// malformed JSON is an error, never a silently empty map.
func ParseConfigJSON(s *string) (map[string]any, error) {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil, nil
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(*s), &cfg); err != nil {
		return nil, fmt.Errorf("config must be a JSON object: %w", err)
	}
	if len(cfg) == 0 {
		return nil, nil
	}
	return cfg, nil
}

// SetTenantEnabled enables or disables a tenant and bumps its generation atomically.
// Every call bumps, even with an unchanged value. During a rolling upgrade, an old
// pod's re-enable after a new pod's disable does not bump and leaves the fence closed
// (fail closed); repeating the re-enable through a new pod remedies this.
// A tenant whose purge has begun is refused with ErrTenantDeleted: toggling it would
// bump the actuation generation and could create a policy-head row in a tenant being
// erased. The store re-checks under the tenant row lock, so a purge that begins
// between the load and the write is refused too.
func (s *Service) SetTenantEnabled(ctx context.Context, token string, enabled bool) (*iam.Tenant, error) {
	t, err := s.loadTenant(ctx, token)
	if err != nil {
		return nil, err
	}
	if t.PurgeState.Deleted() {
		return nil, ErrTenantDeleted
	}
	// Refuse unwired notification BEFORE the write, so a misconfigured service changes nothing.
	if err := s.requireTenantActuation(); err != nil {
		return nil, err
	}
	gen, err := s.iam.SetTenantEnabledAndBumpGeneration(ctx, t, enabled)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTenantNotFound
	}
	if errors.Is(err, iam.ErrTenantPurging) {
		return nil, ErrTenantDeleted
	}
	if err != nil {
		return nil, err
	}
	// The kill carries the disabling transaction's generation, so a later re-enable
	// reopens the fence with its strictly greater generation regardless of publish order.
	// Both writes stay committed on notification failure; repeating a disable resends.
	if !enabled && s.tenantActuation != nil {
		if err := s.tenantActuation.TenantDisabled(ctx, token, gen); err != nil {
			return nil, err
		}
	}
	return s.iam.TenantByToken(ctx, token)
}

// DeleteTenant cuts a tenant's access and begins its purge (ADR-077).
//
// It no longer removes the row. The tenant moves to `purging`, disabled and stamped
// with an epoch: access is gone immediately, its token is reserved FOR AS LONG AS THE
// PURGE RUNS, and the reclamation of its rows across every store happens afterwards —
// driven by the purge coordinator, which removes the row once every store has reported
// clean, and that removal is what releases the token. What this returns is therefore
// "the delete door was walked through", not "the data is gone" — a distinction the
// console copy has to carry too, since the old wording claimed an irreversible deletion
// while removing exactly one row.
//
// Idempotent in both directions: a missing tenant and an already-purging one both
// return (false, nil), so a retry after a partly-failed teardown converges. Still
// rejected while memberships reference the tenant, because removing those is what
// actually revokes human access.
func (s *Service) DeleteTenant(ctx context.Context, token string) (bool, error) {
	t, err := s.iam.TenantByToken(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if t.PurgeState.Deleted() {
		if t.PurgeState == iam.PurgePurging {
			return false, s.notifyTenantPurgeBegan(ctx, token)
		}
		return false, nil
	}
	n, err := s.iam.CountMembershipsInTenant(ctx, token)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, ErrTenantHasMemberships
	}
	if err := s.requireTenantActuation(); err != nil {
		return false, err
	}
	// The fast refusal above is advisory. Serialize the decisive count and
	// the purge with membership creation on this tenant's row.
	started := false
	err = s.iam.InTransactionAt(ctx, sql.LevelReadCommitted, func(tx *iam.Store) error {
		current, err := tx.LockTenant(ctx, token)
		if err != nil {
			return err
		}
		if current.ID != t.ID {
			return ErrTenantDeleted
		}
		if current.PurgeState.Deleted() {
			return nil
		}
		n, err := tx.CountMembershipsInTenant(ctx, token)
		if err != nil {
			return err
		}
		if n > 0 {
			return ErrTenantHasMemberships
		}
		started = true
		return tx.BeginLockedTenantPurge(ctx, current)
	})
	if err != nil {
		return false, err
	}
	// Purge is committed even if notification fails. The purging retry path above
	// resends the kill; GraphQL surfaces the error so the operator can repeat it.
	if err := s.notifyTenantPurgeBegan(ctx, token); err != nil {
		return false, err
	}
	return started, nil
}

func (s *Service) notifyTenantPurgeBegan(ctx context.Context, token string) error {
	if err := s.requireTenantActuation(); err != nil {
		return err
	}
	if s.tenantActuation != nil {
		return s.tenantActuation.TenantPurgeBegan(ctx, token)
	}
	return nil
}

// TierInput is the data to create a tenant tier (ADR-065). Config is the settings
// blob; it is validated against the key registry once consuming keys exist
// (decision 8) — until then an empty blob is the only honest value, since a key
// nothing validates fails open.
type TierInput struct {
	Token       string
	Name        string
	Description string
	Config      map[string]any
	// Color is a palette token (iam.ValidTierColor), or nil / blank for no pill, which
	// stores NULL. Presentation only (ADR-065 S5c). DisplayOrder is not settable here — a
	// new tier lands at 0 and is arranged with ReorderTenantTiers, so ordering is one
	// gesture rather than a number an operator hand-manages against collisions.
	Color *string
}

// TierUpdateRequest is the data to update a tier: its token is fixed and carried by the
// mutation's own argument. Everything else is editable, deliberately — packaging is
// data, not a code deploy (decision 4), and what a tier includes is a product decision
// that changes.
//
// # THE ASYMMETRY THIS TYPE USED TO CARRY IS GONE, BECAUSE IT WAS THE MISSING STATE
//
// Under the full-replace shape, name and description were cleared by omission while
// Config alone was a hand-rolled patch (`*map[string]any`: nil left it alone, a non-nil
// empty map cleared it). That exception existed for a real reason — clearing a name is
// cosmetic, while clearing config silently re-prices every tenant at the tier, dropping
// them to the platform default within core/governance's 60s TTL with no error and no
// log, so `updateTenantTier(token:"gold", request:{name:"Gold Plus"})` would have
// re-priced every gold tenant. What it actually wanted was the ABSENT state, and one
// field got a bespoke version of it while the others went without.
//
// Every field now has it, so config needs no exception: omitted leaves it alone,
// explicit null (or "" or "{}") clears it, an object replaces it.
type TierUpdateRequest struct {
	ExpectedRevision dcgraphql.OptionalString

	Name        dcgraphql.OptionalString
	Description dcgraphql.OptionalString
	// Config is the tier's settings blob as a JSON object string, validated against the
	// ADR-065 key registry when supplied.
	Config dcgraphql.OptionalString
	// Color is a palette token (iam.ValidTierColor), or NULL for no pill: null, "" and
	// whitespace all clear it, and a value is trimmed before it is validated. It is
	// ordinary nullable text, so it folds with ApplyToNullString — not ApplyToRequired,
	// which would refuse the clear that "no pill" needs. DisplayOrder is not here: it is
	// set by ReorderTenantTiers, never by editing one tier in isolation.
	Color dcgraphql.OptionalString
}

// ListTenantTiers returns the tier catalog (ADR-065).
func (s *Service) ListTenantTiers(ctx context.Context) ([]iam.TenantTier, error) {
	return s.iam.ListTenantTiers(ctx)
}

// CountTenantsAtTier returns how many tenants are packaged at a tier — surfaced so
// the console can show the blast radius of editing one, and why deleting it is
// refused.
func (s *Service) CountTenantsAtTier(ctx context.Context, tierID uint) (int64, error) {
	return s.iam.CountTenantsAtTier(ctx, tierID)
}

// MaxTenantTiers bounds the tier catalog, and with it the list reorderTenantTiers
// takes. The two are one bound because a reorder must name every tier: a catalog
// allowed to grow past the reorder cap would be one nobody could reorder. Tiers are
// operator packaging (a free/standard/enterprise ladder), so a hundred is far more
// than any catalog needs. The count is read before the insert, so two creates racing
// at the bound can both land; the only consequence is a catalog one or two over, which
// reorderTenantTiers then refuses (loudly, with this code) until a tier is deleted.
const MaxTenantTiers = 100

// CreateTenantTier registers a new tier. Its config is validated against the key
// registry (ADR-065 decision 8): an unknown key is rejected here rather than
// accepted and silently ignored at read.
func (s *Service) CreateTenantTier(ctx context.Context, in TierInput) (*iam.TenantTier, error) {
	if in.Token == "" {
		return nil, fmt.Errorf("token is required")
	}
	tiers, err := s.iam.ListTenantTiers(ctx)
	if err != nil {
		return nil, err
	}
	if len(tiers) >= MaxTenantTiers {
		return nil, limit.Exceeded("tenant tiers", len(tiers)+1, MaxTenantTiers)
	}
	if err := iam.ValidateTierConfig(in.Config); err != nil {
		return nil, err
	}
	// The STORED value is what is validated: trimmed, and NULL for no pill, which
	// ValidTierColor accepts as "".
	color := rdb.NullStrOf(in.Color)
	if !iam.ValidTierColor(color.String) {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTierColor, color.String)
	}
	t := &iam.TenantTier{
		Token:  in.Token,
		Config: in.Config,
		Color:  color,
		NamedEntity: rdb.NamedEntity{
			Name: rdb.NullStrOf(&in.Name), Description: rdb.NullStrOf(&in.Description),
		},
	}
	if err := s.iam.CreateTenantTier(ctx, t); err != nil {
		return nil, err
	}
	return s.iam.TenantTierByToken(ctx, in.Token)
}

// UpdateTenantTier applies a partial update to a tier: an omitted field leaves the
// stored value alone, an explicit null clears it, a value sets it.
//
// Editing a tier changes behavior for EVERY tenant at it, live and with no deploy.
// That is the point of an entity rather than an enum, but it is a wide blast radius
// on a running system and a commercial act — hence the audit trail (ADR-065
// consequences). It needs no flush: nothing durable is keyed on the tier, so the
// change converges on core/governance's 60s TTL (decision 14).
//
// Everything is decided before the first assignment, so an unknown color or an invalid
// config key refuses the whole update — a tier half-re-priced is a tier nobody chose.
func (s *Service) UpdateTenantTier(ctx context.Context, token string, request *TierUpdateRequest) (*iam.TenantTier, error) {
	t, err := s.loadTier(ctx, token)
	if err != nil {
		return nil, err
	}

	// Validated AFTER folding, so what is checked is exactly what would be stored.
	color := request.Color.ApplyToNullString(t.Color)
	if !iam.ValidTierColor(color.String) {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTierColor, color.String)
	}

	config := t.Config
	if request.Config.Set {
		if config, err = ParseConfigJSON(request.Config.Value); err != nil {
			return nil, err
		}
		if err := iam.ValidateTierConfig(config); err != nil {
			return nil, err
		}
	}

	// Omitted fields may have changed since loadTier. Never write them back.
	var columns []string
	if request.Name.Set {
		t.Name = request.Name.ApplyToNullString(t.Name)
		columns = append(columns, "name")
	}
	if request.Description.Set {
		t.Description = request.Description.ApplyToNullString(t.Description)
		columns = append(columns, "description")
	}
	if request.Color.Set {
		t.Color = color
		columns = append(columns, "color")
	}
	if request.Config.Set {
		t.Config = config
		columns = append(columns, "config")
	}
	if err := s.iam.UpdateTenantTier(ctx, t, columns, request.ExpectedRevision.Value); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTierNotFound // deleted between this call's read and its write
		}
		return nil, err
	}
	return s.iam.TenantTierByToken(ctx, token)
}

// ReorderTenantTiers sets the operator's listing order for the whole catalog (ADR-065
// S5c). orderedTokens must be exactly the current tiers — a stale client is refused
// (iam.ErrTierReorderMismatch) rather than silently dropping a tier it had not loaded.
// Presentation only: it moves nothing but where tiers appear in a list.
//
// The list is bounded before it reaches the store, as a count (MaxTenantTiers, the
// catalog's own bound) and per token (a tier token's own maximum length), so an
// oversized request is refused with LIMIT_EXCEEDED rather than walked, or echoed in a
// mismatch error.
func (s *Service) ReorderTenantTiers(ctx context.Context, orderedTokens, expectedOrder []string) error {
	if len(expectedOrder) > MaxTenantTiers {
		return limit.Exceeded("expectedOrder", len(expectedOrder), MaxTenantTiers)
	}
	for _, tok := range expectedOrder {
		if len(tok) > core.MaxTokenLen {
			return limit.Exceeded("expectedOrder entry length", len(tok), core.MaxTokenLen)
		}
	}
	if len(orderedTokens) > MaxTenantTiers {
		return limit.Exceeded("orderedTokens", len(orderedTokens), MaxTenantTiers)
	}
	for _, tok := range orderedTokens {
		if len(tok) > core.MaxTokenLen {
			return limit.Exceeded("orderedTokens entry length", len(tok), core.MaxTokenLen)
		}
	}
	return s.iam.ReorderTenantTiers(ctx, orderedTokens, expectedOrder)
}

// DeleteTenantTier removes a tier. Idempotent: a missing tier returns (false, nil).
// REFUSED while any tenant is still packaged at it (ADR-065 decision 9, the ADR-044
// ErrEntityInUse pattern) — a tenant's tier is a required FK, so there is no
// coherent state on the far side of deleting one that is in use. The FK is RESTRICT
// and would refuse it regardless; this check is what makes the refusal legible.
func (s *Service) DeleteTenantTier(ctx context.Context, token string) (bool, error) {
	t, err := s.iam.TenantTierByToken(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	n, err := s.iam.CountTierReferences(ctx, t.ID)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, fmt.Errorf("%w (%d tenant(s) at %q)", ErrTierInUse, n, token)
	}
	if err := s.iam.DeleteTenantTier(ctx, t); err != nil {
		return false, err
	}
	return true, nil
}

// loadTier resolves a tier by token, mapping not-found to ErrTierNotFound.
func (s *Service) loadTier(ctx context.Context, token string) (*iam.TenantTier, error) {
	t, err := s.iam.TenantTierByToken(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTierNotFound
	}
	return t, err
}

// loadRole resolves a role by (scope, token), mapping not-found to ErrRoleNotFound.
func (s *Service) loadRole(ctx context.Context, scope iam.RoleScope, token string) (*iam.Role, error) {
	r, err := s.iam.CatalogueRoleByScopeToken(ctx, scope, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRoleNotFound
	}
	return r, err
}

// loadTenant resolves a tenant by token, mapping not-found to ErrTenantNotFound.
func (s *Service) loadTenant(ctx context.Context, token string) (*iam.Tenant, error) {
	t, err := s.iam.TenantByToken(ctx, token)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTenantNotFound
	}
	return t, err
}

// parseScope maps the wire scope string to a RoleScope, rejecting anything else.
func parseScope(s string) (iam.RoleScope, error) {
	scope := iam.RoleScope(s)
	if !scope.Valid() {
		return "", fmt.Errorf("invalid role scope %q (want %q or %q)", s, iam.ScopeSystem, iam.ScopeTenant)
	}
	return scope, nil
}

// validateAuthorities rejects the request if any authority is not a known
// capability, so a typo cannot create a role that silently grants nothing — and if
// any authority belongs to a tier this role's scope cannot carry (ADR-065).
//
// The tier half exists because a role's scope and its authorities used to be
// unrelated: a TENANT-scoped role could be granted ai:admin (or tenant:write, or
// settings:write), which is how an instance-scoped operator resource became
// reachable from the tenant console. Authorize now refuses a system-tier authority
// on a tenant access token regardless, so such a role would grant nothing it
// claims to — this makes the lie unwritable rather than merely inert, and names
// the valid alternatives so the fix is obvious from the error.
//
// The super-authority "*" is deliberately allowed at either scope: it means
// "everything at the bearer's tier", which the check-time rule now makes literally
// true (a tenant-admin's "*" grants every tenant-tier authority and no more). The
// seeded system `superuser` and tenant `tenant-admin` roles both rely on this.
func validateAuthorities(scope iam.RoleScope, authorities []string) error {
	want := auth.TierTenant
	if scope == iam.ScopeSystem {
		want = auth.TierSystem
	}
	for _, a := range authorities {
		if !auth.ValidAuthority(a) {
			return fmt.Errorf("unknown authority %q", a)
		}
		if auth.Authority(a) == auth.AuthorityAll {
			continue
		}
		tiers, known := auth.TiersOf(auth.Authority(a))
		if !known {
			// Unreachable while ValidAuthority and the tier map share one source, but
			// fail closed rather than granting an authority whose tier is unknown.
			return fmt.Errorf("authority %q declares no tier", a)
		}
		// A dual-tier authority (audit:read) is grantable at either scope — the same
		// capability genuinely exists on both planes.
		if !tiers.Has(want) {
			return fmt.Errorf("authority %q is %s-tier and cannot be granted to a %s-scoped role; %s-scoped roles may grant: %s",
				a, tiers[0], scope, scope, strings.Join(auth.AuthoritiesForScope(want), ", "))
		}
	}
	return nil
}
