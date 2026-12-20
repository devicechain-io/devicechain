// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package credential is the one place a presented secret is compared against a stored
// one, and the one place that comparison is rate-limited.
//
// # The compare belongs to the kind
//
// Each Kind is compared by ONE comparator, fixed in this package (comparators) rather
// than chosen by the caller: a person's password and an OAuth client secret against a
// bcrypt hash, a device's MQTT password against its stored keyed digest (devicesecret.go)
// in constant time. A caller that could pick the comparator could pick a plaintext compare
// for a kind whose store holds bcrypt hashes — a security downgrade expressed as
// configuration — so it cannot.
//
// # Why one primitive
//
// A password guess costs the server a bcrypt compare. Before this package, the login
// mutation and the OAuth token endpoint each ran their own compare with nothing counting
// attempts, so an attacker could guess as fast as the server could hash — and, through
// GraphQL aliases, ~1,500 guesses in one request. Every comparison against a stored
// credential goes through its kind's policy. A flow that has already refused a request
// can pay for a comparison using only the dummy and the same request budget.
// hack/check-credential-compare.sh fails the build if production code outside this
// package names bcrypt.CompareHashAndPassword, or either constant-time compare
// (subtle.ConstantTimeCompare, hmac.Equal), without an exemption for that function and
// that member stating why the compare is not a guessable credential check; every run
// prints the exemptions it honoured.
//
// # The policy: backoff per principal
//
// Each Kind has its own Policy. Under a throttled one, every failed check on a principal
// (for example an email) increases the delay before that principal's next attempt is
// EVALUATED, doubling up to a cap; a success resets it. The state lives in NATS KV so
// every replica of the service sees the same count. An Unthrottled kind is compared
// with no delay and no record at all.
//
// # The cost: a targeted lockout
//
// 🔴 THE THROTTLE IS KEYED ON WHAT THE CALLER PRESENTS, AND A THROTTLED ATTEMPT IS FREE.
// A refused attempt costs one KV read — no charge, no compare, no audit row — so anyone
// who knows a principal's identifier can keep polling it and take the first evaluation
// slot each time a delay expires, sending a wrong secret. While they keep that up the
// real owner is refused as throttled, even with the correct secret: for the attacker's
// target it IS a lockout, lasting as long as the attack. There is no hard lockout that
// outlives the attack, and nothing locks an account nobody is attacking.
//
// That is the price of a per-principal key, which is what slows a guesser spread over
// many sources. A kind whose secret cannot be guessed has nothing to buy with that
// price, so it should be Unthrottled rather than hand anyone a way to lock it out —
// user-management's OAuth client secrets are (identity.CredentialPolicies).
//
// # A budget per request
//
// Separately from the per-principal backoff, every check spends one unit of the
// request's credential-check budget (WithRequestBudget) before it does anything else,
// and is refused with a *RequestBudgetError when none is left. That bounds the bcrypt
// compares ONE REQUEST can buy — however many aliased sign-ins its document carries,
// and whatever the GraphQL layer's reading of that document — and it is refused before
// the principal is looked at, so it says nothing about any account. core/graphql
// installs the budget on every execution; budget.go has the rule for a context
// without one.
//
// # Existence does not leak
//
// The key is derived from the PRESENTED identifier, and an unknown principal runs the
// identical sequence — read, charge, lookup, compare (against its kind's dummy, at the
// same cost as a stored secret of that kind; an Unthrottled kind skips only the read
// and the charge) — so it is throttled on
// exactly the same schedule as a real one. A fast "throttled" reply reveals
// only throttle state the caller built up themselves, and it looks the same whether the
// account exists or not.
//
// Pattern: pay for one bcrypt compare after an identity password attempt has already been refused
// Use: Checker.CompareDummyIdentityPassword
// Replaces: returning early from provider enrolment before doing the password-checking work
// Example: backend/services/user-management/identity/provider_enrollment.go equalizes refusals before the temporary password check
// Not for: authenticating an identity or changing its attempt-store state (use Checker.Check for authentication)
//
// # A full store fails OPEN; an unreachable one fails closed
//
// The attempt bucket is size-bounded, and every presented identifier of a throttled
// kind costs an entry — real or not — so anyone who sprays enough distinct identifiers
// can fill it. If a full bucket refused sign-in, that spray would take sign-in down for
// EVERY account on the instance, and cheaply: on the smallest preset, a few dozen
// requests a second. So a charge that JetStream refuses because the bucket is at its
// byte ceiling is not a refusal of the attempt. The attempt is evaluated WITHOUT its
// backoff — looked up and compared exactly as an admitted one would be, charged nothing
// — and counted as OutcomeStoreFull, which the chart alerts on. Losing the backoff is
// the smaller failure. For a bcrypt kind, guessing stays bounded by the per-request
// work limit and the bcrypt cost of every compare; for KindDeviceCredential, whose
// compare is cheap, it is bounded only by the rate the broker accepts connects, which
// is what the device-management callout had before it was throttled at all. People's
// sign-ins and device connects keep their counts in separate buckets for exactly this
// reason: a spray that fills one does not switch off the other's backoff.
//
// 🔴 WHO LOSES THE BACKOFF IS EVERY PRINCIPAL NOT INSIDE A RUNNING DELAY, not only new
// ones. A replicated bucket checks its byte ceiling before proposing a write, counting
// the bucket's total with no allowance for a message that replaces one under the same
// key, so when full it refuses every Update and Delete as well as every Create. A
// single-server bucket lets a same-size replacement through, but refuses one that grows
// the record, which leaves that record frozen and uncharged. What does still hold is a
// delay already running: reading a record needs no space, so its attempts are refused
// until that delay ends — at most the policy's Cap. After that the principal is
// unthrottled like any other for as long as the store stays full. An account under
// attack while the store is full is therefore NOT protected; the alert is what reports it.
//
// Only that one condition fails open (see storeFull). Every other store failure — the
// broker unreachable, a timeout, a record this code cannot parse — still fails closed
// as ErrUnavailable: nobody can cause those by sending sign-in requests, and failing
// open on them would hand the limiter's off switch to anyone who can degrade NATS.
package credential

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/bcrypt"
)

// Store is the subset of nats.KeyValue the Checker uses. nats.KeyValue satisfies it;
// credentialtest.Store is an in-memory fake with the same compare-and-set semantics.
type Store interface {
	Get(key string) (nats.KeyValueEntry, error)
	Create(key string, value []byte) (uint64, error)
	Update(key string, value []byte, last uint64) (uint64, error)
	Delete(key string, opts ...nats.DeleteOpt) error
}

// Kind is what sort of principal a secret authenticates. Each kind has its own policy.
type Kind string

const (
	// KindIdentity is a human signing in with an email and password. ID is the
	// normalized email.
	KindIdentity Kind = "identity"
	// KindOAuthClient is an OAuth client authenticating with its client secret. ID is
	// the client_id.
	KindOAuthClient Kind = "oauth-client"
	// KindDeviceCredential is a device connecting to the MQTT gateway with a username
	// and password (an MQTT_BASIC credential). ID is "{tenant}:{credentialId}" — the
	// MQTT username as presented — which is unambiguous because the token grammar
	// excludes ":" from a tenant id. Its stored secret is a keyed digest of the password
	// (DeviceSecretKey), so declaring it needs WithDeviceSecretKey.
	KindDeviceCredential Kind = "device-credential"
	// KindServiceAccount is a tenant's service account authenticating at the OAuth token
	// endpoint with its client secret (the client_credentials grant). ID is the client_id;
	// Tenant is the account's tenant, bound into its stored digest. The stored secret is a
	// keyed digest under the service-account key (DeriveServiceAccountSecretKey), so
	// declaring it needs WithServiceAccountSecretKey.
	KindServiceAccount Kind = "service-account"
	// KindProvisioningProfile is a device presenting a provisioning profile's shared secret
	// at the self-registration endpoint. ID is "{tenant}:{provisionKey}"; Tenant is the
	// tenant the profile belongs to, bound into its stored digest. The stored secret is a
	// salted keyed digest under the provisioning key (WithProvisioningSecretKey), a key of
	// its own so a digest from a device or claim row verifies nothing here.
	//
	// It must be Unthrottled (ErrMustBeUnthrottled): the secret is server-generated from 256
	// random bits, so a per-key backoff would buy no guessing resistance, and it would hand
	// a stranger who knows a provision key a way to lock every device out of its own profile.
	KindProvisioningProfile Kind = "provisioning-profile"
	// KindProvisionedCredential is the REPLAY compare of self-registration: a device
	// presenting, again, the access token it already registered with. ID is
	// "{tenant}:{deviceToken}"; Tenant is the device's tenant. The stored value is the
	// deterministic access token digest under the DEVICE key (WithDeviceSecretKey).
	//
	// It is a kind of its own, and not KindDeviceCredential, because a mismatch here must not
	// charge the connect backoff of the username a device presents to the broker, and it
	// must not share that kind's attempt record. It must be Unthrottled (ErrMustBeUnthrottled):
	// a mismatch writes no attempt record at all.
	KindProvisionedCredential Kind = "provisioned-credential"
	// KindIntegration is an inbound integration (a network server or a webhook sender)
	// presenting its bearer token at an ingest route. ID is "{tenant}:{integrationToken}";
	// Tenant is the integration's tenant, bound into its stored digest. The stored secret is
	// a salted keyed digest under the integration key (WithIntegrationSecretKey), a key of its
	// own so a digest from any other kind verifies nothing here.
	//
	// It must be Unthrottled (ErrMustBeUnthrottled), for the reason KindProvisioningProfile
	// is: the token is generated by the server from 256 random bits, so a per-key backoff
	// buys no guessing resistance, and it would hand anyone who knows an integration's slug a
	// way to lock the network server out of its own integration. Spraying is bounded where
	// the requests arrive, by a per-integration failure bucket.
	KindIntegration Kind = "integration"
	// KindTotp is an identity presenting its second factor, a TOTP code or a recovery
	// code, after its password was right. ID is the identity's email. Unlike every other
	// kind it is not compared by Check: its attempt state (the charge-first locks and the
	// replay step) is durable and lives in the owning service's database, so it is checked
	// through CheckOneTime, which spends the request budget, hands the caller the
	// constant-time compares and counts the outcome. Its policy must be Unthrottled
	// (ErrMustBeUnthrottled): the Checker keeps no state for it, and a soft KV backoff
	// that a password success clears would be the wrong throttle for a 10⁶-value code.
	KindTotp Kind = "totp"
)

// comparator is how one kind's presented secret is compared against its stored one.
type comparator struct {
	// compare returns nil on a match and a non-nil error on a mismatch.
	compare func(stored, secret []byte) error
	// bcrypt is whether the stored value is a bcrypt hash, which decides what an
	// unknown principal is compared against (see NewChecker).
	bcrypt bool
	// keyed names which of the Checker's digest keys the stored value was made under
	// (keyNone for a kind that is not keyed); compare is then nil and NewChecker binds the key.
	keyed digestKey
	// unthrottledOnly refuses a policy that is not Unthrottled for this kind (NewChecker).
	unthrottledOnly bool
	// oneTime marks a kind verified through CheckOneTime rather than Check: it has no
	// comparator or dummy here, and Check refuses it (ErrOneTimeKind).
	oneTime bool
}

// digestKey names one of the Checker's keyed-digest keys.
type digestKey int

const (
	keyNone digestKey = iota
	keyDevice
	keyServiceAccount
	// keyProvisioning is the provisioning profile secret's key (WithProvisioningSecretKey).
	keyProvisioning
	// keyIntegration is the inbound integration token's key (WithIntegrationSecretKey).
	keyIntegration
	// keyDeviceAccessToken is the DEVICE key, used to compare a deterministic access token
	// digest (accesstoken.go) and not a salted secret digest.
	keyDeviceAccessToken
)

// comparators is THE mapping from kind to compare. It is fixed here and not supplied
// by callers (see the package doc). A kind with no entry cannot be declared: NewChecker
// refuses it.
var comparators = map[Kind]comparator{
	KindIdentity:         {compare: bcrypt.CompareHashAndPassword, bcrypt: true},
	KindOAuthClient:      {compare: bcrypt.CompareHashAndPassword, bcrypt: true},
	KindDeviceCredential: {keyed: keyDevice},
	KindServiceAccount:   {keyed: keyServiceAccount},

	KindProvisioningProfile:   {keyed: keyProvisioning, unthrottledOnly: true},
	KindProvisionedCredential: {keyed: keyDeviceAccessToken, unthrottledOnly: true},
	KindIntegration:           {keyed: keyIntegration, unthrottledOnly: true},
	KindTotp:                  {unthrottledOnly: true, oneTime: true},
}

// constantTimeCompare is subtle.ConstantTimeCompare. It is a variable only so a test
// can see the lengths DeviceSecretKey.Verify hands it (export_test.go).
var constantTimeCompare = subtle.ConstantTimeCompare

// ErrUnknownKind is returned by NewChecker for a declared kind this package has no
// comparator for: a typo, or a kind added without deciding how it is compared.
var ErrUnknownKind = errors.New("credential: no comparator for kind")

// ErrUndeclaredKind is returned by Check for a principal whose kind the Checker was
// not built with. Nothing is read, charged or compared: a kind with no policy has no
// schedule to apply, and falling back to some default would be a policy nobody chose.
var ErrUndeclaredKind = errors.New("credential: kind was not declared to this Checker")

// Principal names who is being authenticated. ID is the PRESENTED identifier, whether
// or not it names anything that exists — that is what keeps existence from leaking.
type Principal struct {
	Kind Kind
	ID   string
	// Tenant is the tenant a keyed principal's stored digest is bound to, so it is part of
	// the compare: for KindDeviceCredential the tenant it presented, for KindServiceAccount
	// the tenant of the account its client_id names (empty for an unknown one). It is not
	// part of Key and is unused by the other kinds. Empty never matches a keyed digest.
	Tenant string
}

// Policy is one kind's backoff schedule.
//
// Unthrottled, set ALONE, means the kind is not rate-limited: its secret is compared
// (and an unknown principal's against the dummy, at the same cost) but no attempt is
// read, charged or recorded. It is a field of its own rather than a zero schedule so a
// Policy{} left unset is refused at construction instead of meaning "off".
//
// Charges are counted per principal since its last success. The first Free charges
// carry no delay, so Free attempts are evaluated back to back. The Free-th charge sets
// a delay of Base before the next attempt may be evaluated, and each charge after it
// doubles that delay, up to Cap:
//
//	attempt:  1 … Free-1   Free   Free+1   Free+2   …
//	delay:    0            Base   2·Base   4·Base   … Cap
//
// The delay is measured from the moment the attempt was charged, which is BEFORE its
// compare ran (see Check).
type Policy struct {
	Free int
	Base time.Duration
	Cap  time.Duration

	Unthrottled bool
}

// AttemptTTL is how long a principal's record outlives its last write — the attempt
// bucket's TTL. A principal that stays quiet this long starts again from attempt 1.
//
// 🔴 IT MUST BE WELL ABOVE EVERY POLICY'S Cap, and validate enforces twice. A record is
// rewritten only when an attempt is charged, so the longest silence an escalating
// principal's record must survive is one full delay. A TTL at or under the cap would
// let the record expire DURING the delay it is enforcing, and an attacker who simply
// waited the cap out would find the count back at zero — the limiter would never climb
// past its first capped step.
//
// It is also kept short, because the attempt is charged before the account is looked
// up, so every presented identifier of a throttled kind — real or not — costs one entry
// for this long. How
// many entries fit is in the bucket's declaration (kv.BucketCredentialAttempts).
const AttemptTTL = 10 * time.Minute

func (p Policy) validate() error {
	if p.Unthrottled {
		if p.Free != 0 || p.Base != 0 || p.Cap != 0 {
			return fmt.Errorf("an Unthrottled policy carries no schedule, got Free=%d Base=%s Cap=%s",
				p.Free, p.Base, p.Cap)
		}
		return nil
	}
	if p.Free < 1 {
		return fmt.Errorf("Free must be at least 1, got %d", p.Free)
	}
	if p.Base <= 0 || p.Cap < p.Base {
		return fmt.Errorf("need 0 < Base <= Cap, got Base=%s Cap=%s", p.Base, p.Cap)
	}
	if 2*p.Cap > AttemptTTL {
		return fmt.Errorf("Cap %s is more than half the record TTL %s, so a record could expire "+
			"during the delay it enforces", p.Cap, AttemptTTL)
	}
	return nil
}

// delay is the wait imposed by the n-th charge (1-based).
func (p Policy) delay(n int) time.Duration {
	if n < p.Free {
		return 0
	}
	shift := n - p.Free
	// Past ~62 doublings the shift overflows; anything that far out is the cap anyway.
	if shift >= 62 || p.Base > time.Duration(math.MaxInt64>>shift) {
		return p.Cap
	}
	d := p.Base << shift
	if d > p.Cap {
		return p.Cap
	}
	return d
}

// ErrMismatch is returned when the secret does not match — or when the principal does
// not exist, which is deliberately indistinguishable.
var ErrMismatch = errors.New("credential: secret does not match")

// ErrUnavailable wraps a failure of the attempt store. The check FAILS CLOSED: an
// attempt that cannot be counted is not evaluated. Failing open would let anyone who
// can degrade NATS switch the limiter off, and the services that use this already
// depend on NATS for sign-in (their refresh-token store is a KV bucket), so failing
// closed costs no availability they had.
//
// 🔴 A FULL STORE IS THE ONE EXCEPTION, and it fails OPEN instead (see the package
// doc and storeFull): unlike an outage, fullness is something a sign-in request can
// cause, so failing closed on it would let anyone take sign-in down for everyone.
var ErrUnavailable = errors.New("credential: the attempt store is unavailable")

// errStoreFull is admit's report that the charge was refused because the attempt
// bucket is at its byte ceiling. It never leaves this package: check turns it into
// an attempt evaluated without its backoff.
var errStoreFull = errors.New("credential: the attempt store is full")

// The JetStream error a write to a bucket at its MaxBytes returns. KV buckets are
// DiscardNew streams, so at the ceiling JetStream REFUSES the new message rather than
// evicting an old one, and answers with a *nats.APIError carrying the generic
// "store failed" code whose description is the store's own error text — the server's
// ErrMaxBytes. Observed against a real embedded server (jetstream_test.go):
//
//	&nats.APIError{Code: 503, ErrorCode: 10077, Description: "maximum bytes exceeded"}
//
// The clustered path's pre-proposal limit check (a replicated bucket) builds the same
// error from the same ErrMaxBytes. 10077 is shared by every store refusal — maximum
// messages, a message too large, an I/O failure — so the description is what names
// fullness, and both have to match.
const (
	jsErrCodeStreamStoreFailed nats.ErrorCode = 10077
	jsMaxBytesExceeded                        = "maximum bytes exceeded"
)

// storeFull reports whether err is JetStream refusing a write because the bucket is
// at its byte ceiling — and nothing else.
func storeFull(err error) bool {
	var apiErr *nats.APIError
	return errors.As(err, &apiErr) &&
		apiErr.ErrorCode == jsErrCodeStreamStoreFailed &&
		apiErr.Description == jsMaxBytesExceeded
}

// ThrottledError is returned when a principal's next attempt is not yet allowed. The
// attempt was NOT evaluated: no lookup, no compare, no charge.
//
// It is reported DISTINCTLY rather than as a mismatch, and that is safe because it
// reveals nothing about the account or the secret — the attempt was never evaluated,
// and an unknown principal is throttled on the same schedule as a real one. Reporting
// it as "invalid credentials" would do harm: during a delay the real owner, typing the
// CORRECT password, would be told it is wrong and pushed toward a needless reset.
type ThrottledError struct {
	RetryAfter time.Duration
}

// RetryAfterSeconds is the delay rounded UP to whole seconds, and never below 1, so a
// client that waits exactly that long is not throttled again by rounding.
func (e *ThrottledError) RetryAfterSeconds() int {
	s := int(math.Ceil(e.RetryAfter.Seconds()))
	if s < 1 {
		return 1
	}
	return s
}

func (e *ThrottledError) Error() string {
	return "too many failed sign-in attempts; try again in " + e.RetryAfterText()
}

// RetryAfterText is the delay as prose, "1 second" or "N seconds", for a message a
// person reads.
func (e *ThrottledError) RetryAfterText() string {
	if s := e.RetryAfterSeconds(); s != 1 {
		return fmt.Sprintf("%d seconds", s)
	}
	return "1 second"
}

// Extensions makes a GraphQL error carrying this one machine-readable: graphql-go copies
// it onto the error's `extensions`, so a client branches on the code rather than on the
// prose.
func (e *ThrottledError) Extensions() map[string]any {
	return map[string]any{"code": CodeThrottled, "retryAfterSeconds": e.RetryAfterSeconds()}
}

// The GraphQL extension codes a credential failure can carry.
const (
	CodeThrottled   = "THROTTLED"
	CodeUnavailable = "UNAVAILABLE"
)

// UnavailableError is how Check reports ErrUnavailable (errors.Is matches it). It
// carries an extension code so a GraphQL client can tell "the server could not check"
// from "the password is wrong" — otherwise every NATS outage would read as a wrong
// password, and push users toward resets for the same reason a throttled attempt would.
type UnavailableError struct{ Err error }

// unavailable wraps a store failure as ErrUnavailable.
func unavailable(format string, args ...any) error {
	return &UnavailableError{Err: fmt.Errorf("%w: %s", ErrUnavailable, fmt.Sprintf(format, args...))}
}

func (e *UnavailableError) Error() string {
	return "sign-in is temporarily unavailable; try again shortly"
}
func (e *UnavailableError) Unwrap() error { return e.Err }
func (e *UnavailableError) Extensions() map[string]any {
	return map[string]any{"code": CodeUnavailable}
}

// Outcome labels for the checks counter.
const (
	OutcomeSuccess     = "success"
	OutcomeMismatch    = "mismatch"
	OutcomeThrottled   = "throttled"
	OutcomeUnavailable = "unavailable"
	// OutcomeStoreFull is an attempt evaluated WITHOUT its backoff because the attempt
	// store was full: looked up and compared, charged nothing. It replaces the attempt's
	// own success/mismatch/error label, so it counts every attempt the limiter did not
	// govern. Any non-zero rate means the per-account backoff is OFF for every principal
	// not already inside a running delay (the package doc says why that is not only new
	// ones), and the chart alerts on it.
	OutcomeStoreFull = "store_full"
	// OutcomeRequestBudget is a check refused because its request had already spent
	// its credential-check budget (see WithRequestBudget). Nothing was evaluated. A
	// non-zero rate means some request carried more sign-ins than any client sends.
	OutcomeRequestBudget = "request_budget"
	// OutcomeError is an admitted attempt whose lookup failed — a database error, not a
	// decision about the secret.
	OutcomeError = "error"
)

// casAttempts bounds the compare-and-set retries on one principal's record.
const casAttempts = 3

// contendedRetry is what a caller is told when its charge lost the compare-and-set
// race casAttempts times: concurrent attempts on one principal are exactly what the
// limiter exists to slow down.
const contendedRetry = time.Second

// Checker compares secrets against stored ones behind a per-principal backoff.
type Checker struct {
	store    Store
	policies map[Kind]Policy
	// dummies is, per declared kind, what an unknown principal's secret is compared
	// against: a bcrypt hash of the production cost for a bcrypt kind, and a digest of
	// the dummy secret under the device secret key for the device kind.
	dummies map[Kind][]byte
	now     func() time.Time
	checks  *prometheus.CounterVec
	// compares is each declared kind's comparator. It is a field only so a test can
	// observe WHICH stored value each check paid for (export_test.go): the dummy
	// compare is the timing equalizer, and an outcome-level test cannot see it being
	// skipped.
	compares map[Kind]func(p Principal, stored, secret []byte) error

	// deviceKey is what KindDeviceCredential's digests are made under (WithDeviceSecretKey).
	deviceKey *DeviceSecretKey
	// serviceAccountKey is what KindServiceAccount's digests are made under
	// (WithServiceAccountSecretKey).
	serviceAccountKey *DeviceSecretKey
	// provisioningKey is what KindProvisioningProfile's digests are made under
	// (WithProvisioningSecretKey).
	provisioningKey *DeviceSecretKey
	// integrationKey is what KindIntegration's digests are made under
	// (WithIntegrationSecretKey).
	integrationKey *DeviceSecretKey
	// observer is WithCompareObserver's, applied once the compares exist.
	observer func(stored []byte)

	// fullLog rate-limits the warning a full store logs: during the spray that fills
	// the bucket, every sign-in attempt fails open, and a line per attempt would turn
	// the attack into a log flood as well.
	fullLog struct {
		sync.Mutex
		last       time.Time
		suppressed int
	}
}

// storeFullLogInterval is the most often a full attempt store is logged.
const storeFullLogInterval = time.Minute

// Option configures a Checker.
type Option func(*Checker)

// WithCompareObserver calls seen with the stored value of every compare the checker
// runs — the dummy included — before running it. It only observes: it cannot change
// what is compared or the result. It exists so a test in another package can count the
// compares a request actually paid for, which no outcome or error can show.
func WithCompareObserver(seen func(hash []byte)) Option {
	return func(c *Checker) { c.observer = seen }
}

// WithDeviceSecretKey is the key KindDeviceCredential's stored digests were made under. A
// Checker declaring that kind without one is refused (ErrNoDeviceSecretKey).
func WithDeviceSecretKey(k *DeviceSecretKey) Option {
	return func(c *Checker) { c.deviceKey = k }
}

// WithServiceAccountSecretKey is the key KindServiceAccount's stored digests were made
// under. A Checker declaring that kind without one is refused (ErrNoServiceAccountSecretKey).
func WithServiceAccountSecretKey(k *DeviceSecretKey) Option {
	return func(c *Checker) { c.serviceAccountKey = k }
}

// WithProvisioningSecretKey is the key KindProvisioningProfile's stored digests were made
// under. A Checker declaring that kind without one is refused (ErrNoProvisioningSecretKey).
func WithProvisioningSecretKey(k *DeviceSecretKey) Option {
	return func(c *Checker) { c.provisioningKey = k }
}

// WithIntegrationSecretKey is the key KindIntegration's stored digests were made under. A
// Checker declaring that kind without one is refused (ErrNoIntegrationSecretKey).
func WithIntegrationSecretKey(k *DeviceSecretKey) Option {
	return func(c *Checker) { c.integrationKey = k }
}

// ErrNoIntegrationSecretKey is NewChecker's refusal to declare KindIntegration without a key
// (WithIntegrationSecretKey).
var ErrNoIntegrationSecretKey = errors.New("credential: KindIntegration needs an integration secret key (WithIntegrationSecretKey)")

// ErrNoProvisioningSecretKey is NewChecker's refusal to declare KindProvisioningProfile
// without a key (WithProvisioningSecretKey).
var ErrNoProvisioningSecretKey = errors.New("credential: KindProvisioningProfile needs a provisioning secret key (WithProvisioningSecretKey)")

// ErrMustBeUnthrottled is NewChecker's refusal of a throttled policy for a kind that is
// only ever Unthrottled (KindProvisioningProfile, KindProvisionedCredential, KindIntegration).
var ErrMustBeUnthrottled = errors.New("credential: this kind must be declared Unthrottled")

// ErrNoServiceAccountSecretKey is NewChecker's refusal to declare KindServiceAccount without
// a key (WithServiceAccountSecretKey).
var ErrNoServiceAccountSecretKey = errors.New("credential: KindServiceAccount needs a service account secret key (WithServiceAccountSecretKey)")

// observeCompares wraps every declared kind's compare so seen is told the stored
// value first.
func (c *Checker) observeCompares(seen func(stored []byte)) {
	for k, inner := range c.compares {
		c.compares[k] = func(p Principal, stored, secret []byte) error {
			seen(stored)
			return inner(p, stored, secret)
		}
	}
}

// WithClock replaces the wall clock, so a test can step time instead of sleeping.
func WithClock(now func() time.Time) Option { return func(c *Checker) { c.now = now } }

// WithCounter records every check's outcome on a counter labelled {kind, outcome}.
//
// It is the only view of an attack held at the cap: a throttled attempt writes no audit
// row (so an attacker cannot drive database writes with it), which leaves this counter
// and the unavailable outcome as the signals. It is also the only view of a full attempt
// store (OutcomeStoreFull), which is why NewChecker exports that series at zero for every
// throttled kind: an alert over increase() cannot see a series' FIRST sample, so a
// series created by the first fail-open would hide exactly that one.
func WithCounter(c *prometheus.CounterVec) Option { return func(ch *Checker) { ch.checks = c } }

// dummySecret is what an unknown principal is compared against, so it pays a real
// compare: hashed with bcrypt at construction for a bcrypt kind, and digested under the
// device secret key for the device kind.
const dummySecret = "dc-credential-timing-equalizer"

// NewChecker builds a Checker for the kinds policies declares: the map's keys, and
// only those, so a Check on any other kind fails with ErrUndeclaredKind. A nil store,
// an empty map, a kind this package has no comparator for (ErrUnknownKind), the device
// kind without WithDeviceSecretKey (ErrNoDeviceSecretKey) and an invalid policy are
// refused: a checker that could not count attempts would be the unthrottled compare this
// package exists to remove.
func NewChecker(store Store, policies map[Kind]Policy, opts ...Option) (*Checker, error) {
	if store == nil {
		return nil, errors.New("credential: a Checker needs an attempt store")
	}
	if len(policies) == 0 {
		return nil, errors.New("credential: a Checker needs at least one kind's policy")
	}
	// Sorted so that, of several bad kinds, the same one is reported every time.
	kinds := make([]Kind, 0, len(policies))
	for k := range policies {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)

	c := &Checker{store: store, policies: policies, now: time.Now,
		dummies:  map[Kind][]byte{},
		compares: map[Kind]func(p Principal, stored, secret []byte) error{}}
	for _, o := range opts {
		o(c)
	}
	// The bcrypt dummy is generated only when a bcrypt kind is declared (a hash at
	// production cost is time a service checking only device passwords has no reason
	// to spend at startup), and once, however many bcrypt kinds share it.
	var bcryptDummy []byte
	for _, k := range kinds {
		cmp, ok := comparators[k]
		if !ok {
			return nil, fmt.Errorf("%w %q", ErrUnknownKind, k)
		}
		if err := policies[k].validate(); err != nil {
			return nil, fmt.Errorf("credential: policy for kind %q: %w", k, err)
		}
		if cmp.unthrottledOnly && !policies[k].Unthrottled {
			return nil, fmt.Errorf("%w: kind %q", ErrMustBeUnthrottled, k)
		}
		if cmp.oneTime {
			continue
		}
		if cmp.keyed != keyNone {
			key := c.deviceKey
			missing := ErrNoDeviceSecretKey
			switch cmp.keyed {
			case keyServiceAccount:
				key, missing = c.serviceAccountKey, ErrNoServiceAccountSecretKey
			case keyProvisioning:
				key, missing = c.provisioningKey, ErrNoProvisioningSecretKey
			case keyIntegration:
				key, missing = c.integrationKey, ErrNoIntegrationSecretKey
			}
			if key == nil {
				return nil, fmt.Errorf("%w: kind %q", missing, k)
			}
			// The dummy is a digest for a tenant no principal can name (the token grammar
			// refuses the space), so it costs a real verify and never matches.
			var (
				dummy string
				err   error
			)
			if cmp.keyed == keyDeviceAccessToken {
				// The replay compare is a deterministic access token digest, not a salted one.
				c.compares[k] = func(p Principal, stored, secret []byte) error {
					return VerifyAccessToken(key, p.Tenant, string(stored), string(secret))
				}
				dummy, err = key.AccessTokenDigest(" dummy", dummySecret)
			} else {
				c.compares[k] = func(p Principal, stored, secret []byte) error {
					return key.verify(p.Tenant, string(stored), string(secret))
				}
				dummy, err = key.Digest(" dummy", dummySecret)
			}
			if err != nil {
				return nil, err
			}
			c.dummies[k] = []byte(dummy)
			continue
		}
		bcryptCompare := cmp.compare
		c.compares[k] = func(_ Principal, stored, secret []byte) error { return bcryptCompare(stored, secret) }
		if bcryptDummy == nil {
			h, err := bcrypt.GenerateFromPassword([]byte(dummySecret), bcrypt.DefaultCost)
			if err != nil {
				return nil, err
			}
			bcryptDummy = h
		}
		c.dummies[k] = bcryptDummy
	}
	if c.observer != nil {
		c.observeCompares(c.observer)
	}
	if c.checks != nil {
		for k, p := range policies {
			if !p.Unthrottled {
				c.checks.WithLabelValues(string(k), OutcomeStoreFull)
			}
		}
	}
	return c, nil
}

// record is one principal's stored state.
type record struct {
	// Failures counts charges since the last success, INCLUDING an attempt whose
	// compare is still running.
	Failures int `json:"f"`
	// NotBefore is when the next attempt may be evaluated (Unix milliseconds).
	NotBefore int64 `json:"nb"`
}

// Key is the attempt-store key for a principal. The identifier is hashed because a KV
// key has a restricted grammar an email does not fit, and so that no plaintext email or
// client_id is written to NATS. The kind is inside the hash as well as in front of it,
// so two kinds with the same identifier can never share a record.
func Key(p Principal) string {
	sum := sha256.Sum256([]byte(string(p.Kind) + "\x00" + p.ID))
	return string(p.Kind) + "." + hex.EncodeToString(sum[:])
}

// CompareDummyIdentityPassword spends one unit of the request budget on the same
// dummy used by Check for an absent identity. Use it for requests already refused
// before password checking, where the existing flow did no attempt-store work.
// The compare result is discarded. Authenticating requests must use Check or
// CheckPasswordAndOneTime so that the per-principal policy applies.
func (c *Checker) CompareDummyIdentityPassword(ctx context.Context, password string) {
	p := Principal{Kind: KindIdentity}
	if compare := c.compares[p.Kind]; compare != nil && spend(ctx) {
		_ = compare(p, c.dummies[p.Kind], []byte(password))
	}
}

// CompareDummyIdentityPasswordAfterThrottle pays for the one compare a throttled Check skipped.
// Check spends the request's budget unit before it asks the throttle, so a throttled attempt
// leaves the unit spent and no compare done. Only an account that exists can be throttled, so a
// flow that answers a throttled attempt without a compare of its own tells the caller the account
// exists. This runs the dummy compare without spending a second unit: the request still does
// exactly one. Call it only after Check returned a *ThrottledError.
func (c *Checker) CompareDummyIdentityPasswordAfterThrottle(password string) {
	p := Principal{Kind: KindIdentity}
	if compare := c.compares[p.Kind]; compare != nil {
		_ = compare(p, c.dummies[p.Kind], []byte(password))
	}
}

// Check authenticates secret for principal p.
//
// lookup returns the stored secret (a bcrypt hash, or for KindDeviceCredential a
// DeviceSecretKey digest), or "" when the principal does not exist or is not allowed to
// authenticate, in which case the kind's dummy is compared instead, so the two cost
// the same. "" never matches, whatever is presented. lookup is called only for an
// attempt that is admitted.
//
// It returns nil on a match, ErrMismatch on a mismatch, a *ThrottledError when the
// attempt is not yet allowed, a lookup error unchanged, and an *UnavailableError
// (matching ErrUnavailable) when the attempt store cannot be read or written — except
// when the write is refused because the store is FULL, in which case the attempt is
// evaluated without its backoff and returns whatever that evaluation returns (see the
// package doc).
//
// 🔴 THE ATTEMPT IS CHARGED BEFORE ITS COMPARE RUNS. Counting only on failure leaves a
// hole the size of the compare: N requests arriving together all read "no failures
// yet", all pass admission, and all run. Charging first means each admitted attempt
// has already moved the schedule for the next one, so concurrent requests cannot all
// get in — and an attempt that crashes mid-compare still counts. A success clears the
// principal's record by deleting it, unconditionally: that also erases any charges
// other attempts made while this one's compare ran. Each of those was still admitted
// and evaluated on its turn; what a success forgives is the count they leave behind.
//
// An Unthrottled kind skips all of that — no read, no charge, no delete — and only
// compares.
func (c *Checker) Check(ctx context.Context, p Principal, secret string, lookup func(context.Context) (string, error)) error {
	// 🔴 THE REQUEST BUDGET IS SPENT FIRST, before the principal is so much as keyed:
	// a refusal here does no read, no charge, no lookup and no compare, and so it
	// looks the same for every principal (see budget.go).
	if !spend(ctx) {
		err := &RequestBudgetError{}
		c.observe(p.Kind, err, false)
		return err
	}
	failedOpen, err := c.check(ctx, p, secret, lookup)
	c.observe(p.Kind, err, failedOpen)
	return err
}

// check reports, beside its result, whether the attempt was evaluated WITHOUT its
// backoff because the store was full.
func (c *Checker) check(ctx context.Context, p Principal, secret string, lookup func(context.Context) (string, error)) (bool, error) {
	policy, ok := c.policies[p.Kind]
	if !ok {
		return false, fmt.Errorf("%w: %q", ErrUndeclaredKind, p.Kind)
	}
	if comparators[p.Kind].oneTime {
		return false, fmt.Errorf("%w: %q", ErrOneTimeKind, p.Kind)
	}
	compare := c.compares[p.Kind]
	key := Key(p)

	// hadRecord is whether a success has a record to clear. It is always true for a
	// charged attempt — the charge wrote one — and false only for a fail-open attempt
	// on a principal with no record, where a delete would write a tombstone into a
	// bucket that has no room for it.
	failedOpen, hadRecord := false, true
	if !policy.Unthrottled {
		had, err := c.admit(key, policy)
		switch {
		case errors.Is(err, errStoreFull):
			// 🔴 FAIL OPEN: the rest of this function runs exactly as it does for an
			// admitted attempt — the same lookup, the same compare (the dummy for an
			// unknown principal) — so neither the answer nor the Checker's own work
			// differs by whether the principal exists (what the caller's lookup does
			// can: see the caller). Only the charge is missing.
			failedOpen, hadRecord = true, had
			c.logStoreFull(p.Kind)
		case err != nil:
			return false, err
		}
	}

	hash, err := lookup(ctx)
	if err != nil {
		// The charge stands: a lookup that fails is not a free attempt.
		return failedOpen, err
	}
	stored := []byte(hash)
	if hash == "" {
		stored = c.dummies[p.Kind]
	}
	if compare(p, stored, []byte(secret)) != nil || hash == "" {
		return failedOpen, ErrMismatch
	}
	if policy.Unthrottled || !hadRecord {
		return failedOpen, nil
	}

	if err := c.store.Delete(key); err != nil && !errors.Is(err, nats.ErrKeyNotFound) {
		// The secret matched, so the caller authenticates. The record that failed to
		// clear only errs toward a delay on this principal's next failure, and it
		// expires with the bucket's TTL.
		if storeFull(err) {
			// A delete writes a tombstone, so a full bucket can refuse it too; that is
			// the condition already being reported, not a new one per success.
			c.logStoreFull(p.Kind)
		} else {
			log.Warn().Err(err).Str("kind", string(p.Kind)).
				Msg("Could not reset a credential attempt record after a successful check.")
		}
	}
	return failedOpen, nil
}

// logStoreFull warns that the attempt store is full, at most once per
// storeFullLogInterval, carrying how many fail-opens the interval hid. The counter,
// not this line, is what sees every one.
//
// The message is worded for every kind, since each service's Checker logs it under its
// own name: "sign-ins" alone would send an operator reading device-management's log
// looking for people when the cause is MQTT connects. The one string the alerts quote,
// "credential attempt store is full", is kept at its head.
func (c *Checker) logStoreFull(kind Kind) {
	c.fullLog.Lock()
	now := c.now()
	if !c.fullLog.last.IsZero() && now.Sub(c.fullLog.last) < storeFullLogInterval {
		c.fullLog.suppressed++
		c.fullLog.Unlock()
		return
	}
	suppressed := c.fullLog.suppressed
	c.fullLog.last, c.fullLog.suppressed = now, 0
	c.fullLog.Unlock()

	log.Warn().Str("kind", string(kind)).Int("suppressed", suppressed).
		Msg("The credential attempt store is full, so attempts of this kind are being checked " +
			"WITHOUT their per-principal backoff until entries expire. This usually means " +
			"someone is presenting many distinct identifiers (sign-in addresses, or MQTT " +
			"usernames for device credentials); for device credentials, a large fleet " +
			"reconnecting at once can fill it too.")
}

// admit reads the principal's record, refuses the attempt while its delay is running,
// and otherwise charges it by compare-and-set.
//
// It reports whether the principal had a record, and returns errStoreFull — and
// nothing else — when the charge was refused because the store is full. A read that
// succeeded followed by a charge refused for fullness is still errStoreFull: the
// attempt was not in a delay, so it is evaluated, not denied.
func (c *Checker) admit(key string, policy Policy) (bool, error) {
	for i := 0; i < casAttempts; i++ {
		now := c.now()
		var rec record
		var rev uint64
		entry, err := c.store.Get(key)
		switch {
		case err == nil:
			if jerr := json.Unmarshal(entry.Value(), &rec); jerr != nil {
				// A record this code did not write is not trusted to mean "no failures".
				return false, unavailable("unreadable attempt record: %v", jerr)
			}
			rev = entry.Revision()
		case errors.Is(err, nats.ErrKeyNotFound):
			// First attempt, or the record expired, or a success cleared it.
		default:
			return false, unavailable("%v", err)
		}

		if wait := time.UnixMilli(rec.NotBefore).Sub(now); wait > 0 {
			return true, &ThrottledError{RetryAfter: wait}
		}

		next := record{Failures: rec.Failures + 1}
		next.NotBefore = now.Add(policy.delay(next.Failures)).UnixMilli()
		body, _ := json.Marshal(next)
		if rev == 0 {
			_, err = c.store.Create(key, body)
		} else {
			_, err = c.store.Update(key, body, rev)
		}
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, nats.ErrKeyExists), errors.Is(err, nats.ErrKeyRevisionMismatch):
			// Another attempt on this principal charged first; read again.
			continue
		case storeFull(err):
			return rev != 0, errStoreFull
		default:
			return false, unavailable("%v", err)
		}
	}
	return true, &ThrottledError{RetryAfter: contendedRetry}
}

func (c *Checker) observe(kind Kind, err error, failedOpen bool) {
	if c.checks == nil {
		return
	}
	outcome := OutcomeSuccess
	var throttled *ThrottledError
	switch {
	case failedOpen:
		outcome = OutcomeStoreFull
	case errors.Is(err, ErrRequestBudgetExhausted):
		outcome = OutcomeRequestBudget
	case err == nil:
	case errors.As(err, &throttled):
		outcome = OutcomeThrottled
	case errors.Is(err, ErrUnavailable):
		outcome = OutcomeUnavailable
	case errors.Is(err, ErrMismatch):
		outcome = OutcomeMismatch
	default:
		outcome = OutcomeError
	}
	c.checks.WithLabelValues(string(kind), outcome).Inc()
}
