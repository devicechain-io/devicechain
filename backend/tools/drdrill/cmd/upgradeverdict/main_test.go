// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func TestVerdict(t *testing.T) {
	const attempt = "123.2"
	for _, tc := range []struct {
		name, wanted, claimsResult, passed, mode, baseline, before, after string
		wantError                                                         string
	}{
		{"full drill", "true", "success", attempt, "data", "v1", "old", "new", ""},
		{"claims removed from needs", "true", "", "", "", "", "", "", "missing from"},
		{"unexpected skip", "true", "skipped", attempt, "data", "v1", "old", "new", "result"},
		{"cancelled after verdict", "true", "cancelled", attempt, "data", "v1", "old", "new", "result"},
		{"failed receipt judge", "true", "failure", attempt, "data", "v1", "old", "new", "result"},
		{"marker from another run", "true", "success", "122.2", "data", "v1", "old", "new", "attempt"},
		{"marker from earlier attempt", "true", "success", "123.1", "data", "v1", "old", "new", "attempt"},
		{"missing verdict", "true", "success", "", "data", "v1", "old", "new", "attempt"},
		{"different baseline tag", "true", "success", attempt, "data", "v2", "old", "new", "baseline"},
		{"different baseline digests", "true", "success", attempt, "data", "v1", "other", "new", "before"},
		{"different target digests", "true", "success", attempt, "data", "v1", "old", "other", "after"},
		{"missing target census", "true", "success", attempt, "data", "v1", "old", "", "after"},
		{"recreate", "true", "success", attempt, "recreate", "v1", "", "", ""},
		{"out of scope", "false", "skipped", "", "", "", "", "", ""},
		{"missing scoped-out dependency", "false", "", "", "", "", "", "", "missing from"},
		{"deferred", "deferred", "skipped", "", "", "", "", "", "draft PR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drill := job{"success", map[string]string{
				"mode": tc.mode, "baseline": "v1", "passed": attempt, "before": "old", "after": "new",
			}}
			if tc.wanted != "true" {
				drill.Result = "skipped"
			}
			needs := map[string]job{
				"scope": {"success", map[string]string{"run": tc.wanted, "layout": "standard"}},
				"drill": drill, "claims_cd": {Result: "skipped"}, "claims_store": {Result: "skipped"},
				"attributes": {Result: "skipped"}, "bulkchange": {Result: "skipped"}, "target": {Result: "skipped"},
			}
			if tc.claimsResult != "" {
				needs["claims"] = job{tc.claimsResult, map[string]string{
					"mode": tc.mode, "baseline": tc.baseline, "passed": tc.passed, "before": tc.before, "after": tc.after,
				}}
			}
			err := verdict(needs, attempt)
			if (err == nil) != (tc.wantError == "") || (err != nil && !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("verdict = %v, want %q", err, tc.wantError)
			}
		})
	}
}

func TestQueueVerdictRequiresEveryResult(t *testing.T) {
	const attempt = "123.2"
	full := map[string]job{
		"scope":  {"success", map[string]string{"run": "true", "layout": "queue"}},
		"target": {"success", map[string]string{"passed": attempt}},
	}
	for _, name := range []string{"drill", "claims", "claims_cd", "claims_store", "attributes", "bulkchange"} {
		full[name] = job{"success", map[string]string{
			"mode": "data", "baseline": "v1", "passed": attempt, "before": "old", "after": "new",
		}}
	}
	full["claims"].Outputs["claims_part"] = "device-management"
	full["claims_cd"].Outputs["claims_part"] = "command-delivery"
	full["claims_store"].Outputs["claims_part"] = "store"
	if err := verdict(full, attempt); err != nil {
		t.Fatalf("complete queue drill failed: %v", err)
	}
	for _, name := range []string{"target", "claims_cd", "claims_store", "attributes", "bulkchange"} {
		t.Run(name, func(t *testing.T) {
			saved := full[name]
			defer func() { full[name] = saved }()
			delete(full, name)
			if err := verdict(full, attempt); err == nil || !strings.Contains(err.Error(), name+" is missing") {
				t.Fatalf("verdict without %s = %v", name, err)
			}
			full[name] = job{Result: "skipped", Outputs: saved.Outputs}
			if err := verdict(full, attempt); err == nil || !strings.Contains(err.Error(), name+" result") {
				t.Fatalf("verdict with skipped %s = %v", name, err)
			}
		})
	}
	full["claims_store"].Outputs["claims_part"] = "command-delivery"
	if err := verdict(full, attempt); err == nil || !strings.Contains(err.Error(), "claims_store claims part") {
		t.Fatalf("verdict with a duplicated claims part = %v", err)
	}
}
