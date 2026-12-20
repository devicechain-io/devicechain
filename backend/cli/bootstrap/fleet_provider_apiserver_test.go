// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package bootstrap

import (
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dcctl/releasemanifest"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	ch := testFleetChart(t, images.operator.Tag)
	for i, name := range providerInstallPhases {
		t.Run(name, func(t *testing.T) {
			manifests, err := renderProviderInstallPhase(ch, p, images, providerInstallPhase(i))
			require.NoError(t, err)
			count := 0
			for _, template := range manifests {
				for _, doc := range splitManifests(template) {
					obj := &unstructured.Unstructured{}
					require.NoError(t, yaml.Unmarshal([]byte(doc), &obj.Object))
					if obj.GetKind() == "" {
						continue
					}
					options := &client.CreateOptions{
						DryRun: []string{metav1.DryRunAll},
						Raw:    &metav1.CreateOptions{FieldValidation: metav1.FieldValidationStrict},
					}
					require.NoErrorf(t, c.Create(t.Context(), obj, options), "%s/%s", obj.GetKind(), obj.GetName())
					count++
				}
			}
			require.Positive(t, count)
		})
	}
}
