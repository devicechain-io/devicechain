// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
)

const (
	MaxOwnerBytes = maxActivationEvidence
	OwnerLifetime = 2 * time.Minute
	// OwnerClockSkew bounds comparisons between clocks for endorsements
	// and database observations. It never extends an expiry or deadline.
	OwnerClockSkew = 5 * time.Second
)

var ErrOwnerProof = errors.New("claims: invalid or stale owner proof")

// KeyLookup resolves a trusted instance key. user-management uses its registry.
// An owner uses the key its enrolment channel delivered.
type KeyLookup = func(keyID string) (ed25519.PublicKey, error)

// OwnerBoot names the live container and process. Instance, namespace, account and
// account UID identify the principal. Pod name and UID distinguish replacements.
// Area, release and runtime image digest pin the workload. Container ID and
// start distinguish restarts even within one pod. KeyID pins this process's
// ephemeral public key. None proves quiescence, tenant authority or liveness
// after observation. Receivers must obtain current boot facts independently.
type OwnerBoot struct {
	Instance, Namespace        string
	ServiceAccount, AccountUID string
	PodName, PodUID            string
	Area, Release, ImageDigest string
	ContainerID                string
	StartedAt                  time.Time
	KeyID                      string
}

func (b OwnerBoot) valid() bool {
	return b.Instance != "" && b.Namespace != "" && b.ServiceAccount != "" && b.AccountUID != "" && b.PodName != "" &&
		b.PodUID != "" && (b.Area == DeviceManagement || b.Area == CommandDelivery) &&
		b.Release != "" && b.ImageDigest != "" && b.ContainerID != "" && !b.StartedAt.IsZero() && b.StartedAt.Location() == time.UTC && b.KeyID != ""
}

// OwnerEndorsement says that user-management saw the live boot prove possession
// of a process key at IssuedAt. It ends with the projection at the latest and
// grants no tenant rights. Its stored form is PurposeKeyEndorsement evidence,
// signed by the activation registry. No other key can make one.
type OwnerEndorsement struct {
	Boot                 OwnerBoot
	PublicKey            ed25519.PublicKey
	IssuedAt, ValidUntil time.Time
}

// EndorseOwner returns the statement for the registry to sign, after review and
// proof of possession.
func EndorseOwner(boot OwnerBoot, public ed25519.PublicKey, now, expires time.Time) ([]byte, error) {
	if limit := now.Add(OwnerLifetime); expires.After(limit) {
		expires = limit
	}
	c := OwnerEndorsement{Boot: boot, PublicKey: public, IssuedAt: now.UTC(), ValidUntil: expires.UTC()}
	if !c.valid(boot, now) {
		return nil, ErrOwnerProof
	}
	return ownerBytes(c)
}

func (c OwnerEndorsement) valid(live OwnerBoot, now time.Time) bool {
	return live.valid() && c.Boot == live && len(c.PublicKey) == ed25519.PublicKeySize && live.KeyID == ActivationKeyID(c.PublicKey) &&
		c.IssuedAt.Location() == time.UTC && c.ValidUntil.Location() == time.UTC &&
		!c.IssuedAt.Before(live.StartedAt) && !now.Add(OwnerClockSkew).Before(c.IssuedAt) && now.Before(c.ValidUntil) &&
		!c.ValidUntil.After(c.IssuedAt.Add(OwnerLifetime))
}

// VerifyOwnerEndorsement rejects even an unexpired endorsement after a container restart.
func VerifyOwnerEndorsement(live OwnerBoot, evidence []byte, keys KeyLookup, now time.Time) (OwnerEndorsement, error) {
	var c OwnerEndorsement
	data, err := VerifyActivationEvidence(PurposeKeyEndorsement, evidence, keys)
	if err != nil || decodeOwner(data, &c) != nil || !c.valid(live, now) {
		return OwnerEndorsement{}, ErrOwnerProof
	}
	return c, nil
}

// The only wire form is compact JSON in declared field order with UTC times
// and padded standard base64 byte slices. Round-trip both directions so
// duplicate, unknown, mis-cased, trailing and lossy input cannot be accepted.
func ownerBytes[T any](v T) ([]byte, error) {
	data, err := workload.Canonical(v)
	if err != nil || len(data) > MaxOwnerBytes {
		return nil, ErrOwnerProof
	}
	return data, nil
}

func decodeOwner[T any](data []byte, v *T) error {
	if len(data) > MaxOwnerBytes || json.Unmarshal(data, v) != nil {
		return ErrOwnerProof
	}
	canonical, err := ownerBytes(*v)
	if err != nil || !bytes.Equal(data, canonical) {
		return ErrOwnerProof
	}
	return nil
}
