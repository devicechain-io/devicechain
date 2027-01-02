// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// Exemption excuses one table from the sweep, with the reason recorded next to it.
//
// A reason is mandatory and is not a formality: it is the only thing distinguishing
// "we checked, this holds nothing of any one tenant's" from "we could not work out
// what this was". The registry is read by a purge that is about to claim a tenant's
// data is gone, so an entry that cannot state why a table is safe to skip has not
// earned its place.
type Exemption struct {
	// Schema is the functional-area schema.
	Schema string
	// Name is the table name, matched exactly.
	Name string
	// Class is ClassExempt (holds no single tenant's data), ClassDeferred (holds
	// tenant data this mechanism does not yet erase), or ClassExternal (holds tenant
	// data that a named store erases by another route).
	Class Class
	// Reason says why. For ClassDeferred it must name what is left behind.
	Reason string
	// Store is the purge store that erases this table, for ClassExternal only. It is
	// the coordinator's store name, not prose: the point of naming it is that the
	// name can be checked against the registered store set, which is what stops
	// "something else handles it" from being an unfalsifiable claim.
	Store string
}

var commandBootRegistry = Table{Schema: "command-delivery", Name: "command_shadow_boots"}
var commandBrokers = Table{Schema: "command-delivery", Name: "command_shadow_brokers"}
var commandPublishers = Table{Schema: "command-delivery", Name: "command_shadow_publishers"}
var commandBootObservations = Table{Schema: "command-delivery", Name: "command_shadow_observations"}

// exemptions is every table the catalog cannot classify but the platform can explain.
//
// 🔴 THE RULE FOR ADDING TO THIS LIST: an entry is a claim about what a table HOLDS.
// Before adding one, look at the table's rows, not at its name, and then pick the class
// that is true rather than the one that is convenient:
//
//   - ClassExempt — it holds no data belonging to any single tenant.
//   - ClassExternal — it holds this tenant's data, but a named purge store erases it by
//     a route this sweep cannot take. The store name is not decoration: the coordinator's
//     side asserts that store is registered (see ExternalStores). Be exact about how far
//     that goes — it establishes that the NAMED store exists, not that it still covers
//     this table — but it is what turns "handled elsewhere" from an assertion into
//     something with a failing test behind it.
//   - ClassDeferred — it holds this tenant's data and NOTHING erases it. The reason must
//     name what survives, and every purge on the instance stops completing until it does.
//
// The three exist so the last case stays visible instead of blending into a wall of
// exemptions, and so the middle one does not have to masquerade as either neighbour: as
// exempt it would hide a real hole, as deferred it would block every purge over data that
// is in fact erased. Nothing is ClassDeferred today; that is a statement about where the
// arc got to, not a reason to stop reaching for it.
//
// The list is checked only for tables the catalog could not classify on its own, so a
// stale entry naming a table that has since gained a tenant column is inert rather
// than dangerous — the catalog wins.
var exemptions = []Exemption{
	{Schema: commandBrokers.Schema, Name: commandBrokers.Name, Class: ClassExempt, Reason: "Broker generations belong to publisher processes across all tenants and contain no tenant data."},
	{Schema: commandPublishers.Schema, Name: commandPublishers.Name, Class: ClassExempt, Reason: "Instance-wide process and container identities must survive tenant purge with their boot registrations."},
	{
		Schema: commandBootObservations.Schema, Name: commandBootObservations.Name, Class: ClassExempt,
		Reason: "Instance-wide publisher and broker observations with no tenant data. A purge must preserve the first look and the clearance audit.",
	},
	{
		Schema: commandBootRegistry.Schema, Name: commandBootRegistry.Name, Class: ClassExempt,
		Reason: "Instance-wide publisher identities, with no tenant data. A purge must preserve evidence of possible buffered commands.",
	},
	// ---- dashboard-management ------------------------------------------------
	{
		Schema: "dashboard-management", Name: "dashboard_share_budgets", Class: ClassExempt,
		Reason: "the public share endpoint's fixed-window request counters, keyed only by \"tenant:<token>\" or \"link:<id>\". " +
			"Each row stores the bucket key, window minute, spend, admitted count and throttled count. The share-budget sweep removes buckets whose window is more than seven days old.",
	},
	// ---- user-management: the instance's own control plane -------------------
	// As with audit_stream_pending and audit_stream_state, the NULL-only tenant_id
	// lets older catalogs classify coverage as direct during the rollout.
	{
		Schema: "user-management", Name: "audit_stream_coverage", Class: ClassExempt,
		Reason: "Instance coverage boundaries and stop reasons only. The tenant marker is constrained to NULL.",
	},
	//
	// This area is where "no tenant column" most often means "genuinely shared"
	// rather than "unmarked", because it holds the catalog every tenant is defined
	// against. Each entry below says which.
	{
		Schema: "user-management", Name: "iam_identities", Class: ClassExempt,
		Reason: "an identity is a PERSON and is instance-global: the same login can hold memberships " +
			"in several tenants, so deleting one tenant must not delete the human being. Their link to " +
			"the purged tenant is the membership row, which is tenant-scoped and IS swept.",
	},
	{
		Schema: "user-management", Name: "iam_identity_system_roles", Class: ClassExempt,
		Reason: "joins an identity to an INSTANCE-level role (operator, superuser). Both ends are " +
			"instance-global; no tenant is expressible in this table.",
	},
	// iam_roles is NOT here, and was until tenants could own roles (ADR-081). It now carries
	// a tenant column: a tenant's own roles (tenant_id = its token) are swept with it by the
	// catalog like any direct table, and the operator's catalogue (tenant_id NULL) matches no
	// tenant's predicate and is left alone — no exemption needed for either half. An entry
	// here would have been inert (the catalog wins over a stale exemption) but would have
	// told every reader that roles outlive their tenants, which for a tenant's own roles is
	// the retention the purge exists to end.
	{
		Schema: "user-management", Name: "iam_tenant_tiers", Class: ClassExempt,
		Reason: "operator-defined packaging (governance ceilings, AI model entitlement). A tier is " +
			"authored by the operator and read by tenants; it is not owned by one.",
	},
	{
		Schema: "user-management", Name: "iam_oauth_clients", Class: ClassExempt,
		Reason: "an OAuth client is a platform-level registration; the tenant is chosen per grant at " +
			"the authorize step, so no row here belongs to a tenant.",
	},
	{
		Schema: "user-management", Name: "signing_keys", Class: ClassExempt,
		Reason: "the instance's JWT signing keys, shared by every tenant's tokens.",
	},
	{
		Schema: "user-management", Name: "system_settings", Class: ClassExempt,
		Reason: "instance-wide settings; no tenant dimension.",
	},
	{
		Schema: "user-management", Name: "iam_idp_connections", Class: ClassExempt,
		Reason: "an external identity provider registration is instance-global: one connection can serve " +
			"several tenants, and one that serves none is still the operator's configuration. It holds " +
			"an issuer, a client id, the NAME of a sealed secret and the approved discovery snapshot — no " +
			"person and no tenant data. A tenant's relationship to a connection is the " +
			"iam_idp_connection_tenants row, which carries the tenant column and IS swept, along with " +
			"the tenant's role mappings.",
	},
	{
		Schema: "user-management", Name: "iam_idp_connection_domains", Class: ClassExempt,
		Reason: "an email domain asserted for an identity provider connection. It belongs to the " +
			"connection, not to a tenant (the connection may serve several), and names an organisation's " +
			"mail domain, not a person.",
	},
	{
		Schema: "user-management", Name: "iam_identity_links", Class: ClassExempt,
		Reason: "binds a PERSON to an external account, so it is identity-global exactly as " +
			"iam_identities is: the same person may hold memberships in several tenants. Deleting one " +
			"tenant must not unlink the human being. The link is removed with the identity (cascade), " +
			"and with its connection.",
	},
	{
		Schema: "user-management", Name: "iam_sso_link_requests", Class: ClassExempt,
		Reason: "a refused sign-in awaiting an operator's decision, keyed by connection and external " +
			"subject and naming the email the person presented. Like iam_identities it is instance-global " +
			"and is decided by the instance operator, not the tenant; it grants nothing and is removed " +
			"when decided or when its connection is deleted.",
	},
	{
		Schema: "user-management", Name: "iam_mfa_factors", Class: ClassExempt,
		Reason: "a second factor belongs to a PERSON, and identities are global exactly as " +
			"iam_identities is: the same person may hold memberships in several tenants, and deleting " +
			"one tenant must not remove the human being's factor. It holds the NAME of a sealed seed, " +
			"never the seed, and a failure count. It is removed with the identity (cascade, plus the " +
			"sealed seed in the same transaction).",
	},
	{
		Schema: "user-management", Name: "iam_mfa_source_failures", Class: ClassExempt,
		Reason: "the per-source half of a factor's lock: a count and a lock time keyed by factor and " +
			"client address prefix. It belongs to the factor, not to a tenant, and is removed with it " +
			"(cascade) or when a sign-in succeeds.",
	},
	{
		Schema: "user-management", Name: "iam_mfa_recovery_codes", Class: ClassExempt,
		Reason: "single-use recovery codes of a PERSON, held as digests only. Identity-global like the " +
			"factor they belong to; removed with the identity (cascade) and whenever the factor is " +
			"removed or the codes are regenerated.",
	},
	{
		Schema: "user-management", Name: "iam_tenant_purges", Class: ClassExempt,
		Reason: "the DELETION RECORD, which has to outlive the tenant it records — erasing it would " +
			"destroy the evidence that the erasure happened, and it is the only durable proof there " +
			"is once the tenant row is gone. What it retains about the tenant is stated rather than " +
			"waved at: the token, the purge epoch, a completion timestamp and a row count. No name, " +
			"no contact, no configuration. The token is unavoidable — a record that cannot say WHICH " +
			"tenant was erased is not a record.",
	},
	{
		Schema: "user-management", Name: "iam_tenant_purge_stores", Class: ClassExempt,
		Reason: "the deletion record's per-store ledger: one row per (purge, store) carrying a row " +
			"count, a completion flag and the text of anything left behind. It names no tenant except " +
			"through the record it belongs to, and it is the part an auditor reads to see WHAT was " +
			"erased rather than merely that something was.",
	},
	{
		Schema: "user-management", Name: "iam_partition_config", Class: ClassExempt,
		Reason: "the instance's one vpartition count P and the generation of its placement. No tenant " +
			"dimension at all: one row per instance.",
	},
	{
		Schema: "user-management", Name: "iam_vpartition_assignments", Class: ClassExempt,
		Reason: "which shard group owns each of the instance's P vpartitions. Keyed by vpartition, not " +
			"by tenant, so it holds no tenant's data and names no tenant.",
	},
	{
		Schema: "user-management", Name: "iam_tenant_vpartition_overrides", Class: ClassExempt,
		Reason: "a tenant token pinned to a vpartition by the operator: the token and a number, no name, " +
			"no contact, no configuration. It is retained THROUGH the purge, because the purge reaches " +
			"the tenant's stores through that placement and so needs it until the very end, and " +
			"cleared at token release: the completion step deletes the pin in the same transaction " +
			"as the tenant row, so a successor taking the token is not placed by its predecessor's " +
			"pin. The column is tenant_token, not tenant, so the sweep does not classify it as tenant " +
			"data. What it retains is stated: the token of a pinned tenant, until the token is released.",
	},
	{
		Schema: "user-management", Name: "iam_tenants", Class: ClassExempt,
		Reason: "the tenant's OWN row, and the one table the sweep must not touch. It holds the token " +
			"reservation that stops a successor being created mid-purge, so it is removed by the " +
			"completion step after every other area has been swept and verified — never by the sweep " +
			"that depends on it.",
	},

	// ---- ai-inference: operator-owned provider registry ----------------------
	{
		Schema: "ai-inference", Name: "ai_providers", Class: ClassExempt,
		Reason: "operator-registered inference providers (endpoint + write-only key handle). Shared " +
			"across tenants; a tenant's ACCESS to one is the grant row, which is tenant-scoped and " +
			"IS swept.",
	},
	{
		Schema: "ai-inference", Name: "ai_provider_tier_grants", Class: ClassExempt,
		Reason: "grants a provider to a TIER, not to a tenant. Per-tenant grants live in " +
			"ai_provider_tenant_grants, which carries a tenant column and is swept.",
	},

	// ---- event-management: the usage rollup's own bookkeeping ----------------
	{
		Schema: "event-management", Name: "tenant_usage_ledger", Class: ClassExempt,
		Reason: "records which UTC hours of each day the usage rollup has computed, for ALL tenants " +
			"at once (one row per day, a bitmask of hours). It names no tenant and holds no " +
			"tenant's figures; those are in tenant_usage_daily/_hourly/_devices, which carry a " +
			"tenant column and are swept.",
	},
	{
		Schema: "event-management", Name: "tenant_usage_state", Class: ClassExempt,
		Reason: "the usage rollup's own watermark: one row per rollup naming the next UTC hour it " +
			"owes. It names no tenant and holds no tenant's figures.",
	},

	{
		Schema: "event-management", Name: "rollup_levels", Class: ClassExempt,
		Reason: "records, per rollup level, the hour from which the level is complete. It names no " +
			"tenant and holds no tenant's figures; the aggregates it describes are classified " +
			"through their own materializations.",
	},
	{
		Schema: "event-management", Name: "analytics_surface_generation", Class: ClassExempt,
		Reason: "a single instance-wide row recording which build generation last reconciled the " +
			"SQL/BI analytics surface. It names no tenant and holds no tenant's data.",
	},

	// ---- device-management: token quarantine drain proof --------------------
	{
		Schema: "device-management", Name: "device_token_downstream_checkpoints", Class: ClassExempt,
		Reason: "Instance-wide device token drain checkpoint with a revision and stream cuts only. Holds no tenant data.",
	},

	// ---- device-state: projection affinity control state --------------------
	// Register these a release before their DDL so v1.12 purge workers can
	// classify the live catalog during a v1.13 rolling upgrade. Tenant-bearing
	// ledgers are handled by affinityTenantTables and the normal column rule.
	{
		Schema: "device-state", Name: "projection_affinity_bootstrap", Class: ClassExempt,
		Reason: "Instance-wide provisioning marker for database identity, protocol, topology and initial source " +
			"positions. Holds no tenant bindings. Preserve it during a tenant purge.",
	},
	{
		Schema: "device-state", Name: "projection_affinity_worker_leases", Class: ClassExempt,
		Reason: "Instance-wide worker identities, capacity and lease expiry. Workers serve many tenants. Preserve " +
			"their registrations during a tenant purge.",
	},
	{
		Schema: "device-state", Name: "projection_affinity_bucket_leases", Class: ClassExempt,
		Reason: "Instance-wide bucket ownership, fencing generations and expiry. Each bucket serves many tenants. " +
			"Preserve the leases and their generations during a tenant purge.",
	},
	{
		Schema: "device-state", Name: "projection_affinity_relay_leases", Class: ClassExempt,
		Reason: "Instance-wide relay ownership and expiry per physical source stream. Preserve the leases so " +
			"relays can continue to serve the other tenants on each source.",
	},
	{
		Schema: "device-state", Name: "projection_affinity_relay_progress", Class: ClassExempt,
		Reason: "Instance-wide source coordinates and window bounds per physical source, with no tenant tokens, " +
			"per-member state or payloads. Preserve the shared relay position during a tenant purge.",
	},
	{
		Schema: "device-state", Name: "projection_affinity_bucket_checkpoints", Class: ClassExempt,
		Reason: "Instance-wide committed stream position per bucket, with no tenant tokens or payloads. Preserve " +
			"the shared position so the other tenants can resume in order.",
	},

	// ---- dc_rollout_fence: the shared rollout fence's private ledger ---------
	// Owned by the instance's NOLOGIN fence owner, outside every functional area. dcctl creates
	// these only at the first `dcctl rollout-fence raise`, which waits until no pod of an earlier
	// release (whose purge could not classify them) is left, so this release is the first to
	// meet them. None holds a tenant token: the fence is per instance and per functional area.
	{
		Schema: "dc_rollout_fence", Name: "rollout_protocol_floors", Class: ClassExempt,
		Reason: "Instance-wide protocol floor per functional area (instance, area, level). No tenant data; " +
			"a floor applies to every tenant's writes alike.",
	},
	{
		Schema: "dc_rollout_fence", Name: "rollout_protocol_advertisements", Class: ClassExempt,
		Reason: "Per-process evidence: Pod UID and name, container incarnation, image digest, protocol level " +
			"and heartbeat. Describes the instance's own processes, each serving every tenant; no tenant data.",
	},
	{
		Schema: "dc_rollout_fence", Name: "fence_state", Class: ClassExempt,
		Reason: "One revision counter per functional area, bumped when its floor changes. No tenant data.",
	},
	{
		Schema: "dc_rollout_fence", Name: "writer_generations", Class: ClassExempt,
		Reason: "Which database login writes which area at which protocol level. Logins are per instance " +
			"and area, never per tenant; no tenant data.",
	},
	{
		Schema: "dc_rollout_fence", Name: "raise_operations", Class: ClassExempt,
		Reason: "One row per floor-raise epoch: its target levels by area and its state. Instance " +
			"operations, no tenant data.",
	},
	{
		Schema: "dc_rollout_fence", Name: "write_guards", Class: ClassExempt,
		Reason: "Registered write guards: area, guard name, the protected table and the epoch it last " +
			"acknowledged. Names tables, not rows; no tenant data.",
	},

	// ---- usage meters: coverage bookkeeping, listed AHEAD of its tables ------
	// The daily usage report's registered-device, accepted-command, AI-call and connector-
	// dispatch meters add four tenant-free bookkeeping tables in a LATER release than this one. A user-management
	// pod of this release, still running beside the release that creates them, classifies
	// the live catalog on every purge pass and would refuse every tenant purge with
	// ErrUnclassified, so the exemptions ship first. The per-tenant totals beside them
	// carry tenant_id and are swept by the ordinary column rule; nothing is needed here.
	{
		Schema: "device-management", Name: "usage_inventory_seals", Class: ClassExempt,
		Reason: "one row per UTC day whose registry cutoff was taken under the device write " +
			"fence: a date and nothing else. It names no tenant and holds no balance; the " +
			"balances live in tenant_usage_inventory, which carries tenant_id and is swept.",
	},
	{
		Schema: "command-delivery", Name: "usage_command_coverage", Class: ClassExempt,
		Reason: "a single instance-wide row holding the first UTC day the command admission " +
			"counter covers and the last day it has sealed: two dates. It names no tenant; the " +
			"counts live in tenant_usage_command_stripes (open days) and tenant_usage_commands " +
			"(sealed days), which carry tenant_id and are swept.",
	},
	{
		Schema: "ai-inference", Name: "usage_ai_coverage", Class: ClassExempt,
		Reason: "instance-wide UTC dates for the first covered AI admission day and the last sealed day. " +
			"The dates carry no tenant usage; tenant_usage_ai_receipts carries tenant_id and is swept.",
	},
	{
		Schema: "outbound-connectors", Name: "usage_connector_coverage", Class: ClassExempt,
		Reason: "instance-wide UTC dates for the first covered REACT dispatch day and the last sealed day. " +
			"The dates carry no tenant usage; tenant_usage_connector_receipts carries tenant_id and is swept.",
	},

	// ---- event-processing: the DETECT engine's own state --------------------
	// detect_stream_topology was listed one release AHEAD of the migration that creates it,
	// so a user-management pod from the previous release, still running beside a newer
	// event-processing during a rolling upgrade, classifies the table instead of refusing
	// every tenant purge with ErrUnclassified. Keep it: removing it would undo that.
	{
		Schema: "event-processing", Name: "detect_stream_topology", Class: ClassExempt,
		Reason: "Instance-wide stream suffix, group count and format version only; no tenant data or checkpoint partitions.",
	},
	{
		Schema: "event-processing", Name: "detect_snapshots", Class: ClassExternal, Store: "detect",
		Reason: "🔴 HOLDS TENANT DATA THAT THIS SWEEP CANNOT REACH, and is erased by the `detect` " +
			"store instead. One row per DETECT partition (one per instance, or one per shard group " +
			"when resolved-events is sharded), each an opaque blob holding EVERY one of its tenants' open detection windows " +
			"and timers — including buffered event values for the purged tenant. It has no tenant " +
			"column because the engine keys tenancy inside the payload (on the rule id), which no " +
			"SQL predicate can address. Deleting the row is not the answer either: it is the " +
			"checkpoint every other tenant's replay-correct recovery depends on. So the erasure " +
			"runs where the state is owned — the `detect` store asks the engine that owns the " +
			"partition to evict the tenant in-process and re-checkpoint, and the row is rewritten " +
			"without it rather than deleted.",
	},
}

// affinityTenantTables records the purge contract for the future per-member
// ledgers. The catalog must still discover the tenant column. The migration and
// activation must give the relational eraser DELETE and SELECT on these tables.
var affinityTenantTables = map[Table]string{
	{Schema: "device-state", Name: "projection_affinity_source_dedup"}: "Tenant-scoped source-coordinate " +
		"deduplication records for applied members. Delete and verify by tenant_id after fencing and draining affinity work.",
	{Schema: "device-state", Name: "projection_affinity_source_dispositions"}: "Tenant-scoped source-member " +
		"disposition records. Delete and verify by tenant_id after fencing and draining affinity work.",
}

// DetectPartitionsQuery lists the DETECT partitions that hold a durable checkpoint.
//
// It lives here, beside the exemption entry for the same table, because those are two facts
// about ONE table and they have to move together: the entry says detect_snapshots is erased
// out of band, and this is the statement the store erasing it uses to find out who owes an
// answer. The alternative is a literal in the store and a copy of it in the test that proves
// the literal works — which proves it about the copy.
//
// It is a raw statement rather than a model read on purpose. The shape belongs to
// event-processing; one column of one table is a far smaller thing for another area to
// depend on than a struct that area is free to change, and the dependency is pinned by
// TestTheDetectPartitionQueryRunsOnTheRealSchema in the migration drill, which executes it
// against a database with every area's migrations applied.
const DetectPartitionsQuery = `SELECT partition_id FROM "event-processing"."detect_snapshots"`

// ExternalStores returns the purge-store names the registry's ClassExternal entries
// claim their tables are erased by, deduplicated.
//
// It exists so the claim can be checked from the other end. This package cannot see
// the coordinator's store set — core cannot import a service — so on its own an
// external entry is only an assertion that something, somewhere, erases the table.
// Exposing the names lets the side that OWNS the store set assert the correspondence,
// which is the difference between a documented hole and a closed one. Without it the
// failure is silent in exactly the direction that matters: renaming or dropping a
// store leaves the table classified external and swept by nobody, and every purge
// completes reporting success.
func ExternalStores() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, e := range exemptions {
		if e.Class != ClassExternal || seen[e.Store] {
			continue
		}
		seen[e.Store] = true
		out = append(out, e.Store)
	}
	return out
}

// exemptionFor returns the registry entry covering a table, if one exists.
//
// Matching is EXACT on both schema and name — there is no pattern language, and that is
// a deliberate narrowing. The one repetition worth generalising is each area's own
// gormigrate bookkeeping table, and it is handled by migrationTableExemption below,
// which derives the exact name from the schema instead of matching a suffix. The
// difference is not cosmetic: a `*_migrations` rule would also exempt a future feature
// table that happened to end in that word — say a firmware `channel_migrations` — under
// a reason about gormigrate that has nothing to do with it, and the coverage gate would
// go green over real tenant data.
func exemptionFor(t Table) (Exemption, bool) {
	if e, ok := migrationTableExemption(t); ok {
		return e, true
	}
	if e, ok := fenceTableExemption(t); ok {
		return e, true
	}
	for _, e := range exemptions {
		if e.Schema == t.Schema && e.Name == t.Name {
			return e, true
		}
	}
	return Exemption{}, false
}

// writerFloorExemption covers the tables that decide which logins may write claims. A CHECK keeps
// their tenant_id NULL, so they hold no tenant's rows, and the purge's login has no rights on them: a
// DELETE that matches nothing is refused all the same.
func writerFloorExemption(t Table) (Exemption, bool) {
	if config.SchemaOwnerLoginKey(t.Schema) == "" || !slices.Contains(rdb.WriterFloorTables, t.Name) {
		return Exemption{}, false
	}
	return Exemption{Schema: t.Schema, Name: t.Name, Class: ClassExempt,
		Reason: "Instance-wide writer registrations. A CHECK keeps tenant_id NULL, and the purge's login has no rights on them."}, true
}

// migrationTableExemption covers one table per area: the gormigrate ledger, whose name
// rdb.MigrationTableName derives from the functional area by replacing dashes with
// underscores. Deriving the name the same way means this matches that table and nothing
// else in the schema.
func migrationTableExemption(t Table) (Exemption, bool) {
	if t.Name != strings.ReplaceAll(t.Schema, "-", "_")+"_migrations" {
		return Exemption{}, false
	}
	return Exemption{
		Schema: t.Schema, Name: t.Name, Class: ClassExempt,
		Reason: "gormigrate bookkeeping: one row per applied migration id, for this functional " +
			"area. Records schema history, never tenant data.",
	}, true
}

// fenceTableExemption covers the second table every area carries: the ADR-077 erasure
// fence, created by core in each schema it manages (see rdb.PurgedTenant).
//
// 🔑 THE HONEST PART IS THAT THIS TABLE DOES NAME A TENANT. It is exempt anyway, and not
// because the token in it is unimportant — it is the same identifier the deletion record
// deliberately retains, on the same reasoning: a record certifying that a tenant's data
// was erased cannot certify anything if it may not say whose. What it holds is evidence
// OF the erasure, not any of the data erased. There is no measurement, no device, no
// address and no name in it; the columns are a token, the purge cut, and two timestamps.
//
// 🔴 SWEEPING IT WOULD DELETE THE FENCE MID-PURGE. The fence is planted before the sweep
// precisely so writes stop while the sweep runs; a sweep that then deleted it would
// re-open the area on its own last statement, and every subsequent pass would repeat the
// cycle while reporting the area clean. The row is not left behind either — the pass that
// releases the token stamps it completed, which is what lets a successor at that token
// write. That is the mechanism, not an omission from it.
func fenceTableExemption(t Table) (Exemption, bool) {
	if t.Name != rdb.FenceTable {
		return Exemption{}, false
	}
	return Exemption{
		Schema: t.Schema, Name: t.Name, Class: ClassExempt,
		Reason: "the ADR-077 erasure fence for this functional area: one row per purge of a " +
			"token, carrying the token, the purge epoch and when the fence was planted and " +
			"lifted. It is evidence OF an erasure and holds none of the data erased. Sweeping " +
			"it would delete, inside the sweep's own transaction, the fence that stops writes " +
			"arriving while the sweep runs.",
	}, true
}

// Redaction keeps a table's rows and destroys the identifiers in them, for a table the
// platform has decided to RETAIN through a purge.
//
// It is a different kind of statement from an Exemption and lives in its own type for
// that reason. An exemption says "this table holds nothing of the tenant's". A redaction
// says the opposite — the table holds the tenant's personal data, the rows are being kept
// on purpose, and here is exactly which columns stop carrying anyone's identity.
type Redaction struct {
	// Name is the table name, matched exactly, in any schema.
	Name string
	// Columns are emptied for the purged tenant's rows. Every one of them must be
	// nullable or defaulted; the purge writes the empty string, not NULL, so the value
	// reads back through every existing surface exactly as an unset one always has.
	Columns []string
	// Reason says what is retained and why, and what the redaction costs.
	Reason string
}

// RetainedSeparator joins a purged tenant's token to its purge epoch in RetainedTenant.
//
// It is outside the token grammar (core.ValidateToken admits letters, digits, hyphen and
// underscore), so no tenant can ever be created whose token equals a retained key, and no
// tenant-scoped read — which matches its tenant column exactly — can reach a retained row.
const RetainedSeparator = "~"

// RetainedTenant is the value a purge writes into the tenant column of the rows it RETAINS
// for a tenant (see redactions), in place of the bare token.
//
// 🔴 WHY THE TOKEN ALONE IS NOT ENOUGH. A token is released when its purge completes, and a
// new tenant may then be created with it. Every tenant-plane read selects on the tenant
// column, so retained rows left under the bare token would be read back by that new tenant
// as its own history. Re-keying them is what separates the two: the retained rows stay
// where an operator can find them, and stop belonging to whichever tenant holds the token.
//
// The epoch is rendered exactly as the deletion record publishes it (RFC 3339 with
// fractional seconds, UTC), so the key can be read off the record as "{token}~{epoch}".
// The record identifies one purge, so two purges of one token keep two sets of retained
// rows apart.
func RetainedTenant(token string, epoch time.Time) string {
	return token + RetainedSeparator + epoch.UTC().Format(time.RFC3339Nano)
}

// redactionFor returns the redaction covering a table, if one exists.
//
// 🔴 IT MATCHES IN ANY SCHEMA, like the migration-bookkeeping and fence rules, because
// audit_events is core-owned and exists in every functional area's schema. A per-schema
// list would be ten entries that have to be extended when an area is added — and the area
// that got missed would keep its tenants' emails through every erasure, with the coverage
// gate green because the catalog can explain that table perfectly well.
func redactionFor(t Table) (Redaction, bool) {
	for _, r := range redactions {
		if r.Name == t.Name {
			return r, true
		}
	}
	return Redaction{}, false
}

// redactions is every table kept through a purge with its identifiers destroyed.
//
// 🔴 THE RULE FOR ADDING TO THIS LIST: a redaction is a decision to RETAIN a tenant's
// rows past their erasure, so it needs a reason that says what the retained row is
// evidence OF. If the answer is "nothing in particular", the table wants ClassDirect and
// the sweep. And the columns must be exhaustive: a redaction that covers one of two
// channels is worse than none, because it reads as the question having been settled.
var redactions = []Redaction{
	{
		Name:    "audit_events",
		Columns: []string{"actor", "entity_label", "on_behalf_of"},
		Reason: "the audit journal is retained through a purge because it is the evidence that " +
			"the deletion happened — sweeping it destroys the record of the erasure it is part of. " +
			"Every column that CARRIES a person's name is emptied: `actor` is the acting JWT's username, " +
			"which for every human token IS the email; `entity_label` is documented as a token, name " +
			"or email, and really carries both — an identity row's label IS its email, and the " +
			"customer-chosen tokens promoted from TokenReference across ~26 models are routinely " +
			"people's and companies' names; `on_behalf_of` is the principal an approver acted for, " +
			"which is the proposer's email (no row carries one yet, and it is listed ahead of its " +
			"first writer so that writer cannot ship before the redaction). `client_id` (an OAuth " +
			"client label), `session_id` (an opaque random sign-in value) and `proposal` (a server " +
			"token) name no one and are retained with the rest of the shape. What survives is the SHAPE of the activity: when, which " +
			"table, which operation, how many rows. What is destroyed cannot be recovered: the " +
			"columns are written empty rather than hashed, because an email is a low-entropy " +
			"enumerable space and a digest of one is reversible by anyone holding a user list. " +
			"Two bounds, so this is not read as more than it is: `entity_pk` still points at the " +
			"row that changed, and for a profile edit that row is an identity, which survives the " +
			"purge deliberately — so an operator who can read both can still join them. And a " +
			"purge selects on `tenant_id`, so the auth rows written before a tenant is chosen, " +
			"which carry an email and no tenant, are reached by no tenant's deletion at all. The " +
			"retained rows are also RE-KEYED: their `tenant_id` becomes RetainedTenant(token, epoch), " +
			"so a later tenant created with the released token does not read them as its own " +
			"history, while an operator finds them from the deletion record.",
	},
}
