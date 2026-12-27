// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

// The whole exchange over a real broker: the new certificate in the TLS handshake, the current
// key's signature in the password.
func TestX509KeyChangeOnTheWire(t *testing.T) {
	r := newJitRig(t, jitRigOpts{})
	_, err := r.api.SetProvisioningProfileRenewal(r.ctx, r.profile, model.X509RenewalPolicyInput{
		Enabled: dcgraphql.OptionalBoolOf(true), AllowKeyChange: dcgraphql.OptionalBoolOf(true),
	})
	require.NoError(t, err)
	const cn = "key-change-device"
	id := r.clientID(cn)
	first := r.ca.simDevice(t, cn, time.Hour)
	next := r.ca.simDevice(t, cn, 2*time.Hour)
	r.grants(x509ResultJitCreated, id, first)
	proof := func(signer *testCert) string {
		sum := sha256.Sum256(x509trust.KeyChangeStatement(r.tenant, cn, first.cert, next.cert))
		sig, err := signer.key.Sign(rand.Reader, sum[:], crypto.SHA256)
		require.NoError(t, err)
		return x509trust.KeyChangePrefix + base64.RawURLEncoding.EncodeToString(sig)
	}
	refused := func(result, password string) {
		t.Helper()
		before := r.counts()
		_, err := r.connect(id, r.user(), password, *presenting(next))
		require.Error(t, err)
		r.moved(before, result)
		require.EqualValues(t, 1, r.rows().credentials)
	}
	// A connect with a certificate from a renewal is answered before it is counted, so the client
	// can be connected while the callout has still to count it.
	settled := func() {
		t.Helper()
		require.Eventually(t, func() bool { return r.resp.InFlight() == 0 }, 10*time.Second, 10*time.Millisecond)
	}
	refused("jit_certificate_key_change_refused", "")
	refused("jit_certificate_key_change_refused", proof(next))
	refused(x509ResultPasswordPresented, "not-a-proof")

	before := r.counts()
	session, err := r.connect(id, r.user(), proof(first), *presenting(next))
	require.NoError(t, err)
	require.True(t, session.IsConnectionOpen())
	settled()
	r.moved(before, x509ResultJitRenewed)
	require.EqualValues(t, 1, r.rows().credentials, "the old certificate goes when the new key is first used")
	r.refuses(x509ResultJitRevoked, id, first)

	// Firmware that keeps sending the proof is an ordinary pinned connect.
	before = r.counts()
	_, err = r.connect(id, r.user(), proof(first), *presenting(next))
	require.NoError(t, err)
	settled()
	r.moved(before, x509ResultOK)
}
