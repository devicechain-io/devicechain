// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	"gorm.io/gorm"
)

// Errors returned by AuthenticateDevice. They are sentinels so callers (e.g. the
// inbound event resolver) can distinguish "nothing was presented" from an
// outright authentication failure without string matching. Every failure mode
// other than ErrCredentialNotPresented means a credential was offered but did
// not pass verification.
var (
	// ErrCredentialNotPresented means no usable credential was supplied. The
	// caller decides whether that is allowed (see DeviceAuthMode).
	ErrCredentialNotPresented = errors.New("no device credential was presented")
	// ErrCredentialTypeInvalid means the presented credential type is not in the
	// known vocabulary (ADR-014).
	ErrCredentialTypeInvalid = errors.New("presented credential type is not recognized")
	// ErrCredentialNotResolved means the presented (type, id) did not match any
	// enabled credential in the tenant. Disabling or deleting a credential is the
	// revocation path, so a revoked credential surfaces here.
	ErrCredentialNotResolved = errors.New("presented credential did not resolve to an enabled device credential")
	// ErrCredentialExpired means the credential resolved but its ExpiresAt has
	// passed.
	ErrCredentialExpired = errors.New("presented credential has expired")
	// ErrCredentialSecretMismatch means the credential type carries a secret and
	// the presented secret was absent or did not match.
	ErrCredentialSecretMismatch = errors.New("presented credential secret did not match")
	// ErrCredentialMisconfigured means the stored credential requires a secret
	// (e.g. MQTT_BASIC) but none was persisted, or what was persisted is not a digest
	// this replica's key made (a database restored next to another root key, or no key
	// wired at all), so it can never authenticate.
	ErrCredentialMisconfigured = errors.New("stored credential is missing required secret material")
)

// IsCredentialRefusal reports whether err is the DEVICE's wrong answer — nothing presented,
// an unknown type, an unknown or revoked credential, an expired one, or a wrong secret —
// as opposed to a failure on the platform's side. A refusal is routine traffic (a
// misconfigured or stale device retries it forever) and callers log it quietly; anything
// else is worth an operator's attention.
//
// 🔴 ErrCredentialMisconfigured IS DELIBERATELY NOT A REFUSAL. It is a defect in STORED
// data — a credential that requires a secret and has none, so it can never authenticate —
// and no device can fix it by answering differently. It must be seen by an operator, not
// filed with the wrong-password noise. This is the ONE place that classification is made;
// a caller that needs it asks here rather than listing the sentinels again.
func IsCredentialRefusal(err error) bool {
	return errors.Is(err, ErrCredentialNotPresented) ||
		errors.Is(err, ErrCredentialTypeInvalid) ||
		errors.Is(err, ErrCredentialNotResolved) ||
		errors.Is(err, ErrCredentialExpired) ||
		errors.Is(err, ErrCredentialSecretMismatch)
}

// PresentedCredential is the authentication material a connecting device offers,
// carried inbound on the event from the transport (ADR-014). CredentialId is the
// public identifier the device presents (access token or MQTT username); Secret is the accompanying bearer secret when the credential type
// requires one (e.g. an MQTT password) and is nil otherwise.
type PresentedCredential struct {
	CredentialType string
	CredentialId   string
	Secret         *string
}

// credentialRequiresSecret reports whether a credential type carries a secret
// that the device must present and that is verified by comparison. ACCESS_TOKEN
// proves possession out of band (the token id is itself the bearer secret), so
// only MQTT_BASIC compares a stored secret.
func credentialRequiresSecret(ctype string) bool {
	return CredentialType(ctype) == CredentialMqttBasic
}

// evaluateCredential verifies a resolved credential against what was presented:
// it is past the enabled/tenant lookup, so it only enforces expiry and, for
// credential types that carry one, the secret, against its stored digest under key.
// It is pure (no I/O) so the policy is unit-testable in isolation. now is supplied by
// the caller for the same reason.
func evaluateCredential(key *credential.DeviceSecretKey, cred *DeviceCredential, presented *PresentedCredential, now time.Time) error {
	// Fail closed for a stored row of a type outside the supported vocabulary (a retired
	// type): it has no verification, so it never authenticates.
	if !CredentialType(cred.CredentialType).PresentedById() {
		return ErrCredentialTypeInvalid
	}
	if err := checkExpiry(cred, now); err != nil {
		return err
	}

	// Secret verification for credential types that carry a comparable secret.
	if credentialRequiresSecret(cred.CredentialType) {
		stored, err := storedSecret(key, cred)
		if err != nil {
			return err
		}
		if presented.Secret == nil {
			return ErrCredentialSecretMismatch
		}
		// The stored digest is checked by the key that made it, in constant time over
		// two fixed-width MACs (credential.VerifyDeviceSecret), so the check leaks
		// neither the secret's content nor its length.
		//
		// This compare serves the per-event path only (AuthenticateDevice, from the
		// event resolver), whose verdict never reaches the sender. It runs on every
		// event, including one CachedApi answers from memory: the cache keeps the stored
		// row, never the verdict. The MQTT auth callout, which DOES answer, does not come
		// here for a password: it resolves the credential with ResolveDeviceCredential and
		// compares through credential.Checker, under a per-credential backoff.
		if credential.VerifyDeviceSecret(key, cred.TenantId, stored, *presented.Secret) != nil {
			return ErrCredentialSecretMismatch
		}
	}
	return nil
}

// checkExpiry is the time-bounded half of evaluateCredential: revocation by disable is
// the enabled-only lookup's job.
func checkExpiry(cred *DeviceCredential, now time.Time) error {
	if cred.ExpiresAt.Valid && !now.Before(cred.ExpiresAt.Time) {
		return ErrCredentialExpired
	}
	return nil
}

// storedSecret is the digest a secret-carrying credential stores, or
// ErrCredentialMisconfigured when it stores none, or one key did not make. An EMPTY
// stored digest is misconfigured too: the create and update paths store NULL for an
// empty value and a digest for any other, so an empty string there is a defect in the
// stored data, and it must reach an operator rather than authenticate anyone.
//
// 🔴 A DIGEST THE KEY DOES NOT RECOGNIZE IS MISCONFIGURED, NOT A WRONG PASSWORD. It is
// what a database restored next to the wrong root key looks like (every MQTT_BASIC device
// refused at once), and what a missing key looks like; no device can fix either by
// answering differently, so it must not be filed with the wrong-password noise.
func storedSecret(key *credential.DeviceSecretKey, cred *DeviceCredential) (string, error) {
	if !cred.SecretDigest.Valid || cred.SecretDigest.String == "" || key == nil {
		return "", ErrCredentialMisconfigured
	}
	if err := key.Recognizes(cred.SecretDigest.String); err != nil {
		return "", fmt.Errorf("%w: %v", ErrCredentialMisconfigured, err)
	}
	return cred.SecretDigest.String, nil
}

// The paths a device credential is checked on, as MisconfiguredSecrets labels them.
const (
	CredentialPathConnect = "connect"
	CredentialPathEvent   = "event"
)

// countMisconfigured counts err on path when it is ErrCredentialMisconfigured.
func (api *Api) countMisconfigured(path string, err error) {
	if api.MisconfiguredSecrets != nil && errors.Is(err, ErrCredentialMisconfigured) {
		api.MisconfiguredSecrets.WithLabelValues(path).Inc()
	}
}

// AuthenticateDevice resolves a presented credential to its owning device and
// verifies it (ADR-014). It is the authentication primitive of the PER-EVENT path —
// the event resolver re-authenticates every event whose body carries a credential —
// where the verdict never reaches the sender: the lookup is enabled-only and tenant
// scoped (the global tenant callback constrains it to the context tenant), so a
// credential from another tenant or a disabled/revoked credential never
// authenticates. Expiry and any required secret are checked on top.
//
// 🔴 THE MQTT AUTH CALLOUT DOES NOT USE IT FOR A PASSWORD, and must not: the callout
// answers the device, so its password compare has to sit behind a per-credential
// backoff. For an MQTT_BASIC connect it calls ResolveDeviceCredential and compares
// through credential.Checker instead. An access-token connect, which compares no secret
// (the token IS the credential id), runs this same check through AuthenticateDeviceConnect,
// which nothing caches. This path stays unthrottled on purpose — a throttle here would cost a KV round trip on every such
// event, and would let a device's own event stream push its connects into backoff.
//
// CachedApi answers a credential verified within the in-memory time (inMemoryCache.ttlSeconds) from memory,
// checked exactly as here (see CachedApi.AuthenticateDevice). An access-token CONNECT is
// never answered from memory: the callout calls AuthenticateDeviceConnect.
//
// It returns the owning Device on success, or one of the ErrCredential* sentinels
// on failure. now is supplied by the caller so expiry is deterministic in tests.
func (api *Api) AuthenticateDevice(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, error) {
	cred, device, err := api.authenticateCredential(ctx, presented, now)
	if err != nil {
		return nil, err
	}
	return api.eventDevice(ctx, device, cred)
}

type eventSourceUnitKey struct{}

// WithEventSourceUnit requests physical attribution for resolved events.
func WithEventSourceUnit(ctx context.Context) context.Context {
	return context.WithValue(ctx, eventSourceUnitKey{}, true)
}

// eventDevice copies the authenticated device before attaching the matched credential's unit.
func (api *Api) eventDevice(ctx context.Context, device *Device, cred *DeviceCredential) (*Device, error) {
	if api.Replacement == nil || ctx.Value(eventSourceUnitKey{}) == nil {
		return device, nil
	}
	d := withConnectExpiry(device, cred)
	if err := api.CheckConnectUnit(ctx, d); err != nil {
		return nil, err
	}
	return d, nil
}

// AuthenticateDeviceConnect is AuthenticateDevice for an MQTT connect that presents an
// access token: the auth callout's one call into this path.
//
// 🔴 IT IS A METHOD OF ITS OWN SO THAT NO CACHE CAN SIT IN FRONT OF IT. A connect that
// succeeds is granted a device JWT the broker honours until the connection drops or the
// JWT expires, hours later, so a connect answered from a copy that a revocation had not
// yet reached would outlive that copy by hours: the revoked token would keep the device's
// command subscription. CachedApi overrides AuthenticateDevice and must never override
// this; every connect reads the database, which is what makes a revocation refuse the
// next connect on every replica at once.
func (api *Api) AuthenticateDeviceConnect(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, error) {
	cred, device, err := api.authenticateCredential(ctx, presented, now)
	if err != nil {
		return nil, err
	}
	d := withConnectExpiry(device, cred)
	if err := api.CheckConnectUnit(ctx, d); err != nil {
		return nil, err
	}
	return d, nil
}

// authenticateCredential is AuthenticateDevice returning the verified row as well, for
// CachedApi to keep. The row is deviceCredentialForAuth's: the columns the event check and
// the access-token connect read, not the password connect finder's (whose row must never
// reach evaluateCredential) and not every column.
func (api *Api) authenticateCredential(ctx context.Context, presented *PresentedCredential,
	now time.Time) (*DeviceCredential, *Device, error) {
	cred, err := api.lookupPresentedCredential(ctx, presented, api.deviceCredentialForAuth)
	if err != nil {
		return nil, nil, err
	}
	if err := evaluateCredential(api.DeviceSecretKey, cred, presented, now); err != nil {
		api.countMisconfigured(CredentialPathEvent, err)
		return nil, nil, err
	}
	device, err := credentialDevice(cred)
	if err != nil {
		return nil, nil, err
	}
	if accessTokenCredential(presented.CredentialType) {
		// A token below the floor a write now holds new ones to was stored before the floor
		// existed, or imported as a device's existing factory credential. It still
		// authenticates; it is counted and logged so it gets rotated.
		noteShortAccessToken(cred, presented.CredentialId)
	}
	return cred, device, nil
}

// withConnectExpiry returns a COPY of device carrying the expiry of the credential that
// authenticated a connect (Device.ConnectCredentialExpiresAt) and that credential's id
// (Device.ConnectCredentialID, which ConnectReplacement reads by). A copy, because the device a
// lookup returns can be shared with a cached credential row.
func withConnectExpiry(device *Device, cred *DeviceCredential) *Device {
	d := *device
	d.ConnectCredentialID = cred.ID
	d.ConnectCredentialExpiresAt = cred.ExpiresAt
	return &d
}

// ResolveDeviceCredential is AuthenticateDevice WITHOUT the secret compare, for a
// caller that compares through credential.Checker: the MQTT auth callout. It resolves
// a presented MQTT_BASIC credential exactly as AuthenticateDevice does (enabled-only,
// tenant-scoped, expiry) and returns its owning device together with the STORED
// digest, for the Checker to compare against what was presented under the same key.
//
// 🔴 A DEVICE RETURNED FROM HERE IS NOT AUTHENTICATED. Nothing has compared the
// presented secret. The caller must complete the compare and CheckConnectUnit. That is
// why it refuses a credential type that carries no secret (ErrCredentialTypeInvalid):
// for an access token or a certificate there is nothing left for a Checker to compare,
// so a device returned for one would be a grant with no check at all.
//
// 🔴 THE DEVICE RETURNED CARRIES ONLY ITS ID, TENANT AND TOKEN. The lookup reads
// nothing else (see deviceCredentialForConnect), so that the row an existing username
// costs does not grow with the device's metadata; a caller that needs any other field of
// the device must read it itself, after the Checker has compared.
//
// It returns ErrCredentialMisconfigured for a stored credential with no secret, and
// the other ErrCredential* sentinels as AuthenticateDevice does, except
// ErrCredentialSecretMismatch, which only a compare can produce.
func (api *Api) ResolveDeviceCredential(ctx context.Context, presented *PresentedCredential, now time.Time) (*Device, string, error) {
	if presented != nil && presented.CredentialId != "" && CredentialType(presented.CredentialType).Valid() &&
		!credentialRequiresSecret(presented.CredentialType) {
		return nil, "", fmt.Errorf("%w: %s carries no secret to compare", ErrCredentialTypeInvalid, presented.CredentialType)
	}
	cred, err := api.lookupPresentedCredential(ctx, presented, api.deviceCredentialForConnect)
	if err != nil {
		return nil, "", err
	}
	if err := checkExpiry(cred, now); err != nil {
		return nil, "", err
	}
	stored, err := storedSecret(api.DeviceSecretKey, cred)
	if err != nil {
		api.countMisconfigured(CredentialPathConnect, err)
		return nil, "", err
	}
	device, err := credentialDevice(cred)
	if err != nil {
		return nil, "", err
	}
	return withConnectExpiry(device, cred), stored, nil
}

// lookupPresentedCredential validates what was presented and finds the enabled
// credential it names with find: deviceCredentialForAuth for the columns the event check
// reads, or deviceCredentialForConnect for the few a password connect reads.
func (api *Api) lookupPresentedCredential(ctx context.Context, presented *PresentedCredential,
	find func(ctx context.Context, credentialType string, credentialId string) (*DeviceCredential, error)) (*DeviceCredential, error) {
	if presented == nil || presented.CredentialId == "" {
		return nil, ErrCredentialNotPresented
	}
	if !CredentialType(presented.CredentialType).PresentedById() {
		return nil, ErrCredentialTypeInvalid
	}
	// An access token is looked up by its keyed digest, never by the token: the stored id
	// of an ACCESS_TOKEN row is that digest. The lookup is an equality on a value the
	// presenter cannot compute without the key.
	lookupId, err := api.presentedCredentialLookupId(ctx, presented.CredentialType, presented.CredentialId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialNotResolved
		}
		return nil, err
	}
	cred, err := find(ctx, presented.CredentialType, lookupId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCredentialNotResolved
		}
		return nil, err
	}
	if accessTokenCredential(presented.CredentialType) {
		// The row was matched by the digest; confirm it in constant time, over the digest
		// the presented token yields and the one the row stores, so a row the lookup
		// returned for any other reason (a collation that folds case, say) never
		// authenticates a token that is not its own.
		//
		// This is not a throttled credential check, and does not need to be: the lookup is
		// the guess, and a guess needs the key.
		if credential.VerifyAccessToken(api.DeviceSecretKey, cred.TenantId, cred.CredentialId, presented.CredentialId) != nil {
			return nil, ErrCredentialNotResolved
		}
	}
	return cred, nil
}

// credentialDevice is the device a resolved credential belongs to, from the lookup's
// JOIN. The joined row is accepted only if it is the credential's own device (by id) in
// the credential's own tenant.
//
// 🔴 THE TENANT CHECK IS REQUIRED, NOT DEFENSIVE. The join carries the soft-delete
// predicate but NOT the tenant predicate — the scope callback qualifies only the
// statement's own table — so a device_id that points across tenants (corrupt data: a
// normal create resolves the device inside the tenant) would otherwise authenticate as
// the other tenant's device. The tenant-scoped preload this replaced refused it; this
// refuses it the same way. The tenant check also refuses a soft-deleted or missing device
// if the scan ever allocates an empty Device instead of leaving it nil (gorm leaves it nil
// when the joined columns are NULL, but that depends on how each column scans, and a
// future Device field with a serializer could change it): an empty Device's TenantId is "".
//
// The id check is belt-and-braces, and no test reaches it: the join's ON clause already
// pins devices.id to the credential's device_id, and the only other way to get a
// mismatched id — an empty Device — is refused by the tenant check first. It stays because
// it states what the joined row must be at the one place that trusts it.
func credentialDevice(cred *DeviceCredential) (*Device, error) {
	d := cred.Device
	if d == nil || d.ID != cred.DeviceId || d.TenantId != cred.TenantId {
		return nil, ErrCredentialNotResolved
	}
	return d, nil
}
