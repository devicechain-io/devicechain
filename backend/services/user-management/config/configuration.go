// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"golang.org/x/crypto/bcrypt"
)

// ProviderIdentity is the entire non-secret provider document. In particular
// there is no client list, grant, tenant, broker URL or bootstrap credential.
type ProviderIdentity struct {
	Issuer string `json:"issuer"`
	// Login names the one console client that may sign people in. Absent, sign-in is off
	// and the realm may hold no OAuth client at all.
	Login *ProviderLogin `json:"login,omitempty"`
}

// ProviderLogin must match the registration already in the realm exactly. It does not
// create one.
type ProviderLogin struct {
	ClientID string `json:"clientId"`
	Callback string `json:"callback"`
}

func (c *ProviderIdentity) Validate() error {
	if validateIssuerUrl(c.Issuer) != nil || !strings.HasPrefix(c.Issuer, "https://") {
		return fmt.Errorf("provider identity requires an absolute HTTPS issuer")
	}
	if err := validateProviderHost(c.Issuer); err != nil {
		return fmt.Errorf("provider issuer: %w", err)
	}
	if c.Login != nil {
		return ValidateProviderLogin(c.Issuer, c.Login.ClientID, c.Login.Callback)
	}
	return nil
}

// MaxSigningKeyDays is the largest day count main.go's time.Duration(days) * 24 *
// time.Hour conversion can hold. Above it the product overflows and wraps, which
// for the max age reads as rotation disabled or an arbitrary age.
const MaxSigningKeyDays = int(math.MaxInt64 / int64(24*time.Hour))

// MaxDurationSeconds is the largest whole number of seconds a time.Duration can hold;
// a larger value overflows when converted.
const MaxDurationSeconds = int(math.MaxInt64 / int64(time.Second))

// MaxDurationDays is the largest whole number of days a time.Duration can hold.
const MaxDurationDays = int(math.MaxInt64 / int64(24*time.Hour))

// AuthConfiguration controls JWT issuance, signing-key rotation, and the
// one-time bootstrap admin.
type AuthConfiguration struct {
	// IssuerUrl is the external https origin of this Authorization Server (ADR-047).
	// When set it becomes the "iss" claim of *every* minted token (a decisive
	// platform-wide cutover from the legacy internal identifier — the validator
	// selects keys by "kid", never pins "iss", so cross-service verification is
	// unaffected) AND turns on the OAuth 2.1 AS surface: the token's issuer must
	// equal the base URL where the RFC 8414 metadata is served. Empty (the default)
	// keeps the legacy derived issuer and leaves the entire OAuth surface OFF,
	// fail-closed — mirroring how an empty service-auth secret disables service-token
	// minting. Must be an absolute http/https URL with no query or fragment (http is
	// tolerated only for a localhost issuer, for local development).
	IssuerUrl string

	// Token lifetimes in seconds (0 falls back to the auth package defaults).
	AccessTokenTtlSeconds  int
	RefreshTokenTtlSeconds int

	// SigningKeyMaxAgeDays triggers age-based signing-key rotation while running,
	// after a 15-minute startup grace
	// when the active key is older than this. 0 disables age-based rotation
	// (rotation can still be invoked explicitly). A negative value, or one above
	// MaxSigningKeyDays, is refused at load. SigningKeyRetentionDays is how long a
	// rotated-out key is kept (its public half stays in the JWKS) so tokens it signed
	// keep verifying. 0 takes the default of 8 days; a negative value, or one above
	// MaxSigningKeyDays, is refused at load. When SigningKeyMaxAgeDays is above 0,
	// SigningKeyRetentionDays must cover the refresh-token lifetime; it is refused at
	// load rather than left to Manager.RotateSigningKey, which would lengthen it
	// silently to the lifetime plus a day.
	SigningKeyMaxAgeDays    int
	SigningKeyRetentionDays int

	// SuperuserEmail is the global superuser seeded on first startup when no identity
	// exists (ADR-033): an email identity holding the `superuser` system role
	// (authority `*`). Defaults to auth.DefaultSuperuserEmail.
	//
	// 🔴 ITS PASSWORD IS NOT CONFIGURATION, AND THERE IS NO FIELD FOR IT HERE. This
	// document is delivered in a ConfigMap, and it used to carry the seed password with
	// a literal default that was the same on every instance ever built. The password
	// now arrives only through the SuperuserPasswordEnv environment variable, which the
	// chart projects from a Secret dcctl generates per instance. A document that still
	// carries `superuserPassword` FAILS TO LOAD as an unknown key, and that is the
	// intended outcome: do not "fix" it by declaring the key retired. A retired key is
	// stripped with a warning, which would quietly discard a password an operator
	// believes they chose, and the superuser would then be seeded from a different one.
	SuperuserEmail string

	// SeedClients registers OAuth 2.1 clients at startup (idempotent upsert), so a
	// deployment can provision a confidential client — e.g. Grafana SSO (ADR-047) —
	// without a manual admin call. The secret is delivered PRE-HASHED (bcrypt); the
	// cleartext lives only in the consuming client's own config (the mint-once
	// pattern the NATS service password uses). Config is the source of truth: a
	// redeploy re-syncs each client's redirect URIs / scopes / secret hash. Empty by
	// default (no seeded clients).
	SeedClients []SeedOAuthClientConfig
}

// SeedOAuthClientConfig is a single OAuth client provisioned at startup (ADR-047).
// ClientId is its stable identifier; RedirectURIs the exact-match allowlist; Scopes
// the scopes it may request; SecretHash the bcrypt hash of its secret for a
// confidential client (empty ⇒ a public PKCE client). The cleartext secret is never
// carried here — only its hash — so a config dump never yields a usable credential.
type SeedOAuthClientConfig struct {
	ClientId     string
	RedirectURIs []string
	Scopes       []string
	SecretHash   string
}

// TenantPurgeConfiguration tunes the ADR-077 purge coordinator: the loop that erases a
// deleted tenant's data across every store and then releases its token.
//
// All three fields take 0 to mean the default. 🔴 ONLY IntervalSeconds TAKES A NEGATIVE
// TO MEAN "DISABLED" — the other two reject one at load, and the asymmetry is the design
// rather than an oversight. Disabling the loop is a real operational lever (a maintenance
// window where nothing should be deleting rows) and it is safe by construction: the
// tenant row is the work list, so a disabled coordinator leaves every purge pending
// rather than losing it, and no token is released while it is off. Disabling either
// WINDOW would instead complete purges that were never observed clean, or release a
// token while a pre-deletion session can still write under it. See Validate.
type TenantPurgeConfiguration struct {
	// IntervalSeconds is how often a pass runs. A pass is cheap when nothing is
	// purging — one indexed query returning no rows.
	IntervalSeconds int

	// SettleSeconds is how long EVERY store must keep reporting clean before the purge
	// completes and the token is released. It is not padding; the derivation of the
	// default is on defaultTenantPurgeSettleSeconds below.
	SettleSeconds int

	// TokenHoldSeconds is how long the token stays reserved after every store went clean
	// (never counted from earlier than the cut) — the moment no further broker credential
	// can be minted for the tenant, because its credential rows are gone.
	//
	// It answers a different question from SettleSeconds and neither substitutes for the
	// other. Settling asks "has everything already written stopped arriving?". This asks
	// "can anything still be admitted at all?", and the answer outlives the sweep by a
	// long way: see defaultTenantPurgeTokenHoldSeconds.
	TokenHoldSeconds int
}

// DeadLettersConfiguration bounds the ADR-024 store.
type DeadLettersConfiguration struct {
	// RetentionDays is how long a dead letter is kept, measured from when the platform
	// gave up on it.
	//
	// 🔑 IT IS DELIBERATELY LONGER THAN THE STREAM IT DRAINS. The dead-letter stream ages
	// out in seven days, and the whole reason this store exists is that ADR-024 asks for
	// a record that OUTLIVES the messages it describes — so a retention at or below the
	// stream's would leave the table costing disk and buying nothing.
	RetentionDays int

	// SweepSeconds is how often the retention sweep runs. A NEGATIVE value disables it,
	// which is a real operational lever (a maintenance window in which nothing should be
	// deleting rows) and is safe: the table grows, which is visible, rather than
	// something being lost, which is not.
	SweepSeconds int
}

type UserManagementConfiguration struct {
	RdbConfiguration config.MicroserviceDatastoreConfiguration

	// TsdbConfiguration sizes the purge's guest connection to the TELEMETRY cluster
	// (ADR-077). This service stores nothing there and owns no schema in it; the
	// connection exists only so a deleted tenant's events can be erased from the one
	// database no service running the coordinator owns. It is separate from
	// RdbConfiguration because the two pools serve different work and should not have
	// to be sized together.
	TsdbConfiguration config.MicroserviceDatastoreConfiguration

	Auth        AuthConfiguration
	TenantPurge TenantPurgeConfiguration
	DeadLetters DeadLettersConfiguration

	// AgentActuation is the INSTANCE switch for agent actions: whether this instance's
	// authorization server may grant act:* scopes to AI agents at all.
	AgentActuation AgentActuationConfiguration
}

// AgentActuationConfiguration is the instance switch for agent actions.
//
// 🔴 OFF BY DEFAULT, AND ONLY ONE OF THREE SWITCHES. Off, the act:* scopes are not advertised, an
// OAuth client cannot be registered for one, every request for one is refused at every mint, and
// every agent decision is a refusal. On, a tenant must ALSO publish an agent policy that enables
// actuation and lists the client, and the operator must not have suspended the tenant. Turn it on
// only after a rolling upgrade has completed, so no old replica is serving.
type AgentActuationConfiguration struct {
	Enabled bool
}

// DeadLetterRetention is how long a stored dead letter is kept.
func (c *UserManagementConfiguration) DeadLetterRetention() time.Duration {
	return time.Duration(c.DeadLetters.RetentionDays) * 24 * time.Hour
}

// DeadLetterSweepInterval is the retention sweep's period, or 0 when it is disabled.
func (c *UserManagementConfiguration) DeadLetterSweepInterval() time.Duration {
	if c.DeadLetters.SweepSeconds < 0 {
		return 0
	}
	return time.Duration(c.DeadLetters.SweepSeconds) * time.Second
}

// TenantPurgeInterval is the coordinator's tick period, or 0 when the coordinator is
// disabled.
func (c *UserManagementConfiguration) TenantPurgeInterval() time.Duration {
	if c.TenantPurge.IntervalSeconds < 0 {
		return 0
	}
	return time.Duration(c.TenantPurge.IntervalSeconds) * time.Second
}

// TenantPurgeSettle is how long every store must stay clean before completion.
func (c *UserManagementConfiguration) TenantPurgeSettle() time.Duration {
	return time.Duration(c.TenantPurge.SettleSeconds) * time.Second
}

// TenantPurgeTokenHold is how long a purged token stays reserved after the purge went clean.
func (c *UserManagementConfiguration) TenantPurgeTokenHold() time.Duration {
	return time.Duration(c.TenantPurge.TokenHoldSeconds) * time.Second
}

// SuperuserPasswordEnv names the environment variable the superuser's SEED password is
// read from. The chart projects it from the instance's superuser Secret, which dcctl
// generates at bootstrap; see AuthConfiguration.SuperuserEmail for why it is not a key
// in this document.
//
// It is read only to seed an empty identity table. Once the superuser exists it
// changes its password through the API, and neither this variable nor the Secret
// behind it is consulted again.
const SuperuserPasswordEnv = "DC_SUPERUSER_PASSWORD"

// Creates the default user management configuration
func NewUserManagementConfiguration() *UserManagementConfiguration {
	cfg := &UserManagementConfiguration{}
	cfg.ApplyDefaults()
	return cfg
}

// ApplyDefaults fills unset fields with their defaults so configuration loaded
// from a document that omits them is still well-formed (ADR-022 decision 1). It
// runs on both the constructor and the load path so there is one source of
// defaults. SigningKeyMaxAgeDays is intentionally left at 0 (age-based rotation
// off); SqlDebug is intentionally left at its zero value (SQL query logging off).
func (c *UserManagementConfiguration) ApplyDefaults() {
	if c.Auth.AccessTokenTtlSeconds == 0 {
		c.Auth.AccessTokenTtlSeconds = 900 // 15 minutes
	}
	if c.Auth.RefreshTokenTtlSeconds == 0 {
		c.Auth.RefreshTokenTtlSeconds = 604800 // 7 days
	}
	if c.Auth.SigningKeyRetentionDays == 0 {
		c.Auth.SigningKeyRetentionDays = 8 // > refresh-token lifetime (7 days)
	}
	if c.Auth.SuperuserEmail == "" {
		c.Auth.SuperuserEmail = auth.DefaultSuperuserEmail
	}
	if c.TenantPurge.IntervalSeconds == 0 {
		c.TenantPurge.IntervalSeconds = defaultTenantPurgeIntervalSeconds
	}
	if c.TenantPurge.SettleSeconds == 0 {
		c.TenantPurge.SettleSeconds = defaultTenantPurgeSettleSeconds
	}
	if c.TenantPurge.TokenHoldSeconds == 0 {
		c.TenantPurge.TokenHoldSeconds = defaultTenantPurgeTokenHoldSeconds
	}
	if c.DeadLetters.RetentionDays == 0 {
		c.DeadLetters.RetentionDays = defaultDeadLetterRetentionDays
	}
	if c.DeadLetters.SweepSeconds == 0 {
		c.DeadLetters.SweepSeconds = defaultDeadLetterSweepSeconds
	}
}

const (
	// deadLetterStreamDays is the dead-letter stream's own age-out, mirrored from
	// messaging.streamMaxAge — which is a per-manager constant with no per-stream
	// override, so it cannot simply be read from the stream's declaration.
	//
	// 🔴 IF THAT CONSTANT MOVES, NOTHING HERE NOTICES — the floor below compares against
	// this copy, not against the stream. An earlier version of this comment claimed the
	// check would catch it, which is the reassuring reading and the wrong one: the two
	// numbers agree today because someone wrote them to, and they will keep agreeing
	// until someone changes the other one. It is a copy rather than an import because
	// core/messaging is not reachable from a service's config package without inverting
	// the dependency for one integer.
	deadLetterStreamDays = 7

	// defaultDeadLetterRetentionDays keeps a month, which is four times the stream's own
	// window. The number is chosen for the question these records answer: "what has been
	// failing, and since when" is asked in a post-incident review, and a review that
	// happens the week after an incident is an early one.
	defaultDeadLetterRetentionDays = 30

	// defaultDeadLetterSweepSeconds runs the retention sweep hourly. A dead letter is a
	// rare row, so nothing is gained by pruning promptly and a pass over nothing is one
	// indexed delete matching no rows.
	defaultDeadLetterSweepSeconds = 3600
)

const (
	// defaultTenantPurgeIntervalSeconds ticks the coordinator once a minute. A pass over
	// nothing is one indexed query returning no rows, and a purge that has work to do
	// wants to be prompt: an operator who just deleted a tenant is watching.
	defaultTenantPurgeIntervalSeconds = 60

	// defaultTenantPurgeSettleSeconds is five minutes: long enough for a write that was
	// ALREADY ADMITTED when the fence closed to finish reaching storage, which is what a
	// residual scan run straight after a sweep cannot see. The ingest fence's
	// tenant-lifecycle cache TTL (governance.defaultCacheTTL, 60 seconds) bounds how long
	// after the cut a straggler can still be let in; this leaves five times that for it
	// to land. The asymmetry is the point: waiting too long reserves a token for a few
	// extra minutes, not waiting long enough writes an erasure record that is false.
	//
	// 🔴 IT ALSO HAS A FLOOR IT MUST NOT DROP BELOW: messaging.RetainedCacheWindow. A
	// stream purge does not stop retained delivery immediately — nats-server answers a new
	// subscriber from an in-memory cache before it reads JetStream, for up to two minutes,
	// with no configuration knob. A purge that completed inside that window would write a
	// record saying the tenant's data is gone while the broker was still handing its
	// retained payloads to new subscribers. The default clears it by a wide margin, and
	// TestTheSettleDefaultOutlastsTheBrokersRetainedCache is what keeps that true rather
	// than coincidental. That floor also has to outlast a database transaction left idle
	// (rdb.IdleInTransactionTimeout), after which the database rolls back a writer that
	// went quiet; TestTheSettleFloorOutlastsAnIdleTransaction holds that.
	//
	// 🔴 IT IS NOT THE BOUND ON WHEN THE TOKEN MAY BE RELEASED, and reading it that way
	// is the misreading governance.TenantLifecycleResolver's own doc warns about: the 60s
	// TTL bounds how long the gate keeps SAYING "active", not how long the device plane
	// keeps moving. TokenHoldSeconds is that bound.
	defaultTenantPurgeSettleSeconds = 300
)

// defaultTenantPurgeTokenHoldSeconds is how long a purged token stays reserved, and it is
// tied to the broker credential's own lifetime rather than chosen.
//
// 🔴 EVERY REFUSAL ENDS AT COMPLETION, BOTH KINDS OF IT, AND THAT IS WHY THIS NUMBER
// EXISTS. Two mechanisms refuse work for a deleted tenant, and completion switches both
// off in the same pass. The device-plane gates resolve the lifecycle through
// user-management, where an UNKNOWN tenant reads as not deleted — the fail-open posture is
// deliberate and documented, because failing closed would make user-management a hard
// dependency of device connectivity — so removing the row makes them admit the released
// token again. The per-area erasure fence (rdb.PurgedTenant) is the correctness path and
// does not fail open, but it is LIFTED deliberately, immediately before the row is
// removed, because a token released behind a standing fence would belong to a successor
// that could never write.
//
// So neither is a bound on the straggler; this is. Nothing downstream is epoch-aware —
// the fence's epoch identifies the PURGE, not the writer, because a device presenting a
// pre-deletion credential has no epoch to present.
//
// What can still present itself at that point is a session whose credential was minted
// before the sweep removed the rows it was minted from — which is not the same moment as the
// cut: the lifecycle gate in front of the mint caches and fails open, so a device can be
// issued a fresh credential after the delete until the relational sweep commits. That is why
// the hold is counted from when the purge went clean (purge.Waiting), not from the epoch. Its
// credential rows were swept, so it cannot re-authenticate — but the broker arms its
// force-close on the JWT's own expiry, so an already-connected device keeps its live
// connection for up to one credential TTL. Release the token before that elapses and a
// straggler's writes land under it, to be inherited by the successor: the exact defect
// ADR-077 exists to close, re-entering through its own completion step.
//
// Hence the value, not a round number: natsauth.DefaultUserJWTTTL, read from the constant
// so the two cannot drift apart silently. Lowering it trades erasure certainty for a token
// that can be reused sooner, and that is a real operational choice — a deleted tenant's
// name is unavailable for this long — but it is a choice about correctness, not tidiness.
var defaultTenantPurgeTokenHoldSeconds = int(natsauth.DefaultUserJWTTTL / time.Second)

// Validate enforces semantic constraints after decoding and defaulting, failing
// the load closed on an invalid configuration (ADR-022 decision 1). It is
// defense in depth: the bootstrap admin must be named, and token TTLs must be
// positive so a key-value store is never created with a zero TTL.
//
// 🔴 THE SEED PASSWORD IS NOT CHECKED HERE, because it is not in this document and it
// is not needed on every start. It is needed exactly once, to seed an EMPTY identity
// table, and identity.Manager refuses to seed without one. Requiring it at load would
// stop every instance whose superuser was seeded before dcctl generated the password —
// those have no Secret to project, and nothing to use one for.
func (c *UserManagementConfiguration) Validate() error {
	if c.Auth.SuperuserEmail == "" {
		return fmt.Errorf("auth.superuserEmail must not be empty")
	}
	if c.Auth.AccessTokenTtlSeconds <= 0 {
		return fmt.Errorf("auth.accessTokenTtlSeconds must be positive (got %d)", c.Auth.AccessTokenTtlSeconds)
	}
	if c.Auth.AccessTokenTtlSeconds > MaxDurationSeconds {
		return fmt.Errorf("auth.accessTokenTtlSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.Auth.AccessTokenTtlSeconds)
	}
	if c.Auth.RefreshTokenTtlSeconds <= 0 {
		return fmt.Errorf("auth.refreshTokenTtlSeconds must be positive (got %d)", c.Auth.RefreshTokenTtlSeconds)
	}
	if c.Auth.RefreshTokenTtlSeconds > MaxDurationSeconds {
		return fmt.Errorf("auth.refreshTokenTtlSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.Auth.RefreshTokenTtlSeconds)
	}
	// A negative max age, or one that overflows main.go's Duration conversion, can
	// reach MaybeRotateOnAge as a non-positive age, which it reads as disabled.
	// Refusing these values at load is the fail-closed answer.
	if c.Auth.SigningKeyMaxAgeDays < 0 || c.Auth.SigningKeyMaxAgeDays > MaxSigningKeyDays {
		return fmt.Errorf("auth.signingKeyMaxAgeDays must be between 0 and %d (got %d): 0 turns age-based signing-key rotation off; a negative or larger value would turn it off silently", MaxSigningKeyDays, c.Auth.SigningKeyMaxAgeDays)
	}
	if c.Auth.SigningKeyRetentionDays < 0 || c.Auth.SigningKeyRetentionDays > MaxSigningKeyDays {
		return fmt.Errorf("auth.signingKeyRetentionDays must be between 0 and %d (got %d): 0 takes the default of 8 days", MaxSigningKeyDays, c.Auth.SigningKeyRetentionDays)
	}
	if c.Auth.SigningKeyMaxAgeDays > 0 && int64(c.Auth.SigningKeyRetentionDays)*86400 < int64(c.Auth.RefreshTokenTtlSeconds) {
		return fmt.Errorf("auth.signingKeyRetentionDays (%d days) must cover auth.refreshTokenTtlSeconds (%d) while auth.signingKeyMaxAgeDays turns rotation on: a rotated-out key has to stay published for as long as a refresh token it signed can be used, and a shorter retention would be lengthened silently at rotation", c.Auth.SigningKeyRetentionDays, c.Auth.RefreshTokenTtlSeconds)
	}
	// Bound the raw seconds before the settle-floor check converts them to durations.
	if c.TenantPurge.IntervalSeconds > MaxDurationSeconds {
		return fmt.Errorf("tenantPurge.intervalSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.TenantPurge.IntervalSeconds)
	}
	if c.TenantPurge.SettleSeconds > MaxDurationSeconds {
		return fmt.Errorf("tenantPurge.settleSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.TenantPurge.SettleSeconds)
	}
	if c.TenantPurge.TokenHoldSeconds > MaxDurationSeconds {
		return fmt.Errorf("tenantPurge.tokenHoldSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.TenantPurge.TokenHoldSeconds)
	}
	// A negative interval disables the coordinator, which is a supported lever. A
	// negative SETTLE is not the same kind of knob: it would mean "complete the purge
	// without ever having observed the stores clean", i.e. release the token and record
	// an erasure on the strength of a delete returning no error. There is deliberately
	// no configuration that buys that.
	if c.TenantPurge.TokenHoldSeconds < 0 {
		return fmt.Errorf("tenantPurge.tokenHoldSeconds must not be negative (got %d): it is what "+
			"keeps a token reserved until no pre-deletion device session can still write under it",
			c.TenantPurge.TokenHoldSeconds)
	}
	// Bound the raw values before the retention sweep converts them to durations.
	if c.DeadLetters.RetentionDays > MaxDurationDays {
		return fmt.Errorf("deadLetters.retentionDays must be at most %d days, the longest a duration can hold (got %d)", MaxDurationDays, c.DeadLetters.RetentionDays)
	}
	if c.DeadLetters.SweepSeconds > MaxDurationSeconds {
		return fmt.Errorf("deadLetters.sweepSeconds must be at most %d seconds, the longest a duration can hold (got %d)", MaxDurationSeconds, c.DeadLetters.SweepSeconds)
	}
	// 🔴 A RETENTION AT OR BELOW THE STREAM'S BUYS NOTHING. The stream ages out in seven
	// days; the store exists to outlive it. Accepting a shorter retention would leave an
	// operator with a table that costs disk, appears to be the durable record, and
	// forgets sooner than the thing it was built to outlast — which is worse than not
	// having it, because it looks like it works.
	if c.DeadLetters.RetentionDays <= deadLetterStreamDays {
		return fmt.Errorf("deadLetters.retentionDays must exceed %d (got %d): the dead-letter "+
			"stream itself ages out at %d days, and the store exists to outlive it",
			deadLetterStreamDays, c.DeadLetters.RetentionDays, deadLetterStreamDays)
	}
	if c.TenantPurge.SettleSeconds < 0 {
		return fmt.Errorf("tenantPurge.settleSeconds must not be negative (got %d): the window is what "+
			"turns one clean residual scan into a sustained one, and a purge cannot complete without it",
			c.TenantPurge.SettleSeconds)
	}
	// 🔴 THE FLOOR IS A CORRECTNESS BOUND, NOT A PREFERENCE, and it is checked here rather
	// than left to the default because a default only protects an operator who never
	// touches the knob. A stream purge does not stop retained delivery immediately:
	// nats-server answers a new subscriber from an in-memory cache before it reads
	// JetStream, for messaging.RetainedCacheWindow, with no configuration knob of its own.
	// Complete a purge inside that window and the deletion record says the tenant's data
	// is gone while the broker is still handing its retained payloads to whoever
	// subscribes next.
	//
	// THE FLOOR IS THE CACHE WINDOW PLUS PurgeTimeout. The second term was introduced when
	// the coordinator stamped a store's clean-since BEFORE calling it, so the purge that
	// empties the retained stream could land up to a whole broker PurgeTimeout after the
	// timestamp the settle window is measured from. Clean-since is now stamped when the
	// pass finishes (Coordinator.eraseOne), which closes that gap on its own; the term is
	// kept as margin, because a floor that only just clears the cache window would make
	// the next change to how the stamp is taken a correctness change.
	//
	// Strictly greater, not merely equal, for the same reason at the other end: the last
	// stamp can be the instant of the purge, so equality puts completion exactly on the
	// boundary.
	floor := messaging.RetainedCacheWindow + messaging.PurgeTimeout
	if settle := c.TenantPurgeSettle(); settle > 0 && settle <= floor {
		return fmt.Errorf("tenantPurge.settleSeconds is %s, which does not clear the broker's "+
			"retained-message cache (%s) plus the time one broker purge may take (%s): a purge could "+
			"complete while the broker is still delivering this tenant's retained payloads to new "+
			"subscribers, so the deletion record would be false",
			settle, messaging.RetainedCacheWindow, messaging.PurgeTimeout)
	}
	if c.Auth.IssuerUrl != "" {
		if err := validateIssuerUrl(c.Auth.IssuerUrl); err != nil {
			return fmt.Errorf("auth.issuerUrl: %w", err)
		}
	}
	seen := make(map[string]struct{}, len(c.Auth.SeedClients))
	for i, sc := range c.Auth.SeedClients {
		if err := validateSeedClient(sc); err != nil {
			return fmt.Errorf("auth.seedClients[%d]: %w", i, err)
		}
		if _, dup := seen[sc.ClientId]; dup {
			return fmt.Errorf("auth.seedClients: duplicate clientId %q", sc.ClientId)
		}
		seen[sc.ClientId] = struct{}{}
	}
	return nil
}

// validateSeedClient enforces the same shape the admin API requires of a runtime
// client (a valid clientId, at least one OAuth-2.1-legal redirect URI, and at least
// one scope this AS grants), failing startup closed on a malformed seed entry.
func validateSeedClient(sc SeedOAuthClientConfig) error {
	if err := validateClientId(sc.ClientId); err != nil {
		return err
	}
	if len(sc.RedirectURIs) == 0 {
		return fmt.Errorf("at least one redirectUri is required")
	}
	for _, u := range sc.RedirectURIs {
		if err := auth.ValidateRedirectURI(u); err != nil {
			return fmt.Errorf("redirectUri: %w", err)
		}
	}
	if len(sc.Scopes) == 0 {
		return fmt.Errorf("at least one scope is required")
	}
	for _, s := range sc.Scopes {
		// A seeded client is a standing operator registration: an act:* scope on one is refused
		// here whatever the instance flag says, so agent access is always a deliberate admin-plane
		// registration rather than a line in a deployment file.
		if !auth.IsSupportedScope(s) {
			return fmt.Errorf("unknown scope %q (supported: %s)", s, strings.Join(auth.SupportedScopes, ", "))
		}
	}
	// A confidential client's secret is delivered PRE-HASHED. Require it to actually
	// be a bcrypt hash so a boot-time config error catches an operator who pasted the
	// cleartext (which would otherwise be stored as the "hash", fail every token
	// exchange with a confusing remote invalid_client, and leave cleartext in config)
	// or an over-length string (which would fail later at the varchar(100) column).
	// Empty is allowed — a public PKCE client.
	if sc.SecretHash != "" {
		if _, err := bcrypt.Cost([]byte(sc.SecretHash)); err != nil {
			return fmt.Errorf("secretHash must be a bcrypt hash (the pre-hashed client secret), not cleartext: %w", err)
		}
	}
	return nil
}

// validateClientId enforces a bounded, URL/config-safe clientId (letters, digits,
// '-', '_', '.'; ≤128 chars) — the same rule the admin API applies, kept in sync
// here so a seeded client cannot carry an id the admin API would reject.
func validateClientId(id string) error {
	if id == "" {
		return fmt.Errorf("clientId is required")
	}
	if len(id) > 128 {
		return fmt.Errorf("clientId must be at most 128 characters")
	}
	// Service account client ids start with "dcsa_"; an OAuth client named like one would be
	// a label claiming to be an account (and would collide with the agent policy's client list).
	if strings.HasPrefix(strings.ToLower(id), "dcsa_") {
		return fmt.Errorf("clientId may not start with %q, which is reserved for service accounts", "dcsa_")
	}
	for _, r := range id {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.'
		if !ok {
			return fmt.Errorf("clientId may contain only letters, digits, '-', '_', '.' (got %q)", id)
		}
	}
	return nil
}

// OAuthEnabled reports whether the OAuth 2.1 Authorization-Server surface is
// turned on — it is exactly when an issuer URL is configured (fail-closed: no
// issuer, no OAuth). The metadata/authorize/token handlers register only when
// this is true, and the same URL is stamped as every token's "iss".
func (c *UserManagementConfiguration) OAuthEnabled() bool {
	return c.Auth.IssuerUrl != ""
}

// ValidateProviderLogin checks the one public client supplied by provider startup.
// Instance seed clients and their scope vocabulary are deliberately separate.
func ValidateProviderLogin(issuer, clientID, callback string) error {
	if err := validateIssuerUrl(issuer); err != nil {
		return err
	}
	if err := validateClientId(clientID); err != nil {
		return err
	}
	if !strings.HasPrefix(issuer, "https://") || !strings.HasPrefix(callback, "https://") {
		return fmt.Errorf("provider login requires HTTPS")
	}
	if err := validateProviderHost(issuer); err != nil {
		return fmt.Errorf("provider issuer: %w", err)
	}
	if err := validateProviderHost(callback); err != nil {
		return fmt.Errorf("provider callback: %w", err)
	}
	return auth.ValidateRedirectURI(callback)
}

var providerHostname = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// validateProviderHost is stricter than the shared URL checks because a browser compares and
// parses these hosts. The issuer's must equal the Origin header, which omits a default port,
// and the callback's becomes a Content-Security-Policy source, where punctuation is syntax.
func validateProviderHost(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("not a valid URL: %w", err)
	}
	host, port, hasPort := strings.Cut(u.Host, ":")
	if u.User != nil || !providerHostname.MatchString(host) {
		return fmt.Errorf("host must be a lowercase DNS name or IPv4 address (got %q)", u.Host)
	}
	if n, err := strconv.ParseUint(port, 10, 16); hasPort && (err != nil || n == 0 || n == 443 || strconv.FormatUint(n, 10) != port) {
		return fmt.Errorf("port must be between 1 and 65535, and the default port omitted (got %q)", u.Host)
	}
	return nil
}

// validateIssuerUrl enforces the RFC 8414 issuer-identifier shape: an absolute
// URL, https (http tolerated only for a localhost issuer during local dev), with
// no query or fragment. A trailing slash is rejected so the stored issuer and the
// "iss" claim compare byte-for-byte against what clients derive from discovery.
func validateIssuerUrl(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("not a valid URL: %w", err)
	}
	if !u.IsAbs() || u.Hostname() == "" {
		return fmt.Errorf("must be an absolute URL with a host (got %q)", raw)
	}
	if u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return fmt.Errorf("port must be between 1 and 65535")
		}
	}
	// The raw string is what gets stamped as "iss" and concatenated into endpoint
	// URLs, so reject anything the parsed-field checks below would miss on a
	// technicality: a bare "?"/"#" (url.Parse records these as ForceQuery / empty
	// fragment, slipping past the RawQuery/Fragment checks) and any query/fragment
	// delimiter at all. An issuer with either can never compare byte-for-byte
	// against what a client derives from discovery.
	if u.ForceQuery || strings.ContainsAny(raw, "?#") {
		return fmt.Errorf("must have no query or fragment (got %q)", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("must have no query or fragment (got %q)", raw)
	}
	if u.User != nil {
		return fmt.Errorf("must not contain userinfo/credentials (got %q)", raw)
	}
	if strings.HasSuffix(u.Path, "/") {
		return fmt.Errorf("must not end with a trailing slash (got %q)", raw)
	}
	// The scheme and host must already be lowercase in the RAW string (it is what
	// is stored/emitted as "iss"), so an uppercase "HTTPS://Host" fails a
	// normalizing client's issuer match. url.Parse lowercases u.Scheme (so check the
	// raw prefix) but preserves u.Host's case.
	if i := strings.Index(raw, "://"); i >= 0 {
		if s := raw[:i]; s != strings.ToLower(s) {
			return fmt.Errorf("scheme must be lowercase (got %q)", raw)
		}
	}
	if host := u.Host; host != strings.ToLower(host) {
		return fmt.Errorf("host must be lowercase (got %q)", raw)
	}
	host := u.Hostname()
	isLocalhost := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && isLocalhost) {
		return fmt.Errorf("must use https (http allowed only for a localhost issuer; got scheme %q host %q)", u.Scheme, host)
	}
	return nil
}

// SamlPreviewEnv is this process's opt-in to SAML connections. It is an environment variable
// and not a key of the service document, because a pod of an earlier release refuses to start
// on a key it does not know.
//
// 🔴 Set it only once every pod runs a release that has it: an earlier pod cannot sign anybody in
// through a SAML connection, but it can still change or delete one.
const SamlPreviewEnv = "DC_SAML_PREVIEW"

// ScimPreviewEnv is this process's opt-in to the SCIM address, where a provider keeps a tenant's
// people and groups up to date. An environment variable for the reason SamlPreviewEnv is one.
const ScimPreviewEnv = "DC_SCIM_PREVIEW"

// SamlPreviewEnabled reads the opt-in. A value it does not know is an error.
func SamlPreviewEnabled(getenv func(string) string) (bool, error) {
	return previewEnabled(getenv, SamlPreviewEnv)
}

// ScimPreviewEnabled reads the opt-in. A value it does not know is an error.
func ScimPreviewEnabled(getenv func(string) string) (bool, error) {
	return previewEnabled(getenv, ScimPreviewEnv)
}

func previewEnabled(getenv func(string) string, name string) (bool, error) {
	switch getenv(name) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, fmt.Errorf("%s must be true or false", name)
}
