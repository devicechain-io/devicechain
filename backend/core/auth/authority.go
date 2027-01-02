// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"slices"
	"sort"
)

// Authority is an atomic, capability-style permission of the form
// "resource:action" (e.g. "device:write"). Authorization is capability-based
// (ADR-008 RBAC): a Role bundles a set of authorities, a user's effective
// authorities are the union of their roles', and a resolver checks for the
// specific authority it requires — never a role name — so a role can be
// re-scoped without code changes.
type Authority string

// Tier declares the plane an authority belongs to, mirroring iam.RoleScope on the
// role that grants it (ADR-033). It closes a gap the two had between them: a role
// carried a scope, but the authorities inside it carried none, so nothing stopped a
// *tenant*-scoped role from being granted an instance-global capability like
// ai:admin — which is exactly how the ADR-065 provider screen ended up reachable
// from the tenant console (ADR-065, "how it arose").
//
// The tier is enforced in two places, and it takes both to close the hole:
//
//   - At the CHECK (Authorize): a tenant access token can never satisfy a
//     system-tier authority, however privileged it is. This is what the flat
//     vocabulary could not express — the seeded `tenant-admin` role grants "*",
//     which HasAuthority passes for every check, so tiering the authority alone
//     would have changed nothing. Service tokens are NOT bound by this: they are
//     instance-level machine callers minted from the shared service secret with an
//     explicit least-privilege list (see TokenTypeService), not tenants — the
//     enforcing services read tenant:read that way.
//   - At the GRANT (user-management's role validation): a tenant-scoped role may
//     not name a system-tier authority, so an operator cannot build a role that
//     LOOKS like it confers provider admin while the check above silently refuses
//     it.
type Tier string

const (
	// TierSystem is instance-global: the capability spans tenants and is an
	// operator concern (the tenant registry, the role catalog, instance settings,
	// the OAuth client allowlist, the AI provider list). It rides an identity token
	// on an admin plane, or a service token between services.
	TierSystem Tier = "system"
	// TierTenant is scoped to one tenant's own resources. It rides a tenant access
	// token on the data plane.
	TierTenant Tier = "tenant"
)

// Tiers is the set of tiers an authority belongs to. It is a SET rather than a
// single tier because a capability can honestly exist on both planes: audit:read is
// the standing example — a tenant reads its own journal on device-management's data
// plane, and an operator reads the instance journal on user-management's admin
// plane. That is one capability with two scopes, not two capabilities.
//
// Dual-tier is deliberately rare, and a test names the ones that are (audit:read,
// role:read and role:write), so adding another is a decision rather than a slip. It is also the weakest entry in the
// model: an authority listing both tiers is satisfiable from a tenant access token,
// so it must never gate something instance-global. When in doubt, single-tier.
type Tiers []Tier

// Has reports whether the set contains a tier.
func (t Tiers) Has(x Tier) bool {
	for _, v := range t {
		if v == x {
			return true
		}
	}
	return false
}

// system and tenant name the two common cases so the vocabulary below reads as a
// declaration rather than as slice literals.
var (
	system = Tiers{TierSystem}
	tenant = Tiers{TierTenant}
)

const (
	// AuthorityAll is the super-authority: a subject holding it passes every
	// authorization check AT ITS OWN TIER. The bootstrap superuser's system role
	// grants it, and so does the seeded tenant-admin tenant role — which is why
	// Authorize tiers the check rather than trusting "*" to mean the same thing on
	// both planes. On a tenant access token "*" means "every tenant-tier
	// authority", which is now literally what it does.
	AuthorityAll Authority = "*"

	// Identity + role directory (user-management). UserRead/UserWrite gate the
	// admin identity and membership operations; RoleRead/RoleWrite gate the role
	// catalog (ADR-033) on the admin plane and, since ADR-081, the roles a tenant
	// owns on its own data plane (see the vocabulary entry for why that is one
	// capability with two scopes rather than two capabilities).
	UserRead  Authority = "user:read"
	UserWrite Authority = "user:write"
	RoleRead  Authority = "role:read"
	RoleWrite Authority = "role:write"

	// MemberRead / MemberWrite gate a tenant administering its OWN members on its own
	// data plane (ADR-081): listing members and invitations, and inviting, assigning
	// roles, setting a member's scope, enabling, disabling and removing. Tenant-tier
	// only. They are deliberately NOT user:read/user:write re-tiered: on the admin
	// plane user:write creates identities and resets passwords, and on a tenant role
	// it would be the strongest-looking string on a role that cannot touch an
	// identity. Neither is in the viewer baseline.
	MemberRead  Authority = "member:read"
	MemberWrite Authority = "member:write"
	// MemberVerify is reserved for dashboard-management's internal query. It has no role tier.
	MemberVerify Authority = "member:verify"
	// ShareLinkRead is reserved for dashboard-management's share-link peers.
	ShareLinkRead Authority = "share-link:read"
	// IdentitySessionStanding is reserved for the fleet manager's question about a provider
	// sign-in (identitySessionStanding on the admin plane). It has no role tier.
	IdentitySessionStanding Authority = "identity:session-standing"

	// CommandReconcile is reserved for the dispatch reconciler's reads of, and final reports on,
	// dispatch attempts whose holder is gone. It is not command:claim: a holder of that one could
	// otherwise discharge another process's send, and the reconciler could take a command out of
	// delivery. It has no role tier, and the shared secret never mints it.
	CommandReconcile Authority = "command:reconcile"
	// OTAEligibilityRead is reserved for device-management's read-only assignment preview.
	OTAEligibilityRead Authority = "ota:eligibility-read"
	// ReportToken is reserved for the board-report caller's operations on user-management's
	// internal listener (core/boardreport). It has no role tier, and the shared secret never
	// mints it.
	ReportToken Authority = "report:token"
	// OTAFleetHandoff authorizes the fleet receipt operations and exact-attempt reads.
	OTAFleetHandoff Authority = "ota:fleet-handoff"
	// CommandFleetHandoff is reserved for device-management's bulk command changes: handing one
	// approved line to command-delivery and reading what became of it.
	CommandFleetHandoff Authority = "command:fleet-handoff"

	// Tenant control plane (user-management admin API, ADR-033).
	TenantRead  Authority = "tenant:read"
	TenantWrite Authority = "tenant:write"

	// UsageRead reads the per-tenant usage record on the instance admin plane
	// (event-management's tenantEventUsage). System-tier only: it is what a self-hoster
	// bills their own customers from, so it is an operator's view across tenants, and a
	// tenant does not read its own figures through it. It is its own authority rather than
	// tenant:read so a billing integration can be granted the usage record without the
	// tenant catalogue.
	UsageRead Authority = "usage:read"

	// Device management (device-management). Enforcement is rolled out per service
	// in later PRs; the vocabulary is defined here up front so resolvers across
	// services reference one canonical set.
	DeviceRead  Authority = "device:read"
	DeviceWrite Authority = "device:write"

	// DeviceESIMIdentifiersRead permits full EID and ICCID reads and exact matching.
	DeviceESIMIdentifiersRead Authority = "device:esim:identifiers:read"

	// FleetOperate is reserved for starting, pausing, resuming and aborting fleet
	// operations over a tenant's devices, in addition to each effect's own authority.
	//
	// SEPARATE FROM device:write BECAUSE OF BLAST RADIUS: one call can change every
	// device in a tenant. Permission to edit one device must not thereby permit a
	// fleet-wide change.
	//
	// It is tenant-tier: it acts within ONE tenant and confers nothing over clusters,
	// the fleet manager or any cloud identity. Holders of "*" satisfy it. It is not
	// seeded into any built-in role; custom roles may grant it explicitly.
	//
	// It gates the bulk-change operations (Preview from v1.10) and their readiness query. It shipped
	// a release ahead of them because role writes validate the whole authority set: a
	// previous-release user-management pod refuses a role containing a name it does not
	// know, even when the edit changes something unrelated to that authority.
	FleetOperate Authority = "fleet:operate"

	// FleetExportEvidence permits a whole-tenant human member to extract a signed
	// bulk-change evidence file (Preview): the metadata query and the download check it,
	// together with device:read and the member's current standing. It was reserved in v1.13,
	// a minor before anything checked it, so every previous-release user-management pod in
	// a rolling upgrade already accepts roles naming it. No OAuth ceiling or service token
	// may carry it.
	FleetExportEvidence Authority = "fleet:export-evidence"

	// ControlHold permits placing, renewing, releasing and reading control holds (Preview
	// from v1.11): a person's recorded claim on a device's, or a published group version's,
	// control points.
	//
	// 🔴 A HOLD REFUSES EFFECTS ONLY IN A TENANT THAT ENFORCES CLAIMS. There this authority is
	// the power to stop other writers; in SHADOW, the default, a hold records and refuses nothing.
	//
	// SEPARATE FROM device:write because a hold is a supervisory instrument over what other
	// writers may do, not an edit of the device. It is tenant-tier and confers nothing
	// outside one tenant. Holders of "*" satisfy it. It is not seeded into any built-in
	// role; custom roles may grant it explicitly, and a member whose access is limited to
	// part of the tenant acts only on the holds inside that part.
	//
	// Role writes validate the whole authority set, so a previous-release user-management
	// pod refuses a role naming it, even on an edit that changes something else: grant it
	// only once every user-management pod runs this release, and remove the grants before
	// a downgrade.
	ControlHold Authority = "control:hold"

	// Event history (event-management) + live state (device-state).
	EventRead Authority = "event:read"

	// EventExport permits a whole-tenant member to inspect and manage Parquet
	// delivery, including its destination and publication evidence. Keep it
	// separate from the viewer baseline and agent grants.
	EventExport Authority = "event:export"
	StateRead   Authority = "state:read"

	// StateDemote permits returning a source's ASSERTED device-state rows to
	// INFERRED — releasing a presence source's custody of devices it is no longer
	// speaking for (ADR-067 demotion). It gates device-state's
	// demoteAssertedPresence mutation, the manual door beside the automatic
	// release a source performs at its own disable boundary.
	//
	// 🔴 SEPARATE FROM state:read BECAUSE IT IS A WRITE, AND SEPARATE FROM ANY
	// state:write BECAUSE THERE ISN'T ONE. Every other door onto this projection is
	// a read; this is the only thing that writes it from outside the event pipeline,
	// and its blast radius is an entire event source's devices in one call. Folding
	// it into state:read would hand a fleet-wide presence write to every viewer, and
	// the read-only baseline every enabled member receives carries state:read.
	//
	// It is tenant-tier: a demotion acts on ONE tenant's own projection rows, scoped
	// by the same RDB callback as every read beside it. Nothing about it spans
	// tenants, so system-tier would be a category error — and would make the
	// mutation unreachable from the plane it is served on.
	//
	// It is deliberately absent from user-management's read-only viewer baseline,
	// which needs no test of its own: that baseline is asserted to hold only
	// authorities ending in ":read", and this one does not.
	StateDemote Authority = "state:demote"

	// Position (event-management history + device-state's last-known projection).
	//
	// 🔴 SEPARATE FROM EventRead ON PURPOSE, and the separation only works while the
	// read-only baseline does NOT grant it. Every event read is otherwise gated on a
	// single event:read, which would make a device's POSITION carry exactly the same
	// permission as its temperature. Knowing where a vehicle — or a person — is
	// differs in kind from knowing how warm it is, and fleet and workforce tenants
	// ask about that distinction immediately.
	//
	// It is deliberately absent from viewerAuthorities. Putting it there would make
	// the split ceremonial: every enabled member would receive it on top of their
	// roles and nobody would ever have chosen to grant it. Note that it satisfies
	// TestViewerAuthoritiesAreReadOnly trivially, since it ends in ":read" — that
	// test constrains what MAY be in the baseline, never what must, so it cannot
	// catch a later mistake here. The ABSENCE is the decision and it needs its own
	// test.
	//
	// Adding it now is cheap; adding it once roles exist in the wild is a breaking
	// change to every one of them.
	LocationRead Authority = "location:read"

	// LocationInstalledRead gates reading where a FIXED asset was installed: a streetlight,
	// a parking spot, a cabinet. That is installation data, not a track, so it is a narrower
	// capability than LocationRead and can be granted without it.
	//
	// 🔴 LocationRead IMPLIES THIS ONE and this one never implies LocationRead. Authority is
	// checked per position SOURCE before any fallback runs: a caller holding only this
	// authority is handed the installed position even when the device also reports fresh GPS,
	// and is never handed the effective position, because the effective rule would give it a
	// live fix. See CanReadInstalledPosition for the one place the implication lives.
	//
	// It is deliberately absent from the viewer baseline (a maintainer decision, not a
	// default): whether lamp-post coordinates belong in the pinned baseline is a separate
	// question from whether the authority exists.
	LocationInstalledRead Authority = "location:installed:read"

	// Alarms (device-management, ADR-041). AlarmRead gates reading raised alarms;
	// AlarmWrite gates the operator transitions (acknowledge, clear). Distinct from
	// device:* because acknowledging an alarm is an operational action a monitoring
	// operator performs, not a change to the device or its profile.
	AlarmRead  Authority = "alarm:read"
	AlarmWrite Authority = "alarm:write"
	// Preview grants for tenant-owned roles only, after writer convergence.
	// Each requires an explicit console grant and confers no raw write.
	AlarmDelegatedAckPropose Authority = "alarm:propose-delegated-ack"
	AlarmDelegatedAckReview  Authority = "alarm:review-delegated-ack"

	// Command delivery (command-delivery).
	CommandRead  Authority = "command:read"
	CommandWrite Authority = "command:write"
	// CommandClaim permits taking a still-dispatchable command OUT of the delivery
	// sweep's reach in order to dispatch it directly — the LwM2M wake drain, which
	// issues a sleeping device's withheld commands over the CoAP session it opens on
	// Register. It is deliberately NOT part of command:write.
	//
	// 🔴 It is SYSTEM-tier, and that tier is what enforces "service tokens only".
	// Claiming is not an operation any human performs: it removes a command from the
	// dispatchable set WITHOUT publishing it, so a caller that claims and then fails
	// to dispatch leaves the command sitting in SENT until it dies as TIMEOUT — a
	// terminal that blames the DEVICE for a delivery the platform suppressed. Cancel
	// records the truth; this manufactures a lie with nothing in the audit trail to
	// contradict it.
	//
	// Splitting it from command:write is what makes the grant PRECISE rather than
	// merely restricted. Gating on command:write plus a token-type check would still
	// admit every service holding command:write — event-processing's REACT sink mints
	// exactly that — so a mutation for one caller would answer to two. A separate
	// authority is granted to the one service that needs it and to nothing else, and
	// being system-tier means an operator cannot put it on a tenant-scoped role
	// either, which a resolver-level token-type check cannot police at all.
	CommandClaim Authority = "command:claim"
	// CommandWake permits returning a device's WITHHELD commands to the delivery
	// queue because that device has just come back — the transport that owns the
	// connection telling command-delivery the wait is over.
	//
	// 🔑 IT IS COMMAND:CLAIM'S MIRROR IMAGE, AND THE ASYMMETRY IS THE POINT. Claiming
	// takes a command OUT of the dispatchable set without delivering it, which is why
	// that one is dangerous. Waking puts one BACK IN, and the worst a spurious wake can
	// do is cost one extra evaluation: the delivery sweep re-reads presence and simply
	// withholds the command again. That is stated plainly rather than dressed up —
	// pretending both carry the same risk would make the real argument for splitting
	// them harder to find.
	//
	// The real argument is LEAST PRIVILEGE, not danger. Gating the wake on
	// command:claim would hand event-sources a delivery-suppression primitive it has
	// no use for; gating it on command:write would let event-processing's REACT sink
	// wake commands, so a mutation for one caller would answer to two. A separate
	// authority is granted to the transports that own device connections and to
	// nothing else.
	//
	// System-tier for the same reason command:claim is: waking is a machine operation,
	// and the tier is what makes it reachable only by a service token — satisfies()
	// bounds a tenant access token, including one holding "*", to tenant-tier
	// authorities, which a resolver-level check could not police.
	CommandWake Authority = "command:wake"
	// CommandPark permits handing a DISPATCHED command back because the transport
	// found the device unreachable, taking it SENT -> PARKED. A queue-mode device is
	// registered but asleep, so the platform publishes on presence and the transport
	// discovers only then that there is no live session to deliver over.
	//
	// 🔴 IT IS THE ONLY WAY ANYTHING OUTSIDE command-delivery CAN MOVE A ROW BACKWARDS
	// OUT OF SENT, WHICH MAKES IT STRICTLY STRONGER THAN command:wake. Waking returns a
	// WITHHELD command to the queue, and its worst case is one extra evaluation.
	// Parking returns a DISPATCHED one, so a holder aiming it at another transport's
	// in-flight command re-arms hardware that may already have acted. That is why it is
	// not folded into either neighbour: command:claim documents itself as taking
	// commands OUT of the dispatchable set — the opposite direction — and reusing it
	// would falsify that, while command:wake covers a strictly weaker move (a WITHHELD
	// command back to the queue, worst case one wasted evaluation) and is held by a
	// different service, event-sources, which has no unreachable-after-publish case at
	// all. Granting either would hand a re-arm primitive to a holder that has no use
	// for one.
	//
	// The re-arm it permits is bounded by the dispatch nonce rather than by this grant:
	// a park names the dispatch it was handed, so it cannot move a row that has since
	// been re-claimed. The authority bounds WHO may park; the nonce bounds WHICH
	// dispatch. Neither substitutes for the other.
	//
	// System-tier for the same reason its neighbours are: parking is a machine
	// operation, and the tier is what makes it reachable only by a service token —
	// satisfies() bounds a tenant access token, including one holding "*", to
	// tenant-tier authorities, which a resolver-level check could not police.
	CommandPark Authority = "command:park"

	// Dashboards (dashboard-management, ADR-039). Gate the dashboard-definition
	// CRUD API; the live telemetry a dashboard renders is still gated by EventRead
	// on event-management's subscription.
	DashboardRead  Authority = "dashboard:read"
	DashboardWrite Authority = "dashboard:write"

	// Notifications (notification-management, ADR-017). Gate the per-tenant
	// notification configuration API: the delivery channels (SMTP/webhook, with
	// their write-only secrets) and the routing policies that map alarm severities
	// to channels + recipients. Distinct from alarm:* because configuring who gets
	// paged is an administrative concern, separate from acknowledging an alarm.
	NotificationRead  Authority = "notification:read"
	NotificationWrite Authority = "notification:write"

	// Scheduled board reports (Preview). report:write lets a member have a published dashboard
	// emailed on a schedule, read with that member's own rights (core/boardreport). It is checked
	// again each time a report is read, so removing it stops the member's reports. It is not in
	// the viewer baseline: sending readings out of the platform is granted on purpose.
	ReportWrite Authority = "report:write"

	// Audit journal read (ADR-019). Gates the read-side query over the audit_events
	// table; the journal is written by construction and is never mutated through the
	// API, so there is no audit:write.
	//
	// "Never through the API" is the exact claim, and it is narrower than the
	// "append-only" this used to say. The ADR-077 tenant purge UPDATEs the journal —
	// it empties the two columns that name a person for a deleted tenant, keeping the
	// row as the evidence of the erasure. That is the only writer, it runs under a
	// system context inside the sweep's own transaction, and no authority reaches it.
	AuditRead Authority = "audit:read"

	// System settings (user-management settings API, ADR-042 P2). Instance-global,
	// admin-edited configuration (e.g. token masks); gates the read/write of the
	// system_settings override store. Only a system-authority holder (superuser)
	// carries these — they are not tenant-scoped.
	SettingsRead  Authority = "settings:read"
	SettingsWrite Authority = "settings:write"

	// OAuth client registry (user-management admin API, ADR-047). Instance-global:
	// gate the read/write of the OAuth 2.1 client allowlist (client_id, redirect
	// URIs, permitted scopes) that the Authorization Server validates the
	// authorization-code flow against. System-scoped, like the role/tenant catalog.
	ClientRead  Authority = "client:read"
	ClientWrite Authority = "client:write"

	// Outbound connectors (outbound-connectors, ADR-060). Gate the per-tenant
	// versioned Connector CRUD API — the registered {type, config, write-only
	// SecretRef} targets a `publish` REACT action delivers through. Distinct from
	// notification:* because a connector is an automation-egress resource (an
	// external system a rule pushes to), not a human-notification channel.
	ConnectorRead  Authority = "connector:read"
	ConnectorWrite Authority = "connector:write"

	// Update artifacts (update-management). Gate the per-tenant artifact catalogue -
	// the firmware / software / configuration images a device update installs - and the
	// streaming upload of an image's bytes. Writing creates and retires catalogue
	// entries and uploads content; reading lists and inspects them. Kept apart from
	// device:write on purpose: who may register a device and who may publish a binary
	// that devices will later be told to install are different trust decisions.
	ArtifactRead  Authority = "artifact:read"
	ArtifactWrite Authority = "artifact:write"
	// ArtifactTrust gates the per-tenant registry of artifact signers: registering the public key
	// whose signature makes an artifact trusted, and revoking it. Separate from artifact:write
	// because publishing a binary and deciding whose signature makes it trustworthy are different
	// trust decisions: whoever can upload an image must not be able to appoint the signer that
	// vouches for it. Attaching a signature to an artifact stays artifact:write - the signature is
	// verified against the registry, so it adds no trust the registry did not already grant.
	ArtifactTrust Authority = "artifact:trust"

	// Tenant branding self-service (user-management, ADR-038). Gates the
	// self-scoped setTenantBranding mutation — a tenant admin white-labeling their
	// OWN tenant (title/palette/logo). Reads need no authority: resolved branding
	// rides the self-scoped `tenant` query, visible to any member (it's their own
	// brand), like tenantGovernance. Distinct from tenant:write, which is the
	// instance-scoped operator authority over any tenant's control-plane record.
	BrandingWrite Authority = "branding:write"

	// Tenant basemap self-service (user-management, ADR-079). Gates the self-scoped
	// setTenantBasemap mutation — a tenant choosing the tile source, credit line and
	// fallback view its maps draw on. Reads need no authority, exactly as for
	// branding: the resolved basemap rides the self-scoped `tenant` query, and gating
	// it would leave the map blank for precisely the people who need it.
	//
	// 🔴 Deliberately NOT folded into branding:write, though both are "how this tenant
	// looks". The tile URL carries the tenant's own PROVIDER CREDENTIAL, so sharing one
	// authority would make each grant imply the other in both directions: whoever
	// restyles the logo could read the map key, and whoever configures maps could
	// restyle the console. Separating them costs one constant and one vocabulary entry.
	BasemapWrite Authority = "basemap:write"

	// Tenant default-locale self-service (user-management, ADR-066 sub-workstream d).
	// Gates the self-scoped setTenantLocale mutation — a tenant declaring the language
	// its console opens in for members who have not chosen one. Reads need no
	// authority, exactly as for branding and basemap: the resolved locale rides the
	// self-scoped `tenant` query and is applied to every member's shell, so gating the
	// read would leave the console in the wrong language for precisely the people the
	// default exists for.
	//
	// 🔴 Its own authority rather than a fold into branding:write, following the
	// basemap precedent above — but the reason is DIFFERENT and weaker, and that is
	// worth stating rather than borrowing. basemap:write is separate because the tile
	// URL carries a CREDENTIAL, so sharing a grant would leak a secret. Nothing here is
	// secret. What is here is BLAST RADIUS: this one value re-languages the console for
	// every member of the tenant who has not made an explicit choice, which is a
	// different kind of act from restyling a logo and plausibly belongs to different
	// people (an ops admin owns the brand; whoever runs the regional team owns the
	// language). Folding it into branding:write would make each grant imply the other
	// and delete that choice for every operator; separating them costs one constant and
	// one vocabulary entry, and an instance that wants them together grants both.
	LocaleWrite Authority = "locale:write"

	// AI inference provider administration (ai-inference, ADR-056). Gates the
	// INSTANCE-scoped, operator-managed AIProvider CRUD — the registered inference
	// providers (kind, endpoint, model, write-only API key) NL→rule authoring routes
	// through — AND the tier↔provider grants that decide which tenants are offered
	// which model (ADR-065). Instance-global like settings:*/client:*: a provider list,
	// its keys, and the packaging built on it are an operator concern, not a tenant's
	// (a tenant only CONSENTS to external routing, gated separately by the ADR-023
	// governance flag). A tenant able to grant itself a provider would be writing its
	// own entitlements, which is why this is system-tier.
	AIAdmin Authority = "ai:admin"

	// AIInfer gates the inference CALL itself (ai-inference inferRuleCandidate,
	// ADR-056). It is deliberately separate from — and far narrower than — ai:admin.
	// Its INTENDED holder is the event-processing service token that carries a human's
	// NL→rule authoring prompt to whichever model the tenant's tier offers (Slice 1).
	//
	// It is NOT its only possible holder, and the difference matters to anyone reasoning
	// about the surface: ai:infer is tenant-tier (see the vocabulary below), so any
	// tenant access token carrying it — including one holding "*" — satisfies it, and
	// ai-inference's data plane is published at /api/ai-inference. A tenant admin can
	// therefore call inferRuleCandidate directly, with its own prompt AND system prompt,
	// skipping the drafting loop. That is bounded, not free: the tier menu, the consent
	// gate, the per-tenant rate ceiling, and the prompt/output caps all still apply, and
	// the sanctioned draft door already returns the raw candidate on a compile failure —
	// so this is another entry point to a capability the tenant has, not a new one.
	//
	// Tenant-tier is the deliberate choice (a holder acts WITHIN one tenant); the point
	// here is only that "service tokens are the sole holders" would be a false comfort to
	// build on. If that ever needs to be true, it takes an explicit TokenType check at
	// the resolver — the tier vocabulary alone will not deliver it.
	//
	// The inference service holds NO ambient authority over tenant data with it (ADR-047
	// confused-deputy red line): the call returns only a candidate string, which flows
	// back through the deterministic rules.Compile firewall carrying the human's own
	// token. A holder can run a prompt through the model its tenant is entitled to; it
	// cannot read, list, grant, or change provider config (that is ai:admin) or touch any
	// tenant resource.
	AIInfer Authority = "ai:infer"

	// AIAssistant lets a person ask the Console assistant a question (ai-inference, Preview).
	// It opens no tenant data: every read the assistant makes runs under the person's own
	// token and needs that read's own authority. The resolver also refuses service tokens,
	// agents and superusers acting in a tenant. No seeded role names it; "*" satisfies it.
	AIAssistant Authority = "ai:assistant"

	// AIAssistantPolicy lets a tenant administrator turn the assistant on or off for the
	// tenant. Separate from asking, because turning it on lets question text leave for the
	// model provider.
	AIAssistantPolicy Authority = "ai:assistant-policy"

	// AgentAdmin gates a tenant's AGENT POLICY: the published document that decides whether AI
	// agents may act in the tenant at all, which clients may, what needs a person's approval, and
	// the tenant kill switch (setAgentActuation). Tenant-tier: a tenant governs its own agents.
	//
	// 🔴 NO OAuth CEILING MAY EVER HOLD IT. An agent that could edit the policy that bounds it
	// would be bounded by nothing; the act:* ceilings hold proposal authorities only, and a
	// ratchet (TestAgentAdminNeverInActCeiling) pins that this one is never among them.
	AgentAdmin Authority = "agent:admin"

	// IntentRead and IntentWrite are the intent layer's: reading a tenant's declared intents
	// with their versions, plans and shadow reports, and authoring, publishing, suspending,
	// resuming and retiring them (the automation area, Preview).
	//
	// Tenant-tier: an intent acts on one tenant's devices. Holders of "*" satisfy both. Neither
	// is seeded into any built-in role nor into the read-only viewer baseline (intent:read
	// ends in ":read", so that absence is a decision, with its own test), and no OAuth
	// ceiling, service token or proposal authority carries either. Neither implies the
	// other.
	//
	// They shipped a minor before anything checked them, for the reason fleet:operate did:
	// role writes validate the whole authority set, so a previous-release user-management pod
	// refuses a role containing a name it does not know, even when the edit changes something
	// unrelated to it.
	IntentRead  Authority = "intent:read"
	IntentWrite Authority = "intent:write"

	// IntentActuationPolicy permits a tenant administrator to opt into intent promotion.
	// It is human-only at the resolver and carries no device or service-token authority.
	IntentActuationPolicy Authority = "intent:actuation-policy"
)

// vocabulary maps every known authority to its tier. A Role may only grant
// authorities in this set (plus AuthorityAll), so a typo in a role definition is
// rejected at write time rather than silently granting nothing. It is extended as
// each service's resolvers are brought under enforcement.
//
// AuthorityAll is deliberately absent: "*" is the super-authority and belongs to
// whichever tier its token carries it on, so it has no tier of its own. Every
// lookup below treats it as a special case rather than giving it a wrong answer.
var vocabulary = map[Authority]Tiers{
	// Instance-global operator surfaces. Each is served on an admin plane behind an
	// identity token, or read between services over a service token — never by a
	// tenant acting in its own tenant.
	UserRead:    system,
	UserWrite:   system,
	TenantRead:  system,
	TenantWrite: system,
	UsageRead:   system,
	// role:read and role:write are DUAL-tier (ADR-081), on exactly the audit:read
	// argument: one capability with two scopes, told apart by the plane and by the
	// row's tenant, not two capabilities. On the admin plane (an identity token)
	// they reach the operator's role catalogue; on a tenant's data plane (an access
	// token) they reach only the roles that tenant OWNS, plus a read of the
	// catalogue roles assignable there.
	//
	// 🔴 WHAT MAKES THIS SAFE IS THE PLANE, NOT THE TIER. A tenant access token now
	// SATISFIES role:write at the check, so the operator's catalogue stays out of a
	// tenant's reach only because every resolver that writes it is served on the
	// admin plane, whose handler refuses an access token before any resolver runs
	// (TestAnAccessTokenHoldingRoleWriteCannotReachTheAdminPlane pins that), and
	// because the tenant-plane resolvers stamp and filter by the caller's tenant.
	// A role:write resolver added to a DATA plane that forgets the tenant is a
	// catalogue write from a tenant token.
	RoleRead:  {TierSystem, TierTenant},
	RoleWrite: {TierSystem, TierTenant},
	// A tenant's own members (ADR-081). Tenant-only: the admin plane manages
	// memberships under user:write.
	MemberRead:  tenant,
	MemberWrite: tenant,
	// Claiming a command for direct dispatch is a machine operation, never a
	// human one — system-tier on a data-plane resolver is what makes it
	// reachable only by a service token (satisfies() bounds a tenant access
	// token, including one holding "*", to tenant-tier authorities, and the
	// data-plane handler already refuses identity tokens).
	CommandClaim: system,
	// Waking a device's withheld commands is likewise a machine operation: the
	// transport that owns the connection is the only thing that knows the device
	// came back.
	CommandWake: system,
	// Parking a dispatched command is the same kind of machine operation, and the
	// strongest of the three: it is the only way anything outside command-delivery
	// moves a row backwards out of SENT. Only a transport can know that a device it
	// just published to was not actually reachable.
	CommandPark: system,
	// The AI provider list is instance config an operator owns — the ADR-065
	// correction. A tenant only CONSENTS to external routing (a separate flag).
	AIAdmin:       system,
	SettingsRead:  system,
	SettingsWrite: system,
	ClientRead:    system,
	ClientWrite:   system,

	// A tenant's own resources.
	DeviceRead:  tenant,
	DeviceWrite: tenant,
	EventRead:   tenant,
	EventExport: tenant,
	StateRead:   tenant,

	DeviceESIMIdentifiersRead: tenant,

	// A demotion writes one tenant's own projection rows. Tenant-tier is what makes
	// it reachable at all from the data plane the mutation is served on; the reason
	// it is not simply state:read is on the constant.
	StateDemote:           tenant,
	FleetOperate:          tenant,
	FleetExportEvidence:   tenant,
	ControlHold:           tenant,
	LocationRead:          tenant,
	LocationInstalledRead: tenant,
	AlarmRead:             tenant,
	AlarmWrite:            tenant,
	CommandRead:           tenant,
	CommandWrite:          tenant,
	DashboardRead:         tenant,
	DashboardWrite:        tenant,
	NotificationRead:      tenant,
	NotificationWrite:     tenant,
	ReportWrite:           tenant,
	ConnectorRead:         tenant,
	ConnectorWrite:        tenant,
	ArtifactRead:          tenant,
	ArtifactWrite:         tenant,
	ArtifactTrust:         tenant,
	BrandingWrite:         tenant,
	BasemapWrite:          tenant,
	LocaleWrite:           tenant,
	// audit:read was the first DUAL-tier authority, and it has to be: two different
	// resolvers on two different planes gate on it. A tenant reads its own journal on
	// device-management's data plane (tenant-tier), and an operator reads the instance
	// journal on user-management's admin plane (system-tier, since an identity token
	// carries only SYSTEM-role authorities).
	//
	// Making it tenant-only would not have been a leak — the check side works either
	// way, because the tier bounds what an ACCESS token may satisfy and an identity
	// token is exempt. It would have been a silent LOSS: the GRANT side would refuse
	// audit:read on a system role, so "an operator who may read the instance audit
	// journal" becomes unexpressible, leaving only the superuser's "*", and any
	// existing system role holding it becomes uneditable (UpdateRole revalidates the
	// whole replacement set, so even a rename would fail).
	AuditRead: {TierSystem, TierTenant},
	// ai:infer rides a service token carrying one tenant's authoring prompt. It is
	// deliberately NOT system-tier despite being held only by a service: it acts
	// within a tenant, and the inference service holds no ambient authority over
	// tenant data with it (ADR-047 confused-deputy red line).
	AIInfer: tenant,
	// The Console assistant: a person's own questions, and the tenant's own switch.
	AIAssistant:       tenant,
	AIAssistantPolicy: tenant,
	// The agent policy is a tenant's own governance of its own agents.
	AgentAdmin: tenant,
	// The intent layer's; the reasons are on the constants.
	IntentRead:            tenant,
	IntentWrite:           tenant,
	IntentActuationPolicy: tenant,
}

// ValidAuthority reports whether s belongs to the ordinary role vocabulary (including the
// super-authority "*"). A proposal authority is known but not grantable, so it answers false:
// no role and no service-token request may name one (see proposal.go).
func ValidAuthority(s string) bool {
	if Authority(s) == AuthorityAll {
		return true
	}

	_, ok := vocabulary[Authority(s)]
	return ok
}

// reservedServiceAuthorities are known only to service tokens: no role grants them, and the
// mint ceiling limits which caller may name each one.
var reservedServiceAuthorities = []Authority{MemberVerify, ShareLinkRead, IdentitySessionStanding, CommandReconcile, OTAEligibilityRead, OTAFleetHandoff, ReportToken, CommandFleetHandoff}

// ReservedServiceAuthorities returns the authorities reserved to service tokens.
func ReservedServiceAuthorities() []string {
	out := make([]string, len(reservedServiceAuthorities))
	for i, a := range reservedServiceAuthorities {
		out[i] = string(a)
	}
	return out
}

// ValidServiceAuthority includes capabilities reserved to inter-service tokens.
// The mint ceiling separately limits which caller may name each capability.
func ValidServiceAuthority(s string) bool {
	return slices.Contains(reservedServiceAuthorities, Authority(s)) || (ValidAuthority(s) && !IsDelegatedAlarmAckAuthority(s))
}

// Staged grants stay out of the ordinary catalogue and service-token vocabulary.
// User-management admits them separately on the enabled tenant plane.
var stagedAuthorities = []Authority{AlarmDelegatedAckPropose, AlarmDelegatedAckReview}

// StagedAuthorities returns the authorities behind a separate rollout switch.
func StagedAuthorities() []string {
	out := make([]string, len(stagedAuthorities))
	for i, a := range stagedAuthorities {
		out[i] = string(a)
	}
	return out
}

// IsDelegatedAlarmAckAuthority identifies the console-only delegated ACK grants.
func IsDelegatedAlarmAckAuthority(s string) bool {
	return s == string(AlarmDelegatedAckPropose) || s == string(AlarmDelegatedAckReview)
}

// TiersOf returns the set of tiers an authority belongs to. It reports ok=false for
// the super-authority "*" (which has no tier of its own — it means "everything at
// the bearer's tier") and for an unknown authority, so a caller must decide what an
// untiered authority means rather than receiving a plausible default. Callers that
// gate on the answer must fail closed when ok is false.
//
// Derived proposal authorities and opt-in delegated ACK grants are tenant-tier
// even though neither belongs to the ordinary role catalogue.
func TiersOf(a Authority) (Tiers, bool) {
	if _, ok := proposalSources[a]; ok || IsDelegatedAlarmAckAuthority(string(a)) {
		return tenant, true
	}
	t, ok := vocabulary[a]
	return t, ok
}

// Authorities returns the full known authority vocabulary, sorted, including the
// super-authority "*". The admin API exposes it so the console can offer a
// checklist when defining a role rather than asking for free-text authority
// strings (which a typo would silently break).
func Authorities() []string {
	out := make([]string, 0, len(vocabulary)+1)
	out = append(out, string(AuthorityAll))
	for a := range vocabulary {
		out = append(out, string(a))
	}
	sort.Strings(out)
	return out
}

// AuthoritiesForScope returns the authorities a role at the given tier may grant,
// sorted, including the super-authority "*" (valid at either tier — it expands to
// everything the bearer's own tier allows). It backs the console's role editor, so
// the checklist offers only authorities the role can actually carry rather than
// letting an operator pick one the write path will reject.
func AuthoritiesForScope(tier Tier) []string {
	out := make([]string, 0, len(vocabulary)+1)
	out = append(out, string(AuthorityAll))
	for a, tiers := range vocabulary {
		if tiers.Has(tier) {
			out = append(out, string(a))
		}
	}
	sort.Strings(out)
	return out
}
