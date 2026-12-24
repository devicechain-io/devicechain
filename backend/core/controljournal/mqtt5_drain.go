// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"time"
)

// MQTT5Closure is the identity of a tenant's closed MQTT 5 route before there is a
// stage or a proof round. Incarnation is user-management's tenant row ID. Every other
// coordinate and the digest come from device-management's verified CLOSED record,
// never from a listener.
type MQTT5Closure struct {
	Instance, Tenant                                         string
	Incarnation                                              uint
	Generation, PlacementGroup, PlacementEpoch, ErasureEpoch int64
	Digest                                                   [sha256.Size]byte
}

// MQTT5Boot binds a process key to the random session-control member of one listener
// boot. A pod name, even a pod UID, cannot identify a restart.
type MQTT5Boot struct {
	Member    string
	PublicKey [ed25519.PublicKeySize]byte
}

// MQTT5DrainLifetime bounds how long one challenge can be answered.
const MQTT5DrainLifetime = 10 * time.Second

// MQTT5Challenge asks one listener boot whether it has drained one closed tenant.
type MQTT5Challenge struct {
	Closure            MQTT5Closure
	Boot               MQTT5Boot
	Nonce              [32]byte
	IssuedAt, Deadline time.Time
}

func NewMQTT5Challenge(closure MQTT5Closure, boot MQTT5Boot, now, deadline time.Time) (MQTT5Challenge, error) {
	q := MQTT5Challenge{Closure: closure, Boot: boot, IssuedAt: now.UTC(), Deadline: deadline.UTC()}
	if _, err := rand.Read(q.Nonce[:]); err != nil || !q.valid(now) {
		return MQTT5Challenge{}, ErrOwnerProof
	}
	return q, nil
}

func (q MQTT5Challenge) valid(now time.Time) bool {
	c := q.Closure
	return c.Instance != "" && c.Tenant != "" && c.Incarnation > 0 && c.Generation > 0 &&
		c.PlacementGroup >= 0 && c.PlacementEpoch >= 0 && c.ErasureEpoch >= 0 && c.Digest != [32]byte{} &&
		q.Boot.Member != "" && q.Boot.PublicKey != [32]byte{} && q.Nonce != [32]byte{} &&
		!q.IssuedAt.IsZero() && q.IssuedAt.Location() == time.UTC && q.Deadline.Location() == time.UTC &&
		!q.IssuedAt.After(now.Add(OwnerClockSkew)) && q.Deadline.After(q.IssuedAt) &&
		!q.Deadline.After(q.IssuedAt.Add(MQTT5DrainLifetime)) && now.Before(q.Deadline)
}

// Encode returns the bytes user-management signs as PurposeMQTT5Challenge.
func (q MQTT5Challenge) Encode() ([]byte, error) { return ownerBytes(q) }

// OpenMQTT5Challenge verifies a signed challenge against the live issuer keys.
func OpenMQTT5Challenge(raw []byte, live KeyLookup, now time.Time) (MQTT5Challenge, error) {
	var q MQTT5Challenge
	data, err := VerifyActivationEvidence(PurposeMQTT5Challenge, raw, live)
	if err != nil || decodeOwner(data, &q) != nil || !q.valid(now) {
		return MQTT5Challenge{}, ErrOwnerProof
	}
	return q, nil
}

// MQTT5Report is one listener boot's answer. Drained means the boot sealed the tenant and
// found no local work left, and the seal's wait for the SHADOW lease has elapsed.
// PolicyAnswered means a policy question put through the deployed policy door just now
// came back with an answer, so the listener's grants reach it.
type MQTT5Report struct {
	Challenge      [sha256.Size]byte
	ObservedAt     time.Time
	Drained        bool
	PolicyAnswered bool
}

// SignMQTT5Report signs the answer to the exact signed challenge raw with the boot's key.
func SignMQTT5Report(raw []byte, key ed25519.PrivateKey, r MQTT5Report) ([]byte, error) {
	r.Challenge, r.ObservedAt = sha256.Sum256(raw), r.ObservedAt.UTC()
	data, err := ownerBytes(r)
	if err != nil {
		return nil, err
	}
	return SignActivationEvidence(PurposeMQTT5Report, key, data)
}

// Verify checks the exact outstanding challenge as well as its live issuer. Only the
// independently inventoried process key can answer.
func (q MQTT5Challenge) Verify(raw, reply []byte, live KeyLookup, now time.Time) (MQTT5Report, error) {
	got, err := OpenMQTT5Challenge(raw, live, now)
	if err != nil || got != q {
		return MQTT5Report{}, ErrOwnerProof
	}
	data, err := VerifyActivationEvidence(PurposeMQTT5Report, reply, func(string) (ed25519.PublicKey, error) {
		return q.Boot.PublicKey[:], nil
	})
	var r MQTT5Report
	if err != nil || decodeOwner(data, &r) != nil || r.Challenge != sha256.Sum256(raw) ||
		r.ObservedAt.Location() != time.UTC || r.ObservedAt.Before(q.IssuedAt.Add(-OwnerClockSkew)) ||
		r.ObservedAt.After(now.Add(OwnerClockSkew)) || !r.ObservedAt.Before(q.Deadline) {
		return MQTT5Report{}, ErrOwnerProof
	}
	return r, nil
}
