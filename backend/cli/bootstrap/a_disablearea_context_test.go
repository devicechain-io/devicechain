// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/api/v1beta1"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestSettledDisableRechecksTheExplicitContextUnderClaim(t *testing.T) {
	const ns = "devicechain-system"
	st := &State{Instance: "i", KubeContext: testKubeContext, AreaChange: &AreaChange{Removed: "automation", Settled: true}}
	name := helmReleaseNameFor(st.Instance)
	current, _ := inMemoryHelm(t, deviceChainRelease(name, st.Instance))
	explicit, store := inMemoryHelm(t, deviceChainRelease(name, st.Instance))
	stubKubeContexts(t, "current")
	oldHelm, oldClients, oldAcquire, oldRequire := helmActionConfigFor, claimClientsFor, acquireClaimFor, requireOperatorFor
	t.Cleanup(func() {
		helmActionConfigFor, claimClientsFor, acquireClaimFor, requireOperatorFor = oldHelm, oldClients, oldAcquire, oldRequire
	})
	helmActionConfigFor = func(kubeContext string) (*action.Configuration, error) {
		switch kubeContext {
		case testKubeContext:
			return explicit, nil
		case "current":
			return current, nil
		default:
			t.Fatalf("unexpected Helm context %q", kubeContext)
			return nil, nil
		}
	}
	if err := precheckPendingRelease(st); err != nil {
		t.Fatalf("first check refused a deployed release: %v", err)
	}

	// Only the target cluster changes between the first check and the recheck.
	typed := kubefake.NewSimpleClientset()
	claimClientsFor = func(string) (string, kubernetes.Interface, error) { return ns, typed, nil }
	requireOperatorFor = func(context.Context, string, string, string) error { return nil }
	acquireClaimFor = func(ctx context.Context, kube kubernetes.Interface, ns, instance, kubeContext string) (*Claim, error) {
		claim, err := AcquireClaim(ctx, kube, ns, instance, kubeContext)
		if err != nil {
			return nil, err
		}
		pending := deviceChainRelease(name, instance)
		pending.Version, pending.Info.Status = 2, release.StatusPendingUpgrade
		if err := store.Create(pending); err != nil {
			giveBackUpgradeClaim(ctx, claim)
			t.Fatal(err)
		}
		return claim, nil
	}
	finished, err := runSettledAreaRemoval(t.Context(), st, typed,
		func(ctx context.Context) (*Claim, error) {
			return takeSettledRemovalClaim(ctx, testKubeContext, st, localProvider{}, ClusterBinding{KubeContext: testKubeContext})
		},
		func(context.Context) (*v1beta1.Instance, error) {
			return nil, errors.New("reached the declaration read despite the pending release")
		})
	if !finished || err == nil || !strings.Contains(err.Error(), "Recover forward") || !strings.Contains(err.Error(), "at revision 2") {
		t.Errorf("settled disable = %v, %v, want refusal for pending revision 2 in %s", finished, err, testKubeContext)
	}
	for _, a := range typed.Actions() {
		if v := a.GetVerb(); v != "get" && v != "list" && a.GetResource().Resource != "leases" {
			t.Errorf("refused cleanup performed %s on %s", v, a.GetResource().Resource)
		}
	}
	if _, err := typed.CoordinationV1().Leases(ns).Get(t.Context(), claimLeaseName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("refused cleanup did not release the claim: %v", err)
	}
}
