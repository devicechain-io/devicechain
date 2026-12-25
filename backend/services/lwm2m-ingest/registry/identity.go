// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"crypto/sha256"
	"fmt"

	piondtls "github.com/pion/dtls/v3"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-lwm2m-ingest/config"
)

// authIdentity recovers the AUTHENTICATED DTLS PSK identity from a CoAP request's
// connection — the tenancy anchor (ADR-075 D1). On the server side pion stores the
// client's presented PSK identity into the connection state's IdentityHint once the PSK
// callback has authenticated it, and go-coap surfaces the underlying pion conn verbatim
// through mux.Conn.NetConn(). It returns the identity and whether it could be recovered;
// a false result MUST fail the request closed (a request on a connection that is not the
// DTLS-PSK conn we authenticated, or that carries no identity, has no trustworthy
// tenancy).
//
// This is a concrete-type assertion on a third-party connection, so it is deliberately
// pinned by a real-DTLS-handshake test (identity_integration_test) rather than trusted:
// if go-coap ever wraps the conn, that test reddens instead of tenancy silently breaking.
//
// A connection that authenticated with a client certificate is identified by that certificate, and
// this is looked at FIRST: pion records a PSK identity only for a pre-shared key handshake, but
// nothing here should depend on that to tell the two apart.
func (h *Handlers) authIdentity(conn mux.Conn) (identity string, chain [][]byte, ok bool) {
	dc, ok := conn.NetConn().(*piondtls.Conn)
	if !ok {
		return "", nil, false
	}
	state, ok := dc.ConnectionState()
	if !ok {
		return "", nil, false
	}
	if len(state.PeerCertificates) > 0 {
		identity, ok := h.certificates[fmt.Sprintf("%x", sha256.Sum256(state.PeerCertificates[0]))]
		return identity, state.PeerCertificates, ok
	}
	if len(state.IdentityHint) == 0 {
		return "", nil, false
	}
	return string(state.IdentityHint), nil, true
}

// CertificateChecker asks device-management whether a certificate chain (DER, leaf first) is
// the device's and still good. An error is no answer.
type CertificateChecker func(ctx context.Context, tenant, deviceToken string, chain [][]byte) (bool, error)

// UseCertificates lets the handlers serve devices that authenticated with a client certificate:
// identities maps a certificate's SHA-256 to its identity.
func (h *Handlers) UseCertificates(identities map[string]string, check CertificateChecker) {
	h.certificates, h.checkCertificate = identities, check
}

// certificateRefusal asks about the certificate behind a Register or an Update, and answers the
// code to refuse with, or 0. The DTLS handshake proved that the client holds the key; only this
// says that the certificate is registered to this device, chains to an enabled trust anchor and
// is not revoked. It fails closed: no answer is 5.03.
func (h *Handlers) certificateRefusal(ctx context.Context, binding config.PskBinding, chain [][]byte) codes.Code {
	if !binding.Certificate {
		return 0
	}
	if h.checkCertificate == nil || len(chain) == 0 {
		return codes.Forbidden
	}
	token, outcome, err := h.reg.resolver.Resolve(ctx, binding.Tenant, binding.ExternalId, adapter.IngestPolicy{Source: SourceLwM2M})
	if err != nil {
		return codes.ServiceUnavailable
	}
	if !outcome.Ingestible() {
		return codes.Forbidden
	}
	good, err := h.checkCertificate(ctx, binding.Tenant, token, chain)
	switch {
	case err != nil:
		log.Warn().Err(err).Str("tenant", binding.Tenant).Msg("Could not check an LwM2M device's certificate; asking it to retry.")
		return codes.ServiceUnavailable
	case !good:
		incr(h.metrics.AuthErrors, 1)
		log.Info().Str("tenant", binding.Tenant).Str("device", token).Msg("Refusing an LwM2M device: its certificate does not authenticate it.")
		return codes.Forbidden
	default:
		return 0
	}
}
