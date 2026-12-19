// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"k8s.io/client-go/rest"
)

// ingressLister answers the discovery and list calls a render makes against a cluster holding
// the given Ingress objects in the instance namespace, and nothing else: a Secret read finds
// nothing, as on a cluster that has no such Secret yet.
type ingressLister struct {
	t     *testing.T
	items []string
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
	case p == "/apis/networking.k8s.io/v1/namespaces/dci-devicechain/ingresses":
		body = `{"apiVersion":"networking.k8s.io/v1","kind":"IngressList","items":[` + strings.Join(l.items, ",") + `]}`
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

func liveIngress(name, release, releaseNamespace string) string {
	return fmt.Sprintf(`{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"name":%q,"namespace":"dci-devicechain",`+
		`"annotations":{"meta.helm.sh/release-name":%q,"meta.helm.sh/release-namespace":%q}}}`, name, release, releaseNamespace)
}

func renderAgainstIngresses(t *testing.T, input string, live []string, offline bool) (map[string]string, error) {
	t.Helper()
	return renderIngressCase(t, input, live, offline, true, false)
}

func renderIngressCase(t *testing.T, input string, live []string, offline, upgrade, forbidden bool) (map[string]string, error) {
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
	owned := []string{liveIngress("devicechain", "test", "default")}
	for _, tc := range []struct {
		name    string
		input   string
		live    []string
		offline bool
		refusal string
	}{
		{name: "owned Ingress, no acknowledgement", input: handoffBase, live: owned, refusal: "still serve"},
		{name: "owned Ingress, acknowledged", input: handoffBase + "ingress:\n  removeLegacyRoutes: true\n", live: owned},
		{name: "offline render sees none", input: handoffBase, offline: true},
		{name: "empty cluster", input: handoffBase, live: nil},
		{name: "another release's Ingress", input: handoffBase, live: []string{liveIngress("other", "someone-else", "default")}},
		{name: "same release name, another release namespace", input: handoffBase, live: []string{liveIngress("devicechain", "test", "elsewhere")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderAgainstIngresses(t, tc.input, tc.live, tc.offline)
			switch {
			case tc.refusal == "" && err != nil:
				t.Fatalf("must render: %v", err)
			case tc.refusal != "" && err == nil:
				t.Fatal("rendered over a live Ingress this release owns; Helm would prune it")
			case tc.refusal != "":
				for _, want := range []string{tc.refusal, "ingress.removeLegacyRoutes", "--drop-legacy-ingress"} {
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
