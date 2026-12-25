// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type routeKeys struct {
	Keys
	public ed25519.PublicKey
}

func (k routeKeys) Verify(_ *gorm.DB, p cj.ActivationPurpose, raw []byte) ([]byte, error) {
	return cj.VerifyActivationEvidence(p, raw, func(string) (ed25519.PublicKey, error) { return k.public, nil })
}

func routeCensusFixture(t *testing.T) (Census, cj.RouteManifest, cj.RouteProof, cj.ActivationReceipt) {
	t.Helper()
	c := Census{Writers: map[string][]Writer{}}
	for _, a := range []string{cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery} {
		c.Writers[a] = []Writer{{UID: a, IP: "10.0.0.1", ContainerID: "boot", Trusted: true, ExpectedArea: true}}
	}
	m := cj.RouteManifest{Version: 1, RoutePin: cj.RoutePin{
		Instance: "acme", TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2, VPartition: 4,
		Floors: cj.ErasureFloors{Command: 7}, IssuerFloor: 8,
	}}
	for _, r := range cj.RouteRequirements() {
		m.Components = append(m.Components, cj.RouteComponent{RouteRequirement: r, Generation: 11, Digest: bytes.Repeat([]byte{1}, 32),
			AdmissionGeneration: 12, QualifiedRosterDigest: bytes.Repeat([]byte{2}, 32)})
	}
	p, err := c.BindRoutes(m)
	require.NoError(t, err)
	hash, err := p.CensusHash()
	require.NoError(t, err)
	r := cj.ActivationReceipt{
		ActivationProof: cj.ActivationProof{ActivationBinding: cj.ActivationBinding{
			TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2, Epoch: 4, Revision: 5, RequestID: "req", Target: "ENFORCE",
		}, ProofRound: 6, CensusHash: hash},
		Owner: cj.UserManagement, Kind: cj.ReceiptCensus, Subject: cj.StoreSubject, ObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	return c, m, p, r
}

func TestRouteCensusVersions(t *testing.T) {
	c, m, p, r := routeCensusFixture(t)
	pub, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	keys := routeKeys{public: pub}
	store := func(payload []byte) cj.ActivationReceipt {
		row := r
		row.Evidence, err = cj.SignActivationEvidence(cj.PurposeStoredReceipt, key, payload)
		require.NoError(t, err)
		return row
	}
	raw, err := c.RouteCensusPayload(r, m.RoutePin, p)
	require.NoError(t, err)
	require.Equal(t, "a12e0c09c42cce725d34d056d84ccd2ea66f42554d40ca8cb29d654c720ef0dd", fmt.Sprintf("%x", sha256.Sum256(raw)))
	row := store(raw)
	row.ObservedAt = row.ObservedAt.In(time.FixedZone("db", 3600))
	pin, got, err := PinnedRoutes(nil, keys, row, "acme")
	require.NoError(t, err)
	require.Equal(t, p, got)
	require.Equal(t, m.RoutePin, pin)
	_, _, err = PinnedRoutes(nil, keys, row, "another")
	require.ErrorIs(t, err, cj.ErrOwnerProof, "a manifest of another instance")
	require.Error(t, Authenticate(nil, keys, row))
	_, err = PinnedFloors(nil, keys, row)
	require.Error(t, err)

	legacy := CensusPayload(r, m.Floors)
	require.Equal(t, "a2ad5a1df799d1c0695b7559f4a78b0254ba3828e52b774c75d7a82f3d64187d", fmt.Sprintf("%x", sha256.Sum256(legacy)))
	require.NoError(t, Authenticate(nil, keys, store(legacy)))
	floors, err := PinnedFloors(nil, keys, store(legacy))
	require.NoError(t, err)
	require.Equal(t, m.Floors, floors)
	for _, bad := range [][]byte{
		legacy, Statement(r),
		bytes.Replace(raw, []byte(`"Version":2`), []byte(`"Version":3`), 1),
		bytes.Replace(raw, []byte(`"Routes"`), []byte(`"Extra":1,"Routes"`), 1),
		bytes.Replace(raw, []byte(`"Device":0`), []byte(`"Device":0,"Device":0`), 1),
		bytes.Replace(raw, []byte(`"Generation":11`), []byte(`"Generation":12`), 1),
		bytes.Replace(raw, []byte(`"ProofRound":6`), []byte(`"ProofRound":5`), 1),
	} {
		_, _, err := PinnedRoutes(nil, keys, store(bad), "acme")
		require.ErrorIs(t, err, cj.ErrOwnerProof)
	}
	earlier := store(Statement(r))
	require.Error(t, Authenticate(nil, keys, earlier))
	_, err = PinnedFloors(nil, keys, earlier)
	require.Error(t, err)
	row.Evidence[len(row.Evidence)-1] ^= 1
	_, _, err = PinnedRoutes(nil, keys, row, "acme")
	require.ErrorIs(t, err, cj.ErrActivationEvidence)
}

func TestRouteCensusInventory(t *testing.T) {
	c, m, p, r := routeCensusFixture(t)
	require.NotEqual(t, c.Hash(), r.CensusHash)
	c.Writers[cj.UserManagement][0].ContainerID = "replacement"
	_, err := c.RouteCensusPayload(r, m.RoutePin, p)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	next, err := c.BindRoutes(m)
	require.NoError(t, err)
	require.Equal(t, p.ManifestHash, next.ManifestHash)
	hash, err := next.CensusHash()
	require.NoError(t, err)
	require.NotEqual(t, r.CensusHash, hash)
	_, err = c.RouteCensusPayload(r, m.RoutePin, next)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	c.Writers[cj.DeviceManagement][0].ContainerID = ""
	_, err = c.BindRoutes(m)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	delete(c.Writers, cj.DeviceManagement)
	_, err = c.BindRoutes(m)
	require.ErrorIs(t, err, cj.ErrOwnerProof)
}

func TestRoutePublicCodes(t *testing.T) {
	codes := map[string]bool{}
	for _, r := range cj.RouteRequirements() {
		codes[r.Route] = true
	}
	require.Len(t, codes, 9)
	for _, r := range excludedRoutes {
		require.True(t, codes[r.route], r.route)
		delete(codes, r.route)
	}
	require.Empty(t, codes)
}
