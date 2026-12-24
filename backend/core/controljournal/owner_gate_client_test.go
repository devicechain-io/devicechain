// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCallGateTrustsOnlyAnEndorsedCommandDelivery(t *testing.T) {
	f := newOperationFixture(t)
	self := f.op.Boot // a device-management boot of the same instance
	issuer := f.issuer.Public().(ed25519.PublicKey)
	body := make([]byte, activationEvidenceHeader+8)
	serve := func(area string) string {
		boot := self
		boot.Area = area
		f.enrol(t, boot, f.issuer)
		api := &gateWire{reply: []byte("{}")}
		return serveWire(t, NewOwnerTransport(f.p, api), nil)
	}
	addr := serve(CommandDelivery)
	got, peer, status, err := callGate(t.Context(), addr, self, issuer, "seal", body)
	require.NoError(t, err)
	require.Equal(t, 200, status)
	require.JSONEq(t, "{}", string(got))
	require.Equal(t, CommandDelivery, peer.Area)

	other := self
	other.Instance = "elsewhere"
	_, _, _, err = callGate(t.Context(), addr, other, issuer, "seal", body)
	require.Error(t, err)

	_, _, _, err = callGate(t.Context(), addr, self, issuer, "operation", body)
	require.Error(t, err, "only the two gate steps are sent")
	_, _, _, err = f.p.CallGate(t.Context(), "127.0.0.1", "seal", body)
	require.Error(t, err, "compiled off")
	_, _, _, err = callGate(t.Context(), serve(DeviceManagement), self, issuer, "seal", body)
	require.Error(t, err)
}

func TestGatePeerBindsTheEndorsementToTheCertificateKey(t *testing.T) {
	f := newOperationFixture(t)
	self := f.op.Boot
	boot := self
	boot.Area = CommandDelivery
	f.enrol(t, boot, f.issuer)
	_, issuer, evidence, err := f.p.endorsed(time.Now())
	require.NoError(t, err)
	leaf := func(pub ed25519.PublicKey) tls.ConnectionState {
		return tls.ConnectionState{PeerCertificates: []*x509.Certificate{{PublicKey: pub, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Minute),
			Extensions: []pkix.Extension{{Id: endorsementOID, Value: evidence}}}}}
	}
	got, err := gatePeer(self, issuer, leaf(f.p.hello.PublicKey), time.Now())
	require.NoError(t, err)
	require.Equal(t, boot, got)
	thief, _, _ := ed25519.GenerateKey(rand.Reader)
	_, err = gatePeer(self, issuer, leaf(thief), time.Now())
	require.Error(t, err)
}
