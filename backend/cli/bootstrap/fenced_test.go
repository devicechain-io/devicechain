// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dcctl/backup"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// Reclaim after a successful boundary check, then hide the takeover behind
// a failed GET. CheckHeld still passes, so only a strict fence can stop us.
func recoveryWriters(t *testing.T) (*Writers, func()) {
	t.Helper()
	cs := fake.NewClientset(heldLease(testClaimNS, "ours", "prod", time.Now(), "1"))
	claim := testClaim(cs, testClaimNS, "ours")
	w, err := newWriters(t.Context(), claim)
	require.NoError(t, err)
	return w, func() {
		t.Helper()
		require.NoError(t, claim.CheckHeld(t.Context()))
		stealLease(t, cs, testClaimNS, "successor")
		breakVerb(cs, "get").Store(true)
		require.NoError(t, claim.CheckHeld(t.Context()))
	}
}

func TestWritersRequireLiveClaim(t *testing.T) {
	ctx := t.Context()
	cs := fake.NewClientset(heldLease(testClaimNS, "successor", "prod", time.Now(), "1"))
	for _, claim := range []*Claim{nil, {}, testClaim(cs, testClaimNS, "ours")} {
		w, err := newWriters(ctx, claim)
		require.Error(t, err)
		require.Nil(t, w)
	}
	zero := &Writers{}
	require.Error(t, zero.Attempt(ctx, "write", 0, func(context.Context) error {
		t.Fatal("zero Writers dispatched a write")
		return nil
	}))
}

func TestWritersRequireRemainingWindow(t *testing.T) {
	ctx := t.Context()
	cs := fake.NewClientset(heldLease(testClaimNS, "ours", "prod", time.Now(), "1"))
	w, err := newWriters(ctx, testClaim(cs, testClaimNS, "ours"))
	require.NoError(t, err)
	const window = 15 * time.Second
	calls := 0
	write := func(ctx context.Context) error {
		calls++
		until, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(until), window)
		return nil
	}
	require.NoError(t, w.Attempt(ctx, "bounded", window, write))
	ageLeaseRenewal(t, cs, claimLeaseDuration-time.Second)
	refuseLeaseUpdates(cs)
	require.ErrorContains(t, w.Attempt(ctx, "bounded", window, write), "bounded")
	require.Error(t, w.Attempt(ctx, "bounded", -1, write))
	require.Equal(t, 1, calls)
}

func TestHeldDeclarationRechecksAfterRead(t *testing.T) {
	for _, verb := range []string{"create", "update"} {
		t.Run(verb, func(t *testing.T) {
			w, revoke := recoveryWriters(t)
			dyn := declarationClient()
			if verb == "update" {
				inst, err := instanceToUnstructured(&dcv1beta1.Instance{
					ObjectMeta: metav1.ObjectMeta{Name: "prod", Annotations: map[string]string{recoveryHoldAnnotation: "held"}},
					Spec:       desiredSpec(),
				})
				require.NoError(t, err)
				dyn = declarationClient(inst)
			}
			dyn.PrependReactor("get", "instances", func(k8stesting.Action) (bool, runtime.Object, error) {
				revoke()
				return false, nil, nil
			})
			err := writeInstanceDecl(t.Context(), dyn, "prod", desiredSpec(), "v", dcv1beta1.PhaseBootstrapping, markLive, w)
			for _, a := range dyn.Actions() {
				require.Equal(t, "get", a.GetVerb(), "declaration write reached the API")
			}
			require.ErrorContains(t, err, "writing the held instance declaration")
		})
	}
}

func TestRecoveryRechecksEachPVC(t *testing.T) {
	w, revoke := recoveryWriters(t)
	typed := fake.NewSimpleClientset()
	creates := 0
	typed.PrependReactor("create", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		creates++
		if creates == 1 {
			revoke()
		}
		return false, nil, nil
	})
	st := &State{Instance: "prod", InstanceUID: "uid"}
	pvc := "apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  namespace: %s\n  name: "
	doc := fmt.Sprintf(pvc, InstanceNamespace(st.Instance))
	err := stageRecoveryBlobClaims(t.Context(), w, typed, st, doc+"a\n---\n"+doc+"b\n")
	require.Equal(t, 1, creates, "second PVC reached the API")
	require.ErrorContains(t, err, "creating recovery volume claim")
}

func TestRecoveryRecordRequiresLiveClaim(t *testing.T) {
	w, revoke := recoveryWriters(t)
	typed := fake.NewSimpleClientset()
	revoke()
	err := createRecoveryRecord(t.Context(), w, typed, "ns", "uid", "generation")
	require.Empty(t, typed.Actions())
	require.ErrorContains(t, err, "creating the stream recovery record")
}

func TestRecoveryJournalRechecksAfterGeneration(t *testing.T) {
	w, revoke := recoveryWriters(t)
	replicas := int32(1)
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: natsStatefulSetName, Namespace: "ns", UID: "broker"},
		Spec: appsv1.StatefulSetSpec{Replicas: &replicas, VolumeClaimTemplates: []corev1.PersistentVolumeClaim{
			{ObjectMeta: metav1.ObjectMeta{Name: "data"}},
		}},
		Status: appsv1.StatefulSetStatus{ReadyReplicas: 1},
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data-" + sts.Name + "-0", Namespace: "ns", UID: "store"},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: "volume"},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: recoveryRecordName, Namespace: "ns"}, Data: map[string]string{"instance": "uid"}}
	typed := fake.NewSimpleClientset(sts, pvc, record)
	generation, err := recoveryBrokerGeneration(t.Context(), typed, "ns")
	require.NoError(t, err)
	save := recoveryJournalSaver(t.Context(), w, typed, record, generation)
	typed.PrependReactor("get", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		revoke()
		return false, nil, nil
	})
	err = save(backup.StreamJournal{Set: "backup"})
	for _, a := range typed.Actions() {
		require.Equal(t, "get", a.GetVerb(), "journal update reached the API")
	}
	require.ErrorContains(t, err, "updating the stream recovery journal")
}

func TestCheckpointRechecksEveryMutation(t *testing.T) {
	steps := []string{"pg_create_restore_point", "dc_stream_checkpoint_marker", "pg_switch_wal"}
	for stop := 0; stop <= len(steps); stop++ {
		t.Run(fmt.Sprintf("after-%d", stop), func(t *testing.T) {
			w, revoke := recoveryWriters(t)
			if stop == 0 {
				revoke()
			}
			calls := 0
			run := func(_ context.Context, sql ...string) (string, error) {
				require.Less(t, calls, stop, "SQL reached the primary after reclaim: %v", sql)
				require.Contains(t, sql[0], steps[calls])
				for _, later := range steps[calls+1:] {
					require.NotContains(t, strings.Join(sql, " "), later)
				}
				calls++
				if calls == stop && stop < len(steps) {
					revoke()
				}
				return []string{"lsn\ntime", "file|size", "switch"}[calls-1], nil
			}
			raw, err := writeCheckpointSQL(t.Context(), w, run, "cut")
			require.Equal(t, stop, calls)
			if stop < len(steps) {
				require.ErrorContains(t, err, "stopping before")
			} else {
				require.NoError(t, err)
				require.Equal(t, "lsn\ntime\nfile|size\nswitch", raw)
			}
		})
	}
}

func TestRecoverySecretWritesRecheckAfterRead(t *testing.T) {
	for _, tc := range []struct {
		path   string
		update bool
	}{
		{"login", false}, {"login", true},
		{"config", false}, {"config", true},
		{"automation", false}, {"automation", true},
		{"root", false},
	} {
		t.Run(fmt.Sprintf("%s/update=%t", tc.path, tc.update), func(t *testing.T) {
			w, revoke := recoveryWriters(t)
			st := &State{Instance: "prod", InstanceUID: "uid", Claim: w.fence.(claimFence).claim,
				Values: map[string]string{"secretsRootKey": testRootKey}}
			ns := InstanceNamespace(st.Instance)
			var set instanceConfigSecretSet
			var name string
			switch tc.path {
			case "login":
				name = recoveryRecordName
			case "config":
				name = "config"
				set.Secrets = []ownedSecret{{Name: name, Namespace: ns}}
			case "automation":
				name = intentEventKeysSecretName(st.Instance)
				set.RuntimeChecksums = map[string]string{"automation": "checksum"}
			case "root":
				name = rootKeySecretName(st.Instance)
			}
			typed := fake.NewSimpleClientset()
			if tc.update {
				obj := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
				setAnnotations(obj, instanceOwner(st.Instance, st.InstanceUID), time.Now().Format(mintedAtTimeFormat))
				typed = fake.NewSimpleClientset(obj)
			}
			typed.PrependReactor("get", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if a.(k8stesting.GetAction).GetName() == name {
					revoke()
				}
				return false, nil, nil
			})
			var err error
			if tc.path == "login" {
				err = writeRecoveryLogin(t.Context(), typed, st)
			} else {
				err = writeInstanceConfigSecrets(t.Context(), typed, st, set, w)
			}
			for _, a := range typed.Actions() {
				require.Equal(t, "get", a.GetVerb(), "Secret write reached the API")
			}
			require.ErrorContains(t, err, "recovery Secret "+name)
		})
	}
}
