// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/installplain"
	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestBootstrapRefusesMissingFrontendIndexBeforeRecordingInstance(t *testing.T) {
	const instance, version, clusterUID = "pin-test", "v1.18.1", "release-pin-cluster"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	resetBootstrapFlags(t)

	areas, err := functionalarea.ResolveProfileAreas("default", nil)
	require.NoError(t, err)
	digest := func(data string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data))) }
	manifest := releasemanifest.Manifest{
		Schema: releasemanifest.IndexSchema, Release: version, Registry: bootstrap.DefaultImageRegistry,
		Artifacts: []releasemanifest.Artifact{{
			Name: "chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain", Digest: digest("chart"),
		}},
	}
	for _, name := range append([]string{"operator", "dc-nats-server", "dc-broker-admin"}, areas...) {
		index := fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"amd64"}},
{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":%q,"platform":{"os":"linux","architecture":"arm64","variant":"v8"}}]}`,
			digest(name+"/amd64"), digest(name+"/arm64"))
		manifest.Artifacts = append(manifest.Artifacts, releasemanifest.Artifact{
			Name: name, Kind: releasemanifest.KindImage, Repository: name, Digest: digest(index), Index: []byte(index),
		})
	}
	stamp, err := releasemanifest.Encode(manifest)
	require.NoError(t, err)
	oldVersion, oldStamp := bootstrap.DefaultImageVersion, bootstrap.DefaultReleaseManifest
	t.Cleanup(func() { bootstrap.DefaultImageVersion, bootstrap.DefaultReleaseManifest = oldVersion, oldStamp })
	bootstrap.DefaultImageVersion, bootstrap.DefaultReleaseManifest = version, stamp

	record, err := json.Marshal(bootstrap.InstallRecord{
		Schema: 5, Phase: "installed", ClusterUID: clusterUID,
		Outputs: bootstrap.InstallOutputs{
			Rdb: bootstrap.ClusterRdb{Namespace: "dc-system", ClusterName: "store", ProvisionerSecret: "provisioner", MaxConnections: 100},
		},
	})
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			t.Errorf("unexpected cluster write %s %s", r.Method, r.URL.Path)
			http.Error(w, "read-only fixture", http.StatusMethodNotAllowed)
			return
		}
		var body string
		switch {
		case r.URL.Path == "/api/v1/namespaces/kube-system":
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"Namespace","metadata":{"name":"kube-system","uid":%q}}`, clusterUID)
		case r.URL.Path == "/api/v1/namespaces/dc-system/configmaps/dc-install":
			body = fmt.Sprintf(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"annotations":{"devicechain.io/managed-by":"dcctl"}},"data":{"install.json":%q}}`, record)
		case strings.HasPrefix(r.URL.Path, "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/"):
			body = fmt.Sprintf(`{"apiVersion":"apiextensions.k8s.io/v1","kind":"CustomResourceDefinition","metadata":{"name":%q}}`, filepath.Base(r.URL.Path))
		case r.URL.Path == "/apis/core.devicechain.io/v1beta1/instanceoperations":
			body = `{"apiVersion":"core.devicechain.io/v1beta1","kind":"InstanceOperationList","items":[]}`
		case r.URL.Path == "/api/v1/namespaces/dc-k8s-system/configmaps/dcctl-infra-custody":
			http.NotFound(w, r)
			return
		default:
			t.Errorf("unexpected cluster read %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	config := clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"pin-test": {Server: server.URL}},
		Contexts:       map[string]*clientcmdapi.Context{"pin-test": {Cluster: "pin-test"}},
		CurrentContext: "pin-test",
	}
	kubeconfig := filepath.Join(home, "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(config, kubeconfig))
	t.Setenv("KUBECONFIG", kubeconfig)

	engine, preflight, err := setupBootstrapRun([]string{
		"dcctl", "bootstrap", "local", instance, "--kube-context", "pin-test", "--profile", "default", "--skip-preflight", "--no-escrow", "--yes",
	}, nil)
	require.NoError(t, err)
	pipelineStarted := false
	engine.Pipeline = bootstrap.Pipeline{Steps: []bootstrap.Step{{
		Name: "Ensure local registry",
		Run: func(context.Context, *bootstrap.State) error {
			pipelineStarted = true
			return errors.New("bootstrap pipeline started")
		},
	}}}
	presenter := installplain.Presenter{Stdout: io.Discard, Stderr: io.Discard}
	err = presenter.Run(t.Context(), engine, installflow.Request{Operation: installflow.OperationBootstrap, AssumeYes: true}, preflight)
	assert.ErrorContains(t, err, `missing the required multi-platform index digest for image "frontend"`)
	assert.False(t, pipelineStarted)
	_, err = bootstrap.ReadInstanceRecord(instance)
	assert.ErrorIs(t, err, bootstrap.ErrNoInstanceRecord)
}
