// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// CallGate posts one signed handoff envelope to a command-delivery pod and returns its answer and
// HTTP status; what a status means is the caller's. For a view the body is the tenant, which this
// process signs. Compiled off, it refuses before it dials.
func (p *OwnerProcess) CallGate(ctx context.Context, ip, step string, body []byte) ([]byte, OwnerBoot, int, error) {
	if !control.Enforced || net.ParseIP(ip) == nil {
		return nil, OwnerBoot{}, 0, ErrOwnerProof
	}
	return p.callGate(ctx, net.JoinHostPort(ip, OwnerRPCPort), step, body)
}

func (p *OwnerProcess) callGate(ctx context.Context, address, step string, body []byte) ([]byte, OwnerBoot, int, error) {
	self, issuer, evidence, err := p.endorsed(time.Now())
	if err == nil && step == "view" && len(body) != 0 {
		body, err = p.signCaller(PurposeGateView, evidence, body)
	}
	if err != nil {
		return nil, OwnerBoot{}, 0, ErrOwnerProof
	}
	return callGate(ctx, address, self, issuer, step, body)
}

// endorsedBy verifies a registry endorsement signed by issuer and current at now.
func endorsedBy(issuer ed25519.PublicKey, evidence []byte, now time.Time) (OwnerEndorsement, error) {
	data, err := VerifyActivationEvidence(PurposeKeyEndorsement, evidence, func(id string) (ed25519.PublicKey, error) {
		if id != ActivationKeyID(issuer) {
			return nil, ErrOwnerProof
		}
		return issuer, nil
	})
	var c OwnerEndorsement
	if err != nil || decodeOwner(data, &c) != nil || !c.valid(c.Boot, now) {
		return OwnerEndorsement{}, ErrOwnerProof
	}
	return c, nil
}

// gatePeer accepts only a registry-endorsed command-delivery process of this instance, for the key
// that signed the certificate.
func gatePeer(self OwnerBoot, issuer ed25519.PublicKey, cs tls.ConnectionState, now time.Time) (OwnerBoot, error) {
	if len(cs.PeerCertificates) != 1 {
		return OwnerBoot{}, ErrOwnerProof
	}
	leaf := cs.PeerCertificates[0]
	pub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return OwnerBoot{}, ErrOwnerProof
	}
	for _, ext := range leaf.Extensions {
		if !ext.Id.Equal(endorsementOID) {
			continue
		}
		c, err := endorsedBy(issuer, ext.Value, now)
		if err == nil && bytes.Equal(c.PublicKey, pub) &&
			c.Boot.Area == CommandDelivery && c.Boot.Instance == self.Instance && c.Boot.Namespace == self.Namespace {
			return c.Boot, nil
		}
	}
	return OwnerBoot{}, ErrOwnerProof
}

func callGate(ctx context.Context, address string, self OwnerBoot, issuer ed25519.PublicKey, step string, body []byte) ([]byte, OwnerBoot, int, error) {
	if len(body) <= activationEvidenceHeader || len(body) > MaxOwnerBytes || step != "seal" && step != "reopen" && step != "view" {
		return nil, OwnerBoot{}, 0, ErrOwnerProof
	}
	return postEndorsed(ctx, address, gatePrefix+step, self, issuer, func(OwnerBoot) ([]byte, error) { return body, nil })
}

// postEndorsed is one POST on one connection to an endorsed command-delivery process. The body is
// built after the handshake, for the process that answered.
func postEndorsed(ctx context.Context, address, path string, self OwnerBoot, issuer ed25519.PublicKey,
	body func(peer OwnerBoot) ([]byte, error)) ([]byte, OwnerBoot, int, error) {
	ctx, cancel := context.WithTimeout(ctx, OwnerRPCTimeout)
	defer cancel()
	var peer OwnerBoot
	dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: time.Second}, Config: &tls.Config{MinVersion: tls.VersionTLS13,
		InsecureSkipVerify: true, // replaced by the pinned check below
		VerifyConnection:   func(cs tls.ConnectionState) (err error) { peer, err = gatePeer(self, issuer, cs, time.Now()); return }}}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, OwnerBoot{}, 0, err
	}
	defer conn.Close()
	data, err := body(peer)
	if err != nil || len(data) > MaxOwnerBytes {
		return nil, peer, 0, ErrOwnerProof
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+address+path, bytes.NewReader(data))
	if err != nil {
		return nil, peer, 0, err
	}
	req.Header.Set("Content-Type", ownerMedia)
	tr := &http.Transport{DialTLSContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, peer, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxOwnerBytes+1))
	if err != nil || len(raw) > MaxOwnerBytes {
		return nil, peer, resp.StatusCode, ErrOwnerProof
	}
	return raw, peer, resp.StatusCode, nil
}
