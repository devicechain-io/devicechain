// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package replaymanifest verifies a release's replay protocol manifest before dcctl may act on
// it: the manifest the release pipeline PUBLISHED, and the release maintainer's separate
// APPROVAL of that manifest's exact SHA-256. Both signatures are required, each by its own
// identity, and nothing here can waive either: replay activation has no equivalent of the
// release's RELEASE_SIGNING=warn hatch. Without both, activation is unavailable, which is the
// safe state.
//
// dcctl's replay preflight (`dcctl replay preflight`) consumes it through VerifyRelease, against
// the trust root compiled into dcctl (CompiledTrustedRoot). Failed-event replay stays locked
// off whatever it says. The release pipeline already runs it (through
// cmd/replaymanifest), on the manifest release.yml publishes and the approval
// replay-manifest-approval.yml attests, so every release proves its real bundles verify.
//
// THE IDENTITY MODEL is the one hack/verify-release-signatures.sh checks release images
// against: a Sigstore keyless signature whose Fulcio certificate names a GitHub Actions
// workflow of this repository AT THE RELEASE TAG (certificate identity) and GitHub's OIDC
// issuer. The publication is release.yml's identity, the same one that signs the images. The
// approval is a second workflow's identity, replay-manifest-approval.yml, dispatched on the tag
// and gated by a protected environment whose reviewer is the release maintainer. Identities are
// matched EXACTLY, never by regexp, and both name the tag, so another release's genuine
// signatures do not verify.
//
// THE TRUST ROOT is an explicit input (a Sigstore trusted_root.json, or any TrustedMaterial);
// dcctl always passes CompiledTrustedRoot (release.go explains why it is compiled in).
// Verification is offline: nothing here fetches TUF metadata or calls Rekor. Each signature
// must carry a transparency log entry and an observer timestamp, which together prove the
// short-lived certificate was valid when it signed. Certificate transparency (SCT) is not
// additionally demanded.
//
// WHAT IS SIGNED:
//   - publication: a plain message signature over the manifest's bytes (cosign sign-blob
//     --bundle). An attestation is refused here, so the two signatures cannot stand in for
//     each other.
//   - approval: a DSSE in-toto statement (cosign attest-blob --bundle) whose ONE subject is
//     the manifest's SHA-256, with predicate type ApprovalPredicateType and predicate
//     {"release","commit","manifest"} repeating the release tag, the commit and the manifest
//     digest. A plain signature is refused here.
package replaymanifest

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

const (
	// GitHubActionsIssuer is the OIDC issuer of GitHub Actions workflow identities.
	GitHubActionsIssuer = "https://token.actions.githubusercontent.com"
	// PublisherWorkflow publishes and signs the manifest; it also signs the release images.
	PublisherWorkflow = "release.yml"
	// ApprovalWorkflow attests the release maintainer's approval of the manifest's hash.
	ApprovalWorkflow = "replay-manifest-approval.yml"
	// ApprovalPredicateType is the in-toto predicate type of an approval.
	ApprovalPredicateType = "https://devicechain.io/attestations/replay-manifest-approval/v1"
	// MaxBundleBytes bounds a signature bundle before any parsing.
	MaxBundleBytes = 1 << 20
	// MaxStatementBytes bounds the approval statement before it is parsed.
	MaxStatementBytes = 64 << 10
)

// The in-toto statement types an approval may carry. Both have the same shape.
var statementTypes = []string{"https://in-toto.io/Statement/v1", "https://in-toto.io/Statement/v0.1"}

// ErrRefused is wrapped by every refusal in this package.
var ErrRefused = errors.New("replay manifest refused")

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// Identity is a keyless signer: the certificate's subject alternative name and OIDC issuer,
// both matched exactly.
type Identity struct {
	Issuer                 string
	SubjectAlternativeName string
}

func (i Identity) valid() bool { return i.Issuer != "" && i.SubjectAlternativeName != "" }

// Policy is what a manifest must satisfy: the release it is for, and the two identities that
// must have signed it.
type Policy struct {
	Release   string
	Publisher Identity
	Approver  Identity
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

// ReleasePolicy derives the policy for a release tag of a repository (owner/name): the
// release workflow and the approval workflow, each at refs/tags/<release>.
func ReleasePolicy(repo, release string) (Policy, error) {
	if !repoPattern.MatchString(repo) {
		return Policy{}, refused("repository %q is not owner/name", repo)
	}
	if !rolloutfence.ReleaseTagValid(release) {
		return Policy{}, refused("release %q is not a release tag", release)
	}
	workflow := func(file string) Identity {
		return Identity{
			Issuer:                 GitHubActionsIssuer,
			SubjectAlternativeName: fmt.Sprintf("https://github.com/%s/.github/workflows/%s@refs/tags/%s", repo, file, release),
		}
	}
	return Policy{Release: release, Publisher: workflow(PublisherWorkflow), Approver: workflow(ApprovalWorkflow)}, nil
}

// Verified is a manifest that passed every check, with the hash the approval named.
type Verified struct {
	Manifest rolloutfence.ReplayManifest
	SHA256   string
}

// Verifier checks manifests against one policy and one trust root.
type Verifier struct {
	policy              Policy
	publisher, approver verify.CertificateIdentity
	signatures          *verify.Verifier
}

// NewVerifier refuses a policy that could not require two distinct signatures.
func NewVerifier(trusted root.TrustedMaterial, policy Policy) (*Verifier, error) {
	if isNil(trusted) {
		return nil, refused("a trusted root is required")
	}
	if !rolloutfence.ReleaseTagValid(policy.Release) {
		return nil, refused("policy release %q is not a release tag", policy.Release)
	}
	if !policy.Publisher.valid() || !policy.Approver.valid() {
		return nil, refused("the policy needs a publisher and an approver identity, each with an issuer")
	}
	if policy.Publisher == policy.Approver {
		// One identity for both would let one signer satisfy both signatures.
		return nil, refused("the publisher and the approver must be different identities")
	}
	publisher, err := verify.NewShortCertificateIdentity(policy.Publisher.Issuer, "", policy.Publisher.SubjectAlternativeName, "")
	if err != nil {
		return nil, refused("publisher identity: %v", err)
	}
	approver, err := verify.NewShortCertificateIdentity(policy.Approver.Issuer, "", policy.Approver.SubjectAlternativeName, "")
	if err != nil {
		return nil, refused("approver identity: %v", err)
	}
	signatures, err := verify.NewVerifier(trusted, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return nil, refused("signature verifier: %v", err)
	}
	return &Verifier{policy: policy, publisher: publisher, approver: approver, signatures: signatures}, nil
}

// ParseBundle reads a Sigstore bundle (cosign --bundle output).
func ParseBundle(raw []byte) (*bundle.Bundle, error) {
	if len(raw) > MaxBundleBytes {
		return nil, refused("the bundle is %d bytes; at most %d are accepted", len(raw), MaxBundleBytes)
	}
	var b bundle.Bundle
	if err := b.UnmarshalJSON(raw); err != nil {
		return nil, refused("not a Sigstore bundle: %v", err)
	}
	return &b, nil
}

// Verify checks the manifest's bytes, its publication signature and its approval, and returns
// the parsed manifest only when every check passes. Any refusal returns the zero Verified.
func (v *Verifier) Verify(manifest []byte, publication, approval verify.SignedEntity) (Verified, error) {
	if isNil(publication) {
		return Verified{}, refused("the publication signature is missing")
	}
	if isNil(approval) {
		return Verified{}, refused("the approval signature is missing")
	}
	p, err := v.VerifyPublication(manifest, publication)
	if err != nil {
		return Verified{}, err
	}
	if err := v.verifyApproval(p.Manifest, p.SHA256, approval); err != nil {
		return Verified{}, err
	}
	return Verified(p), nil
}

// Published is a manifest whose bytes and publication signature passed, and nothing more: it
// has NOT been approved, and nothing may act on it as if it had.
type Published struct {
	Manifest rolloutfence.ReplayManifest
	SHA256   string
}

// VerifyPublication checks the manifest's bytes and the release workflow's signature over
// them, without the approval. It is what the approval workflow checks before the release
// maintainer attests, and what the release workflow checks right after signing; it is never
// an activation input (Verify is).
func (v *Verifier) VerifyPublication(manifest []byte, publication verify.SignedEntity) (Published, error) {
	if isNil(publication) {
		return Published{}, refused("the publication signature is missing")
	}
	m, err := rolloutfence.ParseReplayManifest(manifest)
	if err != nil {
		return Published{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if m.Release != v.policy.Release {
		return Published{}, refused("the manifest is for release %s, not %s", m.Release, v.policy.Release)
	}
	if err := v.verifyPublication(manifest, publication); err != nil {
		return Published{}, err
	}
	return Published{Manifest: m, SHA256: rolloutfence.ReplayManifestSHA256(manifest)}, nil
}

func (v *Verifier) verifyPublication(manifest []byte, publication verify.SignedEntity) error {
	content, err := publication.SignatureContent()
	if err != nil {
		return refused("publication: %v", err)
	}
	if content.MessageSignatureContent() == nil || content.EnvelopeContent() != nil {
		return refused("publication: must be a plain signature over the manifest, not an attestation")
	}
	if _, err := v.signatures.Verify(publication, verify.NewPolicy(
		verify.WithArtifact(bytes.NewReader(manifest)), verify.WithCertificateIdentity(v.publisher),
	)); err != nil {
		return refused("publication: %v", err)
	}
	return nil
}

type approvalStatement struct {
	Type          string            `json:"_type"`
	Subject       []approvalSubject `json:"subject"`
	PredicateType string            `json:"predicateType"`
	Predicate     approvalPredicate `json:"predicate"`
}

type approvalSubject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

type approvalPredicate struct {
	Release  string `json:"release"`
	Commit   string `json:"commit"`
	Manifest string `json:"manifest"`
}

func (v *Verifier) verifyApproval(m rolloutfence.ReplayManifest, digest string, approval verify.SignedEntity) error {
	content, err := approval.SignatureContent()
	if err != nil {
		return refused("approval: %v", err)
	}
	envelope := content.EnvelopeContent()
	if envelope == nil || content.MessageSignatureContent() != nil {
		return refused("approval: must be an attestation of the manifest's hash, not a plain signature")
	}
	sum, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
	if err != nil {
		return refused("approval: manifest digest: %v", err)
	}
	if _, err := v.signatures.Verify(approval, verify.NewPolicy(
		verify.WithArtifactDigest("sha256", sum), verify.WithCertificateIdentity(v.approver),
	)); err != nil {
		return refused("approval: %v", err)
	}
	// The signature is good; now read what was signed, strictly. sigstore-go has checked that
	// SOME subject carries the digest; the approval must name the manifest and nothing else.
	raw := envelope.RawEnvelope()
	if raw == nil {
		return refused("approval: no DSSE envelope")
	}
	payload, err := raw.DecodeB64Payload()
	if err != nil {
		return refused("approval: payload: %v", err)
	}
	s, err := parseStatement(payload)
	if err != nil {
		return err
	}
	if !slices.Contains(statementTypes, s.Type) {
		return refused("approval: unknown in-toto statement type %q", s.Type)
	}
	if s.PredicateType != ApprovalPredicateType {
		return refused("approval: predicate type %q is not %q", s.PredicateType, ApprovalPredicateType)
	}
	if len(s.Subject) != 1 {
		return refused("approval: must name exactly one subject, the manifest (it names %d)", len(s.Subject))
	}
	if d := s.Subject[0].Digest; len(d) != 1 || "sha256:"+d["sha256"] != digest {
		return refused("approval: its subject digest must be exactly the manifest's sha256")
	}
	p := s.Predicate
	if p.Manifest != digest {
		return refused("approval: predicate manifest %q is not %s", p.Manifest, digest)
	}
	if p.Release != m.Release {
		return refused("approval: predicate release %q is not %s", p.Release, m.Release)
	}
	if p.Commit != m.Commit {
		return refused("approval: predicate commit %q is not %s", p.Commit, m.Commit)
	}
	return nil
}

func parseStatement(payload []byte) (approvalStatement, error) {
	if len(payload) > MaxStatementBytes {
		return approvalStatement{}, refused("approval: the statement is %d bytes; at most %d are accepted", len(payload), MaxStatementBytes)
	}
	if err := rejectDuplicateKeys(payload); err != nil {
		return approvalStatement{}, refused("approval: %v", err)
	}
	var s approvalStatement
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return approvalStatement{}, refused("approval: statement: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return approvalStatement{}, refused("approval: the statement must be exactly one JSON object")
	}
	return s, nil
}

// rejectDuplicateKeys refuses a JSON document in which any object repeats a key: encoding/json
// would silently keep the last, so the signed bytes would carry two readings. Keys are compared
// case-insensitively too, since encoding/json matches field names that way.
func rejectDuplicateKeys(doc []byte) error {
	dec := json.NewDecoder(bytes.NewReader(doc))
	type frame struct {
		object bool
		keys   map[string]bool
		key    bool // the next string token in this object is a key
	}
	var stack []*frame
	// A value completed: in an object the next token is a key again.
	valueDone := func(stack []*frame) {
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].key = true
		}
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF && len(stack) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("malformed JSON: %v", err)
		}
		var top *frame
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		if top != nil && top.object && top.key {
			if d, ok := tok.(json.Delim); ok && d == '}' {
				stack = stack[:len(stack)-1]
				valueDone(stack)
				continue
			}
			k := foldKey(tok.(string))
			if top.keys[k] {
				return fmt.Errorf("duplicate key %q", tok)
			}
			top.keys[k] = true
			top.key = false
			continue
		}
		switch tok {
		case json.Delim('{'):
			stack = append(stack, &frame{object: true, keys: map[string]bool{}, key: true})
			continue
		case json.Delim('['):
			stack = append(stack, &frame{})
			continue
		case json.Delim(']'):
			stack = stack[:len(stack)-1]
		}
		valueDone(stack)
	}
}

// isNil also catches an interface holding a nil pointer, such as a nil *bundle.Bundle.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func:
		return rv.IsNil()
	}
	return false
}

// foldKey maps a JSON object key to one representative of its Unicode simple case-folding
// class, the matching encoding/json applies to field names: strings.ToLower alone leaves
// U+017F (long s) and U+212A (Kelvin sign) apart from the s and k they fold to.
func foldKey(s string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, s)
}
