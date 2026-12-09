// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

// Repository is the repository whose release workflows sign the replay manifests dcctl
// accepts. It is compiled in, like the trust root: a fork that publishes its own manifests
// builds its own dcctl.
const Repository = "devicechain-io/devicechain"

// THE TRUST ROOT dcctl verifies a replay manifest against is COMPILED IN: Sigstore's
// public-good trusted root (Fulcio certificate authorities, Rekor transparency logs, the
// timestamp authority), as fetched through Sigstore's TUF repository when this file was last
// refreshed. It is the one anchor, deliberately:
//
//   - Air-gapped installs work. Verification is offline (no TUF fetch, no Rekor call), so a
//     cluster with no route to the internet can verify the release assets an operator carried
//     in.
//   - It fails closed. An operator cannot substitute a root: a root the operator supplies
//     would let whoever runs a Fulcio of their own approve a manifest, which is exactly the
//     self-approval the two-signature design exists to prevent. A TUF fetch is not offline,
//     and its result would be one more input to trust at activation time.
//   - Its one failure mode is safe. When Sigstore adds a key after this dcctl was built and a
//     release is signed under it, the manifest does not verify and activation is unavailable
//     until a dcctl carrying the newer root is used. Signatures made under keys this root
//     names (it keeps expired keys with their validity windows) verify for as long as the
//     root is compiled in.
//
// To refresh it, run `replaymanifest trusted-root --out sigstore_trusted_root.json` (a TUF
// fetch, the way cosign does) in this directory and commit the result; the real-bundle test
// proves the file is a genuine Sigstore root.
//
//go:embed sigstore_trusted_root.json
var compiledTrustedRoot []byte

// CompiledTrustedRoot is the trust root dcctl verifies replay manifests against.
func CompiledTrustedRoot() (root.TrustedMaterial, error) {
	trusted, err := root.NewTrustedRootFromJSON(compiledTrustedRoot)
	if err != nil {
		return nil, fmt.Errorf("the compiled Sigstore trusted root does not parse: %w", err)
	}
	return trusted, nil
}

// maxManifestRead bounds the manifest file before ParseReplayManifest bounds it again.
const maxManifestRead = rolloutfence.MaxReplayManifestBytes

// Assets are a release's three replay manifest assets, as the release publishes them. Where
// they came from does not matter (a download, a copy carried into an air-gapped site): only
// the signatures make them trustworthy.
type Assets struct {
	Manifest    []byte
	Publication verify.SignedEntity
	Approval    verify.SignedEntity
}

// ReadAssets reads ManifestAsset, PublicationAsset and ApprovalAsset from dir, each bounded
// before it is parsed. A missing asset is refused by name.
func ReadAssets(dir string) (Assets, error) {
	manifest, err := readBounded(dir, ManifestAsset, maxManifestRead)
	if err != nil {
		return Assets{}, err
	}
	var bundles [2]verify.SignedEntity
	for i, name := range []string{PublicationAsset, ApprovalAsset} {
		raw, err := readBounded(dir, name, MaxBundleBytes)
		if err != nil {
			return Assets{}, err
		}
		b, err := ParseBundle(raw)
		if err != nil {
			return Assets{}, fmt.Errorf("%s: %w", name, err)
		}
		bundles[i] = b
	}
	return Assets{Manifest: manifest, Publication: bundles[0], Approval: bundles[1]}, nil
}

// ErrAssetUnreadable wraps a failure to read an asset that is there (permissions, I/O). It is
// not ErrRefused: it says nothing about the release's manifest, only about the local copy.
var ErrAssetUnreadable = errors.New("replay manifest asset unreadable")

func readBounded(dir, name string, limit int) ([]byte, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, refused("%s is missing from %s", name, dir)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrAssetUnreadable, name, err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrAssetUnreadable, name, err)
	}
	if len(raw) > limit {
		return nil, refused("%s is larger than %d bytes", name, limit)
	}
	return raw, nil
}

// VerifyRelease verifies assets as the manifest of release, under the release policy of
// Repository (ReleasePolicy): the release workflow's publication and the approval workflow's
// attestation, both at refs/tags/<release>. There is no other policy on this path, so a
// dry-run's pull-request identities, another release's signatures and a fork's are all
// refused.
func VerifyRelease(trusted root.TrustedMaterial, release string, a Assets) (Verified, error) {
	policy, err := ReleasePolicy(Repository, release)
	if err != nil {
		return Verified{}, err
	}
	v, err := NewVerifier(trusted, policy)
	if err != nil {
		return Verified{}, err
	}
	return v.Verify(a.Manifest, a.Publication, a.Approval)
}
