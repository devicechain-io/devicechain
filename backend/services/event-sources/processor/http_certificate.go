// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/rs/zerolog/log"
)

// DEVICES THAT AUTHENTICATE OVER HTTPS WITH A CLIENT CERTIFICATE. This service terminates the TLS
// itself, so the proof that the client holds the certificate's key is a handshake it took part in.
// No header is ever read for a certificate: a proxy in front could not vouch for one, and a client
// could write it.
//
// The handshake proves possession and nothing else. Whose certificate it is, whether its chain
// reaches the tenant's trust anchor and whether it is revoked is device-management's answer, asked
// per request (credcheck remembers it for a few seconds), so a long-lived connection does not
// outlive a revocation.

const (
	// CertificateVerdictTTL is how long an accepted certificate is not asked about again, and so
	// about how long a revoked one is still accepted.
	CertificateVerdictTTL = 10 * time.Second
	// CertificateCheckTimeout bounds one question. It leaves room for an OCSP request.
	CertificateCheckTimeout = 5 * time.Second
)

// CertificateListener is the HTTPS device listener's settings and its running server.
type CertificateListener struct {
	// Port to listen on.
	Port int
	// Dir holds the server certificate as tls.crt and tls.key (a mounted kubernetes.io/tls Secret).
	Dir string
	// Verifier answers whether a presented chain is the named device's. Required.
	Verifier CredentialVerifier

	server *core.HttpServer
}

// UseClientCertificates opens the HTTPS device listener beside this source's own when it starts.
func (es *HttpEventSource) UseClientCertificates(l *CertificateListener) error {
	if l == nil || l.Verifier == nil || l.Dir == "" {
		return errors.New("the HTTPS device listener needs a server certificate and a certificate check")
	}
	es.certificates = l
	return nil
}

func (es *HttpEventSource) startCertificateListener() error {
	l := es.certificates
	if l == nil {
		return nil
	}
	server, err := core.LoadServerCertificate(l.Dir)
	if err != nil {
		return fmt.Errorf("unable to read the HTTPS device listener's server certificate: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(fmt.Sprintf("POST /%s/{tenant}/events", es.InstanceId), es.handleEvent)
	l.server = core.NewHttpServerForHandlerWithOptions(int32(l.Port), mux, core.HttpServerOptions{
		ReadHeaderTimeout: es.Ingest.HeaderTimeout(),
		ReadTimeout:       es.Ingest.RequestTimeout(),
		IdleTimeout:       ingestIdleTimeout,
		TLS: &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return server.Get() },
			// Asked for and not verified here: the trust anchors are the tenant's, and the tenant
			// is in the request. crypto/tls still refuses a client that does not hold the key.
			ClientAuth: tls.RequestClientCert,
			NextProtos: []string{"http/1.1"},
		},
	})
	if err := l.server.Start(); err != nil {
		l.server = nil
		return fmt.Errorf("unable to start the HTTPS device listener of %q: %w", es.Id, err)
	}
	log.Info().Str("addr", l.server.Addr()).Msg("HTTPS device listener started: client certificates.")
	return nil
}

func (es *HttpEventSource) stopCertificateListener(ctx context.Context) error {
	if es.certificates == nil || es.certificates.server == nil {
		return nil
	}
	server := es.certificates.server
	es.certificates.server = nil
	return server.Shutdown(ctx)
}

// refusesCertificates answers a request on the HTTPS device listener whose client is no device of the
// tenant, before the tenant is charged for it and before its body is read: neither may be spent by
// whoever can reach the address. Which device it is comes with the body, and is checked then.
func (es *HttpEventSource) refusesCertificates(w http.ResponseWriter, r *http.Request, tenant string) bool {
	if es.certificates == nil || r.TLS == nil {
		return false
	}
	var chain [][]byte
	for _, c := range r.TLS.PeerCertificates {
		chain = append(chain, c.Raw)
	}
	if !x509trust.PresentedInBounds(chain) {
		es.refuseCertificate(w, tenant, "")
		return true
	}
	// An invented tenant takes none of the questions the real ones share.
	if es.checks != nil && es.checks.refusedTenant(r.Context(), tenant) {
		es.checks.count(es.Id, tenant, "", RefusedUnknownTenant)
		writeUnauthorized(w)
		return true
	}
	return es.certificateVerdict(w, r, tenant, credcheck.Presented{Type: credcheck.AnyDevice}) != credcheck.Accepted
}

func (es *HttpEventSource) refuseCertificate(w http.ResponseWriter, tenant, device string) {
	if es.checks != nil {
		es.checks.count(es.Id, tenant, device, RefusedCredential)
	}
	writeUnauthorized(w)
}

// certificateVerdict asks about the client's certificate and answers the request unless it is
// accepted. It FAILS CLOSED: no answer is a 503.
func (es *HttpEventSource) certificateVerdict(w http.ResponseWriter, r *http.Request, tenant string, p credcheck.Presented) credcheck.Verdict {
	var chain strings.Builder
	for _, c := range r.TLS.PeerCertificates {
		_ = pem.Encode(&chain, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	p.Id = chain.String()
	verdict := es.certificates.Verifier.Verify(r.Context(), tenant, p)
	switch verdict {
	case credcheck.Accepted:
	case credcheck.Rejected:
		es.refuseCertificate(w, tenant, p.Device)
	default:
		w.Header().Set("Retry-After", retryAfterSeconds)
		http.Error(w, "the client certificate could not be checked; retry later", http.StatusServiceUnavailable)
	}
	return verdict
}

// acceptCertificateEvent is the rest of an /events request on the HTTPS device listener, once it
// is decoded and within its tenant's ceiling. Unlike a credential in a body, which the resolver
// checks again, this check of the named device is the only one.
func (es *HttpEventSource) acceptCertificateEvent(w http.ResponseWriter, r *http.Request, tenant, eventId string,
	event *model.UnresolvedEvent, payload interface{}, readings int) {
	if credentialInBody(event) {
		http.Error(w, "the client certificate is the credential on this address; send none in the body", http.StatusBadRequest)
		return
	}
	if event.Device == "" {
		http.Error(w, "the body must name its device", http.StatusBadRequest)
		return
	}
	verdict := es.certificateVerdict(w, r, tenant, credcheck.Presented{Device: event.Device})
	if verdict != credcheck.Accepted {
		return
	}
	assertedByClientCertificate(verdict).mark(event)
	if err := es.admit(tenant, es.Id); err != nil {
		writeBackpressured(w)
		return
	}
	if es.liveReadings != nil && readings > 0 {
		es.liveReadings.bind(event, tenant, es.Id, readings)
	}
	es.publishEvent(w, r, tenant, eventId, event, payload)
}
