// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package controljournal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/partition"
)

// NewOwnerForTest lets cross-module tests exercise the real answer handlers
// without a projected volume. Never install a fixture issuer on a live process.
func NewOwnerForTest(t testing.TB, boot OwnerBoot, issuer ed25519.PrivateKey) (*OwnerProcess, OwnerBoot) {
	if !testing.Testing() {
		panic("owner fixture outside tests")
	}
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &OwnerProcess{key: key, instance: boot.Instance, hello: OwnerHello{Area: boot.Area, PodName: boot.PodName, PodUID: boot.PodUID, PublicKey: pub}}
	boot.KeyID = p.KeyID()
	now := time.Now()
	statement, err := EndorseOwner(boot, pub, now, now.Add(OwnerLifetime))
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := SignActivationEvidence(PurposeKeyEndorsement, issuer, statement)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.install(boot, OwnerResult{Issuer: issuer.Public().(ed25519.PublicKey), Endorsement: evidence}); err != nil {
		t.Fatal(err)
	}
	return p, boot
}

// OwnerServerForTest seeds the independent placement snapshot without a
// broker. Keep the production handler, admission, deadlines and TLS config.
func (tr *OwnerTransport) OwnerServerForTest(t testing.TB, table partition.Table) *http.Server {
	t.Helper()
	if !testing.Testing() {
		panic("owner fixture outside tests")
	}
	tr.snapshot.Store(&placementSnapshot{table, func() bool { return true }})
	return tr.newServer(t.Context())
}

// InstallReleaseForTest installs the release that the renewal request would have
// installed, from a context carrying its placement check.
func (tr *OwnerTransport) InstallReleaseForTest(t testing.TB, bound context.Context) {
	t.Helper()
	if !testing.Testing() {
		panic("owner fixture outside tests")
	}
	check, ok := bound.Value(placementKey{}).(placementCheck)
	if !ok {
		t.Fatal("context carries no placement check")
	}
	if err := tr.install(bound, check, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

// CallOwnerForTest bypasses only the compiled-off guard and fixed port.
func CallOwnerForTest(ctx context.Context, address string, boot OwnerBoot, keys CollectorKeys, action string, request []byte) ([]byte, OwnerBoot, error) {
	if !testing.Testing() {
		panic("owner fixture outside tests")
	}
	return callOwner(ctx, address, boot, keys, action, request)
}

// DrainingServerForTest holds the shutdown lock exactly as Stop does.
func (tr *OwnerTransport) DrainingServerForTest(t testing.TB) *http.Server {
	draining := NewOwnerTransport(tr.process, tr.api)
	srv := draining.OwnerServerForTest(t, tr.Mirror())
	draining.requests.Lock()
	t.Cleanup(draining.requests.Unlock)
	return srv
}
