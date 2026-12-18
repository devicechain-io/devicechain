// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// ---------------------------------------------------------------------------
// The Gateway's certificate is a precondition of the steps that make the Gateway the only front end
// ---------------------------------------------------------------------------

func gwObj(ns string, annotations map[string]string, secret string) *unstructured.Unstructured {
	listeners := []interface{}{map[string]interface{}{"name": "http", "protocol": "HTTP", "port": int64(80)}}
	if secret != "" {
		listeners = append(listeners, map[string]interface{}{"name": "https", "protocol": "HTTPS", "port": int64(443),
			"tls": map[string]interface{}{"certificateRefs": []interface{}{map[string]interface{}{"name": secret}}}})
	}
	u := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "gateway.networking.k8s.io/v1", "kind": "Gateway",
		"metadata": map[string]interface{}{"name": instanceGatewayName, "namespace": ns},
		"spec":     map[string]interface{}{"listeners": listeners},
	}}
	if annotations != nil {
		u.SetAnnotations(annotations)
	}
	return u
}

// certIn is cert() in another namespace.
func certIn(ns, name, secret string, owned bool, ready string) *unstructured.Unstructured {
	c := cert(name, secret, owned, ready)
	c.SetNamespace(ns)
	return &c
}

// T1: the REAL read, over a fake cluster. The verdict is what every caller above acts on, and the
// mutants `v.Expected = false` / dropping the ClusterIssuer arm each turn a row below red.
func TestTheGatewayCertificateReadSeesWhatTheClusterHolds(t *testing.T) {
	const secret = "devicechain-tls-gateway"
	read := func(t *testing.T, instance string, objs ...*unstructured.Unstructured) []gatewayCertVerdict {
		t.Helper()
		dyn := newFakeCertDynamic(objs...)
		vs, err := gatewayCertificatesFrom(t.Context(), dyn, instance)
		if err != nil {
			t.Fatal(err)
		}
		return vs
	}
	one := func(t *testing.T, vs []gatewayCertVerdict) gatewayCertVerdict {
		t.Helper()
		if len(vs) != 1 {
			t.Fatalf("got %d verdicts, want 1: %+v", len(vs), vs)
		}
		return vs[0]
	}

	for name, ann := range map[string]map[string]string{
		"Issuer":        {"cert-manager.io/issuer": "dc"},
		"ClusterIssuer": {"cert-manager.io/cluster-issuer": "letsencrypt"},
		"tls-acme":      {"kubernetes.io/tls-acme": "true"},
	} {
		t.Run(name+" expects a Certificate, Ready when the Gateway controls one", func(t *testing.T) {
			v := one(t, read(t, "prod", gwObj("dci-prod", ann, secret), certIn("dci-prod", "gw", secret, true, "True")))
			if !v.Gateway || !v.Expected || !v.Ready {
				t.Errorf("verdict %+v, want Gateway, Expected, Ready", v)
			}
			// Control: the same Gateway, no Certificate yet, is expected and NOT ready.
			v = one(t, read(t, "prod", gwObj("dci-prod", ann, secret)))
			if !v.Expected || v.Ready || v.Why == "" {
				t.Errorf("no Certificate: verdict %+v, want Expected, not Ready, with a reason", v)
			}
		})
	}
	t.Run("a Certificate with no controlling owner is not the Gateway's", func(t *testing.T) {
		v := one(t, read(t, "prod", gwObj("dci-prod", map[string]string{"cert-manager.io/issuer": "dc"}, secret),
			certIn("dci-prod", "devicechain-tls", secret, false, "True")))
		if !v.Expected || v.Ready || !strings.Contains(v.Why, "not controlled by the Gateway") {
			t.Errorf("verdict %+v", v)
		}
	})
	t.Run("an operator's Secret (no issuer annotation) expects nothing", func(t *testing.T) {
		v := one(t, read(t, "prod", gwObj("dci-prod", map[string]string{"unrelated": "x", "kubernetes.io/tls-acme": "false"}, secret)))
		if !v.Gateway || v.Expected {
			t.Errorf("verdict %+v, want a Gateway that expects no Certificate", v)
		}
	})
	t.Run("an issuer with no https Secret expects nothing", func(t *testing.T) {
		if v := one(t, read(t, "prod", gwObj("dci-prod", map[string]string{"cert-manager.io/issuer": "dc"}, ""))); v.Expected {
			t.Errorf("verdict %+v", v)
		}
	})
	t.Run("no Gateway object is an instance with no Gateway", func(t *testing.T) {
		if v := one(t, read(t, "prod")); v.Gateway || v.Namespace != "dci-prod" {
			t.Errorf("verdict %+v", v)
		}
	})
	t.Run("across the cluster: every Gateway of the name, each its own namespace", func(t *testing.T) {
		vs := read(t, "",
			gwObj("dci-a", map[string]string{"cert-manager.io/issuer": "dc"}, secret), certIn("dci-a", "gw", secret, true, "True"),
			gwObj("dci-b", map[string]string{"cert-manager.io/issuer": "dc"}, secret),
			gwObj("dci-c", nil, secret))
		got := map[string]gatewayCertVerdict{}
		for _, v := range vs {
			got[v.Namespace] = v
		}
		if len(got) != 3 || !got["dci-a"].Ready || got["dci-b"].Ready || !got["dci-b"].Expected || got["dci-c"].Expected {
			t.Errorf("verdicts %+v", vs)
		}
	})
	t.Run("the Gateway API absent (NoMatch) is no Gateways, not an error", func(t *testing.T) {
		for name, absent := range map[string]error{
			"NoMatch":  &meta.NoResourceMatchError{PartialResource: gatewayGVR},
			"NotFound": apierrors.NewNotFound(gatewayGVR.GroupResource(), "devicechain"),
		} {
			dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
				map[schema.GroupVersionResource]string{certificateGVR: "CertificateList", gatewayGVR: "GatewayList", secretGVR: "SecretList"})
			dyn.PrependReactor("*", "gateways", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, absent })
			_ = name
			for _, instance := range []string{"prod", ""} {
				vs, err := gatewayCertificatesFrom(t.Context(), dyn, instance)
				if err != nil {
					t.Fatalf("instance %q: %v", instance, err)
				}
				if instance == "" && len(vs) != 0 {
					t.Errorf("cluster-wide: %+v, want none", vs)
				}
				if instance != "" && (len(vs) != 1 || vs[0].Gateway) {
					t.Errorf("instance: %+v, want one verdict with no Gateway", vs)
				}
			}
		}
	})
}
