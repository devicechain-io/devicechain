// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestV2HelmInstallRecordsTheManifestForTheNextUpgrade(t *testing.T) {
	// Isolate the render seam from the package's background chart cache warmup.
	const isolated = "DC_TEST_V2_HELM_INSTALL"
	if os.Getenv(isolated) != "1" {
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), bin, "-test.run=^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), isolated+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("checking the v2 Helm release: %v\n%s", err, output)
		}
		return
	}

	const installedVersion = "v2.0.0"
	st := persistenceState(false, false, bridgeTestProfile)
	st.Instance, st.InstanceUID = "i", "live-instance"
	st.ImageVersion = installedVersion
	areas, err := functionalarea.ResolveProfileAreas(st.Profile, nil)
	if err != nil {
		t.Fatal(err)
	}
	stampBridgeTestReleases(t, areas, installedVersion)

	// Capture the chart and install values helmInstall hands to its preflight.
	// The Helm SDK then writes a deployed release for those inputs in memory.
	stop := errors.New("captured the chart and install values")
	render := clientSideRender
	t.Cleanup(func() { clientSideRender = render })
	var installChart *chart.Chart
	var installValues map[string]interface{}
	clientSideRender = func(ctx context.Context, ch *chart.Chart, vals map[string]interface{}) (string, error) {
		instance, _ := vals["instance"].(map[string]interface{})
		if instance["existingSecret"] == instanceConfigSecretName(st.Instance) {
			installChart, installValues = ch, vals
			return "", stop
		}
		return render(ctx, ch, vals)
	}
	ctx := t.Context()
	if err := helmInstall(ctx, st); !errors.Is(err, stop) {
		t.Fatalf("helmInstall did not reach the install preflight: %v", err)
	}
	releases, _ := inMemoryHelm(t)
	install := action.NewInstall(releases)
	install.ClientOnly, install.DisableHooks = true, true
	install.ReleaseName, install.Namespace = helmReleaseNameFor(st.Instance), helmReleaseNamespace
	if _, err := install.RunWithContext(ctx, installChart, installValues); err != nil {
		t.Fatalf("installing the %s chart: %v", installedVersion, err)
	}

	var pods []runtime.Object
	for _, area := range areas {
		pods = append(pods, bridgeTestPod(area, installedVersion, "sha256:"+strings.Repeat("b", 64)))
	}
	crd := bridgeTestCRD()
	upgrading := bridgeTestTyped(testClaimNS, pods...)
	addBridgeTestCheckpoint(t, upgrading, testClaimNS, crd)
	stampBridgeTestReleases(t, areas, "v2.0.1")
	st.ImageVersion = DefaultImageVersion
	if _, err := checkV2Entry(ctx, upgrading, testClaimNS, releases, crd, "v1", st, areas, false); err != nil {
		t.Fatalf("the deployed %s release did not admit the %s upgrade: %v", installedVersion, st.ImageVersion, err)
	}
}
