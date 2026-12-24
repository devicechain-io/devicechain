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
// HTTP status; what a status means is the caller's. Compiled off, it refuses before it dials.
func (p *OwnerProcess) CallGate(ctx context.Context, ip, step string, body []byte) ([]byte, OwnerBoot, int, error) {
	self, issuer, _, err := p.endorsed(time.Now())
	if !control.Enforced || net.ParseIP(ip) == nil || err != nil {
		return nil, OwnerBoot{}, 0, ErrOwnerProof
	}
	return callGate(ctx, net.JoinHostPort(ip, OwnerRPCPort), self, issuer, step, body)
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
		data, err := VerifyActivationEvidence(PurposeKeyEndorsement, ext.Value, func(id string) (ed25519.PublicKey, error) {
			if id != ActivationKeyID(issuer) {
				return nil, ErrOwnerProof
			}
			return issuer, nil
		})
		var c OwnerEndorsement
		if err == nil && decodeOwner(data, &c) == nil && c.valid(c.Boot, now) && bytes.Equal(c.PublicKey, pub) &&
			c.Boot.Area == CommandDelivery && c.Boot.Instance == self.Instance && c.Boot.Namespace == self.Namespace {
			return c.Boot, nil
		}
	}
	return OwnerBoot{}, ErrOwnerProof
}

func callGate(ctx context.Context, address string, self OwnerBoot, issuer ed25519.PublicKey, step string, body []byte) ([]byte, OwnerBoot, int, error) {
	if len(body) <= activationEvidenceHeader || len(body) > MaxOwnerBytes || step != "seal" && step != "reopen" {
		return nil, OwnerBoot{}, 0, ErrOwnerProof
	}
	ctx, cancel := context.WithTimeout(ctx, OwnerRPCTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+address+gatePrefix+step, bytes.NewReader(body))
	if err != nil {
		return nil, OwnerBoot{}, 0, err
	}
	req.Header.Set("Content-Type", ownerMedia)
	var peer OwnerBoot
	tr := &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, TLSHandshakeTimeout: time.Second,
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, // replaced by the pinned check below
			VerifyConnection: func(cs tls.ConnectionState) (err error) { peer, err = gatePeer(self, issuer, cs, time.Now()); return }}}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return nil, OwnerBoot{}, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxOwnerBytes+1))
	if err != nil || len(raw) > MaxOwnerBytes {
		return nil, peer, resp.StatusCode, ErrOwnerProof
	}
	return raw, peer, resp.StatusCode, nil
}
