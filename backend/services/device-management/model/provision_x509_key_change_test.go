// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
)

const keyChangeDevice = "renewing-device"

// keyChangeProof is what the device sends: signer's signature of the step from current to next.
func keyChangeProof(t *testing.T, tenant string, signer, current, next *pkiNode) []byte {
	t.Helper()
	sum := sha256.Sum256(x509trust.KeyChangeStatement(tenant, keyChangeDevice, current.cert, next.cert))
	sig, err := signer.key.Sign(rand.Reader, sum[:], crypto.SHA256)
	require.NoError(t, err)
	return sig
}

func newKeyChangeFixture(t *testing.T) (*jitFixture, *pkiNode) {
	t.Helper()
	f, first := newRenewalFixture(t, false, 0)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{AllowKeyChange: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err)
	return f, first
}

// rekeyed is a certificate for the same device with a key of its own.
func (f *jitFixture) rekeyed(t *testing.T, validFor time.Duration) *pkiNode {
	return newPki(t, f.ca, pkiOpts{cn: keyChangeDevice, notAfter: time.Now().Add(validFor)})
}

func (f *jitFixture) keyChange(t *testing.T, signer, current, next *pkiNode) *X509Registration {
	reg := f.registration(next)
	reg.KeyChangeProof = keyChangeProof(t, f.deviceByExternal(keyChangeDevice).TenantId, signer, current, next)
	return reg
}

// use connects with a staged replacement and has the broker confirm it.
func (f *jitFixture) use(t *testing.T, reg *X509Registration) {
	t.Helper()
	found, err := f.api.ResolveX509Connect(f.ctx, reg.Verified.Fingerprint, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, reg.Verified, time.Now(), nil, confirmX509TestAdmission))
}

func (f *jitFixture) connects(n *pkiNode) error {
	_, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(n.cert), time.Now())
	return err
}

func TestX509KeyChangeMovesTheDeviceToTheNewKey(t *testing.T) {
	f, first := newKeyChangeFixture(t)
	next := f.rekeyed(t, 3*time.Hour)
	reg := f.keyChange(t, first, first, next)
	res, err := f.register509("pp-x", reg)
	require.NoError(t, err)
	require.Equal(t, ProvisionRenewed, res.Outcome)
	require.NoError(t, f.connects(first), "the device can still use the old certificate until the new one has connected")

	f.use(t, reg)
	require.NoError(t, f.connects(next))
	require.ErrorIs(t, f.connects(first), ErrCredentialNotResolved, "the old certificate outlived the first use of the new key")
	require.Len(t, f.credentialsOf(res.DeviceToken), 1)
	history, err := f.api.DeviceCertificateRenewals(f.ctx, res.DeviceToken, nil, 1)
	require.NoError(t, err)
	require.True(t, history[0].KeyChanged)
	require.True(t, history[0].RetireOnFirstUse, "a pod that does not know key changes retires by this column")
	require.True(t, history[0].RetiredAt.Valid)

	// THE STOLEN OLD KEY. Its certificate does not come back, a newer certificate for it is a
	// different key from the current one, and its signature no longer moves the device.
	f.refused509(ErrProvisioningRevoked, "pp-x", f.registration(first))
	reissued := reissueLeaf(t, f.ca, first, keyChangeDevice)
	reissued = reissueLeaf(t, f.ca, reissued, keyChangeDevice)
	f.refused509(ErrProvisioningKeyChangeRefused, "pp-x", f.registration(reissued))
	stolen := f.rekeyed(t, 6*time.Hour)
	f.refused509(ErrProvisioningKeyChangeRefused, "pp-x", f.keyChange(t, first, next, stolen))
	f.refused509(ErrProvisioningKeyChangeRefused, "pp-x", f.keyChange(t, first, first, stolen))
}

// The attack: a certificate the CA issued for the device's name (a compromised enrolment, a
// duplicated serial number) on a key the device never had.
func TestX509KeyChangeNeedsTheCurrentKeysSignature(t *testing.T) {
	f, first := newKeyChangeFixture(t)
	next := f.rekeyed(t, 3*time.Hour)
	tenant := f.deviceByExternal(keyChangeDevice).TenantId
	other := f.rekeyed(t, 4*time.Hour)
	with := func(proof []byte) *X509Registration {
		reg := f.registration(next)
		reg.KeyChangeProof = proof
		return reg
	}
	for name, proof := range map[string][]byte{
		"none":                         nil,
		"signed by the new key":        keyChangeProof(t, tenant, next, first, next),
		"signed for another cert":      keyChangeProof(t, tenant, first, first, other),
		"signed for another tenant":    keyChangeProof(t, "another-tenant", first, first, next),
		"signed as from another cert":  keyChangeProof(t, tenant, first, other, next),
		"a signature with a bit wrong": append([]byte{0}, keyChangeProof(t, tenant, first, first, next)...),
	} {
		t.Run(name, func(t *testing.T) {
			f.refused509(ErrProvisioningKeyChangeRefused, "pp-x", with(proof))
			require.NoError(t, f.connects(first))
		})
	}
	_, err := f.register509("pp-x", with(keyChangeProof(t, tenant, first, first, next)))
	require.NoError(t, err)
}

func TestX509KeyChangeIsOffByDefault(t *testing.T) {
	f, first := newRenewalFixture(t, false, 0)
	f.refused509(ErrProvisioningAlreadyProvisioned, "pp-x", f.keyChange(t, first, first, f.rekeyed(t, 3*time.Hour)))
}

// The attack: the stolen key's certificate is not the current one but an older one, still valid
// from the overlap of an earlier same-key renewal, or one pinned by hand.
func TestX509KeyChangeRemovesEveryPinOfTheOldKey(t *testing.T) {
	for name, manualHasOldKey := range map[string]bool{"by hand, old key": true, "by hand, its own key": false} {
		t.Run(name, func(t *testing.T) {
			f, first := newKeyChangeFixture(t)
			second := reissueLeaf(t, f.ca, first, keyChangeDevice)
			overlap := f.registration(second)
			_, err := f.register509("pp-x", overlap)
			require.NoError(t, err)
			f.use(t, overlap)
			require.NoError(t, f.connects(first), "a same-key renewal leaves the old certificate until it expires")
			manual := f.rekeyed(t, 2*time.Hour)
			if manualHasOldKey {
				manual = reissueLeaf(t, f.ca, second, keyChangeDevice)
			}
			device := f.deviceByExternal(keyChangeDevice)
			_, err = f.api.CreateDeviceCredential(f.ctx, x509Create("by-hand", device.Token, manual.pem(), "maker"))
			require.NoError(t, err)

			next := f.rekeyed(t, 8*time.Hour)
			reg := f.keyChange(t, second, second, next)
			_, err = f.register509("pp-x", reg)
			require.NoError(t, err)
			require.ErrorIs(t, f.connects(first), ErrCredentialNotResolved, "an older certificate of the old key still connects")
			if manualHasOldKey {
				require.ErrorIs(t, f.connects(manual), ErrCredentialNotResolved, "a hand-made pin of the old key still connects")
			} else {
				require.NoError(t, f.connects(manual), "a pin of another key is not this change's to remove")
			}
			require.NoError(t, f.connects(second))
			f.use(t, reg)
			require.ErrorIs(t, f.connects(second), ErrCredentialNotResolved)
			require.NoError(t, f.connects(next))

			var kicks int64
			require.NoError(t, f.api.RDB.DB(f.ctx).Model(&PendingCertificateRetirementKick{}).Count(&kicks).Error)
			want := int64(2)
			if manualHasOldKey {
				want = 3
			}
			require.Equal(t, want, kicks, "the open sessions of every removed certificate are owed an end")
		})
	}
}

func TestX509KeyChangeSettingNeedsACertificateProfile(t *testing.T) {
	require.Error(t, validateX509RenewalSettings(&ProvisioningProfile{X509RenewalKeyChange: true}))
}
