// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
)

func baseRelease(t *testing.T, s *storage.Storage, version int, status release.Status, manifest string) {
	t.Helper()
	r := &release.Release{Name: "dc-a", Namespace: "dci-a", Version: version, Manifest: manifest,
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "devicechain", Version: "1.0.0"}},
		Info:  &release.Info{Status: status}}
	if err := s.Create(r); err != nil {
		t.Fatal(err)
	}
}

const (
	manifestWithIngress = "---\napiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: dc-api\n  namespace: dci-a\n"
	manifestNoIngress   = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n"
)

// 🔴 THE INGRESSES TO COUNT ARE THOSE OF THE REVISION HELM UPGRADES FROM, not of the latest one. After a
// failed upgrade the latest revision may omit a route that the deployed revision still tracks, and a
// later upgrade prunes by the deployed manifest.
func TestUpgradeBaseIsTheDeployedRevisionWithHelmsFallback(t *testing.T) {
	names := func(t *testing.T, s *storage.Storage) []string {
		t.Helper()
		rel, err := upgradeBaseRelease(&action.Configuration{Releases: s}, "kind-a", "dc-a")
		if err != nil {
			t.Fatal(err)
		}
		if rel == nil {
			return nil
		}
		return ingressNamesInManifest(rel.Manifest, "dci-a")
	}
	t.Run("a failed latest revision that omits the route: the deployed one still names it", func(t *testing.T) {
		s := storage.Init(driver.NewMemory())
		baseRelease(t, s, 1, release.StatusDeployed, manifestWithIngress)
		baseRelease(t, s, 2, release.StatusFailed, manifestNoIngress)
		if got := names(t, s); !slices.Equal(got, []string{"dci-a/dc-api"}) {
			t.Errorf("names = %v, want the deployed revision's route", got)
		}
	})
	t.Run("nothing deployed and the latest failed: Helm upgrades from the latest, so does this", func(t *testing.T) {
		s := storage.Init(driver.NewMemory())
		baseRelease(t, s, 1, release.StatusFailed, manifestWithIngress)
		if got := names(t, s); !slices.Equal(got, []string{"dci-a/dc-api"}) {
			t.Errorf("names = %v", got)
		}
	})
	t.Run("nothing deployed and the latest pending: Helm refuses the upgrade, nothing is pruned from it", func(t *testing.T) {
		s := storage.Init(driver.NewMemory())
		baseRelease(t, s, 1, release.StatusPendingUpgrade, manifestWithIngress)
		if _, err := upgradeBaseRelease(&action.Configuration{Releases: s}, "kind-a", "dc-a"); err == nil {
			t.Error("a release with no deployed revision and a pending latest was given a base")
		} else if step := "kubectl --context=kind-a -n " + helmReleaseNamespace + " delete secret sh.helm.release.v1.dc-a.v1"; !strings.Contains(err.Error(), step) {
			t.Errorf("the refusal does not name %q: %v", step, err)
		}
	})
	t.Run("no release at all: nothing to prune", func(t *testing.T) {
		if got := names(t, storage.Init(driver.NewMemory())); got != nil {
			t.Errorf("names = %v", got)
		}
	})
}
