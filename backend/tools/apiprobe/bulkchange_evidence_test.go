// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/ledger"
)

func TestEvidenceBundleJudge(t *testing.T) {
	// Use the independently signed wire vector also exercised by dcctl.
	bundle, err := os.ReadFile("../../cli/bulkchange/testdata/evidence-v1.dcevidence")
	if err != nil {
		t.Fatal(err)
	}
	trustDoc, err := os.ReadFile("../../cli/bulkchange/testdata/trust-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	trust, err := bulkevidence.ParseTrust(bytes.NewReader(trustDoc))
	if err != nil {
		t.Fatal(err)
	}
	expected := bulkevidence.Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-1"}
	tampered, err := evidenceSignatureFlip(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := bulkevidence.CheckFraming(bytes.NewReader(tampered), expected.TenantID, expected.ChangeToken); err != nil {
		t.Fatalf("signature control must preserve framing: %v", err)
	}
	if _, err := judgeEvidenceBundle(bytes.NewReader(bundle), trust, expected, 3); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		bundle []byte
		pin    bulkevidence.Expected
		want   error
	}{
		{"truncated", bundle[:len(bundle)-16], expected, bulkevidence.ErrFraming},
		{"bad signature", tampered, expected, bulkevidence.ErrSignature},
		{"wrong tenant", bundle, bulkevidence.Expected{IssuerID: "instance-1", TenantID: "tenant-b", ChangeToken: "change-1"}, bulkevidence.ErrTenant},
		{"wrong issuer", bundle, bulkevidence.Expected{IssuerID: "instance-2", TenantID: "tenant-a", ChangeToken: "change-1"}, bulkevidence.ErrIssuer},
		{"wrong change", bundle, bulkevidence.Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-2"}, bulkevidence.ErrChange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := judgeEvidenceBundle(bytes.NewReader(tc.bundle), trust, tc.pin, 3); !errors.Is(err, tc.want) {
				t.Fatalf("judge error = %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := judgeEvidenceBundle(bytes.NewReader(bundle), trust, expected, 10000); err == nil {
		t.Fatal("signed 3-target evidence cannot qualify a 10,000-target operation")
	}
	if _, err := judgeEvidenceBundle(bytes.NewReader(bundle), trust, expected, 2); err == nil {
		t.Fatal("signed 3-target evidence cannot qualify a 2-target operation")
	}
}

func TestEvidenceInterruptedJudge(t *testing.T) {
	before := []byte("existing file")
	if err := judgeEvidenceInterrupted(1, before, bytes.Clone(before)); err != nil {
		t.Fatal(err)
	}
	if err := judgeEvidenceInterrupted(1, before, []byte("partial file")); err == nil {
		t.Fatal("judge accepted a replaced destination")
	}
	if err := judgeEvidenceInterrupted(0, before, before); err == nil {
		t.Fatal("judge accepted a successful interrupted export")
	}
}

func TestEvidencePurgeJudge(t *testing.T) {
	if err := judgeEvidencePurged(http.StatusGone, "EVIDENCE_PURGED\n"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusOK, bulkevidence.Magic},
		{http.StatusGone, "EVIDENCE_NOT_READY\n"},
		{http.StatusNotFound, "EVIDENCE_PURGED\n"},
		{http.StatusGone, "EVIDENCE_PURGED" + strings.Repeat(" ", 241) + "X"},
		{http.StatusGone, "EVIDENCE_PURGED\nX"},
		{http.StatusGone, "EVIDENCE_PURGED\n\n"},
		{http.StatusGone, " EVIDENCE_PURGED\n"},
		{http.StatusGone, "EVIDENCE_PURGED"},
		{http.StatusGone, ""},
	} {
		if err := judgeEvidencePurged(tc.status, tc.body); err == nil {
			t.Fatalf("judge accepted %d %q as a purge refusal", tc.status, tc.body)
		}
	}
}

func TestEvidenceControls(t *testing.T) {
	bundle, err := os.ReadFile("../../cli/bulkchange/testdata/evidence-v1.dcevidence")
	if err != nil {
		t.Fatal(err)
	}
	trustDoc, err := os.ReadFile("../../cli/bulkchange/testdata/trust-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	trust, err := bulkevidence.ParseTrust(bytes.NewReader(trustDoc))
	if err != nil {
		t.Fatal(err)
	}
	expected := bulkevidence.Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-1"}
	passed, err := judgeEvidenceControls(bundle, trust, expected, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(passed) != 5 {
		t.Fatalf("controls refused = %v, want all five", passed)
	}
	// A bundle the judge already refuses cannot vouch for its controls.
	if _, err := judgeEvidenceControls(bundle, trust, expected, 4); err == nil {
		t.Fatal("controls ran over evidence the judge refuses")
	}
	if _, err := judgeEvidenceControls([]byte("short"), trust, expected, 3); err == nil {
		t.Fatal("controls accepted unusable evidence")
	}
}

func TestEvidenceCommandsReportTheRigVerdicts(t *testing.T) {
	args := []string{"--file", "../../cli/bulkchange/testdata/evidence-v1.dcevidence",
		"--trust", "../../cli/bulkchange/testdata/trust-v1.json",
		"--issuer", "instance-1", "--tenant", "tenant-a", "--change", "change-1", "--targets", "3"}
	var out bytes.Buffer
	if err := bcEvidenceBundle(args, &out); err != nil {
		t.Fatal(err)
	}
	var observed map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &observed); err != nil {
		t.Fatal(err)
	}
	if got := string(observed["EvidenceState"]); got != `"OPEN"` {
		t.Fatalf("EvidenceState = %s, want OPEN", got)
	}
	out.Reset()
	if err := bcEvidenceControls(args, &out); err != nil {
		t.Fatal(err)
	}
	const controls = "control refused: truncated framing\n" +
		"control refused: bad signature\n" +
		"control refused: wrong tenant\n" +
		"control refused: wrong issuer\n" +
		"control refused: too few targets\n"
	if got := out.String(); got != controls {
		t.Fatalf("control report = %q, want %q", got, controls)
	}
	for name, command := range map[string]func([]string, io.Writer) error{
		"bundle":   bcEvidenceBundle,
		"controls": bcEvidenceControls,
	} {
		t.Run(name, func(t *testing.T) {
			out.Reset()
			wrongCount := append(append([]string(nil), args...), "--targets", "4")
			err := command(wrongCount, &out)
			if err == nil || codeOf(err) != exitMismatch || out.Len() != 0 {
				t.Fatalf("wrong target count returned %v (exit %d), output %q", err, codeOf(err), out.String())
			}
		})
	}
}

func TestEvidencePurgeProbeChecksTheAuthenticatedDownload(t *testing.T) {
	const token = "change + & 1"
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/user-management/graphql" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Query     string
			Variables map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("invalid auth request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		expires := time.Now().Add(time.Hour).Format(time.RFC3339)
		switch {
		case strings.Contains(req.Query, "login("):
			fmt.Fprintf(w, `{"data":{"login":{"identityToken":"identity","expiresAt":%q,"memberships":[{"tenant":"tenant-a","roles":["tenant-admin"]}]}}}`, expires)
		case strings.Contains(req.Query, "selectTenant(") && req.Variables["tenant"] == "tenant-a":
			fmt.Fprintf(w, `{"data":{"selectTenant":{"accessToken":"tenant-access","refreshToken":"refresh","expiresAt":%q}}}`, expires)
		default:
			t.Errorf("unexpected auth request: %s %v", req.Query, req.Variables)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer auth.Close()
	receipt := filepath.Join(t.TempDir(), "receipt.json")
	if err := writeReceipt(receipt, Receipt{
		Tenant: "tenant-a", Identity: Credential{Email: "fixture@example.invalid", Password: "fixture"},
		Entities: []Recorded{{Name: "device"}},
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		// respond answers the download; nil is the server's own refusal.
		respond func(w http.ResponseWriter, r *http.Request)
	}{
		{"purged", nil},
		{"redirect must not count as purged", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/other", http.StatusFound)
		}},
		// The code, then padding past the first 256 bytes, then data: the whole body is the verdict.
		{"trailing data after padding", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusGone)
			fmt.Fprint(w, "EVIDENCE_PURGED"+strings.Repeat(" ", 241)+"X")
		}},
		{"a body past the bound", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusGone)
			fmt.Fprint(w, "EVIDENCE_PURGED\n"+strings.Repeat("\n", 1<<20))
		}},
	} {
		control := tc.respond != nil
		t.Run(tc.name, func(t *testing.T) {
			pod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/other" {
					t.Error("purge probe followed a redirect")
				} else if r.Method != http.MethodGet || r.URL.Path != "/bulk-change-evidence" ||
					r.URL.Query().Get("token") != token || r.Header.Get("Authorization") != "Bearer tenant-access" {
					t.Errorf("unexpected download: %s %s with authorization %q", r.Method, r.URL, r.Header.Get("Authorization"))
					w.WriteHeader(http.StatusBadRequest)
					return
				} else if control {
					tc.respond(w, r)
					return
				}
				http.Error(w, "EVIDENCE_PURGED", http.StatusGone)
			}))
			defer pod.Close()
			var out bytes.Buffer
			err := bcEvidencePurged(t.Context(), []string{"--server", strings.TrimPrefix(auth.URL, "http://"),
				"--receipt", receipt, "--url", pod.URL + "/graphql", "--token", token}, &out)
			if control {
				if err == nil || codeOf(err) != exitMismatch || out.Len() != 0 {
					t.Fatalf("control returned %v (exit %d), output %q", err, codeOf(err), out.String())
				}
			} else if err != nil || out.String() != "HTTP 410 EVIDENCE_PURGED\n" {
				t.Fatalf("purged download returned %v, output %q", err, out.String())
			}
		})
	}
}

// resignEvidence returns the golden bundle captured at a different instant and
// signed again with the RFC 8032 test key the fixture's trust names. Ed25519 is
// deterministic, so each instant is a fixed, valid bundle with its own signature.
func resignEvidence(t *testing.T, bundle []byte, capturedAt bulkevidence.Timestamp) []byte {
	t.Helper()
	trailerAt := bytes.LastIndex(bundle[:len(bundle)-1], []byte("\n")) + 1
	body, trailerLine := bytes.Clone(bundle[:trailerAt]), bundle[trailerAt:len(bundle)-1]
	var trailer bulkevidence.Trailer
	if err := json.Unmarshal(trailerLine, &trailer); err != nil {
		t.Fatal(err)
	}
	old := []byte(`"capturedAt":"` + string(trailer.Manifest.CapturedAt) + `"`)
	if bytes.Count(body, old) != 1 {
		t.Fatal("fixture header does not name its capture time once")
	}
	body = bytes.Replace(body, old, []byte(`"capturedAt":"`+string(capturedAt)+`"`), 1)
	sum := sha256.Sum256(body)
	trailer.Manifest.CapturedAt = capturedAt
	trailer.Manifest.BodySHA256 = "sha256:" + hex.EncodeToString(sum[:])
	seed, err := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	if err != nil {
		t.Fatal(err)
	}
	input, err := bulkevidence.SigningInput(trailer.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	trailer.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), input))
	raw, err := ledger.Canonical(trailer)
	if err != nil {
		t.Fatal(err)
	}
	return append(append(body, raw...), '\n')
}

// The signature control must reach signature verification whatever the
// signature's first character is. Flipping a bit of the encoded text turned an
// "A" into "@", which is not base64url, so the control was refused as
// malformed before any signature was checked.
func TestEvidenceSignatureControlIsRefusedOnlyBySignatureVerification(t *testing.T) {
	golden, err := os.ReadFile("../../cli/bulkchange/testdata/evidence-v1.dcevidence")
	if err != nil {
		t.Fatal(err)
	}
	trustDoc, err := os.ReadFile("../../cli/bulkchange/testdata/trust-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	trust, err := bulkevidence.ParseTrust(bytes.NewReader(trustDoc))
	if err != nil {
		t.Fatal(err)
	}
	expected := bulkevidence.Expected{IssuerID: "instance-1", TenantID: "tenant-a", ChangeToken: "change-1"}

	// The case that broke: this capture time signs to a signature starting "A".
	regression := resignEvidence(t, golden, "2026-12-05T12:34:56.123456005Z")
	if at := bytes.LastIndex(regression, []byte(`"signature":"A`)); at < 0 {
		t.Fatal("the regression fixture no longer signs to a signature starting with A")
	}
	bundles := [][]byte{golden, regression}
	for nanos := range 32 {
		bundles = append(bundles, resignEvidence(t, golden, bulkevidence.Timestamp(fmt.Sprintf("2026-12-05T12:34:56.123456%03dZ", 100+nanos))))
	}
	firsts := map[byte]bool{}
	for i, bundle := range bundles {
		if _, err := judgeEvidenceBundle(bytes.NewReader(bundle), trust, expected, 3); err != nil {
			t.Fatalf("bundle %d: the untampered evidence was refused: %v", i, err)
		}
		flipped, err := evidenceSignatureFlip(bundle)
		if err != nil {
			t.Fatalf("bundle %d: %v", i, err)
		}
		if len(flipped) != len(bundle) || bytes.Equal(flipped, bundle) {
			t.Fatalf("bundle %d: the flip changed the length or nothing at all", i)
		}
		if err := bulkevidence.CheckFraming(bytes.NewReader(flipped), expected.TenantID, expected.ChangeToken); err != nil {
			t.Fatalf("bundle %d: the tampered signature no longer frames: %v", i, err)
		}
		if _, err := bulkevidence.Verify(bytes.NewReader(flipped), trust, expected); !errors.Is(err, bulkevidence.ErrSignature) {
			t.Fatalf("bundle %d: the tampered signature was refused with %v, want %v", i, err, bulkevidence.ErrSignature)
		}
		passed, err := judgeEvidenceControls(bundle, trust, expected, 3)
		if err != nil || len(passed) != 5 {
			t.Fatalf("bundle %d: controls refused %v, then %v", i, passed, err)
		}
		at := bytes.LastIndex(bundle, []byte(`"signature":"`)) + len(`"signature":"`)
		firsts[bundle[at]] = true
	}
	if len(firsts) < 8 {
		t.Fatalf("the signatures start with only %d distinct characters", len(firsts))
	}
}
