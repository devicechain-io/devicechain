// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
)

func judgeEvidenceBundle(bundle io.Reader, trust bulkevidence.Trust, expected bulkevidence.Expected, targets int64) (bulkevidence.Result, error) {
	result, err := bulkevidence.Verify(bundle, trust, expected)
	if err != nil {
		return bulkevidence.Result{}, err
	}
	if result.Manifest.Counts.Targets != targets {
		return bulkevidence.Result{}, fmt.Errorf("signed evidence has %d targets, want %d", result.Manifest.Counts.Targets, targets)
	}
	return result, nil
}

func judgeEvidenceInterrupted(exitCode int, before, after []byte) error {
	if exitCode == 0 {
		return fmt.Errorf("the interrupted export exited successfully")
	}
	if !bytes.Equal(before, after) {
		return fmt.Errorf("the interrupted export replaced the destination")
	}
	return nil
}

// evidencePurgedBody is the whole body of device-management's purge refusal, as
// http.Error writes it: the code and one LF, nothing before or after.
const evidencePurgedBody = "EVIDENCE_PURGED\n"

// evidencePurgedReadLimit bounds the probe's read of the refusal. It is well
// past the expected body, so a body that exceeds it is a different answer, not a
// truncated right one.
const evidencePurgedReadLimit = 4 << 10

func judgeEvidencePurged(status int, body string) error {
	if status != http.StatusGone || body != evidencePurgedBody {
		return fmt.Errorf("wanted HTTP 410 EVIDENCE_PURGED, got HTTP %d with %q", status, body)
	}
	return nil
}

func bcEvidenceBundle(argv []string, stdout io.Writer) error {
	fs := flagSetFor("bulkchange evidence-bundle")
	var bundlePath, trustPath string
	var expected bulkevidence.Expected
	var targets int64
	fs.StringVar(&bundlePath, "file", "", "evidence file")
	fs.StringVar(&trustPath, "trust", "", "operator trust document")
	fs.StringVar(&expected.IssuerID, "issuer", "", "expected issuer")
	fs.StringVar(&expected.TenantID, "tenant", "", "expected tenant")
	fs.StringVar(&expected.ChangeToken, "change", "", "expected change")
	fs.Int64Var(&targets, "targets", bulkevidence.MaxTargets, "expected signed target count")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	if expected.IssuerID == "" || expected.TenantID == "" || expected.ChangeToken == "" || targets < 1 {
		return failWith(exitSetup, "--issuer, --tenant, --change and a positive --targets are required")
	}
	trustFile, err := os.Open(trustPath)
	if err != nil {
		return err
	}
	defer trustFile.Close()
	trust, err := bulkevidence.ParseTrust(trustFile)
	if err != nil {
		return err
	}
	bundle, err := os.Open(bundlePath)
	if err != nil {
		return err
	}
	defer bundle.Close()
	result, err := judgeEvidenceBundle(bundle, trust, expected, targets)
	if err != nil {
		return failWith(exitMismatch, "%w", err)
	}
	return json.NewEncoder(stdout).Encode(result)
}

func bcEvidenceInterrupted(argv []string) error {
	fs := flagSetFor("bulkchange evidence-interrupted")
	beforePath := fs.String("before", "", "reference file")
	afterPath := fs.String("after", "", "destination after the interrupted export")
	exitCode := fs.Int("exit", 0, "dcctl exit code")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	before, err := os.ReadFile(*beforePath)
	if err != nil {
		return err
	}
	after, err := os.ReadFile(*afterPath)
	if err != nil {
		return err
	}
	if err := judgeEvidenceInterrupted(*exitCode, before, after); err != nil {
		return failWith(exitMismatch, "%w", err)
	}
	return nil
}

// Probe the authenticated download directly. The CLI can stop at metadata, which
// would leave the post-admission purge check unexercised.
func bcEvidencePurged(ctx context.Context, argv []string, stdout io.Writer) error {
	fs := flagSetFor("bulkchange evidence-purged")
	var c connection
	var receipt, endpoint, token string
	c.bind(fs)
	bindSession(fs, &receipt, &endpoint)
	fs.StringVar(&token, "token", "", "bulk-change token")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	s, err := openSession(c, receipt, endpoint)
	if err != nil {
		return err
	}
	download := strings.TrimSuffix(endpoint, "/graphql") + "/bulk-change-evidence?" + url.Values{"token": {token}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, download, nil)
	if err != nil {
		return err
	}
	client := s.session.HTTPClient(endpoint)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	// Read the whole body, bounded: a prefix that looks right says nothing about
	// what follows it.
	body, err := io.ReadAll(io.LimitReader(response.Body, evidencePurgedReadLimit+1))
	if err != nil {
		return err
	}
	if len(body) > evidencePurgedReadLimit {
		return failWith(exitMismatch, "wanted HTTP 410 EVIDENCE_PURGED, got HTTP %d with a body over %d bytes", response.StatusCode, evidencePurgedReadLimit)
	}
	if err := judgeEvidencePurged(response.StatusCode, string(body)); err != nil {
		return failWith(exitMismatch, "%w", err)
	}
	_, err = fmt.Fprintf(stdout, "HTTP %d %s\n", response.StatusCode, strings.TrimSpace(string(body)))
	return err
}

// evidenceSignatureFlip returns a copy of bundle with one bit of its last
// signature changed. The bit is flipped in the decoded signature, which is then
// encoded again: flipping a bit of the base64url text can leave the alphabet
// ("A" becomes "@"), and a signature that does not decode is refused as
// malformed before it is ever verified. Framing is untouched, so only the
// signature check can refuse the result.
func evidenceSignatureFlip(bundle []byte) ([]byte, error) {
	const field = `"signature":"`
	at := bytes.LastIndex(bundle, []byte(field))
	if at < 0 {
		return nil, fmt.Errorf("evidence has no signature to tamper with")
	}
	start := at + len(field)
	end := bytes.IndexByte(bundle[start:], '"')
	if end < 0 {
		return nil, fmt.Errorf("evidence has no signature to tamper with")
	}
	end += start
	encoded := string(bundle[start:end])
	signature, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(signature) != ed25519.SignatureSize || base64.RawURLEncoding.EncodeToString(signature) != encoded {
		return nil, fmt.Errorf("evidence signature is not an unpadded base64url Ed25519 signature")
	}
	signature[0] ^= 1
	tampered := make([]byte, 0, len(bundle))
	tampered = append(tampered, bundle[:start]...)
	tampered = append(tampered, base64.RawURLEncoding.EncodeToString(signature)...)
	return append(tampered, bundle[end:]...), nil
}

// judgeEvidenceControls runs the bundle judge against the real bundle and
// against copies it must refuse, each for its own reason. A control that is
// accepted, or refused for another reason, means the judge proves nothing.
func judgeEvidenceControls(bundle []byte, trust bulkevidence.Trust, expected bulkevidence.Expected, targets int64) ([]string, error) {
	if _, err := judgeEvidenceBundle(bytes.NewReader(bundle), trust, expected, targets); err != nil {
		return nil, fmt.Errorf("the untampered evidence was refused: %w", err)
	}
	if len(bundle) <= 16 {
		return nil, fmt.Errorf("evidence is too short to truncate")
	}
	flipped, err := evidenceSignatureFlip(bundle)
	if err != nil {
		return nil, err
	}
	if err := bulkevidence.CheckFraming(bytes.NewReader(flipped), expected.TenantID, expected.ChangeToken); err != nil {
		return nil, fmt.Errorf("the signature control broke framing: %w", err)
	}
	wrongTenant, wrongIssuer := expected, expected
	wrongTenant.TenantID += "-control"
	wrongIssuer.IssuerID += "-control"
	var passed []string
	for _, c := range []struct {
		name    string
		bundle  []byte
		pin     bulkevidence.Expected
		targets int64
		want    error
	}{
		{"truncated framing", bundle[:len(bundle)-16], expected, targets, bulkevidence.ErrFraming},
		{"bad signature", flipped, expected, targets, bulkevidence.ErrSignature},
		{"wrong tenant", bundle, wrongTenant, targets, bulkevidence.ErrTenant},
		{"wrong issuer", bundle, wrongIssuer, targets, bulkevidence.ErrIssuer},
		{"too few targets", bundle, expected, targets + 1, nil},
	} {
		_, err := judgeEvidenceBundle(bytes.NewReader(c.bundle), trust, c.pin, c.targets)
		switch {
		case err == nil:
			return passed, fmt.Errorf("control %q was accepted", c.name)
		case c.want != nil && !errors.Is(err, c.want):
			return passed, fmt.Errorf("control %q was refused for another reason: %w", c.name, err)
		}
		passed = append(passed, c.name)
	}
	return passed, nil
}

func bcEvidenceControls(argv []string, stdout io.Writer) error {
	fs := flagSetFor("bulkchange evidence-controls")
	var bundlePath, trustPath string
	var expected bulkevidence.Expected
	var targets int64
	fs.StringVar(&bundlePath, "file", "", "verified evidence file")
	fs.StringVar(&trustPath, "trust", "", "operator trust document")
	fs.StringVar(&expected.IssuerID, "issuer", "", "expected issuer")
	fs.StringVar(&expected.TenantID, "tenant", "", "expected tenant")
	fs.StringVar(&expected.ChangeToken, "change", "", "expected change")
	fs.Int64Var(&targets, "targets", bulkevidence.MaxTargets, "expected signed target count")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	if expected.IssuerID == "" || expected.TenantID == "" || expected.ChangeToken == "" || targets < 1 {
		return failWith(exitSetup, "--issuer, --tenant, --change and a positive --targets are required")
	}
	trustFile, err := os.Open(trustPath)
	if err != nil {
		return err
	}
	defer trustFile.Close()
	trust, err := bulkevidence.ParseTrust(trustFile)
	if err != nil {
		return err
	}
	bundle, err := os.ReadFile(bundlePath)
	if err != nil {
		return err
	}
	passed, err := judgeEvidenceControls(bundle, trust, expected, targets)
	for _, name := range passed {
		if _, werr := fmt.Fprintf(stdout, "control refused: %s\n", name); werr != nil {
			return werr
		}
	}
	if err != nil {
		return failWith(exitMismatch, "%w", err)
	}
	return nil
}
