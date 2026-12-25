// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestEligibleRun(t *testing.T) {
	for _, tc := range []struct {
		event, sha, status, conclusion string
		want                           bool
	}{
		{"schedule", "tagged", "completed", "success", true},
		{"workflow_dispatch", "tagged", "completed", "success", true},
		{"merge_group", "tagged", "completed", "success", false},
		{"push", "tagged", "completed", "success", false},
		{"schedule", "other", "completed", "success", false},
		{"schedule", "tagged", "in_progress", "", false},
		{"schedule", "tagged", "completed", "failure", false},
		{"workflow_dispatch", "tagged", "completed", "cancelled", false},
	} {
		r := run{Event: tc.event, HeadSHA: tc.sha, Status: tc.status, Conclusion: tc.conclusion}
		if got := r.eligible("tagged"); got != tc.want {
			t.Errorf("eligible(%+v) = %t, want %t", r, got, tc.want)
		}
	}
}

func TestRecordedFullRaceStep(t *testing.T) {
	proof := step{"Verify full race coverage", "success"}
	for _, tc := range []struct {
		job  job
		want bool
	}{
		{job{"ci-complete", "success", []step{proof}}, true},
		{job{"ci-complete", "success", nil}, false},
		{job{"ci-complete", "success", []step{{"Verify partial race coverage", "success"}}}, false},
		{job{"ci-complete", "success", []step{{proof.Name, "skipped"}}}, false},
		{job{"ci-complete", "success", []step{{proof.Name, "failure"}}}, false},
		{job{"go", "success", []step{proof}}, false},
		{job{"ci-complete", "failure", []step{proof}}, false},
	} {
		if got := tc.job.verified(); got != tc.want {
			t.Errorf("verified(%+v) = %t, want %t", tc.job, got, tc.want)
		}
	}
}
