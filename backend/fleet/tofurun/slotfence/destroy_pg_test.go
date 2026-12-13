// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package slotfence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-fleet/internal/tofutest"
	"github.com/devicechain-io/dc-fleet/tofurun"
	"github.com/devicechain-io/dc-fleet/writerslot"
)

const destroyRequest = "55555555-5555-5555-5555-555555555555"

func createCluster(t *testing.T) *fx {
	t.Helper()
	f := newFx(t)
	ctx := t.Context()
	s, err := f.open(1, tofurun.KindCreate, nil)
	require.NoError(t, err)
	plan, err := s.Plan(ctx)
	require.NoError(t, err)
	_, err = s.Apply(ctx, tofurun.Approval{FactsDigest: plan.Digest, Head: plan.Head})
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))
	require.False(t, f.roleExists(1))
	require.Equal(t, writerslot.StateFree, f.slotState())
	var ciphertext string
	require.NoError(t, f.env.Gorm.Raw(`SELECT data FROM tf_state.states WHERE name = ?`, clusterA).Scan(&ciphertext).Error)
	require.Contains(t, ciphertext, "encrypted_data")
	require.NotContains(t, ciphertext, "terraform_data")

	// Model the successful create read separately from the operator's intent.
	require.NoError(t, f.env.Gorm.Exec(`UPDATE cloud_identities SET cloud_resource_id = 'fixture-1',
		recovered_via = 'apply', recovered_at = now() WHERE cluster_uid = ?`, clusterA).Error)
	return f
}

// A new manager incarnation gets one operator decision. The fixture advances
// the lease clock so the previous manager really is fenced out.
func (f *fx) authorize(request string) {
	t := f.t
	t.Helper()
	operator := writerslot.Actor{ID: "operator", Issuer: "test"}
	observed := writerslot.ObservedCluster{Project: "example-project", Location: "us-central1-a",
		Name: "dcf-a", NonceLabel: nonce, CreateTime: time.Now(), ResourceID: "fixture-1"}
	cfg := writerslot.Config{}.WithFakeDestroy(clusterA, request, observed, operator, time.Now().Add(time.Hour))
	mgr, err := writerslot.NewManager(f.env.Gorm, "operator-manager", cfg)
	require.NoError(t, err)
	require.NoError(t, f.env.Gorm.Exec(`UPDATE manager_lease SET expires_at = now() - interval '1 second'`).Error)
	require.NoError(t, mgr.Take(t.Context(), time.Hour))
	f.mgr, f.fence.mgr, f.fence.cfg.Actor = mgr, mgr, operator
}

func (f *fx) teardown() {
	f.t.Helper()
	result := f.env.Gorm.Exec(`UPDATE cloud_identities SET lifecycle = 'TEARING_DOWN'
		WHERE cluster_uid = ? AND lifecycle = 'ACTIVE'`, clusterA)
	require.NoError(f.t, result.Error)
	require.EqualValues(f.t, 1, result.RowsAffected)
	f.authorize(destroyRequest)
}

func (f *fx) check(lifecycle, slot string, role bool) {
	f.t.Helper()
	var got string
	require.NoError(f.t, f.env.Gorm.Raw(`SELECT lifecycle FROM cloud_identities WHERE cluster_uid = ?`, clusterA).Scan(&got).Error)
	require.Equal(f.t, lifecycle, got)
	require.Equal(f.t, slot, f.slotState())
	require.Equal(f.t, role, f.roleExists(2))
}

func (f *fx) review(n int, request string) (*tofurun.Session, tofurun.Approval) {
	t := f.t
	t.Helper()
	s, err := f.openRequest(n, tofurun.KindDestroy, request, nil)
	require.NoError(t, err)
	require.True(t, f.roleExists(n))
	require.Equal(t, writerslot.StateHeld, f.slotState())
	p, err := s.Plan(t.Context())
	require.NoError(t, err)
	require.True(t, p.Verdict.Allowed)
	require.Len(t, p.Facts.Facts, 1)
	require.Equal(t, "terraform_data.cluster", p.Facts.Facts[0].Address)
	require.Equal(t, []string{"delete"}, p.Facts.Facts[0].Actions)
	require.Equal(t, p.Facts.Digest(), p.Digest)
	return s, tofurun.Approval{FactsDigest: p.Digest, Head: p.Head}
}

func (f *fx) applyDestroy() writerslot.StateHead {
	f.t.Helper()
	s, approval := f.review(2, destroyRequest)
	res, err := s.Apply(f.t.Context(), approval)
	require.NoError(f.t, err)
	require.NoError(f.t, s.Close(f.t.Context()))
	f.check(writerslot.LifecycleTearingDown, writerslot.StateHeld, true)
	return writerslot.StateHead{Lineage: res.Head.Lineage, Serial: res.Head.Serial}
}

// Each step publishes one listing and its operations together. Only an
// explicit negative lookup is absence. A replacement at the same name is
// still a resource, even when the original id has disappeared.
type listing struct {
	resourceID, listError string
	absent, partial       bool
	op, code              string
}

func (f *fx) observe(v listing) {
	f.t.Helper()
	status := "UNKNOWN"
	switch {
	case v.resourceID == "fixture-1":
		status = "RUNNING"
	case v.resourceID != "":
		status = "REPLACED"
	case v.absent:
		status = "ABSENT"
	}
	var ops []writerslot.CloudOperation
	if v.op != "" {
		ops = append(ops, writerslot.CloudOperation{Name: "delete", RunUID: runUID(2),
			Status: v.op, ErrorCode: v.code, Source: writerslot.SourceObserverList})
	}
	require.NoError(f.t, f.mgr.RecordObservation(f.t.Context(), clusterA, writerslot.Observation{
		Complete: !v.partial, Error: v.listError, ClusterStatus: status,
	}, ops...))
}

func TestFleetPGDestroyThroughTheSlot(t *testing.T) {
	ctx := t.Context()
	f := createCluster(t)
	replacement, err := f.open(4, tofurun.KindChange, map[string]string{"rev": "2"})
	require.NoError(t, err)
	p, err := replacement.Plan(ctx)
	require.ErrorIs(t, err, tofurun.ErrGateRefused)
	gate := tofurun.Gate{AllowedTypes: map[string]bool{"terraform_data": true}}
	require.False(t, gate.Judge(tofurun.KindDestroy, p.Facts).Allowed)
	require.NoError(t, replacement.Close(ctx))

	f.teardown()
	head := f.applyDestroy()
	finish := func() error { return f.mgr.FinishFakeDestroy(ctx, runUID(2), head) }
	require.ErrorIs(t, f.mgr.Release(ctx, runUID(2)), writerslot.ErrTransitionRefused)
	for _, step := range []listing{
		{resourceID: "fixture-1"}, {resourceID: "fixture-2", absent: true}, {absent: true, partial: true},
		{absent: true, listError: "page failed"}, {absent: true, op: writerslot.OpRunning},
	} {
		f.observe(step)
		require.ErrorIs(t, finish(), writerslot.ErrTransitionRefused)
		f.check(writerslot.LifecycleTearingDown, writerslot.StateHeld, true)
	}
	f.observe(listing{absent: true, op: writerslot.OpDone})
	stale := head
	stale.Serial--
	require.ErrorIs(t, f.mgr.FinishFakeDestroy(ctx, runUID(2), stale), writerslot.ErrTransitionRefused)

	// Plant a failure at the last write. Neither the role drop nor lifecycle
	// may escape the rollback. Retry only finalization with a fresh listing.
	require.NoError(t, f.env.Gorm.Exec(`ALTER TABLE writer_slot_transitions ADD CONSTRAINT block_release
		CHECK (to_state <> 'FREE') NOT VALID`).Error)
	require.ErrorContains(t, finish(), "block_release")
	f.check(writerslot.LifecycleTearingDown, writerslot.StateHeld, true)
	require.NoError(t, f.env.Gorm.Exec(`ALTER TABLE writer_slot_transitions DROP CONSTRAINT block_release`).Error)
	f.observe(listing{absent: true})
	require.NoError(t, finish())
	f.check(writerslot.LifecycleDestroyed, writerslot.StateFree, false)
	var count int
	require.NoError(t, f.env.Gorm.Raw(`SELECT count(*) FROM runs WHERE kind = 'DESTROY' AND phase = 'RECONCILED'`).Scan(&count).Error)
	require.Equal(t, 1, count)
	_, err = f.openRequest(5, tofurun.KindDestroy, destroyRequest, nil)
	require.ErrorIs(t, err, writerslot.ErrNotAdmitted)
}

func TestFleetPGDestroyFailedAttempts(t *testing.T) {
	for _, fault := range []string{"wrong token", "interrupt", "stale approval", "no apply"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			f := createCluster(t)
			f.teardown()
			env := map[string]string{"FLEET_FAKE_CLOUD_TOKEN": "destroy-token"}
			switch fault {
			case "wrong token":
				env["FLEET_FAKE_CLOUD_TOKEN"] = "apply-token"
			case "interrupt":
				env["FLEET_FAKE_INTERRUPT"] = "yes"
			}
			c, err := tofurun.NewCredentialAllowing(tofurun.ClassDestroy, "fleet-destroy@example", env, "FLEET_FAKE_")
			require.NoError(t, err)
			f.creds[tofurun.ClassDestroy] = c
			s, approval := f.review(2, destroyRequest)
			switch fault {
			case "no apply":
				require.ErrorIs(t, s.Close(ctx), writerslot.ErrTransitionRefused)
			case "stale approval":
				approval.Head.Serial--
				_, err = s.Apply(ctx, approval)
				require.ErrorIs(t, err, tofurun.ErrApprovalMismatch)
				require.NoError(t, s.Close(ctx))
			default:
				_, err = s.Apply(ctx, approval)
				var exit *tofurun.ExitError
				require.ErrorAs(t, err, &exit)
				require.Equal(t, "apply", exit.Command)
				_, err = s.Apply(ctx, approval)
				require.ErrorIs(t, err, tofurun.ErrNoPlan)
				require.NoError(t, s.Close(ctx))
			}
			f.observe(listing{absent: true})
			require.ErrorIs(t, f.mgr.FinishFakeDestroy(ctx, runUID(2), writerslot.StateHead{
				Lineage: approval.Head.Lineage, Serial: approval.Head.Serial,
			}), writerslot.ErrTransitionRefused)
			f.check(writerslot.LifecycleTearingDown, writerslot.StateHeld, true)
			if fault == "no apply" {
				return
			}

			// Even after releasing a known failed attempt, a new run UID
			// cannot turn its authorization into another apply.
			require.NoError(t, f.mgr.DropStateRole(ctx, runUID(2)))
			require.NoError(t, f.mgr.Release(ctx, runUID(2)))
			f.check(writerslot.LifecycleTearingDown, writerslot.StateFree, false)
			f.observe(listing{resourceID: "fixture-1"})
			_, err = f.openRequest(3, tofurun.KindDestroy, destroyRequest, nil)
			var prior *writerslot.ExistingDestroy
			require.ErrorAs(t, err, &prior)
			require.Equal(t, runUID(2), prior.RunUID)
			require.False(t, f.roleExists(3))
			if fault == "wrong token" {
				// A fresh operator decision and review can see the survivor.
				const next = "66666666-6666-6666-6666-666666666666"
				_, err = f.openRequest(3, tofurun.KindDestroy, next, nil)
				require.ErrorIs(t, err, writerslot.ErrNotAdmitted)
				f.authorize(next)
				review, _ := f.review(3, next)
				require.ErrorIs(t, review.Close(ctx), writerslot.ErrTransitionRefused)
			}
		})
	}
}

type missingPod struct{ pods }

func (missingPod) Exited(context.Context, string, string) (writerslot.PodObservation, error) {
	return writerslot.PodObservation{}, errors.New("pod evidence unavailable")
}

// Supply the last actual state pull before Started. The recovery runner
// checks the backend again before doing anything with it.
type recoveryBackend struct {
	roleBackend
	head writerslot.StateHead
}

func (b recoveryBackend) Config(ctx context.Context, run tofurun.RunInfo) (tofurun.BackendConfig, error) {
	if err := b.mgr.VerifyRecoveryStart(ctx, run.RunUID, b.head); err != nil {
		return tofurun.BackendConfig{}, err
	}
	return b.roleBackend.Config(ctx, run)
}

func TestFleetPGDestroyRecovery(t *testing.T) {
	for _, fault := range []string{"lost completion", "errored operation"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			f := createCluster(t)
			f.teardown()
			run := runUID(2)
			var head writerslot.StateHead
			if fault == "lost completion" {
				s, approval := f.review(2, destroyRequest)
				result, err := s.Apply(ctx, approval)
				require.NoError(t, err)
				head = writerslot.StateHead{Lineage: result.Head.Lineage, Serial: result.Head.Serial}
				f.fence.cfg.Pods = missingPod{}
				require.ErrorContains(t, s.Close(ctx), "pod evidence unavailable")
				f.check(writerslot.LifecycleTearingDown, writerslot.StateHeld, true)
				f.fence.cfg.Pods = pods{}
				require.NoError(t, f.mgr.Resume(ctx, run, nil, errors.New("pod lost")))
				require.NoError(t, f.mgr.Doubt(ctx, run, "still missing"))
				f.check(writerslot.LifecycleTearingDown, writerslot.StateUncertain, true)
				f.observe(listing{absent: true})
			} else {
				head = f.applyDestroy()
				f.observe(listing{absent: true, op: writerslot.OpDone, code: "failed"})
				require.ErrorIs(t, f.mgr.FinishFakeDestroy(ctx, run, head), writerslot.ErrQuarantined)
				f.check(writerslot.LifecycleTearingDown, writerslot.StateQuarantined, true)
				require.NoError(t, f.mgr.ResolveOperation(ctx, clusterA, "delete", writerslot.ResolutionReconciled))
			}

			proof := writerslot.Proof{Cloud: writerslot.CloudCut{Proof: writerslot.ProofTermination},
				State: writerslot.StateCut{Method: writerslot.CutProcessTerminated}}
			require.ErrorIs(t, f.mgr.Prove(ctx, run, proof), writerslot.ErrProofRefused)
			proof.Cloud.Pod, _ = (pods{}).Exited(ctx, run, "pod-"+run)
			require.NoError(t, f.mgr.Prove(ctx, run, proof))
			f.check(writerslot.LifecycleTearingDown, writerslot.StateExcluded, true)
			require.NoError(t, f.mgr.DropStateRole(ctx, run))
			recoverUID := runUID(3)
			recovery, err := f.runner.Open(ctx, tofurun.OpenParams{
				ClusterUID: clusterA, RunUID: recoverUID, RequestID: reqID, Kind: tofurun.KindRecover,
				ModuleDir: tofutest.Root(t, "fakecloud"),
				Backend:   recoveryBackend{roleBackend{t: t, mgr: f.mgr, env: f.env}, head},
			})
			require.NoError(t, err)
			plan, err := recovery.Plan(ctx)
			require.NoError(t, err)
			require.Equal(t, tofurun.StateHead{Lineage: head.Lineage, Serial: head.Serial}, plan.Head)
			require.False(t, plan.HasChanges)
			require.NoError(t, recovery.Close(ctx))
			require.NoError(t, f.mgr.DropStateRole(ctx, recoverUID))
			require.NoError(t, f.mgr.FinishRecovery(ctx, recoverUID, writerslot.LockAbsent))
			f.check(writerslot.LifecycleTearingDown, writerslot.StateFree, false)
			_, err = f.openRequest(4, tofurun.KindDestroy, destroyRequest, nil)
			var prior *writerslot.ExistingDestroy
			require.ErrorAs(t, err, &prior)
			require.False(t, f.roleExists(4))
		})
	}
}
