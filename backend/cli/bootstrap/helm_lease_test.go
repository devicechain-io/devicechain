// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestApplyReleaseChecksTheLeaseAgainBeforePruningCredentials(t *testing.T) {
	for _, takeover := range []bool{false, true} {
		name := "held lease"
		if takeover {
			name = "taken over after the restart check"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				st, typed := helmLeaseFixture(t)
				rollOTADeployments(t, typed, st)
				st.SparkplugSourcesGiven = true
				st.SparkplugSources = []SparkplugSource{
					{Tenant: "plant", Broker: SparkplugBroker{URL: "tcp://broker:1883", Password: "keep"}},
					{Tenant: "plant", Broker: SparkplugBroker{URL: "tcp://broker:1883", Password: "old"}},
				}
				_, _, err := syncSparkplugBrokerSecret(ctx, typed, st)
				require.NoError(t, err)
				st.SparkplugSources = st.SparkplugSources[:1]

				stamps, err := areaMintCredentialStamps(ctx, typed, st)
				require.NoError(t, err)
				previous := map[string]interface{}{}
				withAreaMintCredentialStamps(previous, stamps)

				now := time.Now()
				lease := heldLease(testClaimNS, "upgrader", st.Instance, now, "1")
				leases := fake.NewClientset(lease)
				st.Claim = &Claim{client: leases, ns: testClaimNS, holder: "upgrader", lastHeld: now}
				submitted := false
				afterSubmitReads := 0
				leases.PrependReactor("get", "leases", func(clienttesting.Action) (bool, runtime.Object, error) {
					if !submitted {
						return false, nil, nil
					}
					afterSubmitReads++
					if takeover && afterSubmitReads == 1 {
						// The restart fence sees the final read made under the old Lease.
						// A successful release does its own restarts, so no patch is needed here.
						next := heldLease(testClaimNS, "successor", st.Instance, now, "2")
						require.NoError(t, leases.Tracker().Update(coordinationv1.SchemeGroupVersion.WithResource("leases"), next, testClaimNS))
						return true, lease.DeepCopy(), nil
					}
					return false, nil, nil
				})

				err = applyRelease(ctx, typed, st, previous, nil, instanceConfigSecretSet{}, map[string]interface{}{},
					func(context.Context, map[string]interface{}) error { submitted = true; return nil })
				require.True(t, submitted, "Helm submission was skipped")
				if takeover {
					require.ErrorIs(t, err, ErrClaimLost)
					require.ErrorContains(t, err, "stopping before removing credentials the earlier release referenced")
				} else {
					require.NoError(t, err)
				}
				secret, err := typed.CoreV1().Secrets(InstanceNamespace(st.Instance)).Get(ctx,
					sparkplugBrokerSecretName(st.Instance), metav1.GetOptions{})
				require.NoError(t, err)
				credentials := secretValues(secret)
				require.Equal(t, "keep", credentials[sparkplugPasswordEnv(1)])
				old, found := credentials[sparkplugPasswordEnv(2)]
				require.Equal(t, takeover, found, "the obsolete credential must survive exactly when the Lease is lost")
				if takeover {
					require.Equal(t, "old", old)
				}
			})
		})
	}
}

func TestApplyReleaseReturnsAtTheRestartFenceAfterHelmFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		st, typed := helmLeaseFixture(t)
		rollOTADeployments(t, typed, st)
		const area = "automation"
		st.mintedAreaLogins = map[string]bool{area: true}
		ns := InstanceNamespace(st.Instance)
		dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: area, Namespace: ns}}
		dep.Spec.Template.Annotations = map[string]string{areaDatabaseGenerationAnnotation: "old-generation"}
		_, err := typed.AppsV1().Deployments(ns).Create(ctx, dep, metav1.CreateOptions{})
		require.NoError(t, err)

		now := time.Now()
		leases := fake.NewClientset(heldLease(testClaimNS, "upgrader", st.Instance, now, "1"))
		st.Claim = &Claim{client: leases, ns: testClaimNS, holder: "upgrader", lastHeld: now}
		helmErr := errors.New("helm: pre-upgrade hook failed")
		err = applyRelease(ctx, typed, st, nil, nil, instanceConfigSecretSet{}, map[string]interface{}{},
			func(context.Context, map[string]interface{}) error {
				stealLease(t, leases, testClaimNS, "successor")
				return helmErr
			})
		require.ErrorIs(t, err, helmErr)
		require.ErrorIs(t, err, ErrClaimLost)
		require.ErrorContains(t, err, "stopping before restarting areas on their new database logins")
		require.Equal(t, 1, strings.Count(err.Error(), ErrClaimLost.Error()), "only the enclosing restart fence should report a loss")
		for _, action := range typed.Actions() {
			require.False(t, action.Matches("patch", "deployments"), "the fenced run attempted a Deployment restart")
		}
	})
}

func helmLeaseFixture(t *testing.T) (*State, *fake.Clientset) {
	t.Helper()
	st := mintState(t)
	st.Values["secretsRootKey"] = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	typed := uidAssigningClientset()
	ns := InstanceNamespace(st.Instance)
	owner := instanceOwner(st.Instance, st.InstanceUID)
	areas, err := mintCredentialSubjects(st, true)
	require.NoError(t, err)
	for _, area := range areas {
		require.NoError(t, writeOwnedSecret(t.Context(), typed, owner, ownedSecret{
			Name: areaMintSecretName(st.Instance, area), Namespace: ns,
			Data: map[string]string{areaMintCredentialKey: strings.Repeat("a", 64)},
		}, time.Now))
	}
	need, err := instanceConnectionNeed(st)
	require.NoError(t, err)
	for _, login := range append(need.Areas, areaLimit{Area: tenantPurgeLogin}) {
		require.NoError(t, writeOwnedSecret(t.Context(), typed, owner, ownedSecret{
			Name: areaDatabaseSecretName(st.Instance, login.Area), Namespace: ns,
			Annotations: map[string]string{areaDatabaseGenerationAnnotation: "new-generation"},
			Data:        map[string]string{secretKeyPassword: "fixture-password"},
		}, time.Now))
	}
	return st, typed
}

// rollOTADeployments adds the Deployments a run waits on to confirm the hosted callers' credentials
// reached their recipients, rolled out and ready.
func rollOTADeployments(t *testing.T, typed *fake.Clientset, st *State) {
	t.Helper()
	for _, area := range []string{"user-management", "device-management", "notification-management"} {
		if _, err := typed.AppsV1().Deployments(InstanceNamespace(st.Instance)).Get(t.Context(), area, metav1.GetOptions{}); err == nil {
			continue
		}
		_, err := typed.AppsV1().Deployments(InstanceNamespace(st.Instance)).Create(t.Context(),
			rolledDeployment(InstanceNamespace(st.Instance), area, 2, rolloutDone), metav1.CreateOptions{})
		require.NoError(t, err)
	}
}
