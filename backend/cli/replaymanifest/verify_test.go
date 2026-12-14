// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package replaymanifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/sigstore/sigstore-go/pkg/testing/ca"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"github.com/stretchr/testify/require"
)

const (
	testRepo    = "devicechain-io/devicechain"
	testRelease = "v1.15.0"
	testCommit  = "0123456789abcdef0123456789abcdef01234567"
)

func imageDigest(seed string, n int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s-%d", seed, n)))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func manifestFor(release string, level int64) rolloutfence.ReplayManifest {
	m := rolloutfence.ReplayManifest{
		Kind: rolloutfence.ReplayManifestKind, Version: rolloutfence.ReplayManifestVersion, Release: release, Commit: testCommit,
	}
	for i, area := range rolloutfence.ReplayManifestAreas() {
		m.Areas = append(m.Areas, rolloutfence.ReplayManifestArea{
			Area: area, Level: level, RequiredLevel: 1, Index: imageDigest(release, 2*i),
			Platforms: []rolloutfence.ReplayManifestPlatform{{Platform: "linux/amd64", Digest: imageDigest(release, 2*i+1)}},
		})
	}
	return m
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

func hexOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// statement is the approval as the approval job attests it: an in-toto statement whose one
// subject is the manifest and whose predicate repeats the manifest hash, release and commit.
func statement(manifest []byte, release, commit string) map[string]any {
	return map[string]any{
		"_type":         "https://in-toto.io/Statement/v1",
		"subject":       []any{map[string]any{"name": "replay-manifest.json", "digest": map[string]any{"sha256": hexOf(manifest)}}},
		"predicateType": ApprovalPredicateType,
		"predicate":     map[string]any{"release": release, "commit": commit, "manifest": "sha256:" + hexOf(manifest)},
	}
}

type fixture struct {
	sigstore    *ca.VirtualSigstore
	policy      Policy
	manifest    []byte
	publication verify.SignedEntity
	approval    verify.SignedEntity
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	vs, err := ca.NewVirtualSigstore()
	require.NoError(t, err)
	policy, err := ReleasePolicy(testRepo, testRelease)
	require.NoError(t, err)
	f := &fixture{sigstore: vs, policy: policy, manifest: encode(t, manifestFor(testRelease, 3))}
	f.publication = f.sign(t, policy.Publisher, f.manifest)
	f.approval = f.attest(t, policy.Approver, encode(t, statement(f.manifest, testRelease, testCommit)))
	return f
}

func (f *fixture) sign(t *testing.T, id Identity, artifact []byte) verify.SignedEntity {
	t.Helper()
	e, err := f.sigstore.Sign(id.SubjectAlternativeName, id.Issuer, artifact)
	require.NoError(t, err)
	return e
}

func (f *fixture) attest(t *testing.T, id Identity, body []byte) verify.SignedEntity {
	t.Helper()
	e, err := f.sigstore.Attest(id.SubjectAlternativeName, id.Issuer, body)
	require.NoError(t, err)
	return e
}

func (f *fixture) verify(t *testing.T) (Verified, error) {
	t.Helper()
	v, err := NewVerifier(f.sigstore, f.policy)
	require.NoError(t, err)
	return v.Verify(f.manifest, f.publication, f.approval)
}

func TestReleasePolicyIsTheReleaseWorkflowAndTheApprovalWorkflowAtTheTag(t *testing.T) {
	p, err := ReleasePolicy(testRepo, testRelease)
	require.NoError(t, err)
	require.Equal(t, Policy{
		Release: testRelease,
		Publisher: Identity{
			Issuer:                 "https://token.actions.githubusercontent.com",
			SubjectAlternativeName: "https://github.com/devicechain-io/devicechain/.github/workflows/release.yml@refs/tags/v1.15.0",
		},
		Approver: Identity{
			Issuer:                 "https://token.actions.githubusercontent.com",
			SubjectAlternativeName: "https://github.com/devicechain-io/devicechain/.github/workflows/replay-manifest-approval.yml@refs/tags/v1.15.0",
		},
	}, p)

	for _, bad := range []struct{ repo, release string }{
		{"", testRelease}, {"devicechain-io", testRelease}, {"a/b/c", testRelease}, {"devicechain-io/devicechain@x", testRelease},
		{testRepo, ""}, {testRepo, "1.15.0"}, {testRepo, "v1.15"}, {testRepo, "v1.15.0@refs/heads/main"},
	} {
		_, err := ReleasePolicy(bad.repo, bad.release)
		require.ErrorIs(t, err, ErrRefused, "%q %q", bad.repo, bad.release)
	}
}

func TestNewVerifierRefusesAPolicyThatCannotRequireTwoSignatures(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	require.NoError(t, err)
	good, err := ReleasePolicy(testRepo, testRelease)
	require.NoError(t, err)

	_, err = NewVerifier(nil, good)
	require.ErrorContains(t, err, "trusted root")

	cases := map[string]struct {
		edit func(*Policy)
		want string
	}{
		"bad release":          {func(p *Policy) { p.Release = "latest" }, "release"},
		"no publisher SAN":     {func(p *Policy) { p.Publisher.SubjectAlternativeName = "" }, "each with an issuer"},
		"no publisher issuer":  {func(p *Policy) { p.Publisher.Issuer = "" }, "each with an issuer"},
		"no approver SAN":      {func(p *Policy) { p.Approver.SubjectAlternativeName = "" }, "each with an issuer"},
		"no approver issuer":   {func(p *Policy) { p.Approver.Issuer = "" }, "each with an issuer"},
		"one identity for two": {func(p *Policy) { p.Approver = p.Publisher }, "different identities"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := good
			c.edit(&p)
			_, err := NewVerifier(vs, p)
			require.ErrorIs(t, err, ErrRefused)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func TestVerifyAcceptsAManifestPublishedAndApprovedForThisRelease(t *testing.T) {
	f := newFixture(t)
	got, err := f.verify(t)
	require.NoError(t, err)
	want := manifestFor(testRelease, 3)
	require.Equal(t, want, got.Manifest)
	require.Equal(t, "sha256:"+hexOf(f.manifest), got.SHA256)
	require.Equal(t, want.Approved(), got.Manifest.Approved())
}

// Every refusal is its own case: removing any one check turns exactly its case red. Each
// asserts the zero Verified, so no partial result can leak out beside the error.
func TestVerifyRefusesEveryManifestThatIsNotBothPublishedAndApproved(t *testing.T) {
	otherPolicy, err := ReleasePolicy(testRepo, "v1.14.0")
	require.NoError(t, err)
	foreignRepo, err := ReleasePolicy("someone-else/devicechain", testRelease)
	require.NoError(t, err)

	cases := []struct {
		name string
		edit func(*testing.T, *fixture)
		want string
	}{
		{"tampered manifest", func(t *testing.T, f *fixture) {
			// Still a valid manifest, with the same release; only the signed bytes differ.
			f.manifest = encode(t, manifestFor(testRelease, 4))
		}, "publication"},
		{"wrong release in the manifest", func(t *testing.T, f *fixture) {
			f.manifest = encode(t, manifestFor("v1.14.0", 3))
			f.publication = f.sign(t, f.policy.Publisher, f.manifest)
			f.approval = f.attest(t, f.policy.Approver, encode(t, statement(f.manifest, "v1.14.0", testCommit)))
		}, "release"},
		{"another release's genuine signatures", func(t *testing.T, f *fixture) {
			f.publication = f.sign(t, otherPolicy.Publisher, f.manifest)
			f.approval = f.attest(t, otherPolicy.Approver, encode(t, statement(f.manifest, testRelease, testCommit)))
		}, "publication"},
		{"missing level", func(t *testing.T, f *fixture) {
			f.manifest = encode(t, manifestFor(testRelease, 0))
			f.publication = f.sign(t, f.policy.Publisher, f.manifest)
			f.approval = f.attest(t, f.policy.Approver, encode(t, statement(f.manifest, testRelease, testCommit)))
		}, "level"},
		{"missing area", func(t *testing.T, f *fixture) {
			m := manifestFor(testRelease, 3)
			m.Areas = m.Areas[1:]
			f.manifest = encode(t, m)
			f.publication = f.sign(t, f.policy.Publisher, f.manifest)
			f.approval = f.attest(t, f.policy.Approver, encode(t, statement(f.manifest, testRelease, testCommit)))
		}, "missing area"},
		{"publication signature missing", func(_ *testing.T, f *fixture) { f.publication = nil }, "publication"},
		{"approval signature missing", func(_ *testing.T, f *fixture) { f.approval = nil }, "approval"},
		{"publication by the approver", func(t *testing.T, f *fixture) {
			f.publication = f.sign(t, f.policy.Approver, f.manifest)
		}, "publication"},
		{"approval by the publisher", func(t *testing.T, f *fixture) {
			f.approval = f.attest(t, f.policy.Publisher, encode(t, statement(f.manifest, testRelease, testCommit)))
		}, "approval"},
		{"publication from another repository", func(t *testing.T, f *fixture) {
			f.publication = f.sign(t, foreignRepo.Publisher, f.manifest)
		}, "publication"},
		{"publication under another issuer", func(t *testing.T, f *fixture) {
			id := f.policy.Publisher
			id.Issuer = "https://accounts.example.com"
			f.publication = f.sign(t, id, f.manifest)
		}, "publication"},
		{"publication from an untrusted authority", func(t *testing.T, f *fixture) {
			other, err := ca.NewVirtualSigstore()
			require.NoError(t, err)
			e, err := other.Sign(f.policy.Publisher.SubjectAlternativeName, f.policy.Publisher.Issuer, f.manifest)
			require.NoError(t, err)
			f.publication = e
		}, "publication"},
		{"approval from an untrusted authority", func(t *testing.T, f *fixture) {
			other, err := ca.NewVirtualSigstore()
			require.NoError(t, err)
			e, err := other.Attest(f.policy.Approver.SubjectAlternativeName, f.policy.Approver.Issuer,
				encode(t, statement(f.manifest, testRelease, testCommit)))
			require.NoError(t, err)
			f.approval = e
		}, "approval"},
		{"approval for another hash", func(t *testing.T, f *fixture) {
			other := encode(t, manifestFor(testRelease, 4))
			f.approval = f.attest(t, f.policy.Approver, encode(t, statement(other, testRelease, testCommit)))
		}, "approval"},
		{"approval predicate names another hash", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["predicate"].(map[string]any)["manifest"] = "sha256:" + hexOf([]byte("another manifest"))
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "manifest"},
		{"approval predicate names another release", func(t *testing.T, f *fixture) {
			f.approval = f.attest(t, f.policy.Approver, encode(t, statement(f.manifest, "v1.14.0", testCommit)))
		}, "release"},
		{"approval predicate names another commit", func(t *testing.T, f *fixture) {
			f.approval = f.attest(t, f.policy.Approver, encode(t, statement(f.manifest, testRelease, strings.Repeat("f", 40))))
		}, "commit"},
		{"approval of another predicate type", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["predicateType"] = "https://slsa.dev/provenance/v1"
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "predicate type"},
		{"approval of an unknown statement type", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["_type"] = "https://in-toto.io/Statement/v9"
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "statement type"},
		{"approval naming two subjects", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["subject"] = append(s["subject"].([]any),
				map[string]any{"name": "other.json", "digest": map[string]any{"sha256": hexOf([]byte("other"))}})
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "exactly one subject"},
		{"approval subject with a second digest", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["subject"].([]any)[0].(map[string]any)["digest"].(map[string]any)["sha512"] = strings.Repeat("0", 128)
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "digest"},
		{"approval predicate with an unknown field", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["predicate"].(map[string]any)["waiver"] = true
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "unknown field"},
		{"approval predicate with a missing field", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			delete(s["predicate"].(map[string]any), "commit")
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "commit"},
		{"approval with a duplicate key", func(t *testing.T, f *fixture) {
			body := string(encode(t, statement(f.manifest, testRelease, testCommit)))
			body = strings.Replace(body, `"release":"v1.15.0"`, `"release":"v1.14.0","release":"v1.15.0"`, 1)
			f.approval = f.attest(t, f.policy.Approver, []byte(body))
		}, "approval"},
		{"approval with a key repeated in another case", func(t *testing.T, f *fixture) {
			// encoding/json matches "Release" to the release field and keeps the later value,
			// so without the duplicate-key refusal this would read as the right release.
			body := string(encode(t, statement(f.manifest, testRelease, testCommit)))
			body = strings.Replace(body, `"release":"v1.15.0"`, `"Release":"v1.14.0","release":"v1.15.0"`, 1)
			f.approval = f.attest(t, f.policy.Approver, []byte(body))
		}, "duplicate key"},
		{"approval statement over the size bound", func(t *testing.T, f *fixture) {
			s := statement(f.manifest, testRelease, testCommit)
			s["subject"].([]any)[0].(map[string]any)["name"] = strings.Repeat("n", MaxStatementBytes)
			f.approval = f.attest(t, f.policy.Approver, encode(t, s))
		}, "bytes"},
		{"approval given as a plain signature over the manifest", func(t *testing.T, f *fixture) {
			f.approval = f.sign(t, f.policy.Approver, f.manifest)
		}, "attestation"},
		{"publication given as an attestation", func(t *testing.T, f *fixture) {
			f.publication = f.attest(t, f.policy.Publisher, encode(t, statement(f.manifest, testRelease, testCommit)))
		}, "plain signature"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.edit(t, f)
			got, err := f.verify(t)
			require.ErrorIs(t, err, ErrRefused)
			require.ErrorContains(t, err, c.want)
			require.Zero(t, got)
		})
	}
}

func TestParseBundleRefusesWhatIsNotABundle(t *testing.T) {
	_, err := ParseBundle(nil)
	require.ErrorIs(t, err, ErrRefused)
	_, err = ParseBundle([]byte(`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json"}`))
	require.ErrorIs(t, err, ErrRefused)
	_, err = ParseBundle(make([]byte, MaxBundleBytes+1))
	require.ErrorContains(t, err, "bytes")
}

func TestRejectDuplicateKeysAtEveryDepth(t *testing.T) {
	for _, ok := range []string{
		`{}`, `[]`, `{"a":{},"b":[{},{"a":1}],"c":{"a":{"a":1}}}`, `{"a":[1,{"b":2}],"b":{"c":[]}}`,
	} {
		require.NoError(t, rejectDuplicateKeys([]byte(ok)), ok)
	}
	for _, bad := range []string{
		`{"a":1,"a":2}`, `{"a":1,"A":2}`, `{"x":{"a":1,"a":2}}`, `{"x":[{"a":1,"a":2}]}`,
		`{"x":{"y":{}},"x":1}`, `{"x":[1,2],"x":1}`, `{`,
		// encoding/json matches field names by Unicode case folding, in which U+017F (long s)
		// is s and U+212A (Kelvin sign) is k: these name one field twice.
		"{\"subject\":1,\"\u017fubject\":2}", "{\"manifest\":1,\"manife\u017ft\":2}", "{\"k\":1,\"\u212a\":2}",
	} {
		require.Error(t, rejectDuplicateKeys([]byte(bad)), bad)
	}
}

func TestParseStatementRejectsUnicodeDuplicatePredicateKeys(t *testing.T) {
	approval := statement([]byte("m"), testRelease, testCommit)
	predicate := approval["predicate"].(map[string]any)
	_, err := parseStatement(encode(t, approval))
	require.NoError(t, err)

	predicate["manifeſt"] = "sha256:" + hexOf([]byte("other manifest"))
	_, err = parseStatement(encode(t, approval))
	require.ErrorIs(t, err, ErrRefused)
	require.ErrorContains(t, err, `duplicate key "manifeſt"`)
}

// The DSSE layer refuses a statement with trailing data before this parser sees it today; the
// parser does not rely on that.
func TestParseStatementIsExactlyOneObject(t *testing.T) {
	body := encode(t, statement([]byte("m"), testRelease, testCommit))
	_, err := parseStatement(body)
	require.NoError(t, err)
	_, err = parseStatement(append(body, []byte(" {}")...))
	require.ErrorContains(t, err, "exactly one JSON object")
}
