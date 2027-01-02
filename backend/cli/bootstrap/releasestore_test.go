// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"os"
	"path/filepath"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// maxReleaseRecordBytes is the largest release record a profile may render to. The API server
// refuses a Secret past 1,048,576 bytes; a real install's values (certificates, generated
// keys, image pins) add about 40 KB to what these fixtures render, and the rest is room for
// the chart to grow before anybody's install fails.
const maxReleaseRecordBytes = 900_000

// slimStore is release storage as releaseActionConfig builds it, over a fake cluster.
func slimStore() (*action.Configuration, *fake.Clientset) {
	client := fake.NewSimpleClientset()
	cfg := &action.Configuration{Releases: storage.Init(driver.NewSecrets(client.CoreV1().Secrets(helmReleaseNamespace)))}
	storeSlimReleases(cfg)
	return cfg, client
}

// TestEveryProfilesReleaseRecordFitsItsSecret writes each profile's release through the
// storage dcctl uses and measures the Secret. A record past the API server's limit fails
// every install of that profile, after its databases and broker are already up.
func TestEveryProfilesReleaseRecordFitsItsSecret(t *testing.T) {
	t.Parallel()
	for i, p := range renderProfiles {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			ch, err := loadEmbeddedChart()
			if err != nil {
				t.Fatal(err)
			}
			inst := action.NewInstall(&action.Configuration{})
			inst.ReleaseName, inst.Namespace = helmReleaseNameFor(profileInstance(i)), helmReleaseNamespace
			inst.DryRun, inst.ClientOnly = true, true
			inst.APIVersions = []string{"monitoring.coreos.com/v1"}
			rel, err := inst.RunWithContext(t.Context(), ch, profileValues(t, ch, p, profileInstance(i)))
			if err != nil {
				t.Fatal(err)
			}
			cfg, client := slimStore()
			if err := cfg.Releases.Create(rel); err != nil {
				t.Fatal(err)
			}
			secrets, err := client.CoreV1().Secrets(helmReleaseNamespace).List(t.Context(), metav1.ListOptions{})
			if err != nil || len(secrets.Items) != 1 {
				t.Fatalf("release Secrets: %v, %v", secrets, err)
			}
			if got := len(secrets.Items[0].Data["release"]); got == 0 || got > maxReleaseRecordBytes {
				t.Errorf("the release record is %d bytes, want 1 to %d: the API server refuses a Secret past 1048576", got, maxReleaseRecordBytes)
			}
		})
	}
}

// TestStoredReleasesLeaveOutOnlyTheChartFiles pins what is dropped, on both writes, and that
// the release Helm goes on using keeps its files.
func TestStoredReleasesLeaveOutOnlyTheChartFiles(t *testing.T) {
	t.Parallel()
	build := func(chartName string) *release.Release {
		return &release.Release{
			Name: "dc-a", Version: 1, Namespace: helmReleaseNamespace, Manifest: "kind: ConfigMap",
			Info: &release.Info{Status: release.StatusDeployed}, Config: map[string]interface{}{"a": "b"},
			Chart: &chart.Chart{
				Metadata:  &chart.Metadata{Name: chartName, Version: "1.0.0"},
				Templates: []*chart.File{{Name: "templates/a.yaml", Data: []byte("x")}},
				Files:     []*chart.File{{Name: "README.md", Data: []byte("x")}},
				Values:    map[string]interface{}{"replicas": float64(1)},
				Schema:    []byte("{}"),
			},
		}
	}
	for _, tc := range []struct {
		chart string
		files int
	}{{helmChartName, 0}, {"another-chart", 1}} {
		cfg, _ := slimStore()
		rel := build(tc.chart)
		for _, write := range []struct {
			name string
			do   func(*release.Release) error
		}{{"create", cfg.Releases.Create}, {"update", cfg.Releases.Update}} {
			if err := write.do(rel); err != nil {
				t.Fatal(err)
			}
			if len(rel.Chart.Files) != 1 {
				t.Fatalf("%s %s: the caller's chart lost its files", tc.chart, write.name)
			}
			got, err := cfg.Releases.Get("dc-a", 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Chart.Files) != tc.files {
				t.Errorf("%s %s: stored %d chart files, want %d", tc.chart, write.name, len(got.Chart.Files), tc.files)
			}
			if got.Manifest != rel.Manifest || got.Config["a"] != "b" || got.Chart.Values["replicas"] != float64(1) ||
				len(got.Chart.Templates) != 1 || string(got.Chart.Schema) != "{}" || got.Chart.Metadata.Version != "1.0.0" {
				t.Errorf("%s %s: the stored release lost more than chart files: %+v", tc.chart, write.name, got.Chart)
			}
		}
	}
}

// TestHelmActionConfigStoresSlimReleases pins the wiring: every instance release dcctl writes
// goes through releaseActionConfig, which helmActionConfig and helmInstall share.
func TestHelmActionConfigStoresSlimReleases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	const kubeconfig = `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
contexts: [{name: c, context: {cluster: c, user: u}}]
users: [{name: u, user: {}}]
current-context: c
`
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", path)
	cfg, err := helmActionConfig("c")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Releases.Driver.(slimReleases); !ok {
		t.Errorf("release storage is %T, want slimReleases", cfg.Releases.Driver)
	}
}
