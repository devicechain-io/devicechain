// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/intent"
)

func countSpec(group string, version int32, bound int) intent.Spec {
	value := "1"
	return intent.Spec{
		Target:  intent.Target{GroupToken: group, GroupVersion: int64(version)},
		Point:   intent.Point{ConfigKey: "dim"},
		Value:   intent.Value{ValueType: "LONG", Value: &value},
		Class:   intent.ClassOptimization,
		Ceiling: intent.Ceiling{MaxDevices: int64(bound)},
		Reconcile: intent.Reconcile{
			MinIntervalSeconds: 60, MaxLinesPerReconcile: 1, MaxActuationsPerDevicePerDay: 1, ManualDwellSeconds: 3600,
		},
	}
}

func (f *fleet) syncForCounts(token string) *model.DeviceConfigurationRevision {
	f.t.Helper()
	rev, err := f.api.SyncDeviceConfiguration(f.ctx, token, 0)
	f.must(err, "sync "+token)
	if rev == nil {
		f.t.Fatalf("sync %s minted no revision", token)
	}
	return rev
}

func (f *fleet) reportForCounts(token string, rev *model.DeviceConfigurationRevision, status model.ConfigurationStatus) {
	f.t.Helper()
	var errs []string
	if status == model.ConfigurationRejected {
		errs = []string{"declined"}
	}
	f.must(f.api.ApplyDeviceConfigurationReport(f.ctx, token, rev.Revision, rev.Digest, status, errs), "report "+token)
}

func TestReportedCountPostgresOracle(t *testing.T) {
	f := newFleet(t, newSeamApi(t), "count-oracle")
	dim := model.ConfigurationKey{Key: "dim", ValueType: "LONG"}
	other := model.ConfigurationKey{Key: "other", ValueType: "LONG"}
	f.profile("declare", true, other)
	f.deviceType("declare-type", "declare")
	f.device("set-declare", "declare-type", "dim", "LONG", "1", "other", "LONG", "2")
	f.reportForCounts("set-declare", f.syncForCounts("set-declare"), model.ConfigurationApplied)
	f.republish("declare", dim, other)

	f.profile("rollback", true, dim, other)
	f.deviceType("rollback-type", "rollback")
	f.republish("rollback", other)
	f.device("rolled-back", "rollback-type", "dim", "LONG", "1", "other", "LONG", "2")
	f.reportForCounts("rolled-back", f.syncForCounts("rolled-back"), model.ConfigurationApplied)
	_, err := f.api.RollbackDeviceProfile(f.ctx, "rollback", 1)
	f.must(err, "roll back to the declaration of dim")

	f.profile("historical", true, dim, other)
	f.deviceType("move-type", "historical")
	moved := f.device("moved", "move-type", "dim", "LONG", "1")
	applied := f.syncForCounts("moved")
	f.reportForCounts("moved", applied, model.ConfigurationApplied)
	f.attr("moved", "dim", "LONG", "2")
	f.exec(`UPDATE device_types SET profile_id = (SELECT id FROM device_profiles WHERE tenant_id = ? AND token = 'declare')
WHERE tenant_id = ? AND token = 'move-type'`, f.tenant, f.tenant)
	// Repeat the old verdict after the profile and desired revision changed. Its old signal
	// stays quiet and the subsequent RECEIVED for that revision cannot replace the verdict.
	old := time.Now().UTC().Add(-73 * time.Hour)
	f.exec(`UPDATE device_configuration_states SET reported_at = ?, last_sync_at = ?, captured_reported_at = ? WHERE tenant_id = ? AND device_id = ?`, old, old, old, f.tenant, moved.ID)
	f.reportForCounts("moved", applied, model.ConfigurationApplied)
	if err := f.api.ApplyDeviceConfigurationReport(f.ctx, "moved", applied.Revision, applied.Digest, model.ConfigurationReceived, nil); err == nil {
		t.Fatal("late RECEIVED overwrote an APPLIED report")
	}

	f.device("rejected-other", "declare-type", "dim", "LONG", "2")
	f.reportForCounts("rejected-other", f.syncForCounts("rejected-other"), model.ConfigurationRejected)
	f.device("synced", "declare-type", "other", "LONG", "1")
	f.syncForCounts("synced")
	f.deviceType("bare-type", "")
	f.device("unprofiled", "bare-type")
	deleted := f.device("deleted", "declare-type", "dim", "LONG", "1")
	f.reportForCounts("deleted", f.syncForCounts("deleted"), model.ConfigurationApplied)
	f.exec(`UPDATE devices SET deleted_at = now() WHERE tenant_id = ? AND id = ?`, f.tenant, deleted.ID)

	f.group("all", `!("excluded" in attr)`)
	f.setDraftSelector("all", `"excluded" in attr`)
	f.publishGroup("all")
	spec := countSpec("all", 1, 10)
	before := f.digest("all", 1, "dim")
	out, err := f.api.ConfigurationKeyStateCounts(f.ctx, spec, 7, 10)
	f.must(err, "observe counts")
	if out.Rejected || out.Snapshot == nil || out.Target.GroupToken != "all" || out.Target.Version != 1 || out.IntentVersion != 7 {
		t.Fatalf("unexpected frozen count scope: %+v", out)
	}
	want := intentseam.CohortCounts{
		MemberCount:   6,
		DesiredRecord: intent.Counts{InSync: 2, Drifted: 3, KeyUndeclared: 1},
		Reported:      intentseam.ReportedCounts{Confirmed: 1, Pending: 3, NeverReported: 2},
		Quiet:         1,
	}
	got := out.Snapshot
	if got.Group != want || got.ProfileUnavailable || len(got.Profiles) != 2 ||
		got.Profiles["declare"].MemberCount != 4 || got.Profiles["declare"].Reported.Confirmed != 1 ||
		got.Profiles["rollback"].MemberCount != 1 {
		t.Fatalf("snapshot = %+v, want group %+v and current profile attribution", got, want)
	}
	after := f.digest("all", 1, "dim")
	if before.Digest != after.Digest {
		t.Fatal("the count observation changed the desired digest")
	}

	refused, err := f.api.ConfigurationKeyStateCounts(f.ctx, spec, 7, 5)
	f.must(err, "refuse over-bound group")
	if !refused.Rejected || refused.Code != intentseam.CodeTargetTooLarge || refused.Snapshot != nil {
		t.Fatalf("an over-bound target produced counts: %+v", refused)
	}
	empty, err := f.api.ConfigurationKeyStateCounts(f.ctx, countSpec("all", 2, 10), 8, 10)
	f.must(err, "observe empty published group")
	if empty.Rejected || empty.Snapshot == nil || (empty.Snapshot.Group != intentseam.CohortCounts{}) {
		t.Fatalf("empty group did not produce a successful zero snapshot: %+v", empty)
	}

	newer := f.syncForCounts("moved")
	f.reportForCounts("moved", newer, model.ConfigurationApplied)
	out, err = f.api.ConfigurationKeyStateCounts(f.ctx, spec, 7, 10)
	f.must(err, "observe the new accepted report")
	if out.Snapshot == nil || out.Snapshot.Group.Reported.Confirmed != 0 || out.Snapshot.Group.Reported.Pending != 4 {
		t.Fatalf("new report did not replace the old confirmation: %+v", out.Snapshot)
	}
	if after.Digest != f.digest("all", 1, "dim").Digest {
		t.Fatal("a report-only change entered the desired digest")
	}
}
