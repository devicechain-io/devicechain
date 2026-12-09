// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The compiled trust root is genuine: cosign's real bundles, signed by GitHub Actions through
// Sigstore's public-good Fulcio, Rekor and timestamp authority, verify against it offline.
func TestCompiledTrustedRootVerifiesRealCosignBundles(t *testing.T) {
	trusted, err := CompiledTrustedRoot()
	require.NoError(t, err)
	_, policy, _, _, _ := realFixture(t)
	assets, err := ReadAssets(filepath.Join("testdata", "real"))
	require.NoError(t, err)
	v, err := NewVerifier(trusted, policy)
	require.NoError(t, err)
	got, err := v.Verify(assets.Manifest, assets.Publication, assets.Approval)
	require.NoError(t, err)
	require.Equal(t, realRelease, got.Manifest.Release)
}

// The compiled root is the ONLY anchor: a signature from any other Sigstore instance (here
// sigstore-go's virtual CA, whose signatures verify against their own root) is refused, so
// nobody who can run a Fulcio of their own can approve a manifest for dcctl.
func TestCompiledTrustedRootRefusesAnotherSigstore(t *testing.T) {
	f := newFixture(t)
	_, err := f.verify(t)
	require.NoError(t, err, "control: the fixture verifies against its own root")
	trusted, err := CompiledTrustedRoot()
	require.NoError(t, err)
	got, err := VerifyRelease(trusted, testRelease, Assets{Manifest: f.manifest, Publication: f.publication, Approval: f.approval})
	require.ErrorIs(t, err, ErrRefused)
	require.Zero(t, got)
}

// VerifyRelease is the policy dcctl uses: the release workflows of THIS repository at the
// release tag, nothing else.
func TestVerifyReleaseUsesTheRepositoryReleasePolicy(t *testing.T) {
	f := newFixture(t)
	got, err := VerifyRelease(f.sigstore, testRelease, Assets{Manifest: f.manifest, Publication: f.publication, Approval: f.approval})
	require.NoError(t, err)
	require.Equal(t, testRelease, got.Manifest.Release)

	// Another release's policy: the manifest and the identities both name v1.15.0.
	got, err = VerifyRelease(f.sigstore, "v1.15.1", Assets{Manifest: f.manifest, Publication: f.publication, Approval: f.approval})
	require.ErrorIs(t, err, ErrRefused)
	require.Zero(t, got)

	// Signed by a fork's release workflows at the same tag.
	fork, err := ReleasePolicy("someone/devicechain", testRelease)
	require.NoError(t, err)
	forked := Assets{
		Manifest:    f.manifest,
		Publication: f.sign(t, fork.Publisher, f.manifest),
		Approval:    f.attest(t, fork.Approver, encode(t, statement(f.manifest, testRelease, testCommit))),
	}
	got, err = VerifyRelease(f.sigstore, testRelease, forked)
	require.ErrorIs(t, err, ErrRefused)
	require.Zero(t, got)

	for name, a := range map[string]Assets{
		"no publication": {Manifest: f.manifest, Approval: f.approval},
		"no approval":    {Manifest: f.manifest, Publication: f.publication},
	} {
		got, err = VerifyRelease(f.sigstore, testRelease, a)
		require.ErrorIs(t, err, ErrRefused, name)
		require.Zero(t, got, name)
	}
	got, err = VerifyRelease(nil, testRelease, Assets{Manifest: f.manifest, Publication: f.publication, Approval: f.approval})
	require.ErrorIs(t, err, ErrRefused)
	require.Zero(t, got)
}

// The dry-run fixture is real cosign output from a pull-request run: its identities are
// refs/pull, so no release policy accepts it, whatever release it claims and whatever root.
func TestVerifyReleaseNeverAcceptsDryRunIdentities(t *testing.T) {
	trusted, err := CompiledTrustedRoot()
	require.NoError(t, err)
	assets, err := ReadAssets(filepath.Join("testdata", "real"))
	require.NoError(t, err)
	got, err := VerifyRelease(trusted, realRelease, assets)
	require.ErrorIs(t, err, ErrRefused)
	require.ErrorContains(t, err, "publication:")
	require.Zero(t, got)
}

func TestReadAssetsRefusals(t *testing.T) {
	copyReal := func(t *testing.T, skip string) string {
		t.Helper()
		dir := t.TempDir()
		for _, name := range []string{ManifestAsset, PublicationAsset, ApprovalAsset} {
			if name == skip {
				continue
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), readReal(t, name), 0o600))
		}
		return dir
	}
	_, err := ReadAssets(copyReal(t, ""))
	require.NoError(t, err, "control: all three assets read")
	for _, name := range []string{ManifestAsset, PublicationAsset, ApprovalAsset} {
		t.Run("missing "+name, func(t *testing.T) {
			got, err := ReadAssets(copyReal(t, name))
			require.ErrorIs(t, err, ErrRefused)
			require.ErrorContains(t, err, name)
			require.Zero(t, got)
		})
	}
	// An asset that is there but cannot be read (here a directory where the file should be) is
	// the local copy's failure, not the release's: never ErrRefused.
	t.Run("unreadable "+ManifestAsset, func(t *testing.T) {
		dir := copyReal(t, ManifestAsset)
		require.NoError(t, os.Mkdir(filepath.Join(dir, ManifestAsset), 0o700))
		got, err := ReadAssets(dir)
		require.ErrorIs(t, err, ErrAssetUnreadable)
		require.NotErrorIs(t, err, ErrRefused)
		require.ErrorContains(t, err, ManifestAsset)
		require.Zero(t, got)
	})
	t.Run("oversized bundle", func(t *testing.T) {
		dir := copyReal(t, "")
		require.NoError(t, os.WriteFile(filepath.Join(dir, ApprovalAsset), []byte(strings.Repeat(" ", MaxBundleBytes+1)), 0o600))
		got, err := ReadAssets(dir)
		require.ErrorIs(t, err, ErrRefused)
		require.Zero(t, got)
	})
	t.Run("not a bundle", func(t *testing.T) {
		dir := copyReal(t, "")
		require.NoError(t, os.WriteFile(filepath.Join(dir, PublicationAsset), []byte(`{}`), 0o600))
		got, err := ReadAssets(dir)
		require.ErrorIs(t, err, ErrRefused)
		require.Zero(t, got)
	})
	t.Run("oversized manifest", func(t *testing.T) {
		dir := copyReal(t, "")
		require.NoError(t, os.WriteFile(filepath.Join(dir, ManifestAsset), []byte(strings.Repeat(" ", maxManifestRead+1)), 0o600))
		got, err := ReadAssets(dir)
		require.ErrorIs(t, err, ErrRefused)
		require.Zero(t, got)
	})
}
