// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/secrets"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// MigrationChain is this area's migration chain. Its legacy prefix, listed below, is the chain
// exactly as it stood when migrations began to register themselves, and it is FROZEN: never
// reorder, remove or append to it (testdata/frozen-migration-ids.txt pins it byte-for-byte, and
// an existing database's pending work depends on that order). A NEW migration lives in its own
// file and registers itself there, with an ID that sorts after every ID below:
//
//	var _ = MigrationChain.Register(NewFooSchema())
//
// The registered migrations run after the prefix, in ID order (core/rdb/migrationreg).
//
// This area was collapsed to a single baseline pre-GA (see NewBaselineSchema): the 14-migration
// chain that preceded it existed only to walk developer databases forward one column at a time,
// and until v1.0.0 there is no released version to upgrade from — an existing instance is
// recreated, not migrated ONTO THE BASELINE — which is not the same claim as "an existing
// instance is never migrated", and reading it as the second one is how device-management's
// geometry archive shipped without the backfill an upgraded instance needed (#838). Everything
// APPENDED below the baseline runs on live databases: v0.11.0 and v0.12.0 were each reached with
// `helm upgrade`. The IDs of those removed migrations stay recorded in any database that ran
// them, which gormigrate tolerates because the RdbManager runs with ValidateUnknownMigrations off
// (backend/core/rdb). Don't enable that validation without first reconciling those orphaned rows.
//
// The three migrations that had accumulated on top of that baseline — the tier presentation
// columns, the per-tenant shed-priority column, and the tier shed-priority seed — were folded
// back into it at the GA squash, which is what their own note here said would happen. Two were
// DDL and fold in as fields; the seed folded into seededTiers and is covered by
// baseline_seed_test.go, because migration-diff cannot see a row.
//
// CHANGING THE SCHEMA: register a migration (above). Do NOT rely on the baseline's
// AutoMigrate to converge a model change, and never edit the baseline — it builds
// from its own frozen snapshot types precisely so it does not track the live models
// (see baseline_snapshot.go and .agent-os/product/data-modeling.md). A new migration
// declares its own snapshot of just what it touches. Anything appended must be
// individually re-runnable, since migrations run with UseTransaction:false and replay
// from the top after a failure.
var MigrationChain = migrationreg.NewChain("user-management",
	NewBaselineSchema(),
	// ADR-077 tenant lifecycle. The first migration appended after the GA squash,
	// and the worked example of the rule above: its own snapshot, no live models.
	NewTenantPurgeStateMigration(),
	// ADR-077 the deletion record + its per-store ledger. Completion removes the
	// tenant row to release the token, so completion cannot be recorded on it.
	NewTenantPurgeRecordMigration(),
	// ADR-077 the ledger's note column: what a store DECIDED NOT TO LOOK AT, which
	// two of them could previously omit while reporting clean.
	NewTenantPurgeNoteMigration(),
	// ADR-079 the per-tenant basemap override: the tile source, its credit line, and
	// a fallback view. Moves the basemap off every browser's localStorage and onto
	// the tenant that owns the provider credential.
	NewTenantBasemapMigration(),
	// The per-tenant HELD-command ceiling: how many commands a tenant may have parked
	// because the platform is deliberately withholding dispatch from an absent device.
	// An offline fleet's backlog sits there for days and nothing drains it, so it is
	// bounded per tenant above the tier's default.
	NewTenantHeldCommandCeilingMigration(),
	// The three per-tenant geofence caps: how many positions one fence may carry, how
	// many fences the tenant may hold, and how many positions its whole fence set may
	// carry. All three carry a platform maximum — the first governance overrides that do —
	// and the third is the one that bounds a resource the tenant does not own, a compiled
	// fence set in a DETECT process serving every tenant. The costs are stated once, in
	// core/governance; this comment deliberately does not retell them.
	NewTenantGeoFenceCapsMigration(),
	// ADR-024 the dead-letter store: the queryable record of work a consumer
	// accepted and gave up on. It lives here, on the operator plane, so the read
	// surface never has to answer whether a per-entry failure reason is safe to
	// show a tenant.
	NewDeadLettersMigration(),
	// The per-tenant default LOCALE: the language a tenant's console opens in for a
	// user who has not chosen one. Rung 2 of the console's precedence — it beats the
	// browser's advertised languages and loses to an explicit user choice — which
	// moves "what language do we work in?" off every individual browser and onto the
	// tenant that has the answer.
	NewTenantLocaleMigration(),
	// The per-identity SESSION EPOCH: a random value every refresh and identity token
	// carries, and that a password reset, a disable or a delete changes. Before it, a
	// reset left every refresh token already issued able to keep rotating, and an
	// identity deleted and re-created under the same email inherited the old one's.
	NewIdentitySessionEpochMigration(),
	// The secrets table (ADR-059): user-management becomes a secret-store area, and
	// the first thing it seals is the private half of the JWT signing key. Built by
	// core's own migration body under an ID of this chain's, because the shared ID
	// predates everything above and the chain must stay in ID order.
	secrets.NewSecretStoreSchemaAt("20260923130000"),
	// The cleartext private keys leave signing_keys: every existing row, then the
	// column. The migration's own comment says why the rows are deleted rather than
	// demoted, and what it cannot reach (backups, WAL, dead tuples).
	NewSigningKeyPrivateHalfMigration(),
	// A tier's "no pill" becomes NULL: the colour column drops its NOT NULL and its ''
	// default, and every stored '' is converted. It was the one text column here that
	// could not hold NULL, and the only reason a private "emptiable" fold existed.
	NewTierColorNullableMigration(),
	// An identity's empty first/last name becomes NULL. The columns always allowed it;
	// the model now spells it, and this converts the '' rows already written. DML only.
	NewIdentityNamesNullMigration(),
	// The ingest and outbound rate ceilings name their units: ingest is metered in
	// readings and outbound in calls. Renames the two tenant override columns and
	// re-keys every tier config that declares either ceiling, the seeded tiers included.
	NewRateKeysNameUnitsMigration(),
	// Single sign-on through external identity providers: the connections, the tenants and
	// email domains each one serves, group->role mappings, explicit identity links and the
	// queue of refused sign-ins awaiting a link decision, plus iam_memberships.managed_by and
	// iam_tenants.sso_enforced. One migration for the whole feature; nothing here is served
	// until the slices that enforce it land.
	NewSsoConnectionsMigration(),
	// A connection's switch to sign people out at the provider too (OpenID Connect
	// RP-initiated logout) when they sign out here. Off for every existing connection.
	NewSsoProviderSignOutMigration(),
	// A connection's private CA bundle: extra trust anchors for that provider's TLS
	// certificate, beside the system roots. Empty for every existing connection.
	NewSsoCaBundleMigration(),
	// Customer users and delegated tenant administration (ADR-081). A membership may
	// carry a scope — the anchors that bound what it sees inside its tenant; NULL is the
	// whole tenant, as before.
	NewMembershipScopeMigration(),
	// A role may be owned by one tenant: iam_roles.tenant_id, NULL for the operator's
	// catalogue, and token uniqueness per catalogue and per tenant.
	NewRoleTenantMigration(),
	// The one-time invitation links a tenant administrator issues; the row keeps only
	// the digest of the link's secret.
	NewInvitationsMigration(),
	// A tenant's service accounts: non-human principals for the OAuth client_credentials
	// grant, their role assignments, and their secrets (keyed digests only).
	NewServiceAccountsMigration(),
	// The per-tenant self-registration (provisioning) rate override: the sustained rate
	// and burst at which a tenant's devices may register themselves, the fourth
	// governance dimension. Both columns NULL (inherit the tier, then the platform default).
	NewTenantProvisioningGovernanceMigration(),
	// Native multi-factor authentication for password sign-ins: the per-identity factor
	// (its seed sealed in the secret store, never in this table), the per-source failure
	// rows behind the lock, the single-use recovery codes, and iam_tenants.mfa_required.
	NewMfaMigration(),
	// The deletion record's erased_at: the standing claim that every store is clean and has
	// stayed clean for the settle window, earlier than completed_at (the token release).
	NewTenantPurgeErasedAtMigration(),
	// The placement table (core/partition): the one P, which shard group owns each
	// vpartition, and the tenants pinned to a vpartition by hand. Three new tables, no seed;
	// nothing routes by them yet.
	NewPartitionPlacementMigration(),
	// Agentic actions: a tenant's AGENT POLICY (a head row per tenant and its append-only
	// published versions) and the immutable agent flag on service accounts. No seed rows: a
	// tenant with no published policy has agent actuation off.
	NewAgentPolicyMigration(),
	NewAgentActuationOffMigration(),
	NewAgentActuationGenerationMigration(),
	// A password set through an invitation code admits a password sign-in only to the
	// tenants that vouched for it: iam_identities.password_from_invitation and
	// iam_memberships.admits_invited_password, with a backfill of the identities an
	// invitation created and the memberships whose invitation was accepted.
	NewInvitationPasswordScopeMigration(),
)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() { Migrations = MigrationChain.MustAssemble() }
