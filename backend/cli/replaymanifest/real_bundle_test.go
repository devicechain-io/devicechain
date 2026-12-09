// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/stretchr/testify/require"
)

// testdata/real is one run of replay-manifest-dryrun.yml, kept as produced (the artifact
// replay-manifest-dryrun-fixture): a manifest signed with `cosign sign-blob --bundle` by the
// dry-run workflow, its approval attested with `cosign attest-blob --bundle` by the dry-run's
// attest workflow, the Sigstore public-good trusted root fetched at that time, and the two
// certificate identities. Every other test here signs with sigstore-go's virtual CA; this one
// proves the verifier reads the bundles cosign actually writes, offline.
//
// To refresh it, download the artifact of a green dry run (gh run download <id> -n
// replay-manifest-dryrun-fixture) into testdata/real. Never edit a file in it: any byte
// changed is a signature that no longer verifies.

const realRelease = "v0.0.0-dryrun"

func readReal(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "real", name))
	require.NoError(t, err)
	return raw
}

func realFixture(t *testing.T) (root.TrustedMaterial, Policy, []byte, []byte, []byte) {
	t.Helper()
	trusted, err := root.NewTrustedRootFromJSON(readReal(t, "trusted_root.json"))
	require.NoError(t, err)
	ids := strings.Fields(string(readReal(t, "identities.txt")))
	require.Len(t, ids, 2, "identities.txt: the publisher, then the approver")
	policy := Policy{
		Release:   realRelease,
		Publisher: Identity{Issuer: GitHubActionsIssuer, SubjectAlternativeName: ids[0]},
		Approver:  Identity{Issuer: GitHubActionsIssuer, SubjectAlternativeName: ids[1]},
	}
	return trusted, policy, readReal(t, ManifestAsset), readReal(t, PublicationAsset), readReal(t, ApprovalAsset)
}

func TestRealCosignBundlesVerify(t *testing.T) {
	trusted, policy, manifest, pubRaw, apprRaw := realFixture(t)
	publication, err := ParseBundle(pubRaw)
	require.NoError(t, err)
	approval, err := ParseBundle(apprRaw)
	require.NoError(t, err)
	v, err := NewVerifier(trusted, policy)
	require.NoError(t, err)
	got, err := v.Verify(manifest, publication, approval)
	require.NoError(t, err)
	require.Equal(t, realRelease, got.Manifest.Release)
	require.Equal(t, "sha256:"+hexOf(manifest), got.SHA256)
}

// The same real bundles, each refused for the reason planted.
func TestRealCosignBundlesAreRefusedOutsideTheirPolicy(t *testing.T) {
	trusted, policy, manifest, pubRaw, apprRaw := realFixture(t)
	release, err := ReleasePolicy("devicechain-io/devicechain", realRelease)
	require.NoError(t, err)
	swapped := policy
	swapped.Publisher, swapped.Approver = policy.Approver, policy.Publisher
	tampered := []byte(strings.Replace(string(manifest), `"level":1,`, `"level":2,`, 1))
	require.NotEqual(t, manifest, tampered)
	for name, c := range map[string]struct {
		policy                Policy
		manifest              []byte
		publication, approval []byte
		want                  string
	}{
		"the release workflows' identities": {release, manifest, pubRaw, apprRaw, "publication:"},
		"publisher and approver swapped":    {swapped, manifest, pubRaw, apprRaw, "publication:"},
		"the approval as the publication":   {policy, manifest, apprRaw, apprRaw, "not an attestation"},
		"the publication as the approval":   {policy, manifest, pubRaw, pubRaw, "not a plain signature"},
		"one level changed":                 {policy, tampered, pubRaw, apprRaw, "publication:"},
	} {
		t.Run(name, func(t *testing.T) {
			v, err := NewVerifier(trusted, c.policy)
			require.NoError(t, err)
			pub, err := ParseBundle(c.publication)
			require.NoError(t, err)
			appr, err := ParseBundle(c.approval)
			require.NoError(t, err)
			got, err := v.Verify(c.manifest, pub, appr)
			require.ErrorIs(t, err, ErrRefused)
			require.ErrorContains(t, err, c.want)
			require.Zero(t, got)
		})
	}
}
