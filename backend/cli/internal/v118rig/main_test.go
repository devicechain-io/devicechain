// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestRecordedEvidence(t *testing.T) {
	testRecordedEvidence(t, "testdata/evidence.json")
}

func TestV20RecordedEvidence(t *testing.T) {
	testRecordedEvidence(t, "testdata/v20.json")
}

func testRecordedEvidence(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Phase, Reason string
		Evidence            json.RawMessage
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("missing recorded evidence")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := judge(c.Phase, bytes.NewReader(c.Evidence))
			if err != nil || got != c.Reason {
				t.Fatalf("got %q, %v; want %q", got, err, c.Reason)
			}
		})
	}
}

func TestMissingEvidence(t *testing.T) {
	for _, mode := range []string{"rc-first", "old-first", "legacy", "striped", "fleet-refusal", "oauth", "oauth-restart", "command", "keep",
		"interrupted-upgrade", "held-replay", "signed-carry", "automation-carry"} {
		if reason, err := judge(mode, bytes.NewBufferString("{}")); err != nil || reason == "" {
			t.Errorf("%s: missing fields must give a red verdict, got %q, %v", mode, reason, err)
		}
		if _, err := judge(mode, bytes.NewBufferString("{} {}")); err == nil {
			t.Errorf("%s: accepted multiple evidence records", mode)
		}
	}
}
