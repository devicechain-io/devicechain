// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-exec/tfexec"
	tfjson "github.com/hashicorp/terraform-json"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func cert(name, secret string, ownedByGateway bool, ready string) unstructured.Unstructured {
	u := unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "cert-manager.io/v1", "kind": "Certificate",
		"metadata": map[string]interface{}{"name": name, "namespace": "dci-prod"},
		"spec":     map[string]interface{}{"secretName": secret},
	}}
	if ownedByGateway {
		yes := true
		u.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "gateway.networking.k8s.io/v1", Kind: "Gateway",
			Name: instanceGatewayName, Controller: &yes}})
	}
	if ready != "" {
		_ = unstructured.SetNestedSlice(u.Object, []interface{}{map[string]interface{}{"type": "Ready", "status": ready, "message": "waiting"}}, "status", "conditions")
	}
	return u
}

// 🔴 A CERTIFICATE UNDER THE RIGHT NAME IS NOT THE GATEWAY'S. One controlled by the Ingress (or by
// nothing) and Ready is what cert-manager's Gateway support refuses to adopt, and it never comes
// back to it.
func TestGatewayCertificateState(t *testing.T) {
	const secret = "devicechain-tls-gateway"
	ok, why := gatewayCertificateState([]unstructured.Unstructured{cert("gw", secret, true, "True")}, secret)
	if !ok {
		t.Fatalf("a Ready Certificate controlled by the Gateway was refused: %s", why)
	}
	for name, certs := range map[string][]unstructured.Unstructured{
		"none at all":               nil,
		"another Secret's":          {cert("other", "something-else", true, "True")},
		"not controlled by it":      {cert("devicechain-tls", secret, false, "True")},
		"controlled but not Ready":  {cert("gw", secret, true, "False")},
		"controlled, no status yet": {cert("gw", secret, true, "")},
	} {
		if ok, why := gatewayCertificateState(certs, secret); ok || why == "" {
			t.Errorf("%s: accepted, or refused without a reason (ok=%v why=%q)", name, ok, why)
		}
	}
	if _, why := gatewayCertificateState([]unstructured.Unstructured{cert("devicechain-tls", secret, false, "True")}, secret); !strings.Contains(why, "delete certificate") {
		t.Errorf("a foreign Certificate's refusal does not say how to clear it: %s", why)
	}
}

func TestWaitForGatewayCertificate(t *testing.T) {
	prevT, prevP := gatewayCertTimeout, gatewayCertPoll
	gatewayCertTimeout, gatewayCertPoll = 50*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { gatewayCertTimeout, gatewayCertPoll = prevT, prevP })

	st := compactState(false)
	st.Instance = "prod"
	st.GatewayTLSSecret = "devicechain-tls-gateway"
	issued := map[string]string{"cert-manager.io/cluster-issuer": "letsencrypt"}
	gw := gwObj("dci-prod", issued, "devicechain-tls-gateway")

	good := cert("gw", "devicechain-tls-gateway", true, "True")
	if err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(gw, &good), st); err != nil {
		t.Fatalf("a Ready Gateway Certificate was waited on in vain: %v", err)
	}
	// Negative control: the same cluster, with the Certificate the Ingress owns instead.
	foreign := cert("devicechain-tls", "devicechain-tls-gateway", false, "True")
	err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(gw, &foreign), st)
	if err == nil || !strings.Contains(err.Error(), "not controlled by the Gateway") {
		t.Fatalf("a Certificate the Gateway does not control passed the gate: %v", err)
	}
	// Nothing expected: the Gateway asks cert-manager for nothing, names no Secret, is not
	// there, or is not the front end.
	for name, tc := range map[string]struct {
		objs   []*unstructured.Unstructured
		mutate func(*State)
	}{
		"an operator-supplied Secret": {objs: []*unstructured.Unstructured{gwObj("dci-prod", nil, "devicechain-tls-gateway")}},
		"no https Secret":             {objs: []*unstructured.Unstructured{gwObj("dci-prod", issued, "")}},
		"no Gateway":                  {},
	} {
		c := *st
		if tc.mutate != nil {
			tc.mutate(&c)
		}
		if err := waitForGatewayCertificate(t.Context(), newFakeCertDynamic(tc.objs...), &c); err != nil {
			t.Errorf("%s: waited for a certificate nothing was to issue: %v", name, err)
		}
	}
}

// ---------------------------------------------------------------------------
// A re-apply that would drop Traefik is refused before it is applied
// ---------------------------------------------------------------------------

type fakeClusterPlanner struct {
	state *tfjson.State
	plan  *tfjson.Plan
	plans int
}

func (f *fakeClusterPlanner) Show(context.Context, ...tfexec.ShowOption) (*tfjson.State, error) {
	return f.state, nil
}

func (f *fakeClusterPlanner) Plan(_ context.Context, opts ...tfexec.PlanOption) (bool, error) {
	f.plans++
	return true, nil
}

func (f *fakeClusterPlanner) ShowPlanFile(context.Context, string, ...tfexec.ShowOption) (*tfjson.Plan, error) {
	return f.plan, nil
}

// newFakeCertDynamic is a dynamic client holding the Certificates, Gateways and Secrets given.
// Every Certificate with no Secret of its own among them gets one holding a leaf signed by a CA
// and that CA's ca.crt, which is what an instance whose issuer worked has.
func newFakeCertDynamic(objs ...*unstructured.Unstructured) dynamic.Interface {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			certificateGVR: "CertificateList", gatewayGVR: "GatewayList", secretGVR: "SecretList"})
	gvrOf := map[string]schema.GroupVersionResource{"Gateway": gatewayGVR, "Secret": secretGVR}
	have := map[string]bool{}
	// Created by hand: the tracker would guess "gatewaies" for a Gateway.
	for _, o := range objs {
		gvr, ok := gvrOf[o.GetKind()]
		if !ok {
			gvr = certificateGVR
		}
		if o.GetKind() == "Secret" {
			have[o.GetNamespace()+"/"+o.GetName()] = true
		}
		if _, err := dyn.Resource(gvr).Namespace(o.GetNamespace()).Create(context.Background(), o, metav1.CreateOptions{}); err != nil {
			panic(err)
		}
	}
	for _, o := range objs {
		if o.GetKind() != "Certificate" {
			continue
		}
		name, _, _ := unstructured.NestedString(o.Object, "spec", "secretName")
		if name == "" || have[o.GetNamespace()+"/"+name] {
			continue
		}
		have[o.GetNamespace()+"/"+name] = true
		if _, err := dyn.Resource(secretGVR).Namespace(o.GetNamespace()).Create(context.Background(),
			issuedSecret(o.GetNamespace(), name, goodIssuedMaterial()), metav1.CreateOptions{}); err != nil {
			panic(err)
		}
	}
	return dyn
}

func stateWithTraefik() *tfjson.State {
	return &tfjson.State{Values: &tfjson.StateValues{RootModule: &tfjson.StateModule{
		ChildModules: []*tfjson.StateModule{{Resources: []*tfjson.StateResource{{Address: traefikAddress}}}},
	}}}
}

func planDeleting(addresses ...string) *tfjson.Plan {
	p := &tfjson.Plan{}
	for _, a := range addresses {
		p.ResourceChanges = append(p.ResourceChanges, &tfjson.ResourceChange{Address: a,
			Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete}}})
	}
	return p
}

func TestTraefikDeletions(t *testing.T) {
	got := traefikDeletions(planDeleting("module.traefik[0].helm_release.traefik", "module.cnpg[0].helm_release.cnpg", "module.gateway_api_crds[0].x"))
	if !slices.Equal(got, []string{"module.traefik[0].helm_release.traefik", "module.gateway_api_crds[0].x"}) {
		t.Errorf("deletions = %v", got)
	}
	update := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{{Address: "module.traefik[0].helm_release.traefik",
		Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionUpdate}}}}}
	if got := traefikDeletions(update); len(got) != 0 {
		t.Errorf("an update of Traefik was counted as dropping it: %v", got)
	}
	replace := &tfjson.Plan{ResourceChanges: []*tfjson.ResourceChange{{Address: "module.traefik[0].helm_release.traefik",
		Change: &tfjson.Change{Actions: tfjson.Actions{tfjson.ActionDelete, tfjson.ActionCreate}}}}}
	if got := traefikDeletions(replace); len(got) != 1 {
		t.Errorf("a replacement of Traefik (a window with no controller) was not counted: %v", got)
	}
}

func TestADropOfTraefikIsRefusedBeforeTheApply(t *testing.T) {
	// A root whose state does not hold Traefik is never planned for the check: the fresh install pays nothing.
	f := &fakeClusterPlanner{state: &tfjson.State{}}
	if err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_traefik=true"}); err != nil {
		t.Fatal(err)
	}
	if f.plans != 0 {
		t.Errorf("a fresh cluster was planned %d time(s) for a check that cannot fire", f.plans)
	}
	// Traefik in the state, and a plan that removes it: refused, naming what goes, before any apply.
	f = &fakeClusterPlanner{state: stateWithTraefik(), plan: planDeleting("module.traefik[0].helm_release.traefik")}
	err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_traefik=true"})
	if err == nil || !strings.Contains(err.Error(), "module.traefik[0].helm_release.traefik") || f.plans != 1 {
		t.Fatalf("a plan dropping the only controller was not refused (plans=%d): %v", f.plans, err)
	}
	// Control: the same state and a plan that leaves it alone passes.
	f = &fakeClusterPlanner{state: stateWithTraefik(), plan: planDeleting("module.nats[0].x")}
	if err := refuseAnApplyThatDropsTraefik(t.Context(), f, t.TempDir(), []string{"enable_traefik=true"}); err != nil {
		t.Errorf("a plan that keeps Traefik was refused: %v", err)
	}
}
