// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// snapshotTier serves the given ceilings. Every other selected key is an explicit
// null, as the served schema returns an unset limit; a missing key is refused.
func snapshotTier(t *testing.T, fields string) *governance.FleetCeilingResolver {
	t.Helper()
	set := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(fields), &set))
	for key := range governance.FleetCeilingMaxima() {
		if _, ok := set[key]; !ok {
			set[key] = nil
		}
	}
	full, err := json.Marshal(set)
	require.NoError(t, err)
	fields = string(full)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == auth.ServiceTokenPath {
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service", ExpiresAt: 1 << 40})
			return
		}
		fmt.Fprintf(w, `{"data":{"tenantGovernance":%s}}`, fields)
	}))
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().(*net.TCPAddr)
	client := svcclient.New(config.UserManagementConfiguration{Hostname: addr.IP.String(), InternalPort: uint32(addr.Port)},
		"secret", "device-management", []string{string(auth.TenantRead)})
	return governance.NewFleetCeilingResolver(client, srv.URL)
}

func TestSnapshotReservationTier(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	f.api.FleetCeiling = nil
	_, err := f.plan(fleetSnapshotPlanHooks{})
	require.Error(t, err)
	require.Nil(t, f.op())

	for _, tc := range []struct{ field, quota string }{
		{"fleetTargetsPerOperation", ""},
		{"fleetUnpostedLines", "tenant.unpostedLines"},
		{"fleetRetainedLines", "tenant.retainedLines"},
		{"fleetEvidenceOpenLines", "tenant.evidenceOpenLines"},
	} {
		f.api.FleetCeiling = snapshotTier(t, fmt.Sprintf(`{%q:1}`, tc.field))
		_, err := f.plan(fleetSnapshotPlanHooks{})
		if tc.quota == "" {
			requireFleetCode(t, err, FleetCodeOperationTooLarge)
		} else {
			requireAdmissionQuota(t, err, tc.quota)
		}
		require.Nil(t, f.op())
	}

	f.api.FleetCeiling = snapshotTier(t, `{"fleetAttemptsPerSecond":400}`)
	f.req.Safety.MaxPostsPerSecond = ptr32(401)
	_, err = f.plan(fleetSnapshotPlanHooks{})
	requireFleetCode(t, err, FleetCodeInvalidRequest)
	f.req.Safety.MaxPostsPerSecond = ptr32(400)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.EqualValues(t, 400, op.MaxPostsPerSecond)
	req := setReq("explicit", "d1")
	req.Safety = f.req.Safety
	_, err = f.api.PlanFleetOperation(f.ctx, req)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}

func TestSnapshotLastSlot(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	pool, err := f.db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1) // SQLite serializes writers. The PG fixture uses separate connections.
	checkSnapshotLastSlot(t, f)
}

func checkSnapshotLastSlot(t *testing.T, f snapshotPlannerFixture) {
	f.api.FleetCeiling = snapshotTier(t, `{"fleetUnpostedLines":2}`)
	start, done := make(chan struct{}), make(chan error, 2)
	for _, token := range []string{"one", "two"} {
		go func() {
			<-start
			_, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, setReq(token), "creator", nil, fleetSnapshotPlanHooks{})
			done <- err
		}()
	}
	close(start)
	a, b := <-done, <-done
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	requireAdmissionQuota(t, b, "tenant.unpostedLines")
	require.Equal(t, snapshotPlannerUsage{Actual: 2, Retained: 2}, f.usage())
}

func TestSnapshotTierReductionBeforeDispatch(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	f.api.FleetCeiling = snapshotTier(t, `{"fleetAttemptsPerSecond":5}`)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.EqualValues(t, 5, op.EffPostsPerSecond)
	tenant, _ := core.TenantFromContext(f.ctx)
	// Exercise the admission step directly. Public start and resume stay closed.
	admit := func(rate int32) error {
		return f.db.Transaction(func(tx *gorm.DB) error {
			return f.api.fleetAdmitDispatching(f.ctx, tx, tenant, op, rate)
		})
	}
	for _, state := range []string{FleetDispatchReady, FleetDispatchPaused} {
		require.NoError(t, f.db.Model(op).Update("dispatch", state).Error)
		f.api.FleetCeiling = nil
		require.Error(t, admit(5))
		f.api.FleetCeiling = snapshotTier(t, `{"fleetTargetsPerOperation":1}`)
		requireFleetCode(t, admit(5), FleetCodeOperationTooLarge)
		f.api.FleetCeiling = snapshotTier(t, `{"fleetUnpostedLines":1}`)
		requireAdmissionQuota(t, admit(5), "tenant.unpostedLines")
		f.api.FleetCeiling = snapshotTier(t, `{"fleetRetainedLines":1}`)
		requireAdmissionQuota(t, admit(5), "tenant.retainedLines")
		f.api.FleetCeiling = snapshotTier(t, `{"fleetEvidenceOpenLines":1}`)
		requireAdmissionQuota(t, admit(5), "tenant.evidenceOpenLines")
		f.api.FleetCeiling = snapshotTier(t, `{"fleetTargetsPerOperation":2,"fleetAttemptsPerSecond":4,
			"fleetUnpostedLines":2,"fleetRetainedLines":2,"fleetEvidenceOpenLines":2}`)
		requireAdmissionQuota(t, admit(5), "tenant.attemptsPerSecond")
		require.NoError(t, admit(4))
	}
	require.NoError(t, f.db.Model(op).Update("dispatch", FleetDispatchReady).Error)
}

func TestSnapshotAdmissionScaleKeepsInstanceBound(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	f.api.FleetCeiling = snapshotTier(t, `{"fleetUnpostedLines":100000}`)
	padding := FleetOperation{Token: "padding", Kind: FleetKindConfigSet, Dispatch: FleetDispatchPlanning,
		DriverProtocol: 2, TargetKind: fleetTargetKindSnapshot, TargetCount: 99998}
	require.NoError(t, f.db.Create(&padding).Error)
	other := f.api.RDB.DB(core.WithTenant(f.ctx, "other"))
	padding.ID, padding.TenantId, padding.TargetCount = 0, "", 100000
	require.NoError(t, other.Create(&padding).Error)
	extra := FleetOperation{Token: "extra", Dispatch: FleetDispatchPlanning, DriverProtocol: 1, TargetCount: 1}
	require.NoError(t, other.Create(&extra).Error)
	_, err := f.plan(fleetSnapshotPlanHooks{})
	requireAdmissionQuota(t, err, "instance.unpostedLines")
	require.NoError(t, other.Delete(&extra).Error)
	_, err = f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		err := f.api.fleetAdmit(f.ctx, tx, 1, nil)
		requireAdmissionQuota(t, err, "tenant.unpostedLines")
		return nil
	}))
}

func TestSnapshotAdmissionAcrossSeal(t *testing.T) {
	f := newSnapshotReviewFixture(t, fleetSnapshotPlanChunk+1)
	pool, err := f.db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	checkSnapshotAdmissionAcrossSeal(t, f)
}

func checkSnapshotAdmissionAcrossSeal(t *testing.T, f snapshotPlannerFixture) {
	n := int(f.snap.DeviceCount)
	tenant, _ := core.TenantFromContext(f.ctx)
	check := func() {
		t.Helper()
		require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
			if err := fleetLockAdmission(tx, tenant); err != nil {
				return err
			}
			limits := governance.FleetCeilings{UnpostedLines: n + 1, RetainedLines: n + 1, EvidenceOpenLines: n}
			require.NoError(t, f.api.fleetAdmit(f.ctx, tx, 1, &limits), "the staged prefix costs nothing extra")
			requireAdmissionQuota(t, f.api.fleetAdmit(f.ctx, tx, 2, &limits), "tenant.unpostedLines")
			limits.UnpostedLines++
			requireAdmissionQuota(t, f.api.fleetAdmit(f.ctx, tx, 2, &limits), "tenant.retainedLines")
			return nil
		}))
	}
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	require.Len(t, f.lines(f.op()), n-1)
	check() // Abandoned prefix still holds the full reservation.

	// Resume the final chunk and race the separate seal transaction against
	// admission. Both sides of the commit have exactly one spare slot.
	copied, seal, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error {
			close(copied)
			<-seal
			return nil
		}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("did not copy final chunk: %v", err)
	case <-copied:
		close(seal)
	}
	check()
	require.NoError(t, <-done)
	require.Equal(t, FleetDispatchReady, f.op().Dispatch)
	check()
}

func TestSnapshotAdmissionOutstandingExposure(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	add := func(db *gorm.DB, token, dispatch, kind string, postings ...string) {
		t.Helper()
		op := FleetOperation{Token: token, Kind: kind, Dispatch: dispatch, DriverProtocol: 1, TargetCount: int32(len(postings)), PlanDigest: "sealed"}
		require.NoError(t, db.Create(&op).Error)
		for i, posting := range postings {
			line := FleetOperationLine{OperationId: int64(op.ID), Ordinal: int32(i + 1), Posting: posting}
			require.NoError(t, db.Create(&line).Error)
		}
	}
	add(f.db, "running", FleetDispatchRunning, FleetKindConfigSet, FleetPostingPlanned, string(ledger.PostingDispatching))
	add(f.db, "paused", FleetDispatchPaused, FleetKindConfigSet, FleetPostingPlanned, string(ledger.PostingUnknown))
	add(f.db, "aborted", FleetDispatchAborted, FleetKindConfigSet, FleetPostingPlanned, FleetPostingPosted)
	add(f.db, "ready", FleetDispatchReady, FleetKindConfigSet, FleetPostingPlanned)
	add(f.db, "facets", FleetDispatchRunning, FleetKindFacetsSet, FleetPostingPlanned)
	add(f.db, "enabled", FleetDispatchPaused, FleetKindDevicesSetEnabled, FleetPostingPlanned)
	add(f.db, "membership", FleetDispatchRunning, FleetKindGroupsMembership, FleetPostingPlanned)
	add(f.api.RDB.DB(core.WithTenant(f.ctx, "other")), "foreign", FleetDispatchPaused, FleetKindConfigSet, FleetPostingPlanned)
	f.api.FleetCeiling = snapshotTier(t, `{"fleetEvidenceOpenLines":6}`)
	_, err := f.plan(fleetSnapshotPlanHooks{})
	requireAdmissionQuota(t, err, "tenant.evidenceOpenLines")
	f.api.FleetCeiling = snapshotTier(t, `{"fleetEvidenceOpenLines":7}`)
	restoreAdmissionBudgets(t)
	fleetAdmissionBudgets.instanceEvidenceOpen = 7
	_, err = f.plan(fleetSnapshotPlanHooks{})
	requireAdmissionQuota(t, err, "instance.evidenceOpenLines")
	fleetAdmissionBudgets.instanceEvidenceOpen++
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	for _, dispatch := range []string{FleetDispatchReady, FleetDispatchPaused} {
		require.NoError(t, f.db.Model(op).Update("dispatch", dispatch).Error)
		n, err := fleetEvidenceOpenCount(f.db, op)
		require.NoError(t, err)
		require.EqualValues(t, 7, n, "two candidate, four outstanding, one posted")
	}
}
