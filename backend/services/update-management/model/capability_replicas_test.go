// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
)

// missOnce is a secret store whose first Resolve answers "not found": the read a replica makes
// before another replica's insert of the same key has committed.
type missOnce struct {
	secrets.SecretStore
	missed bool
}

func (m *missOnce) Resolve(ctx context.Context, ref secrets.SecretRef) ([]byte, error) {
	if !m.missed {
		m.missed = true
		return nil, secrets.ErrSecretNotFound
	}
	return m.SecretStore.Resolve(ctx, ref)
}

// CreateIfAbsent passes through: the store under the wrapper is the real one.
func (m *missOnce) CreateIfAbsent(ctx context.Context, ref secrets.SecretRef, v []byte) (bool, error) {
	return secrets.CreateIfAbsent(ctx, m.SecretStore, ref, v)
}

// Two replicas minting the first capability of a tenant at once must end with ONE key: the second
// creates insert-if-absent, loses, and signs with the winner key rather than replacing it.
func TestConcurrentFirstMintKeepsOneKey(t *testing.T) {
	e := newUpdateEnv(t)
	kp, err := secrets.NewInstanceKeyProvider(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	shared := secrets.NewStore(e.api.RDB.Database, kp)
	replica := func(store secrets.SecretStore) *Api {
		a := NewApi(&rdb.RdbManager{Database: e.api.RDB.Database}, e.store, Limits{})
		a.Secrets = store
		a.Clock = func() time.Time { return e.clock }
		return a
	}
	a := replica(shared)
	b := replica(&missOnce{SecretStore: shared})
	c := replica(shared)

	ctx := context.Background()
	exp := e.clock.Add(5 * time.Minute)
	first := Capability{Tenant: "acme", DeviceToken: "dev-1", AssignmentID: "asg-1", Digest: "sha256:x", ArtifactTok: "fw-1", Expires: exp}
	second := Capability{Tenant: "acme", DeviceToken: "dev-2", AssignmentID: "asg-2", Digest: "sha256:y", ArtifactTok: "fw-2", Expires: exp}
	capA, err := a.MintCapability(ctx, first)
	require.NoError(t, err)
	// B's forced miss loses the insert. Both its first and cached mint must use A's key.
	capB, err := b.MintCapability(ctx, second)
	require.NoError(t, err)
	again, err := b.MintCapability(ctx, second)
	require.NoError(t, err)
	for name, verifier := range map[string]*Api{"A": a, "B": b, "cold C": c} {
		for _, grant := range []struct {
			raw  string
			want Capability
		}{{capA, first}, {capB, second}, {again, second}} {
			got, err := verifier.VerifyCapability(ctx, grant.raw, grant.want.ArtifactTok)
			require.NoError(t, err, "%s checking %s", name, grant.want.AssignmentID)
			require.Equal(t, &grant.want, got)
		}
	}
}

// Keep a model-level known answer for the v1.16.0 signer. The HTTP test
// also exercises this format against an actual assignment and artifact.
func TestV116CapabilitySignature(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	ref := secrets.SecretRef{Scope: secrets.ScopeTenant, Tenant: "acme", Name: "update/download-capability-key"}
	created, err := secrets.CreateIfAbsent(ctx, e.api.Secrets, ref, bytes.Repeat([]byte{11}, 32))
	require.NoError(t, err)
	require.True(t, created)
	raw, err := e.api.MintCapability(ctx, Capability{Tenant: "acme", DeviceToken: "dev-1", AssignmentID: "asg-116",
		Digest: digestOf([]byte("firmware 1.16")), ArtifactTok: "fw-1", Expires: time.Unix(1791720300, 0)})
	require.NoError(t, err)
	_, mac, ok := strings.Cut(raw, ".")
	require.True(t, ok)
	require.Equal(t, "iBSHtnggKnGnN3SdSQs860Bx7056FN4FZSu_vvHs7rA", mac)
}

// Rows the sweep skips must not starve the rows behind them.
func TestSweepIsNotStarvedBySkippedRows(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "globex", "fw-g", "1.0.0", []byte("globex firmware"))
	e.availableArtifact(t, "acme", "fw-a", "1.0.0", []byte("acme firmware"))
	_, err := e.api.AssignArtifact(tenantCtx("globex"), "dev-1", "fw-g")
	require.NoError(t, err)
	e.advance(time.Minute)
	live, err := e.api.AssignArtifact(tenantCtx("acme"), "dev-1", "fw-a")
	require.NoError(t, err)
	e.api.TenantDeleted = func(tenant string) bool { return tenant == "globex" }

	e.advance(2 * time.Hour) // past the acknowledge deadline for both
	for range 5 {
		_, err := e.api.SweepDeadlines(context.Background(), 1)
		require.NoError(t, err)
	}
	require.Equal(t, ota.StateTimedOut, e.state(t, "acme", live),
		"a deleted tenant's older row filled every page and the live tenant's attempt was never swept")
}
