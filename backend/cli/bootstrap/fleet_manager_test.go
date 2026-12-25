// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/releasemanifest"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const testOperatorDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

func TestValidateFleetManagerTarget(t *testing.T) {
	if err := ValidateFleetManagerTarget("mgmt", "dc-fleet"); err != nil {
		t.Fatalf("positive control refused: %v", err)
	}
	for _, tc := range []struct{ ctx, ns, want string }{
		{"", "dc-fleet", "--kube-context is required"},
		{"  ", "dc-fleet", "--kube-context is required"},
		{"mgmt", "", "not a valid namespace"},
		{"mgmt", "Dc-Fleet", "not a valid namespace"},
		{"mgmt", "dc_fleet", "not a valid namespace"},
		{"mgmt", strings.Repeat("a", 64), "not a valid namespace"},
	} {
		if err := ValidateFleetManagerTarget(tc.ctx, tc.ns); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("(%q, %q): err = %v, want %q", tc.ctx, tc.ns, err, tc.want)
		}
	}
}

func stampedManifest(t *testing.T, version string, artifacts ...releasemanifest.Artifact) string {
	t.Helper()
	m := releasemanifest.Manifest{
		Schema: 1, Release: version, Registry: DefaultImageRegistry,
		Artifacts: append([]releasemanifest.Artifact{
			{Name: "chart", Kind: releasemanifest.KindChart, Repository: "charts/devicechain", Digest: testOperatorDigest},
		}, artifacts...),
	}
	enc, err := releasemanifest.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestResolveFleetImage(t *testing.T) {
	op := releasemanifest.Artifact{Name: "operator", Kind: releasemanifest.KindImage, Repository: "operator", Digest: testOperatorDigest}
	good := stampedManifest(t, "v1.17.0", op)

	img, err := resolveFleetImage(FleetManagerInstallOptions{}, "v1.17.0", good)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := img.ref(), DefaultImageRegistry+"/operator:v1.17.0@"+testOperatorDigest; got != want {
		t.Fatalf("release image = %s, want %s", got, want)
	}
	img, err = resolveFleetImage(FleetManagerInstallOptions{Registry: "mirror.example.com/dc/"}, "v1.17.0", good)
	if err != nil || img.ref() != "mirror.example.com/dc/operator:v1.17.0@"+testOperatorDigest {
		t.Fatalf("mirror keeps the release tag and digest: %v %v", img.ref(), err)
	}
	img, err = resolveFleetImage(FleetManagerInstallOptions{ImageTag: "v1.17.0-rc.2"}, "dev", "")
	if err != nil || img.ref() != DefaultImageRegistry+"/operator:v1.17.0-rc.2" {
		t.Fatalf("explicit tag on a development build: %v %v", img.ref(), err)
	}

	other := releasemanifest.Artifact{Name: "frontend", Kind: releasemanifest.KindImage, Repository: "frontend", Digest: testOperatorDigest}
	moved := op
	moved.Repository = "elsewhere/operator"
	for _, tc := range []struct {
		name             string
		opts             FleetManagerInstallOptions
		version, stamped string
		want             string
	}{
		{"development build without a tag", FleetManagerInstallOptions{}, "dev", "", "development build"},
		{"dev pre-release without a tag", FleetManagerInstallOptions{}, "v1.17.0-dev.3", "", "development build"},
		{"release build without a manifest", FleetManagerInstallOptions{}, "v1.17.0", "", "cannot pin the operator image by digest"},
		{"manifest for another release", FleetManagerInstallOptions{}, "v1.17.1", good, "cannot pin the operator image by digest"},
		{"manifest without the operator", FleetManagerInstallOptions{}, "v1.17.0", stampedManifest(t, "v1.17.0", other), "names no \"operator\" image"},
		{"operator under another repository", FleetManagerInstallOptions{}, "v1.17.0", stampedManifest(t, "v1.17.0", moved), "publishes the operator as"},
		{"digest without a tag", FleetManagerInstallOptions{ImageDigest: testOperatorDigest}, "dev", "", "--image-digest needs --image-tag"},
		{"malformed digest", FleetManagerInstallOptions{ImageTag: "v1.17.0", ImageDigest: "sha256:abc"}, "dev", "", "--image-digest"},
		{"floating tag", FleetManagerInstallOptions{ImageTag: "latest"}, "dev", "", "not a release tag"},
		{"bare semver tag", FleetManagerInstallOptions{ImageTag: "1.17.0"}, "dev", "", "not a release tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveFleetImage(tc.opts, tc.version, tc.stamped)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// fakeFleetCluster answers the cluster reads the lifecycle makes.
type fakeFleetCluster struct {
	crdPresent bool
	crdReason  string
	fm         fleetManagerRecord
}

func (f fakeFleetCluster) providerOperation(context.Context, string) (providerOperation, error) {
	return providerOperation{}, nil
}

func (f fakeFleetCluster) checkNamespace(context.Context, string) error { return nil }

func (f fakeFleetCluster) crd(context.Context) (bool, string, error) {
	return f.crdPresent, f.crdReason, nil
}
func (f fakeFleetCluster) fleetManager(context.Context) (fleetManagerRecord, error) {
	return f.fm, nil
}

func fleetTestConfig() *action.Configuration {
	return &action.Configuration{
		Releases:     storage.Init(driver.NewMemory()),
		KubeClient:   &kubefake.PrintingKubeClient{Out: io.Discard},
		Capabilities: chartutil.DefaultCapabilities,
		Log:          func(string, ...interface{}) {},
	}
}

func testFleetChart(t *testing.T, tag string) *chart.Chart {
	t.Helper()
	ch, err := fleetChart(tag)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func ownedRecord(ns string) fleetManagerRecord {
	return fleetManagerRecord{Present: true, SpecNamespace: ns, ReleaseName: FleetManagerReleaseName, ReleaseNamespace: ns}
}

func TestInstallFleetManagerLifecycle(t *testing.T) {
	ctx := context.Background()
	cfg := fleetTestConfig()
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v1.17.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet"}

	var out bytes.Buffer
	if err := installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, &out); err != nil {
		t.Fatal(err)
	}
	rel, err := cfg.Releases.Last(FleetManagerReleaseName)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Version != 1 || rel.Namespace != "dc-fleet" || rel.Info.Status != release.StatusDeployed {
		t.Fatalf("first run should install revision 1 in dc-fleet: v%d %s %s", rel.Version, rel.Namespace, rel.Info.Status)
	}
	if rel.Chart.Metadata.AppVersion != "v1.17.0" || rel.Chart.Metadata.Version != "1.17.0" {
		t.Fatalf("chart not stamped with the release: %+v", rel.Chart.Metadata)
	}
	wantImage := `image: "` + DefaultImageRegistry + "/operator:v1.17.0@" + testOperatorDigest + `"`
	if !strings.Contains(rel.Manifest, wantImage) || !strings.Contains(rel.Manifest, "- --fleet-manager") {
		t.Fatalf("release manifest does not run the pinned operator in fleet-manager mode:\n%s", rel.Manifest)
	}
	wantOutput := "The fleet manager is observation-only; it holds no credentials and changes no instance.\n" +
		"Fleet manager install: release devicechain-fleet in namespace dc-fleet, image " + img.ref() + "\n" +
		"Fleet manager ready: release devicechain-fleet revision 1 in namespace dc-fleet.\n" +
		"The pod's readiness shows the observer is running; it is not evidence of any fleet operation.\n"
	if out.String() != wantOutput {
		t.Fatalf("observer install output = %q, want %q", out.String(), wantOutput)
	}

	// Re-run: the same owned release is upgraded, not installed beside itself.
	if err := installFleetManager(ctx, cfg, fakeFleetCluster{crdPresent: true, fm: ownedRecord("dc-fleet")},
		testFleetChart(t, img.Tag), img, opts, io.Discard); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if rel, _ := cfg.Releases.Last(FleetManagerReleaseName); rel.Version != 2 {
		t.Fatalf("re-run made revision %d, want 2", rel.Version)
	}

	// Downgrade is refused before anything is written.
	old := fleetImage{Registry: DefaultImageRegistry, Tag: "v1.16.0"}
	err = installFleetManager(ctx, cfg, fakeFleetCluster{crdPresent: true, fm: ownedRecord("dc-fleet")},
		testFleetChart(t, old.Tag), old, opts, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "refusing to downgrade") {
		t.Fatalf("downgrade: err = %v", err)
	}
	if rel, _ := cfg.Releases.Last(FleetManagerReleaseName); rel.Version != 2 {
		t.Fatalf("a refused downgrade wrote revision %d", rel.Version)
	}
}

func TestObserverUpgradeProtectsProviderValues(t *testing.T) {
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v2.0.0", Digest: testOperatorDigest}
	for _, tc := range []struct {
		area      string
		byDefault bool // the chart's own values enable it, not the release's
	}{{"provider", false}, {"providerIdentity", false}, {"provider", true}, {"providerIdentity", true}} {
		area := tc.area
		for _, failed := range []bool{false, true} {
			cfg := fleetTestConfig()
			enabled := map[string]interface{}{area: map[string]interface{}{"enabled": true, "legacySecretValue": providerDryRunCanary}}
			active := &release.Release{
				Name: FleetManagerReleaseName, Namespace: "dc-fleet", Version: 1,
				Info:   &release.Info{Status: release.StatusDeployed},
				Config: enabled,
			}
			if tc.byDefault {
				active.Config = nil
				active.Chart = &chart.Chart{Metadata: &chart.Metadata{AppVersion: "v1.18.0"}, Values: enabled}
			}
			if err := cfg.Releases.Create(active); err != nil {
				t.Fatal(err)
			}
			wantRevision := 1
			if failed {
				wantRevision = 2
				if err := cfg.Releases.Create(&release.Release{
					Name: FleetManagerReleaseName, Namespace: "dc-fleet", Version: 2,
					Info: &release.Info{Status: release.StatusFailed},
				}); err != nil {
					t.Fatal(err)
				}
			}
			for _, dry := range []bool{false, true} {
				var out bytes.Buffer
				err := installFleetManager(t.Context(), cfg, fakeFleetCluster{fm: ownedRecord("dc-fleet")},
					testFleetChart(t, img.Tag), img, FleetManagerInstallOptions{Namespace: "dc-fleet", DryRun: dry}, &out)
				if err == nil || !strings.Contains(err.Error(), "would drop enabled fleet provider values") ||
					strings.Contains(err.Error(), providerDryRunCanary) || out.Len() != 0 {
					t.Fatalf("area %s, failed=%t, dry=%t: err=%v output=%q", area, failed, dry, err, out.String())
				}
				last, err := cfg.Releases.Last(FleetManagerReleaseName)
				if err != nil || last.Version != wantRevision {
					t.Fatalf("observer refusal changed release: %v", err)
				}
			}
		}
	}
}

func TestInstallFleetManagerDryRunWritesNothing(t *testing.T) {
	cfg := fleetTestConfig()
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v1.17.0", Digest: testOperatorDigest}
	var out bytes.Buffer
	err := installFleetManager(context.Background(), cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img,
		FleetManagerInstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet", DryRun: true}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Releases.Last(FleetManagerReleaseName); err != driver.ErrReleaseNotFound {
		t.Fatalf("dry run stored a release: %v", err)
	}
	for _, want := range []string{"[dry-run]", "Deployment/devicechain-fleet-manager", "FleetManager/cluster",
		"ClusterRole/devicechain-fleet-manager", "CustomResourceDefinition/" + fleetManagerCRDName} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out.String())
		}
	}
}

func TestInstallFleetManagerRefusals(t *testing.T) {
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v1.17.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet"}
	pending := func(cfg *action.Configuration) {
		rel := &release.Release{Name: FleetManagerReleaseName, Namespace: "dc-fleet", Version: 1,
			Info:  &release.Info{Status: release.StatusPendingUpgrade},
			Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "devicechain-fleet", Version: "1.17.0", AppVersion: "v1.17.0"}}}
		if err := cfg.Releases.Create(rel); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		cluster fakeFleetCluster
		seed    func(*action.Configuration)
		want    string
	}{
		{"unusable CRD", fakeFleetCluster{crdPresent: true, crdReason: "it does not serve v1alpha1"}, nil, "does not serve v1alpha1"},
		{"foreign FleetManager", fakeFleetCluster{crdPresent: true, fm: fleetManagerRecord{Present: true, SpecNamespace: "x"}}, nil, "not installed by dcctl fleet-manager"},
		{"FleetManager of another release name", fakeFleetCluster{crdPresent: true, fm: fleetManagerRecord{Present: true, ReleaseName: "other", ReleaseNamespace: "dc-fleet"}}, nil, "not installed by dcctl fleet-manager"},
		{"installed in another namespace", fakeFleetCluster{crdPresent: true, fm: ownedRecord("ops")}, nil, "installed in namespace ops"},
		{"record with no release", fakeFleetCluster{crdPresent: true, fm: ownedRecord("dc-fleet")}, nil, "holds no such release"},
		{"pending release", fakeFleetCluster{crdPresent: true, fm: ownedRecord("dc-fleet")}, pending, "pending-upgrade"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fleetTestConfig()
			if tc.seed != nil {
				tc.seed(cfg)
			}
			before, _ := cfg.Releases.ListReleases()
			err := installFleetManager(context.Background(), cfg, tc.cluster, testFleetChart(t, img.Tag), img, opts, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			after, _ := cfg.Releases.ListReleases()
			if len(after) != len(before) {
				t.Fatalf("a refused install wrote a release")
			}
		})
	}
}

func TestUninstallFleetManager(t *testing.T) {
	ctx := context.Background()
	img := fleetImage{Registry: DefaultImageRegistry, Tag: "v1.17.0", Digest: testOperatorDigest}
	opts := FleetManagerInstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet"}

	// Absent release and no record: a successful no-op.
	var out bytes.Buffer
	if err := uninstallFleetManager(ctx, fleetTestConfig(), fakeFleetCluster{}, "dc-fleet", true, &out); err != nil ||
		!strings.Contains(out.String(), "nothing to uninstall") {
		t.Fatalf("absent uninstall: %v %q", err, out.String())
	}
	// A record owned elsewhere, or by nobody, is refused.
	for _, fm := range []fleetManagerRecord{ownedRecord("ops"), {Present: true}, ownedRecord("dc-fleet")} {
		if err := uninstallFleetManager(ctx, fleetTestConfig(), fakeFleetCluster{fm: fm}, "dc-fleet", true, io.Discard); err == nil {
			t.Fatalf("uninstall with record %+v and no release here was accepted", fm)
		}
	}
	// An owned release is removed.
	cfg := fleetTestConfig()
	if err := installFleetManager(ctx, cfg, fakeFleetCluster{}, testFleetChart(t, img.Tag), img, opts, io.Discard); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := uninstallFleetManager(ctx, cfg, fakeFleetCluster{crdPresent: true, fm: ownedRecord("dc-fleet")}, "dc-fleet", true, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Releases.Last(FleetManagerReleaseName); err != driver.ErrReleaseNotFound {
		t.Fatalf("release survived uninstall: %v", err)
	}
	if !strings.Contains(out.String(), "were kept") {
		t.Fatalf("uninstall does not say what it kept: %q", out.String())
	}
}

func TestFleetCRDUnusable(t *testing.T) {
	crd := func(scope string, versions ...map[string]interface{}) *unstructured.Unstructured {
		vs := make([]interface{}, len(versions))
		for i, v := range versions {
			vs[i] = v
		}
		return &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{"scope": scope, "versions": vs}}}
	}
	served := map[string]interface{}{"name": "v1alpha1", "served": true}
	if r := fleetCRDUnusable(crd("Cluster", served)); r != "" {
		t.Fatalf("positive control refused: %s", r)
	}
	for name, obj := range map[string]*unstructured.Unstructured{
		"namespaced":    crd("Namespaced", served),
		"not served":    crd("Cluster", map[string]interface{}{"name": "v1alpha1", "served": false}),
		"other version": crd("Cluster", map[string]interface{}{"name": "v1beta1", "served": true}),
		"no versions":   crd("Cluster"),
	} {
		if fleetCRDUnusable(obj) == "" {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestUninstallFleetManagerRequiresConfirmation(t *testing.T) {
	err := UninstallFleetManager(context.Background(), FleetManagerUninstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("err = %v, want a refusal naming --yes", err)
	}
}
