// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/x509"
	"database/sql"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
	"github.com/nats-io/jwt/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// X509Username is the credential id of the MQTT username "{tenant}:@x509", which selects the
// certificate path: the device authenticates with the client certificate it presented in the TLS
// handshake and presents no password.
const X509Username = "@x509"

// The results callout_x509_total is counted by. A closed list, so a series exists at zero for
// every one and an alert on a rate sees a zero series rather than none.
const (
	x509ResultOK             = "ok"
	x509ResultNoCert         = "no_cert"
	x509ResultChainInvalid   = "chain_invalid"
	x509ResultAnchorDisabled = "anchor_disabled"
	x509ResultRevoked        = "revoked"
	// x509ResultCertRevoked: the certificate (or a CA above it on every verified path) is revoked,
	// by a stored CRL or by a manual entry. Kept apart from revoked, which is a credential or a
	// device DeviceChain itself disabled, so an operator can tell "the CA revoked it" from "we did".
	// x509ResultRevocationUnknown: the anchor requires current revocation data and a path's issuer
	// has no list, or one past nextUpdate plus the grace.
	x509ResultCertRevoked       = "cert_revoked"
	x509ResultRevocationUnknown = "revocation_unknown"
	// x509ResultOcspRevoked and x509ResultOcspUnavailable are the OCSP check's refusals, defined with
	// it in callout_x509_ocsp.go and listed in x509Results below.
	x509ResultClientIDMismatch  = "client_id_mismatch"
	x509ResultUnknownPin        = "unknown_pin"
	x509ResultMisconfigured     = "misconfigured"
	x509ResultPasswordPresented = "password_presented"
	x509ResultUnsealed          = "unsealed"
	// x509ResultIssuerUnpinned: the request was not signed by a live broker server (a forgery, or a
	// server the pin could not learn). x509ResultPinUnavailable: the pin cannot vouch for the
	// server ids at all (system connection down, no membership learned); an operator's problem.
	x509ResultIssuerUnpinned = "issuer_unpinned"
	// x509ResultIssuerPending: the issuer was not known and the re-ping that could have learned it
	// was not allowed or did not finish (a server that joined during a broker roll). Refused; kept
	// apart so issuer_unpinned stays a clean forgery signal.
	x509ResultIssuerPending  = "issuer_pin_pending"
	x509ResultPinUnavailable = "issuer_pin_unavailable"
	x509ResultCertMalformed  = "cert_malformed"
	x509ResultTenantRefused  = "tenant_refused"
	x509ResultError          = "error"
	x509ResultCertIgnored    = "x509_cert_ignored"
	// x509ResultSessionLimited: a per-device session bound refused the connect
	// (callout_session_limited_total says which).
	x509ResultSessionLimited = "session_limited"
	// The registration results belong to registration on first connect, which counts them (see
	// callout_x509_jit.go). A connect that registered its device is counted by what registration
	// did, and not again as ok.
	x509ResultJitCreated     = "jit_created"
	x509ResultJitAdopted     = "jit_adopted"
	x509ResultJitRenewed     = "jit_renewed"
	x509ResultJitReplayed    = "jit_replayed"
	x509ResultJitRateLimited = "jit_rate_limited"
	x509ResultJitBusy        = "jit_busy"
	// x509ResultJitAmbiguous: the chain belongs to more than one usable certificate profile.
	x509ResultJitAmbiguous = "jit_ambiguous"
)

var x509Results = []string{
	x509ResultOK, x509ResultNoCert, x509ResultChainInvalid, x509ResultAnchorDisabled, x509ResultRevoked, x509ResultCertRevoked, x509ResultRevocationUnknown, x509ResultOcspRevoked, x509ResultOcspUnavailable,
	x509ResultClientIDMismatch, x509ResultUnknownPin, x509ResultMisconfigured, x509ResultPasswordPresented, x509ResultUnsealed, x509ResultIssuerUnpinned, x509ResultIssuerPending, x509ResultPinUnavailable, x509ResultCertMalformed,
	x509ResultTenantRefused, x509ResultError, x509ResultCertIgnored, x509ResultSessionLimited,
	x509ResultJitCreated, x509ResultJitAdopted, x509ResultJitRenewed, x509ResultJitReplayed,
	x509ResultJitRateLimited, x509ResultJitBusy, x509ResultJitAmbiguous,
}

func init() {
	// One series for every way registration itself can refuse (the closed vocabulary of
	// model.ProvisioningCodes), built from that list so a code added there is counted here.
	for _, code := range model.ProvisioningCodes() {
		x509Results = append(x509Results, jitResultForCode(code))
	}
	x509Results = append(x509Results, x509ResultJitRevoked)
}

// countX509 counts one certificate connect by result. A responder built without metrics counts
// nothing.
func (c *CalloutResponder) countX509(result string) {
	if c.metrics != nil && c.metrics.X509 != nil {
		c.metrics.X509.WithLabelValues(result).Inc()
	}
}

// refuseX509 counts a refusal and answers it with the generic denial every refusal gets, so the
// wire says nothing of which check failed. The counter is where an operator reads that.
func (c *CalloutResponder) refuseX509(obs *calloutObs, result string) (string, string) {
	if result == x509ResultError {
		obs.errored = true
	}
	c.countX509(result)
	return "", genericAuthFailure
}

// authorizeX509 decides a connect whose username is "{tenant}:@x509". In order:
//
//  1. the deleted-tenant gate (as for every device connect);
//  2. a password is a refusal: this path has none to compare, and a client sending one is
//     confused about which credential it is presenting. A key change proof is the exception;
//  3. the presented certificates, bounded in count and size BEFORE any is parsed;
//  4. the pin lookup, UNCACHED (model.ResolveX509Connect): a disable must refuse the very next
//     connect, on every replica, so no answer is ever read from memory. A certificate that pins
//     nothing goes to registration on first connect when it is on (callout_x509_jit.go), which
//     either refuses or returns the credential it registered, and steps 5 to 7 are the same;
//  5. the credential's trust anchor, which must exist and be enabled;
//  6. the chain, verified against THAT anchor (x509trust.VerifyClientChain: the one definition of
//     the decision);
//     6a. REVOCATION, on the paths that verified (applyRevocation): the anchor's revocation store,
//     read UNCACHED (model.ResolveX509Revocation), drops every path that holds a revoked
//     certificate, and the session is clamped to the path that SURVIVED. A lookup error refuses.
//  7. the same tail as every device connect (grantSession): the device enabled, the MQTT client
//     id its own, the erasure fence, the session clamped, then signed. The clamp is the earlier
//     of the credential's expiry and the earliest notAfter over the verified chain
//     (intermediates and anchor included), so a session never outlives a certificate that
//     vouched for it.
//
// Every refusal is the generic denial. The certificate is public and so is its pin, so none of
// this authenticates on what a device SAYS: the proof of possession is the TLS handshake on this
// very connection, which the broker has already completed before it asks us.
func (c *CalloutResponder) authorizeX509(req jwt.AuthorizationRequest, tenant string, presented *model.PresentedCredential, trusted bool, issuer string, obs *calloutObs) (string, string) {
	if !trusted {
		log.Warn().Str("tenant", tenant).Msg("Auth-callout refused a certificate connect whose request arrived unsealed " +
			"although an xkey is configured: the broker never sends one.")
		return c.refuseX509(obs, x509ResultUnsealed)
	}
	// 🔴 THE ISSUER PIN: the request must have been signed by a live broker server. A certificate
	// grant needs no secret, so this is what stands between a forged request and a grant if the
	// broker's publish-deny on the callout subject were ever wrong. Before any credential work.
	if c.pin != nil {
		ctx, cancel := context.WithTimeout(c.base, c.lookupTimeout)
		verdict := c.pin.Check(ctx, issuer, req.Server.ID)
		cancel()
		switch verdict {
		case pinPinned:
		case pinUnavailable:
			return c.refuseX509(obs, x509ResultPinUnavailable)
		case pinPending:
			return c.refuseX509(obs, x509ResultIssuerPending)
		default:
			log.Warn().Str("tenant", tenant).Str("issuer", issuer).Str("claimedServer", req.Server.ID).
				Msg("Auth-callout refused a certificate connect: the request was not signed by a live broker server.")
			return c.refuseX509(obs, x509ResultIssuerUnpinned)
		}
	}
	if c.tenantDeleted(tenant) {
		log.Debug().Str("tenant", tenant).Msg("Auth-callout refused a certificate connect for a deleted tenant.")
		return c.refuseX509(obs, x509ResultTenantRefused)
	}
	// The one password this path takes: the current key's signature for a renewal onto a new key.
	// It authenticates nothing here. Only a certificate no pin knows reaches the code that checks
	// it; a device that keeps sending it with a certificate already registered is not refused.
	var keyChange []byte
	if presented.Secret != nil {
		keyChange, _ = x509trust.ParseKeyChangeProof(*presented.Secret)
	}
	if presented.Secret != nil && keyChange == nil {
		log.Debug().Str("tenant", tenant).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect that also presented a password.")
		return c.refuseX509(obs, x509ResultPasswordPresented)
	}
	if req.TLS == nil || len(req.TLS.Certs) == 0 {
		log.Debug().Str("tenant", tenant).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect: the client presented no certificate.")
		return c.refuseX509(obs, x509ResultNoCert)
	}
	chain, err := x509trust.ParseChainPEM(req.TLS.Certs)
	if err != nil {
		log.Debug().Err(err).Str("tenant", tenant).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect: the presented certificates are not acceptable.")
		return c.refuseX509(obs, x509ResultCertMalformed)
	}
	pin := x509trust.Fingerprint(chain[0])

	// The connect budget: every OCSP check this connect makes (each registration candidate, then
	// the grant) shares ONE fetch deadline, so no connect waits on OCSP longer than fetchDeadline.
	ctx, cancel := context.WithTimeout(ocspclient.WithConnectBudget(core.WithTenant(c.base, tenant)), c.lookupTimeout)
	defer cancel()
	// 🔴 ResolveX509Connect, never a cached lookup. See the notes on it and on
	// AuthenticateDeviceConnect.
	found, err := c.api.ResolveX509Connect(ctx, pin, c.now())
	if errors.Is(err, model.ErrCredentialNotResolved) {
		// No credential pins this certificate: registration on first connect, if it is on. It
		// returns the credential it registered (or found again), and the connect goes on exactly
		// as if the pin had been there.
		var result string
		if c.jit != nil {
			obs.path = calloutPathX509JIT
		}
		if found, result = c.unknownX509Pin(ctx, req, tenant, chain, keyChange); found == nil {
			return c.refuseX509(obs, result)
		}
		return c.grantX509(ctx, req, tenant, chain, found, result, obs)
	}
	if result := c.x509LookupRefusal(tenant, req, err); result != "" {
		if result == x509ResultRevoked {
			// Public certificate identity and a platform timestamp let external rigs prove
			// this refusal independently of their own transport errors or device snapshots.
			c.evidence().Info().Str("event", "x509_credential_rejected").Str("tenant", tenant).
				Str("fingerprint", pin).Str("rejectedAt", c.now().UTC().Format(time.RFC3339Nano)).
				Msg("Disabled certificate rejected by auth callout.")
		}
		return c.refuseX509(obs, result)
	}
	return c.grantX509(ctx, req, tenant, chain, found, x509ResultOK, obs)
}

// x509LookupRefusal is the result a failed ResolveX509Connect is counted as, "" for success.
func (c *CalloutResponder) x509LookupRefusal(tenant string, req jwt.AuthorizationRequest, err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, model.ErrCredentialNotResolved):
		return x509ResultUnknownPin
	case errors.Is(err, model.ErrCredentialRevoked):
		log.Debug().Str("tenant", tenant).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect: its credential is disabled.")
		return x509ResultRevoked
	case errors.Is(err, model.ErrCredentialExpired):
		log.Debug().Str("tenant", tenant).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect: its credential has expired.")
		return x509ResultChainInvalid
	case errors.Is(err, model.ErrCredentialMisconfigured):
		log.Warn().Str("tenant", tenant).
			Msg("Auth-callout refused a certificate connect: the stored credential names no trust anchor and can never authenticate.")
		return x509ResultMisconfigured
	default:
		c.logAuthFailure(tenant, err)
		return x509ResultError
	}
}

// grantX509 is the half of a certificate connect after the pin has named a credential: the
// credential's anchor, the chain verified to it, and the tail every device connect shares.
// okResult is what a granted connect is counted as ("ok" for a pinned certificate, what
// registration did for one that registered itself).
func (c *CalloutResponder) grantX509(ctx context.Context, req jwt.AuthorizationRequest, tenant string,
	chain []*x509.Certificate, found *model.X509Connect, okResult string, obs *calloutObs) (string, string) {
	device := found.Device
	if device == nil || device.Token == "" {
		log.Error().Str("tenant", tenant).Msg("Auth-callout resolved a certificate credential to no device token.")
		return c.refuseX509(obs, x509ResultError)
	}
	if found.Anchor == nil || !found.Anchor.Enabled {
		log.Debug().Str("tenant", tenant).Str("device", device.Token).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect: its trust anchor is disabled.")
		return c.refuseX509(obs, x509ResultAnchorDisabled)
	}
	anchorCert, err := found.Anchor.Certificate()
	if err != nil {
		log.Warn().Err(err).Str("tenant", tenant).Msg("Auth-callout could not read a stored trust anchor.")
		return c.refuseX509(obs, x509ResultMisconfigured)
	}
	verified, err := x509trust.VerifyClientChain(anchorCert, chain, c.now())
	if err != nil {
		log.Debug().Err(err).Str("tenant", tenant).Str("device", device.Token).Str("host", req.ClientInformation.Host).
			Msg("Auth-callout refused a certificate connect: the chain does not verify to the credential's trust anchor.")
		return c.refuseX509(obs, x509ResultChainInvalid)
	}
	// 🔴 THE REVOCATION CHECK, uncached, on the paths that verified and before the session is
	// clamped, so the clamp follows the path that SURVIVED.
	allPaths := verified
	verified, refusal := c.applyRevocation(ctx, tenant, found.Anchor, verified)
	if refusal != "" {
		log.Debug().Str("tenant", tenant).Str("device", device.Token).Str("host", req.ClientInformation.Host).Str("result", refusal).
			Msg("Auth-callout refused a certificate connect on revocation.")
		return c.refuseX509(obs, refusal)
	}
	// 🔴 THE OCSP CHECK, after every cheap local check (chain, expiry, CRL, manual) so a certificate
	// already refused never costs a fetch, and only for an anchor that asked for it. An OFF anchor
	// (every anchor that predates OCSP) returns from applyOcsp before any OCSP code runs.
	verified, refusal = c.applyOcsp(ctx, tenant, found.Anchor, allPaths, verified, true)
	if refusal != "" {
		log.Debug().Str("tenant", tenant).Str("device", device.Token).Str("host", req.ClientInformation.Host).Str("result", refusal).
			Msg("Auth-callout refused a certificate connect on OCSP.")
		return c.refuseX509(obs, refusal)
	}
	// The device is a copy carrying the credential's expiry (withConnectExpiry); the session is
	// clamped to the earlier of that and the chain's.
	device.ConnectCredentialExpiresAt = earliestExpiry(device.ConnectCredentialExpiresAt, verified.NotAfter)

	userJWT, why := c.grantSession(ctx, req, tenant, device, natsauth.WithX509Credential(found.CredentialId))
	switch why {
	case grantGranted:
		if found.RenewalIssued {
			if err := c.admitRenewal(ctx, req, found, verified, userJWT, obs); err != nil {
				if errors.Is(err, model.ErrX509RenewalBusy) {
					return c.refuseX509(obs, x509ResultJitBusy)
				}
				if errors.Is(err, model.ErrProvisioningRenewalOCSP) {
					return c.refuseX509(obs, jitResultForCode(model.ProvisioningCodeRenewalOCSP))
				}
				if errors.Is(err, model.ErrCredentialRevoked) {
					return c.refuseX509(obs, x509ResultRevoked)
				}
				if result := revocationRefusal(err); result != x509ResultError {
					return c.refuseX509(obs, result)
				}
				c.logAuthFailure(tenant, err)
				return c.refuseX509(obs, x509ResultError)
			}
		}
		c.countX509(okResult)
		return userJWT, ""
	case grantRefusedDevice, grantRefusedSwap:
		// A disabled device is a withdrawal like a disabled credential.
		return c.refuseX509(obs, x509ResultRevoked)
	case grantRefusedClient:
		return c.refuseX509(obs, x509ResultClientIDMismatch)
	case grantRefusedFence:
		return c.refuseX509(obs, x509ResultTenantRefused)
	case grantRefusedExpiry:
		return c.refuseX509(obs, x509ResultChainInvalid)
	case grantRefusedSessionBound:
		return c.refuseX509(obs, x509ResultSessionLimited)
	default:
		return c.refuseX509(obs, x509ResultError)
	}
}

// applyRevocation is the revocation check of a connect whose chain has verified: it reads the
// anchor's revocation state (ResolveX509Revocation, uncached, one indexed read, none for an
// ENTRIES anchor with nothing recorded), drops every verified path that holds a revoked
// certificate, and returns what survives, or the callout result that counts the refusal.
//
// 🔴 FAIL CLOSED, EVERYWHERE. A lookup that errors is "error", never a pass. An ApplyRevocation
// error is classified by ReasonOf, and the switch REFUSES BY DEFAULT: an error whose reason is
// empty (an unclassifiable state, an unknown mode) is "error" as well. The only road to a nil
// refusal is a nil error from ApplyRevocation.
func (c *CalloutResponder) applyRevocation(ctx context.Context, tenant string, anchor *model.DeviceTrustAnchor,
	verified *x509trust.Verified) (*x509trust.Verified, string) {
	state, err := c.api.ResolveX509Revocation(ctx, anchor, verified.RevocationKeys(), c.now())
	if err != nil {
		c.logAuthFailure(tenant, err)
		return nil, x509ResultError
	}
	survivor, err := verified.ApplyRevocation(state)
	if err != nil {
		return nil, revocationRefusal(err)
	}
	if survivor == nil {
		return nil, x509ResultError
	}
	return survivor, ""
}

// revocationRefusal is the result a non-nil ApplyRevocation (or registration recheck) error is
// counted as. The default arm refuses.
func revocationRefusal(err error) string {
	switch x509trust.ReasonOf(err) {
	case x509trust.ReasonRevoked:
		return x509ResultCertRevoked
	case x509trust.ReasonRevocationUnknown:
		return x509ResultRevocationUnknown
	default:
		return x509ResultError
	}
}

// earliestExpiry is the earlier of an optional credential expiry and a chain's notAfter.
func earliestExpiry(credentialExpiry sql.NullTime, chainNotAfter time.Time) sql.NullTime {
	if credentialExpiry.Valid && credentialExpiry.Time.Before(chainNotAfter) {
		return credentialExpiry
	}
	return sql.NullTime{Time: chainNotAfter, Valid: true}
}

// newX509Counter registers callout_x509_total with every result at zero.
func newX509Counter(ms *core.Microservice) *prometheus.CounterVec {
	v := ms.NewCounterVec("callout_x509_total",
		"Device connects by certificate (MQTT username {tenant}:@x509), by result. ok is a granted session; "+
			"no_cert, chain_invalid, anchor_disabled, revoked, cert_revoked, revocation_unknown, ocsp_revoked, ocsp_unavailable, client_id_mismatch, unknown_pin, misconfigured, "+
			"password_presented, unsealed, issuer_unpinned, issuer_pin_pending, issuer_pin_unavailable, cert_malformed, tenant_refused and error are refusals, each answered with the same generic denial. "+
			"x509_cert_ignored counts a certificate presented with a token or password username, which authenticates "+
			"on that credential alone. The jit_ results are registration on first connect: jit_created, jit_adopted, "+
			"jit_renewed and jit_replayed are granted connects (counted by what registration did, and not again as ok); "+
			"jit_rate_limited, jit_busy, jit_ambiguous, jit_revoked and one jit_<code> for each refusal registration "+
			"itself gives (the device-registration vocabulary, lower case) are refusals.",
		[]string{"result"})
	for _, r := range x509Results {
		v.WithLabelValues(r)
	}
	return v
}

// evidence is the logger the platform-evidence records go to: the injected one, else the process logger.
func (c *CalloutResponder) evidence() *zerolog.Logger {
	if c.evidenceLog != nil {
		return c.evidenceLog
	}
	return &log.Logger
}
