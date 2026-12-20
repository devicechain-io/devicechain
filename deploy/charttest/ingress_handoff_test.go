// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// ingressLister answers the discovery and list calls a render makes against a cluster holding
// the given Ingress objects and nothing else. A Secret read finds
// nothing, as on a cluster that has no such Secret yet.
type ingressLister struct {
	t     *testing.T
	items []networkingv1.Ingress
	// forbidden answers every networking.k8s.io call with 403, as a release identity that may not
	// list Ingress objects would be answered.
	forbidden bool
}

func (l ingressLister) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := http.StatusOK, ""
	if l.forbidden && strings.HasPrefix(req.URL.Path, "/apis/networking.k8s.io") {
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Forbidden","code":403}`))}, nil
	}
	switch p := req.URL.Path; {
	case p == "/api/v1":
		body = `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"secrets","kind":"Secret","namespaced":true}]}`
	case p == "/apis/networking.k8s.io/v1":
		body = `{"kind":"APIResourceList","groupVersion":"networking.k8s.io/v1","resources":[{"name":"ingresses","kind":"Ingress","namespaced":true}]}`
	case p == "/apis/networking.k8s.io/v1/ingresses" || strings.HasSuffix(p, "/ingresses"):
		list := networkingv1.IngressList{
			TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressList"},
			Items:    []networkingv1.Ingress{},
		}
		for _, ing := range l.items {
			if p == "/apis/networking.k8s.io/v1/ingresses" || p == "/apis/networking.k8s.io/v1/namespaces/"+ing.Namespace+"/ingresses" {
				list.Items = append(list.Items, ing)
			}
		}
		data, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		body = string(data)
	case strings.HasPrefix(p, "/api/v1/namespaces/dci-devicechain/secrets"):
		if p == "/api/v1/namespaces/dci-devicechain/secrets" {
			body = `{"apiVersion":"v1","kind":"SecretList","items":[]}`
		} else {
			status = http.StatusNotFound
			body = `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"NotFound","code":404}`
		}
	default:
		l.t.Errorf("unexpected Kubernetes lookup %s", p)
		return nil, fmt.Errorf("unexpected Kubernetes lookup")
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body))}, nil
}

func liveIngress(name, namespace string) networkingv1.Ingress {
	return networkingv1.Ingress{
		TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
	}
}

func renderAgainstIngresses(t *testing.T, input string, live []networkingv1.Ingress, offline bool) (map[string]string, error) {
	t.Helper()
	return renderIngressCase(t, input, live, offline, true, false)
}

func renderIngressCase(t *testing.T, input string, live []networkingv1.Ingress, offline, upgrade, forbidden bool) (map[string]string, error) {
	t.Helper()
	ch, err := loader.LoadDir("../helm/devicechain")
	if err != nil {
		t.Fatal(err)
	}
	vals, err := chartutil.ReadValues([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	data, err := chartutil.ToRenderValues(ch, vals, chartutil.ReleaseOptions{Name: "test", Namespace: "default", IsUpgrade: upgrade}, nil)
	if err != nil {
		return nil, err
	}
	if offline {
		return engine.Render(ch, data)
	}
	return engine.RenderWithClient(ch, data, &rest.Config{Host: "https://kubernetes.invalid", Transport: ingressLister{t: t, items: live, forbidden: forbidden}})
}

const handoffBase = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"

// The chart no longer renders the Ingress objects an earlier release did, so applying it prunes
// them. Whatever applies the chart (dcctl, or Helm by hand) must not delete a route that still
// serves the host unless the operator said the routes may go.
func TestTheChartRefusesToPruneLiveIngressesUnlessToldTo(t *testing.T) {
	owned := liveIngress("devicechain", "dci-devicechain")
	owned.Annotations = map[string]string{"meta.helm.sh/release-name": "test", "meta.helm.sh/release-namespace": "default"}
	foreign := liveIngress("devicechain", "dci-devicechain")
	foreign.Annotations = map[string]string{"meta.helm.sh/release-name": "test", "meta.helm.sh/release-namespace": "elsewhere"}
	// The v1.18.0 chart used these names across its profiles. Share links use
	// the API and frontend Ingresses, and updates use their own hosts.
	legacy := []networkingv1.Ingress{
		liveIngress("devicechain-api", "dci-devicechain"),
		liveIngress("devicechain-integrations", "dci-devicechain"),
		liveIngress("devicechain-update-download", "dci-devicechain"),
		liveIngress("devicechain-update-upload", "dci-devicechain"),
		liveIngress("devicechain-web", "dci-devicechain"),
		liveIngress("devicechain-wellknown", "dci-devicechain"),
	}
	legacy[3].Annotations = foreign.Annotations
	for _, tc := range []struct {
		name    string
		input   string
		live    []networkingv1.Ingress
		offline bool
		refusal []string
	}{
		{name: "owned Ingress, no acknowledgement", input: handoffBase, live: []networkingv1.Ingress{owned}, refusal: []string{"devicechain in namespace dci-devicechain"}},
		{name: "legacy names with missing or drifted annotations", input: handoffBase, live: legacy, refusal: []string{
			"devicechain-api, devicechain-integrations, devicechain-update-download, devicechain-update-upload, devicechain-web, devicechain-wellknown",
		}},
		{name: "legacy name, acknowledged", input: handoffBase + "ingress:\n  removeLegacyRoutes: true\n", live: legacy},
		{name: "offline render sees none", input: handoffBase, offline: true},
		{name: "empty cluster", input: handoffBase, live: nil},
		{name: "another release's Ingress", input: handoffBase, live: []networkingv1.Ingress{foreign}},
		{name: "similar name in the instance namespace", input: handoffBase, live: []networkingv1.Ingress{liveIngress("devicechain-api-extra", "dci-devicechain")}},
		{name: "legacy name in another instance namespace", input: handoffBase, live: []networkingv1.Ingress{liveIngress("devicechain-api", "dci-other")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderAgainstIngresses(t, tc.input, tc.live, tc.offline)
			switch {
			case len(tc.refusal) == 0 && err != nil:
				t.Fatalf("must render: %v", err)
			case len(tc.refusal) != 0 && err == nil:
				t.Fatal("rendered over a live Ingress Helm would prune")
			case len(tc.refusal) != 0:
				for _, want := range append(tc.refusal, "ingress.removeLegacyRoutes=true", "--drop-legacy-ingress") {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("refusal does not say %q:\n%v", want, err)
					}
				}
				if strings.Contains(err.Error(), "ADR") {
					t.Errorf("refusal cites an ADR: %v", err)
				}
			}
		})
	}
}

// The guard reads Ingress objects only when it can matter: an upgrade that has not acknowledged the
// removal. A fresh install, and an acknowledged upgrade, never list them, so an identity that
// may not list Ingress objects can still install and can still run the checked drop.
func TestTheGuardListsIngressesOnlyOnAnUnacknowledgedUpgrade(t *testing.T) {
	ack := handoffBase + "ingress:\n  removeLegacyRoutes: true\n"
	for _, tc := range []struct {
		name    string
		input   string
		upgrade bool
		reads   bool
	}{
		{"fresh install", handoffBase, false, false},
		{"acknowledged upgrade", ack, true, false},
		{"unacknowledged upgrade", handoffBase, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderIngressCase(t, tc.input, nil, false, tc.upgrade, true)
			if tc.reads && err == nil {
				t.Error("an unacknowledged upgrade did not read the Ingress objects (the permission is documented as required)")
			}
			if !tc.reads && err != nil {
				t.Errorf("rendering read the Ingress objects although it need not: %v", err)
			}
		})
	}
}

// The chart prints the live check an offline renderer (a GitOps controller that prunes) must run
// before it syncs, because a chart cannot refuse what it cannot see.
func TestTheNotesNameTheLiveCheckBeforeAPruningSync(t *testing.T) {
	files, err := renderAgainstIngresses(t, handoffBase+"ingress:\n  enabled: true\n", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	notes := files["devicechain/templates/NOTES.txt"]
	for _, want := range []string{"kubectl -n dci-", "get ingress", "removeLegacyRoutes"} {
		if !strings.Contains(notes, want) {
			t.Errorf("NOTES lack %q:\n%s", want, notes)
		}
	}
}
