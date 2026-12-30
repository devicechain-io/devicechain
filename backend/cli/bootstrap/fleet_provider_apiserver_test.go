// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	apps "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

func TestProviderInstallPhaseAPIServer(t *testing.T) {
	t.Parallel()
	c, _ := renderAPIServer(t, filepath.Join("..", "..", "..", "deploy", "helm", "devicechain-fleet", "crds"))
	p := providerInstallTestPlan()
	ensureTestNamespace(t, c, p.Namespace)
	m, err := releasemanifest.Decode(providerInstallTestStamp(t, ""), "v2.0.0")
	require.NoError(t, err)
	images, problems := providerInstallImages(m, nil)
	require.Empty(t, problems)
	r, err := newProviderRollout(ProviderInstallOptions{}, p, providerInstallCluster{}, images)
	require.NoError(t, err)
	for i, name := range providerInstallPhases {
		r.phase = providerInstallPhase(i)
		t.Run(name, func(t *testing.T) {
			manifests, err := renderProviderInstallPhase(r.chart, p, images, providerInstallPhase(i))
			require.NoError(t, err)
			count := 0
			for _, template := range manifests {
				for _, doc := range splitManifests(template) {
					obj := &unstructured.Unstructured{}
					require.NoError(t, yaml.Unmarshal([]byte(doc), &obj.Object))
					if obj.GetKind() == "" {
						continue
					}
					check := obj.GetKind() == "Deployment" && (obj.GetName() == providerService || obj.GetName() == identityService)
					if check {
						r.pinTemplate(obj)
					}
					options := &client.CreateOptions{
						DryRun: []string{metav1.DryRunAll},
						Raw:    &metav1.CreateOptions{FieldValidation: metav1.FieldValidationStrict},
					}
					require.NoErrorf(t, c.Create(t.Context(), obj, options), "%s/%s", obj.GetKind(), obj.GetName())
					if check {
						var dep apps.Deployment
						require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &dep))
						_, err := r.verifiedTemplate(&dep)
						require.NoError(t, err, "API defaulted template")
						containers := dep.Spec.Template.Spec.Containers
						if dep.Name == providerService {
							require.Len(t, containers, 2)
							require.Equal(t, "reader", containers[1].Name)
						}
						containers[len(containers)-1].Command = []string{"unverified"}
						_, err = r.verifiedTemplate(&dep)
						require.Error(t, err)
					}
					count++
				}
			}
			require.Positive(t, count)
		})
	}
}
