// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

func TestProviderUpgradeSecretReferences(t *testing.T) {
	p := providerInstallTestPlan()
	setPinTestStamp(t, "v2.0.0", providerInstallTestStamp(t, ""))
	img, problems := providerInstallImages(StampedReleaseManifest())
	require.Empty(t, problems)
	ch := testFleetChart(t, img.operator.Tag)
	v := providerInstallValues(p, img, providerPrivatePhase)
	console := v["provider"].(map[string]any)["console"].(map[string]any)
	console["standingSecretName"] = "next-standing"
	console["trustSecretName"] = "next-trust"
	console["keySecretName"] = "next-browser"
	values, err := chartutil.ToRenderValues(ch, v, chartutil.ReleaseOptions{Name: FleetManagerReleaseName, Namespace: p.Namespace, Revision: 1}, chartutil.DefaultCapabilities)
	require.NoError(t, err)
	files, err := engine.Render(ch, values)
	require.NoError(t, err)
	var content strings.Builder
	for _, file := range files {
		content.WriteString(file)
	}
	rendered := content.String()
	require.Equal(t, 2, strings.Count(rendered, "next-standing"))
	require.Contains(t, rendered, "next-trust")
	require.Contains(t, rendered, "next-browser")
	for _, fixed := range []string{consoleTrust, "fleet-standing", "fleet-browser"} {
		require.NotContains(t, rendered, fixed)
	}
}
