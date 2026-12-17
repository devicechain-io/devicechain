// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"
)

func TestEnsureLocalRegistryPublishesAndAdvertisesConfiguredPort(t *testing.T) {
	dir := dockerShim(t, "")
	t.Setenv("TEST_REGISTRY_STATE", "")
	t.Setenv("TEST_REGISTRY_CONNECTED", "")

	// ensureLocalRegistry builds its own client. Route its create to the fake
	// through kubeconfig, accepting client-go's protobuf or JSON request.
	maps := kubefake.NewSimpleClientset().CoreV1().ConfigMaps("kube-public")
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/namespaces/kube-public/configmaps", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var cm corev1.ConfigMap
		if _, _, err := scheme.Codecs.UniversalDeserializer().Decode(body, nil, &cm); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		created, err := maps.Create(r.Context(), &cm, metav1.CreateOptions{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		if err := json.NewEncoder(w).Encode(created); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	writeKubeconfig(t, strings.Replace(validKubeconfig("", ""), "https://127.0.0.1:1", server.URL, 1))

	st := &State{ImageRegistry: "localhost:5050"}
	if err := ensureLocalRegistry(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if args := readShimFile(t, dir, "argv.run"); !strings.Contains(args, "\n-p\n127.0.0.1:5050:5000\n") {
		t.Errorf("docker run did not publish 127.0.0.1:5050:5000: %q", args)
	}
	cm, err := maps.Get(t.Context(), "local-registry-hosting", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var hosting struct{ Host string }
	if err := yaml.Unmarshal([]byte(cm.Data["localRegistryHosting.v1"]), &hosting); err != nil {
		t.Fatal(err)
	}
	if hosting.Host != "localhost:5050" {
		t.Errorf("advertised registry host = %q, want localhost:5050", hosting.Host)
	}
}
