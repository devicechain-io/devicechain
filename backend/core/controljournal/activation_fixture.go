// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package controljournal

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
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
