// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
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
	tampered := bytes.Clone(bundle)
	sig := bytes.LastIndex(tampered, []byte(`"signature":"`)) + len(`"signature":"`)
	if sig < len(`"signature":"`) {
		t.Fatal("fixture has no signature")
	}
	tampered[sig] ^= 1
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
