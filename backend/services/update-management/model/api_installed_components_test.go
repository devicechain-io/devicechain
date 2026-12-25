// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func inventoryOf(component, version, digest string) ota.Report {
	return ota.Report{V: 1, Kind: ota.KindInventory, Component: component, BootID: "boot-1", Running: &ota.Running{Version: version, Digest: digest}}
}

func installed(t *testing.T, e *updateEnv, tenant, device string) map[string]DeviceInstalledComponent {
	t.Helper()
	rows, err := e.api.InstalledComponents(tenantCtx(tenant), device)
	require.NoError(t, err)
	out := map[string]DeviceInstalledComponent{}
	for _, r := range rows {
		out[r.Component] = r
	}
	return out
}

func TestAnInventoryWithNoAssignmentIsStillRecorded(t *testing.T) {
	e := newUpdateEnv(t)
	// Nothing was ever assigned to dev-1: the report reconciles nothing and says so, and is still remembered.
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.4.2", "sha256:aa"), VerdictUnknownAssignment)
	got := installed(t, e, "acme", "dev-1")
	require.Len(t, got, 1)
	require.Equal(t, "1.4.2", got["firmware"].Version)
	require.Equal(t, "sha256:aa", got["firmware"].Digest)
	require.Equal(t, InstalledSourceInventory, got["firmware"].Source)
	require.EqualValues(t, 1, got["firmware"].DeviceIncarnation)
	require.True(t, got["firmware"].ObservedAt.Equal(e.clock))
}

func TestAnInventoryWhileUnknownRecordsAndReconciles(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
	v, err := e.api.AssignArtifact(tenantCtx("acme"), "dev-2", "fw-2")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-2", progress(v, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	e.advance(40 * time.Minute)
	_, err = e.api.SweepDeadlines(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, ota.StateUnknown, e.state(t, "acme", v))
	require.Empty(t, installed(t, e, "acme", "dev-2"), "an attempt alone says nothing about what runs")

	e.mustApply(t, "acme", "dev-2", inventoryOf("firmware", "2.0.0", ""), ota.VerdictApplied)
	require.Equal(t, ota.StateUpdated, e.state(t, "acme", v))
	got := installed(t, e, "acme", "dev-2")
	require.Equal(t, "2.0.0", got["firmware"].Version)
	require.Equal(t, InstalledSourceInventory, got["firmware"].Source)
}

func TestOlderInventoryCannotReconcileUnknownAttempt(t *testing.T) {
	for _, stale := range []string{"2.0.0", "1.0.0"} {
		t.Run(stale, func(t *testing.T) {
			e := newUpdateEnv(t)
			ctx := tenantCtx("acme")
			e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
			v, err := e.api.AssignArtifact(ctx, "dev-2", "fw-2")
			require.NoError(t, err)
			e.mustApply(t, "acme", "dev-2", progress(v, 1, ota.StageInstalling, "boot-A"), ota.VerdictApplied)

			// While installation is in progress, inventory records the version without settling the attempt.
			t1 := e.clock.Add(time.Minute)
			t2 := t1.Add(time.Minute)
			latest := inventoryOf("firmware", "1.0.0", "")
			latest.BootID = "boot-A"
			e.advance(2 * time.Minute)
			got, err := e.api.ApplyReport(WithObservedAt(ctx, t2), "dev-2", latest)
			require.NoError(t, err)
			require.Equal(t, ota.VerdictUnconfirmed, got)
			e.advance(40 * time.Minute)
			_, err = e.api.SweepDeadlines(context.Background(), 100)
			require.NoError(t, err)
			require.Equal(t, ota.StateUnknown, e.state(t, "acme", v))

			// A different boot would prove success or rollback, but this report predates the stored one.
			report := inventoryOf("firmware", stale, "")
			got, err = e.api.ApplyReport(WithObservedAt(ctx, t1), "dev-2", report)
			require.NoError(t, err)
			require.Equal(t, ota.StateUnknown, e.state(t, "acme", v))
			require.Equal(t, ota.VerdictUnconfirmed, got)
			row := installed(t, e, "acme", "dev-2")["firmware"]
			require.Equal(t, latest.Running.Version, row.Version)
			require.True(t, row.ObservedAt.Equal(t2))

			// The same evidence at a fresh broker time can settle the attempt.
			got, err = e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-2", report)
			require.NoError(t, err)
			require.Equal(t, ota.VerdictApplied, got)
			want := ota.StateUpdated
			if stale != "2.0.0" {
				want = ota.StateFailed
			}
			require.Equal(t, want, e.state(t, "acme", v))
		})
	}
}

func unknownInventoryAttempt(t *testing.T) (*updateEnv, *UpdateAssignmentView) {
	t.Helper()
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
	v, err := e.api.AssignArtifact(ctx, "dev-2", "fw-2")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-2", progress(v, 1, ota.StageInstalling, "boot-A"), ota.VerdictApplied)
	e.advance(40 * time.Minute)
	_, err = e.api.SweepDeadlines(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, ota.StateUnknown, e.state(t, "acme", v))

	return e, v
}

func TestEqualTimeInventoryReconciliation(t *testing.T) {
	for _, change := range []string{"digest", "version", "source", "identical"} {
		t.Run(change, func(t *testing.T) {
			e, v := unknownInventoryAttempt(t)
			ctx := tenantCtx("acme")
			before, err := e.api.attemptOf(ctx, v.Assignment.ID)
			require.NoError(t, err)

			// The observation committed, but the attempt write did not.
			version, digest, source := v.Attempt.TargetVersion, v.Attempt.TargetDigest, InstalledSourceInventory
			switch change {
			case "digest":
				digest = digestOf([]byte("other firmware"))
			case "version":
				version = "1.0.0"
			case "source":
				source = InstalledSourceUpdated
			}
			require.NoError(t, e.api.recordInstalled(ctx, "dev-2", 1, "firmware", version, digest, e.clock, source))
			winner := installed(t, e, "acme", "dev-2")
			report := inventoryOf("firmware", v.Attempt.TargetVersion, v.Attempt.TargetDigest)
			verdict, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-2", report)
			require.NoError(t, err)
			require.Equal(t, winner, installed(t, e, "acme", "dev-2"))
			after, err := e.api.attemptOf(ctx, v.Assignment.ID)
			require.NoError(t, err)
			if change == "identical" {
				require.Equal(t, ota.VerdictApplied, verdict)
				require.Equal(t, string(ota.StateUpdated), after.State)
				require.Equal(t, before.Version+1, after.Version)
				return
			}
			require.Equal(t, ota.VerdictUnconfirmed, verdict)
			require.Equal(t, before.State, after.State)
			require.Equal(t, before.Version, after.Version)
		})
	}
}

func TestInventoryOvertakenBeforeAttemptWriteCannotReconcile(t *testing.T) {
	e, v := unknownInventoryAttempt(t)
	ctx := tenantCtx("acme")

	// Another replica sees a newer version on the original boot. This changes the
	// installed observation without changing the attempt's compare-and-set version.
	e.api.beforeSave = func(UpdateAttempt) {
		e.api.beforeSave = nil
		newer := inventoryOf("firmware", "1.0.0", "")
		newer.BootID = "boot-A"
		got, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock.Add(time.Second)), "dev-2", newer)
		require.NoError(t, err)
		require.Equal(t, ota.VerdictUnconfirmed, got)
	}
	got, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-2", inventoryOf("firmware", "2.0.0", ""))
	require.NoError(t, err)
	require.Nil(t, e.api.beforeSave)
	require.Equal(t, ota.StateUnknown, e.state(t, "acme", v))
	require.Equal(t, ota.VerdictUnconfirmed, got)
	require.Equal(t, "1.0.0", installed(t, e, "acme", "dev-2")["firmware"].Version)
}

func TestReachingUpdatedRecordsTheArtifactsVersion(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "fw-3", "3.1.0", []byte("firmware three"))
	v, err := e.api.AssignArtifact(tenantCtx("acme"), "dev-1", "fw-3")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-1", progress(v, 1, ota.StageDownloaded, "b"), ota.VerdictApplied)
	require.Empty(t, installed(t, e, "acme", "dev-1"), "a progress report that is not UPDATED writes nothing")
	e.mustApply(t, "acme", "dev-1", progress(v, 2, ota.StageInstalling, "b"), ota.VerdictApplied)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	e.mustApply(t, "acme", "dev-1", running(v, 3, "b2"), ota.VerdictApplied)
	require.Equal(t, ota.StateUpdated, e.state(t, "acme", v))
	got := installed(t, e, "acme", "dev-1")
	require.Equal(t, "3.1.0", got["firmware"].Version)
	require.Equal(t, InstalledSourceUpdated, got["firmware"].Source)
	require.Equal(t, v.Attempt.TargetDigest, got["firmware"].Digest)
}

func TestAReorderedOlderReportDoesNotRegressTheVersion(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	later := e.clock.Add(time.Hour)
	// The newer observation arrives first.
	require.NoError(t, e.api.recordInstalled(ctx, "dev-1", 1, "firmware", "2.0.0", "", later, InstalledSourceInventory))
	require.NoError(t, e.api.recordInstalled(ctx, "dev-1", 1, "firmware", "1.0.0", "", e.clock, InstalledSourceInventory))
	require.Equal(t, "2.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
	// An equal timestamp keeps what is there; a newer one replaces it.
	require.NoError(t, e.api.recordInstalled(ctx, "dev-1", 1, "firmware", "9.9.9", "", later, InstalledSourceInventory))
	require.Equal(t, "2.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
	require.NoError(t, e.api.recordInstalled(ctx, "dev-1", 1, "firmware", "2.1.0", "", later.Add(time.Second), InstalledSourceUpdated))
	got := installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "2.1.0", got.Version)
	require.Equal(t, InstalledSourceUpdated, got.Source)
	// One row per component, however many reports.
	rows, err := e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
}

func TestAReplacedIncarnationStartsEmpty(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	// The same token, new hardware.
	e.devices.incarnations = map[string]uint64{"acme/dev-1": 5}
	e.api.disabled.forget("acme/dev-1")
	e.advance(time.Minute)
	e.mustApply(t, "acme", "dev-1", inventoryOf("modem", "7", ""), VerdictUnknownAssignment)
	rows, err := e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.EqualValues(t, 5, rows[0].DeviceIncarnation, "newest incarnation first")
	require.Equal(t, "modem", rows[0].Component)
	require.EqualValues(t, 1, rows[1].DeviceIncarnation)
	// The new hardware reporting firmware does not overwrite what the old one said.
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "2.0.0", ""), VerdictUnknownAssignment)
	rows, err = e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 3)
}

func TestADeviceDeletionFactRemovesWhatItReportedButNotTheReplacements(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	e.devices.incarnations = map[string]uint64{"acme/dev-1": 9}
	e.api.disabled.forget("acme/dev-1")
	e.advance(time.Minute)
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "3.0.0", ""), VerdictUnknownAssignment)
	// Another device is untouched.
	e.mustApply(t, "acme", "dev-2", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)

	require.NoError(t, e.api.DeviceDeleted(ctx, "dev-1", 1, e.clock))
	rows, err := e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 1, "incarnation 1 is gone, the replacement stays")
	require.EqualValues(t, 9, rows[0].DeviceIncarnation)
	require.Len(t, installed(t, e, "acme", "dev-2"), 1)

	require.NoError(t, e.api.DeviceDeleted(ctx, "dev-1", 9, e.clock))
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	// A redelivery changes nothing.
	require.NoError(t, e.api.DeviceDeleted(ctx, "dev-1", 9, e.clock))
	require.Len(t, installed(t, e, "acme", "dev-2"), 1)
}

func TestInstalledVersionsAreTenantScoped(t *testing.T) {
	e := newUpdateEnv(t)
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	e.mustApply(t, "globex", "dev-1", inventoryOf("firmware", "9.0.0", ""), VerdictUnknownAssignment)
	require.Equal(t, "1.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
	require.Equal(t, "9.0.0", installed(t, e, "globex", "dev-1")["firmware"].Version)
}

func TestAnInventoryWithoutARunningVersionRecordsNothing(t *testing.T) {
	e := newUpdateEnv(t)
	e.mustApply(t, "acme", "dev-1", ota.Report{V: 1, Kind: ota.KindInventory, Component: "firmware", BootID: "b"}, VerdictUnknownAssignment)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	e.mustApply(t, "acme", "dev-1", ota.Report{V: 1, Kind: ota.KindInventory, Component: "firmware", BootID: "b", Running: &ota.Running{Version: ""}}, VerdictUnknownAssignment)
	require.Empty(t, installed(t, e, "acme", "dev-1"), "an empty version is not an observation")
}

func TestAnObservationNeedsTheDevicesIncarnation(t *testing.T) {
	e := newUpdateEnv(t)
	err := e.api.recordInstalled(tenantCtx("acme"), "dev-1", 0, "firmware", "1.0.0", "", e.clock, InstalledSourceInventory)
	require.Error(t, err, "an incarnation of zero would let a replaced device inherit the old one's versions")
	require.Empty(t, installed(t, e, "acme", "dev-1"))
}

func TestARedeliveredOlderReportKeepsItsBrokerTimeAndCannotRegressTheVersion(t *testing.T) {
	e := newUpdateEnv(t)
	t0 := e.clock
	at := func(d time.Duration) context.Context { return WithObservedAt(tenantCtx("acme"), t0.Add(d)) }
	apply := func(ctx context.Context, version string) {
		v, err := e.api.ApplyReport(ctx, "dev-1", inventoryOf("firmware", version, ""))
		require.NoError(t, err)
		require.Equal(t, VerdictUnknownAssignment, v)
	}
	apply(at(1*time.Minute), "1.0.0")
	apply(at(2*time.Minute), "2.0.0")
	// The first report is delivered AGAIN, long after (the platform's own clock has moved on), but it
	// carries the broker time it was first appended with.
	e.advance(time.Hour)
	apply(at(1*time.Minute), "1.0.0")
	require.Equal(t, "2.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
	// Negative control: with no stamp the platform's clock is used, and a fresh report is the newest.
	_, err := e.api.ApplyReport(tenantCtx("acme"), "dev-1", inventoryOf("firmware", "3.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, "3.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
}

func TestARetriedUpdatedReportRestoresAnInstalledVersionThatFailedToWrite(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "fw-3", "3.1.0", []byte("firmware three"))
	v, err := e.api.AssignArtifact(tenantCtx("acme"), "dev-1", "fw-3")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-1", progress(v, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	report := running(v, 2, "b2")
	e.advance(time.Minute)
	updatedAt := e.clock
	ctx := WithObservedAt(tenantCtx("acme"), updatedAt.Add(-time.Second))
	fault := errors.New("installed version write failed")
	failOnce := true
	require.NoError(t, e.api.RDB.Database.Callback().Create().Before("gorm:create").Register("test:installed", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*DeviceInstalledComponent); ok && failOnce {
			failOnce = false
			tx.AddError(fault)
		}
	}))
	verdict, err := e.api.ApplyReport(ctx, "dev-1", report)
	require.ErrorIs(t, err, fault)
	require.Empty(t, verdict)
	completed, err := e.api.attemptOf(ctx, v.Assignment.ID)
	require.NoError(t, err)
	require.Equal(t, string(ota.StateUpdated), completed.State)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	// A conflicting report at the same sequence cannot trigger duplicate repair.
	conflicting := running(v, 2, "b2")
	conflicting.Running.Version = "1.0.0"
	e.mustApply(t, "acme", "dev-1", conflicting, ota.VerdictConflict)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	// The same message is redelivered later with its original broker time, and still repairs the
	// observation using the persisted time the attempt reached UPDATED.
	e.advance(time.Hour)
	verdict, err = e.api.ApplyReport(ctx, "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictDuplicate, verdict)
	repaired, err := e.api.attemptOf(ctx, v.Assignment.ID)
	require.NoError(t, err)
	require.Equal(t, completed.Version, repaired.Version)
	rows, err := e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	got := rows[0]
	require.Equal(t, "3.1.0", got.Version)
	require.Equal(t, v.Attempt.TargetDigest, got.Digest)
	require.Equal(t, InstalledSourceUpdated, got.Source)
	require.True(t, got.ObservedAt.Equal(updatedAt.Add(-time.Second)), "repair keeps the completing report's broker time")
}

func TestARepairOfAnAttemptWithNoStoredCompletionTimeFallsBackToItsLastReportTime(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-3", "3.1.0", []byte("firmware three"))
	v, err := e.api.AssignArtifact(ctx, "dev-1", "fw-3")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-1", progress(v, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	report := running(v, 2, "b2")
	e.advance(time.Minute)
	completedAt := e.clock
	verdict, err := e.api.ApplyReport(WithObservedAt(ctx, completedAt.Add(-time.Second)), "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictApplied, verdict)

	// An attempt an older release completed has no stored completion time, and its installed-version
	// write is missing.
	db := e.api.RDB.DB(ctx)
	require.NoError(t, db.Model(&UpdateAttempt{}).Where("device_token = ?", "dev-1").Update("updated_observed_at", nil).Error)
	var row UpdateAttempt
	require.NoError(t, db.Where("device_token = ?", "dev-1").First(&row).Error)
	require.False(t, row.UpdatedObservedAt.Valid)
	require.Equal(t, string(ota.StateUpdated), row.State)
	require.NoError(t, db.Where("device_token = ?", "dev-1").Delete(&DeviceInstalledComponent{}).Error)
	require.Empty(t, installed(t, e, "acme", "dev-1"))

	// The final report is resent later, as a new message with a later broker time.
	e.advance(time.Hour)
	resentAt := e.clock
	verdict, err = e.api.ApplyReport(WithObservedAt(ctx, resentAt), "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictDuplicate, verdict)
	got := installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "3.1.0", got.Version)
	require.False(t, got.ObservedAt.Equal(resentAt), "the resent message's time must not stand in for the completion time")
	require.True(t, got.ObservedAt.Equal(row.LastReportAt), "the repair falls back to the attempt's last report time")
}

func TestAResentUpdatedReportDoesNotOverwriteANewerInstalledVersion(t *testing.T) {
	for _, newer := range []string{"assignment", "inventory"} {
		t.Run(newer, func(t *testing.T) {
			e := newUpdateEnv(t)
			ctx := tenantCtx("acme")
			e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
			a, err := e.api.AssignArtifact(ctx, "dev-1", "fw-2")
			require.NoError(t, err)
			e.mustApply(t, "acme", "dev-1", progress(a, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
			report := running(a, 2, "b2")
			e.advance(time.Minute)
			e.mustApply(t, "acme", "dev-1", report, ota.VerdictApplied)
			require.Equal(t, "2.0.0", installed(t, e, "acme", "dev-1")["firmware"].Version)

			e.advance(time.Minute)
			if newer == "assignment" {
				e.availableArtifact(t, "acme", "fw-3", "3.0.0", []byte("firmware three"))
				b, err := e.api.AssignArtifact(ctx, "dev-1", "fw-3")
				require.NoError(t, err)
				e.mustApply(t, "acme", "dev-1", progress(b, 1, ota.StageInstalling, "b2"), ota.VerdictApplied)
				e.mustApply(t, "acme", "dev-1", running(b, 2, "b3"), ota.VerdictApplied)
			} else {
				verdict, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-1", inventoryOf("firmware", "3.0.0", "sha256:bb"))
				require.NoError(t, err)
				require.Equal(t, ota.VerdictLate, verdict)
				current, err := e.api.AssignmentByToken(ctx, a.Assignment.Token)
				require.NoError(t, err)
				require.False(t, current.Assignment.SupersededAt.Valid, "exercise ordering while A is still current")
			}
			before := installed(t, e, "acme", "dev-1")["firmware"]
			require.Equal(t, "3.0.0", before.Version)

			// Reconnecting publishes the old final report as a NEW message with a later append time.
			e.advance(time.Minute)
			verdict, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-1", report)
			require.NoError(t, err)
			require.Equal(t, ota.VerdictDuplicate, verdict)
			require.Equal(t, before, installed(t, e, "acme", "dev-1")["firmware"], "the newer installed observation must stay unchanged")
		})
	}
}

func TestARepairDoesNotOutrankANewerBrokerObservationUnderClockSkew(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	t0 := e.clock
	// The replica is ahead of the broker, whose timestamps order installed observations.
	e.advance(10 * time.Minute)
	e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
	a, err := e.api.AssignArtifact(ctx, "dev-1", "fw-2")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-1", progress(a, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	report := running(a, 2, "b2")
	completed := WithObservedAt(ctx, t0)
	verdict, err := e.api.ApplyReport(completed, "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictApplied, verdict)
	got := installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "2.0.0", got.Version)
	require.True(t, got.ObservedAt.Equal(t0))

	// A later broker observation supersedes the completed update despite replica skew.
	verdict, err = e.api.ApplyReport(WithObservedAt(ctx, t0.Add(2*time.Minute)), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, ota.VerdictLate, verdict)
	before := installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "1.0.0", before.Version)
	require.True(t, before.ObservedAt.Equal(t0.Add(2*time.Minute)))

	// Redelivery keeps the completing report's original broker time.
	verdict, err = e.api.ApplyReport(completed, "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictDuplicate, verdict)
	got = installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "1.0.0", got.Version, "duplicate repair must not outrank a newer broker observation")
	require.Equal(t, before, got)

	// So does a device resend of the same final report, a new message with a later append time.
	verdict, err = e.api.ApplyReport(WithObservedAt(ctx, t0.Add(3*time.Minute)), "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictDuplicate, verdict)
	require.Equal(t, before, installed(t, e, "acme", "dev-1")["firmware"], "a resend must not outrank a newer broker observation")
}

func TestAResentUpdatedReportForASupersededAssignmentDoesNotOverwriteANewerVersionUnderClockSkew(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	t0 := e.clock
	// The replica runs ahead of the broker throughout.
	e.advance(10 * time.Minute)
	e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
	a, err := e.api.AssignArtifact(ctx, "dev-1", "fw-2")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-1", progress(a, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	old := running(a, 2, "b2")
	oldCtx := WithObservedAt(ctx, t0)
	verdict, err := e.api.ApplyReport(oldCtx, "dev-1", old)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictApplied, verdict)

	e.availableArtifact(t, "acme", "fw-3", "3.0.0", []byte("firmware three"))
	b, err := e.api.AssignArtifact(ctx, "dev-1", "fw-3")
	require.NoError(t, err)
	verdict, err = e.api.ApplyReport(WithObservedAt(ctx, t0.Add(time.Minute)), "dev-1", progress(b, 1, ota.StageInstalling, "b2"))
	require.NoError(t, err)
	require.Equal(t, ota.VerdictApplied, verdict)
	verdict, err = e.api.ApplyReport(WithObservedAt(ctx, t0.Add(2*time.Minute)), "dev-1", running(b, 2, "b3"))
	require.NoError(t, err)
	require.Equal(t, ota.VerdictApplied, verdict)
	before := installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "3.0.0", before.Version)
	require.True(t, before.ObservedAt.Equal(t0.Add(2*time.Minute)))

	// The superseded assignment's final report arrives again: redelivered with its own broker time,
	// and resent by the device as a new message appended after the newer completion.
	for _, at := range []context.Context{oldCtx, WithObservedAt(ctx, t0.Add(3*time.Minute))} {
		verdict, err = e.api.ApplyReport(at, "dev-1", old)
		require.NoError(t, err)
		require.Equal(t, ota.VerdictDuplicate, verdict)
		require.Equal(t, before, installed(t, e, "acme", "dev-1")["firmware"], "a superseded assignment must not overwrite a newer version")
	}
}

func TestASupersededUpdatedDuplicateDoesNotRepairAMissingInstalledVersion(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-2", "2.0.0", []byte("firmware two"))
	a, err := e.api.AssignArtifact(ctx, "dev-1", "fw-2")
	require.NoError(t, err)
	e.mustApply(t, "acme", "dev-1", progress(a, 1, ota.StageInstalling, "b"), ota.VerdictApplied)
	report := running(a, 2, "b2")
	e.mustApply(t, "acme", "dev-1", report, ota.VerdictApplied)

	e.advance(time.Minute)
	e.availableArtifact(t, "acme", "fw-3", "3.0.0", []byte("firmware three"))
	_, err = e.api.AssignArtifact(ctx, "dev-1", "fw-3")
	require.NoError(t, err)
	old, err := e.api.AssignmentByToken(ctx, a.Assignment.Token)
	require.NoError(t, err)
	require.True(t, old.Assignment.SupersededAt.Valid)
	require.NoError(t, e.api.RDB.DB(ctx).Where("device_token = ?", "dev-1").Delete(&DeviceInstalledComponent{}).Error)
	require.Empty(t, installed(t, e, "acme", "dev-1"))

	e.advance(time.Minute)
	verdict, err := e.api.ApplyReport(WithObservedAt(ctx, e.clock), "dev-1", report)
	require.NoError(t, err)
	require.Equal(t, ota.VerdictDuplicate, verdict)
	require.Empty(t, installed(t, e, "acme", "dev-1"), "a superseded assignment cannot repair an installed observation")
}

func TestADeletionFactNeverTouchesAnotherTenantOrAnUnnamedIncarnation(t *testing.T) {
	e := newUpdateEnv(t)
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	e.mustApply(t, "globex", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	// A fact that names no incarnation covers nothing here.
	require.NoError(t, e.api.DeviceDeleted(tenantCtx("acme"), "dev-1", 0, e.clock.Add(time.Hour)))
	require.Len(t, installed(t, e, "acme", "dev-1"), 1)
	// Acme's deletion leaves globex's device of the same token alone.
	require.NoError(t, e.api.DeviceDeleted(tenantCtx("acme"), "dev-1", 1, e.clock))
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	require.Len(t, installed(t, e, "globex", "dev-1"), 1)
}

// Only a duplicate of a report that took the attempt to UPDATED repairs the installed version. A
// redelivered or retransmitted progress report of a current assignment (DOWNLOADED, INSTALLING) is a
// duplicate too, and must not record the target's version before the device has installed it.
func TestADuplicateInFlightReportRecordsNothing(t *testing.T) {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "fw-3", "3.1.0", []byte("firmware three"))
	v, err := e.api.AssignArtifact(tenantCtx("acme"), "dev-1", "fw-3")
	require.NoError(t, err)
	for seq, stage := range []ota.ReportStage{ota.StageDownloaded, ota.StageInstalling} {
		report := progress(v, uint64(seq+1), stage, "b")
		e.mustApply(t, "acme", "dev-1", report, ota.VerdictApplied)
		e.advance(time.Minute)
		e.mustApply(t, "acme", "dev-1", report, ota.VerdictDuplicate)
		require.Empty(t, installed(t, e, "acme", "dev-1"), "a duplicate %s report recorded the target's version", stage)
	}
	// Negative control: the duplicate of the report that reached UPDATED does record it.
	report := running(v, 3, "b2")
	e.mustApply(t, "acme", "dev-1", report, ota.VerdictApplied)
	require.NoError(t, e.api.RDB.DB(tenantCtx("acme")).Where("device_token = ?", "dev-1").Delete(&DeviceInstalledComponent{}).Error)
	e.mustApply(t, "acme", "dev-1", report, ota.VerdictDuplicate)
	require.Equal(t, "3.1.0", installed(t, e, "acme", "dev-1")["firmware"].Version)
}

// A message with no broker append time carries no stamp: the observation falls back to the platform's
// clock. Stored as the zero time instead, every later unstamped report would carry the same zero
// time, never be newer than the stored row, and the device's version would never move again.
func TestAZeroBrokerTimeFallsBackToThePlatformClock(t *testing.T) {
	e := newUpdateEnv(t)
	unstamped := WithObservedAt(tenantCtx("acme"), time.Time{})
	v, err := e.api.ApplyReport(unstamped, "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.NoError(t, err)
	require.Equal(t, VerdictUnknownAssignment, v)
	got := installed(t, e, "acme", "dev-1")["firmware"]
	require.True(t, got.ObservedAt.Equal(e.clock), "stored at %v, want the platform clock %v", got.ObservedAt, e.clock)

	e.advance(time.Minute)
	_, err = e.api.ApplyReport(unstamped, "dev-1", inventoryOf("firmware", "2.0.0", ""))
	require.NoError(t, err)
	got = installed(t, e, "acme", "dev-1")["firmware"]
	require.Equal(t, "2.0.0", got.Version, "a later unstamped report must still move the version")
	require.True(t, got.ObservedAt.Equal(e.clock))
}

// A deletion fact names the incarnation deleted, and removes every incarnation up to it: a token
// re-incarnated without a deletion fact for the old hardware must not keep that hardware's versions
// listed once the current one is deleted. A later incarnation is not touched.
func TestADeletionRemovesEveryEarlierIncarnation(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "1.0.0", ""), VerdictUnknownAssignment)
	// The same token, new hardware, and no deletion fact for incarnation 1.
	e.devices.incarnations = map[string]uint64{"acme/dev-1": 3}
	e.api.disabled.forget("acme/dev-1")
	e.advance(time.Minute)
	e.mustApply(t, "acme", "dev-1", inventoryOf("firmware", "2.0.0", ""), VerdictUnknownAssignment)
	// A row of a later incarnation, as a replica with fresher device facts would write it.
	require.NoError(t, e.api.recordInstalled(ctx, "dev-1", 4, "firmware", "4.0.0", "", e.clock, InstalledSourceInventory))
	rows, err := e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 3)

	require.NoError(t, e.api.DeviceDeleted(ctx, "dev-1", 3, e.clock))
	rows, err = e.api.InstalledComponents(ctx, "dev-1")
	require.NoError(t, err)
	require.Len(t, rows, 1, "incarnations 1 and 3 must both be gone")
	require.EqualValues(t, 4, rows[0].DeviceIncarnation, "a later incarnation survives")
}

func TestADeletionDuringDeviceLookupLeavesNoInventory(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := WithObservedAt(tenantCtx("acme"), e.clock)
	e.api.Devices = deviceLookupFunc(func(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
		facts, found, err := e.devices.DeviceOf(ctx, tenant, device)
		if found {
			delete(e.devices.profiles, tenant+"/"+device)
			require.NoError(t, e.api.DeviceDeleted(ctx, device, facts.Incarnation, e.clock))
		}
		return facts, found, err
	})
	_, err := e.api.ApplyReport(ctx, "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.NoError(t, err)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
	require.Equal(t, 2, e.devices.lookups)
}

func TestInventoryLookupInvalidatedOnEveryAttemptReturnsAnError(t *testing.T) {
	e := newUpdateEnv(t)
	e.api.Devices = deviceLookupFunc(func(ctx context.Context, tenant, device string) (DeviceFacts, bool, error) {
		facts, found, err := e.devices.DeviceOf(ctx, tenant, device)
		require.NoError(t, e.api.DeviceRosterChanged(ctx, device, false))
		return facts, found, err
	})
	_, err := e.api.ApplyReport(tenantCtx("acme"), "dev-1", inventoryOf("firmware", "1.0.0", ""))
	require.Equal(t, 3, e.devices.lookups)
	require.ErrorContains(t, err, `checking device "dev-1"`)
	require.Empty(t, installed(t, e, "acme", "dev-1"))
}
