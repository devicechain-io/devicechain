// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/base64"
	"testing"
	"testing/cryptotest"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/model"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func newDelegatedAckProofEnv(t *testing.T) *delegatedAckEnv {
	t.Helper()
	cryptotest.SetGlobalRandom(t, 1)
	e := newDelegatedAckEnv(t, nil)
	pool, err := e.m.db.Database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	return e
}

func TestDelegatedAlarmAckReviewRequiresProofAudienceAndExpiry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*delegatedAckProof)
	}{
		{"wrong_audience", func(p *delegatedAckProof) { p.Audience = jwt.ClaimStrings{"devicechain:other"} }},
		{"missing_expiry", func(p *delegatedAckProof) { p.ExpiresAt = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newDelegatedAckProofEnv(t)
				e.m.SetDelegatedAlarmAck(true)
				ctx := core.WithTenant(t.Context(), delegatedTenant)
				proposal, err := e.m.DelegatedAlarmAckProposalAuthority(auth.WithClaims(ctx, e.proposer), delegatedCustomer)
				require.NoError(t, err)
				require.NotNil(t, proposal)

				reviewer := auth.WithClaims(ctx, e.reviewer)
				binding := proposal.DelegatedAlarmAckBinding
				decision, err := e.m.DelegatedAlarmAckReviewAuthority(reviewer, binding, proposal.ProposerProof)
				require.NoError(t, err)
				require.Equal(t, new(delegatedAlarmAckProtocol), decision)

				var proof delegatedAckProof
				token, _, err := jwt.NewParser().ParseUnverified(proposal.ProposerProof, &proof)
				require.NoError(t, err)
				tc.change(&proof)
				altered := jwt.NewWithClaims(jwt.SigningMethodRS256, proof)
				altered.Header["kid"] = token.Header["kid"]
				signed, err := altered.SignedString(e.m.activeKey)
				require.NoError(t, err)

				decision, err = e.m.DelegatedAlarmAckReviewAuthority(reviewer, binding, signed)
				require.ErrorIs(t, err, auth.ErrForbidden)
				require.Nil(t, decision)
			})
		})
	}
}

func TestDelegatedAlarmAckReviewFollowsTheRotatedProofKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newDelegatedAckProofEnv(t)
		ctx := core.WithTenant(t.Context(), delegatedTenant)
		db := e.m.db.Database
		require.NoError(t, db.AutoMigrate(&model.SigningKey{}))
		require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
		store, err := secrets.NewFromConfig(t.Context(), config.SecretsConfiguration{
			RootKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		}, db)
		require.NoError(t, err)
		follower := e.m
		follower.secrets = store
		follower.SetDelegatedAlarmAck(true)
		initial, err := follower.loadSigningKeysLocked(t.Context())
		require.NoError(t, err)
		follower.applyKeys(initial)
		e.consoleClaims(t, delegatedTenant, e.reviewer.Username, true)
		reviewerBearer := e.access[e.reviewer.Username]
		oldKid := follower.activeKid

		peer := &Manager{db: follower.db, iam: e.store, secrets: store, refreshKV: follower.refreshKV}
		peer.SetDelegatedAlarmAck(true)
		// Commit the rotation without advancing any follower task. The peer and the
		// follower share only the persistent stores.
		rotated, err := peer.rotateSigningKeyLocked(t.Context(), 24*time.Hour)
		require.NoError(t, err)
		peer.applyKeys(rotated)
		require.NotEqual(t, oldKid, peer.activeKid)
		proposal, err := peer.DelegatedAlarmAckProposalAuthority(auth.WithClaims(ctx, e.proposer), delegatedCustomer)
		require.NoError(t, err)
		require.NotNil(t, proposal)

		reviewer, err := follower.Validator().Validate(reviewerBearer)
		require.NoError(t, err)
		require.Equal(t, oldKid, follower.activeKid, "the reviewer's bearer must use the cached key")
		require.Nil(t, follower.delegatedAckVerificationKey(peer.activeKid))
		decision, err := follower.DelegatedAlarmAckReviewAuthority(auth.WithClaims(ctx, reviewer),
			proposal.DelegatedAlarmAckBinding, proposal.ProposerProof)
		require.NoError(t, err, "the proof must trigger a key refresh")
		require.Equal(t, new(delegatedAlarmAckProtocol), decision)
		require.Equal(t, peer.activeKid, follower.activeKid)
	})
}
