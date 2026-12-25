// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

const (
	OwnerRPCPort    = "8445"
	OwnerRPCTimeout = 3 * time.Second
	ownerPrefix     = "/internal/claims/v2/"
	ownerRenewPath  = ownerPrefix + "renew"
	ownerMedia      = "application/octet-stream"
)

var errOwnerResponseTooLarge = errors.New("claims: owner response exceeds the signed evidence limit")

var endorsementOID = asn1.ObjectIdentifier{2, 25, 260472149, 8445, 1}

type OwnerAPI interface {
	AnswerControlFloor(context.Context, *OwnerProcess, []byte) ([]byte, error)
	AnswerControlOperation(context.Context, *OwnerProcess, []byte) ([]byte, error)
	AnswerDelivery(context.Context, *OwnerProcess, []byte) ([]byte, error)
	// CheckRelease refuses a renewal this owner can see is no longer earned.
	// The context carries the tenant and the verified release.
	CheckRelease(context.Context) error
}
type registryAPI interface {
	AnswerRegistered(context.Context, *OwnerProcess, []byte) ([]byte, error)
}

// GetCertificate reads the current endorsement on each new connection.
// No private key is created or shared by this transport.
func (p *OwnerProcess) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	_, _, raw, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	var c OwnerEndorsement
	if decodeOwner(raw[activationEvidenceHeader:], &c) != nil {
		return nil, ErrOwnerProof
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(c.IssuedAt.UnixNano()), NotBefore: c.IssuedAt.Add(-OwnerClockSkew), NotAfter: c.ValidUntil,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		ExtraExtensions: []pkix.Extension{{Id: endorsementOID, Value: raw}}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, c.PublicKey, p.key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: p.key}, nil
}

// Only the process key ID may be unknown before connecting. TLS proves
// possession. The live registry authenticates that key for the exact boot.
func ownerTLS(boot OwnerBoot, live KeyLookup, peer *OwnerBoot) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, // replaced by pinned workload verification below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 {
				return ErrOwnerProof
			}
			leaf := cs.PeerCertificates[0]
			pub, ok := leaf.PublicKey.(ed25519.PublicKey)
			if !ok || time.Now().Before(leaf.NotBefore) || !time.Now().Before(leaf.NotAfter) {
				return ErrOwnerProof
			}
			if boot.KeyID == "" {
				boot.KeyID = ActivationKeyID(pub)
			}
			for _, ext := range leaf.Extensions {
				if ext.Id.Equal(endorsementOID) {
					c, err := VerifyOwnerEndorsement(boot, ext.Value, live, time.Now())
					if err == nil && bytes.Equal(c.PublicKey, pub) {
						*peer = boot
						return nil
					}
				}
			}
			return ErrOwnerProof
		}}
}

func (t *OwnerTransport) newServer(ctx context.Context) *http.Server {
	rate, working := NewOwnerLimit(300, 60, 10*time.Second), NewOwnerLimit(8, 2, 0)
	// A renewal is one request per released tenant and user-management pod, so its own window
	// holds two passes of 500 tenants from each of three pods. Work stays bounded by the
	// places: one is taken before the body is read or any signature is checked.
	renewals := NewOwnerLimit(3000, 1000, 10*time.Second)
	return &http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, ReadTimeout: 2 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: log.New(io.Discard, "", 0), TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: t.process.certificate, SessionTicketsDisabled: true, NextProtos: []string{"http/1.1"}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !t.requests.TryRLock() {
				w.WriteHeader(http.StatusServiceUnavailable) // stopping
				return
			}
			defer t.requests.RUnlock()
			source, now := OwnerSource(r.RemoteAddr), time.Now()
			// Leave places for renewals from the same UM pod. Only charge a
			// window once a place is available.
			window, reserve, perSource := rate, 2, 1
			if r.Method == http.MethodPost && r.RequestURI == ownerRenewPath {
				window, reserve, perSource = renewals, 0, 0
			}
			if !working.takeLeaving(source, now, reserve, perSource) {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			defer working.Give(source)
			if !window.Take(source, now) {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), OwnerRPCTimeout)
			defer cancel()
			data, status := t.handle(ctx, w, r)
			if status == 200 {
				w.Header().Set("Content-Type", ownerMedia)
			}
			w.WriteHeader(status)
			if status == 200 {
				_, _ = w.Write(data)
			}
		})}
}

func ownerHeaders(h http.Header) bool {
	return len(h.Values("Content-Type")) == 1 && h.Get("Content-Type") == ownerMedia && len(h.Values("Content-Encoding")) == 0
}

func canonicalRequest[T any](data []byte) error { var v T; return decodeOwner(data, &v) }

func (t *OwnerTransport) handle(ctx context.Context, w http.ResponseWriter, r *http.Request) ([]byte, int) {
	if r.Method != "POST" || r.RequestURI != r.URL.Path || !ownerHeaders(r.Header) || len(r.Header.Values("Accept-Encoding")) != 0 {
		return nil, 400
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxOwnerBytes))
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return nil, 413
	}
	if err != nil || len(raw) <= activationEvidenceHeader {
		return nil, 400
	}
	if strings.HasPrefix(r.URL.Path, unitPrefix) {
		return t.handleUnit(ctx, r.URL.Path, raw)
	}
	if strings.HasPrefix(r.URL.Path, gatePrefix) {
		return t.handleGate(ctx, r.URL.Path, raw)
	}
	if r.URL.Path == ownerPrefix+"routes" {
		if t.Routes == nil {
			return nil, 404
		}
		result, err := t.Routes(ctx, t.process, raw)
		return ownerReply(ctx, result, err)
	}
	boot, key, _, err := t.process.endorsed(time.Now())
	if err != nil {
		return nil, 503
	}
	purpose := PurposeActivationBinding
	var shape func([]byte) error
	var answer func(context.Context, *OwnerProcess, []byte) ([]byte, error)
	switch r.URL.Path {
	case ownerPrefix + "floor":
		purpose, shape, answer = PurposeFloorChallenge, canonicalRequest[FloorChallenge], t.api.AnswerControlFloor
	case ownerPrefix + "operation":
		shape, answer = canonicalRequest[OwnerOperation], t.api.AnswerControlOperation
	case ownerPrefix + "route-operation":
		if t.RouteOperation == nil {
			return nil, 404
		}
		shape, answer = canonicalRequest[RouteOperation], t.RouteOperation
	case ownerPrefix + "delivery":
		shape, answer = canonicalRequest[DeliveryOperation], t.api.AnswerDelivery
	case ownerPrefix + "registered":
		cd, ok := t.api.(registryAPI)
		if !ok || boot.Area != CommandDelivery {
			return nil, 404
		}
		shape, answer = canonicalRequest[OwnerOperation], cd.AnswerRegistered
	case ownerPrefix + "identify", ownerRenewPath:
		renew := r.URL.Path == ownerRenewPath
		purpose, _ = challengePurposes(renew)
		shape = canonicalRequest[OwnerChallengeRequest]
		answer = func(ctx context.Context, _ *OwnerProcess, raw []byte) ([]byte, error) {
			return t.challenge(ctx, raw, renew)
		}
	default:
		return nil, 404
	}
	data, err := VerifyActivationEvidence(purpose, raw, func(string) (ed25519.PublicKey, error) { return key, nil })
	if err != nil {
		return nil, 403
	}
	if shape(data) != nil {
		return nil, 400
	}
	result, err := answer(ctx, t.process, raw)
	return ownerReply(ctx, result, err)
}

func ownerReply(ctx context.Context, result []byte, err error) ([]byte, int) {
	if errors.Is(err, ErrActivationEvidence) {
		return nil, 413
	}
	if errors.Is(err, ErrStoreUnavailable) || ctx.Err() != nil {
		return nil, 503
	}
	if err != nil {
		return nil, 409
	}
	if len(result) > MaxOwnerBytes {
		return nil, 413
	}
	if len(result) <= activationEvidenceHeader {
		return nil, 503
	}
	return result, 200
}

// CallOwner uses one connection for one RPC. The authenticated answer
// still needs fresh inventory and locked journal verification before use.
func CallOwner(ctx context.Context, ip string, boot OwnerBoot, keys CollectorKeys, action string, request []byte) ([]byte, OwnerBoot, error) {
	if !control.Enforced || net.ParseIP(ip) == nil || keys.Live == nil || boot.KeyID == "" && action != "identify" {
		return nil, OwnerBoot{}, ErrOwnerProof
	}
	return callOwner(ctx, net.JoinHostPort(ip, OwnerRPCPort), boot, keys, action, request)
}

func callOwner(ctx context.Context, address string, boot OwnerBoot, keys CollectorKeys, action string, request []byte) ([]byte, OwnerBoot, error) {
	var peer OwnerBoot
	switch action {
	case "identify", "renew", "registered", "operation", "route-operation", "delivery", "floor", "routes":
	default:
		return nil, peer, ErrOwnerProof
	}
	if len(request) <= activationEvidenceHeader || len(request) > MaxOwnerBytes {
		return nil, peer, ErrOwnerProof
	}
	ctx, cancel := context.WithTimeout(ctx, OwnerRPCTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+address+ownerPrefix+action, bytes.NewReader(request))
	if err != nil {
		return nil, peer, err
	}
	req.Header.Set("Content-Type", ownerMedia)
	tr := &http.Transport{TLSClientConfig: ownerTLS(boot, keys.Live, &peer), DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, TLSHandshakeTimeout: time.Second,
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, OwnerBoot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests {
		return nil, peer, ErrStoreUnavailable
	}
	if resp.StatusCode != 200 || !ownerHeaders(resp.Header) {
		return nil, peer, ErrOwnerProof
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxOwnerBytes+1))
	if len(raw) > MaxOwnerBytes {
		return nil, peer, errOwnerResponseTooLarge
	}
	if err != nil || len(raw) <= activationEvidenceHeader {
		return nil, peer, ErrOwnerProof
	}
	if err = verifyWireReply(peer, keys, resp.TLS, action, request, raw, time.Now()); err != nil || ctx.Err() != nil {
		return nil, peer, ErrOwnerProof
	}
	return raw, peer, nil
}

func verifyWireReply(peer OwnerBoot, keys CollectorKeys, conn *tls.ConnectionState, action string, request, answer []byte, now time.Time) error {
	switch action {
	case "routes":
		_, err := OpenRouteControlAnswer(request, answer)
		return err
	case "identify", "renew":
		_, err := VerifyOwnerChallenge(peer, action == "renew", request, answer, keys.Live, now)
		return err
	case "floor":
		_, s, err := openChallenge(request, peer, keys.Live, now)
		if err != nil {
			return err
		}
		for _, ext := range conn.PeerCertificates[0].Extensions {
			if ext.Id.Equal(endorsementOID) {
				_, err = VerifyFloor(peer, ext.Value, request, answer, s.ActivationProof, keys.Live, now)
				return err
			}
		}
	case "operation", "registered":
		op, err := openOperation(request, peer, keys.Live, now)
		if err != nil {
			return err
		}
		if action == "registered" {
			_, err = op.VerifyRegistered(request, answer, keys, now)
		} else {
			_, err = op.VerifyReceipt(request, answer, keys, now)
		}
		return err
	case "route-operation":
		// This proves the peer signed an answer to this request. Only the
		// collector holds the pin, so it must still run VerifyReceipt.
		var q RouteOperation
		data, err := VerifyActivationEvidence(PurposeActivationBinding, request, keys.Live)
		if err != nil || decodeOwner(data, &q) != nil || q.Operation.Boot != peer {
			return ErrOwnerProof
		}
		_, err = q.Operation.verifyAnswer(request, answer, keys, now)
		return err
	case "delivery":
		op, err := openDelivery(request, peer, keys.Live, now)
		if err != nil {
			return err
		}
		_, err = op.VerifyAnswer(request, answer, keys, now)
		return err
	}
	return ErrOwnerProof
}
