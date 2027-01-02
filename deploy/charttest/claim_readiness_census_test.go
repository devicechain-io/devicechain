// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"crypto/sha256"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestClaimReadinessCensusUsesDedicatedNamespaceCredential(t *testing.T) {
	const template = "devicechain/templates/claim-readiness-census.yaml"
	const name = "dc-devicechain-claim-readiness"
	for _, enabled := range []bool{false, true} {
		input := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
		if enabled {
			input += "claimReadinessCensus:\n  enabled: true\n"
		}
		files, err := renderWithRootKeyLookup(t, input, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (strings.TrimSpace(files[template]) != "") != enabled {
			t.Fatalf("census objects rendered with enabled=%v: %s", enabled, files[template])
		}
		if enabled {
			decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files[template]), 4096)
			var account corev1.ServiceAccount
			var role rbacv1.Role
			var binding rbacv1.RoleBinding
			for _, resource := range []any{&account, &role, &binding} {
				if err := decoder.Decode(resource); err != nil {
					t.Fatal(err)
				}
			}
			if account.Name != name || account.Namespace == "" || account.AutomountServiceAccountToken == nil || *account.AutomountServiceAccountToken {
				t.Fatalf("unexpected census account: %+v", account)
			}
			wantRules := []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"list"}}}
			if role.Kind != "Role" || role.Name != name || role.Namespace != account.Namespace || !reflect.DeepEqual(role.Rules, wantRules) {
				t.Fatalf("unexpected census role: %+v", role)
			}
			wantSubjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: account.Namespace}}
			if binding.Kind != "RoleBinding" || binding.Namespace != account.Namespace || binding.RoleRef.Kind != "Role" ||
				binding.RoleRef.Name != name || !reflect.DeepEqual(binding.Subjects, wantSubjects) {
				t.Fatalf("unexpected census role binding: %+v", binding)
			}
		}

		decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files["devicechain/templates/deployment.yaml"]), 4096)
		var userManagement bool
		for {
			var deployment appsv1.Deployment
			err := decoder.Decode(&deployment)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if deployment.Kind != "Deployment" {
				continue
			}
			isUserManagement := deployment.Spec.Template.Labels["devicechain.io/functional-area"] == "user-management"
			userManagement = userManagement || isUserManagement
			pod := deployment.Spec.Template.Spec
			var censusVolume bool
			for _, volume := range pod.Volumes {
				if volume.Name == "claim-readiness-census" {
					censusVolume = volume.Projected != nil && len(volume.Projected.Sources) == 3 &&
						volume.Projected.Sources[0].ServiceAccountToken != nil && volume.Projected.Sources[0].ServiceAccountToken.Path == "token"
				}
			}
			var censusMount, secretName bool
			for _, container := range pod.Containers {
				for _, mount := range container.VolumeMounts {
					censusMount = censusMount || (mount.Name == "claim-readiness-census" && mount.MountPath == "/var/run/devicechain/claim-readiness" && mount.ReadOnly)
				}
				for _, env := range container.Env {
					secretName = secretName || (env.Name == "DC_CLAIM_READINESS_CONFIG_SECRET" && env.Value == configSecret)
				}
			}
			wantCensus := enabled && isUserManagement
			if (pod.ServiceAccountName == name) != wantCensus || censusVolume != wantCensus || censusMount != wantCensus || secretName != wantCensus {
				t.Errorf("unexpected census wiring for %s with enabled=%v", deployment.Name, enabled)
			}
		}
		if !userManagement {
			t.Fatal("user-management Deployment did not render")
		}
	}
	conflict := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n" +
		"claimReadinessCensus:\n  enabled: true\nserviceAccount:\n  name: " + name + "\n"
	if _, err := renderWithRootKeyLookup(t, conflict, nil); err == nil || !strings.Contains(err.Error(), "must differ from the dedicated claim readiness census account") {
		t.Fatalf("shared service account could take the census identity: %v", err)
	}
}

// censusRender renders the chart and returns the census ConfigMaps it produced and the
// user-management pod template's census volume and container env/mounts.
func censusRender(t *testing.T, input string) ([]corev1.ConfigMap, map[string]corev1.PodSpec) {
	t.Helper()
	files, err := renderWithRootKeyLookup(t, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	return censusManifests(t, files)
}

func censusManifests(t *testing.T, files map[string]string) ([]corev1.ConfigMap, map[string]corev1.PodSpec) {
	t.Helper()
	var maps []corev1.ConfigMap
	for name, body := range files {
		if strings.HasSuffix(name, "/NOTES.txt") {
			continue // text for the operator, not a manifest
		}
		decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(body), 4096)
		for {
			var cm corev1.ConfigMap
			if err := decoder.Decode(&cm); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if cm.Kind == "ConfigMap" && strings.Contains(cm.Name, "claim-readiness") {
				if name != "devicechain/templates/claim-readiness-census.yaml" {
					t.Fatalf("census ConfigMap %s rendered by %s", cm.Name, name)
				}
				maps = append(maps, cm)
			}
		}
	}
	pods := make(map[string]corev1.PodSpec)
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files["devicechain/templates/deployment.yaml"]), 4096)
	for {
		var deployment appsv1.Deployment
		if err := decoder.Decode(&deployment); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if deployment.Kind == "Deployment" {
			pods[deployment.Spec.Template.Labels["devicechain.io/functional-area"]] = deployment.Spec.Template.Spec
		}
	}
	return maps, pods
}

// The release catalogue travels only to user-management, read-only, inside the census volume
// it already mounts, in an immutable ConfigMap named by its content, and only when the census
// is on. Enrolment separately adds get on pods and create on TokenReviews.
func TestClaimReadinessReleaseCatalogueIsProjectedOnlyIntoTheCensus(t *testing.T) {
	const base = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	const catalogue = `{"schema":1,"release":"v2.0.0"}`
	const other = `{"schema":1,"release":"v2.0.1"}`
	withRelease := func(enabled bool, release string) string {
		return base + "claimReadinessCensus:\n  enabled: " + map[bool]string{true: "true", false: "false"}[enabled] +
			"\n  release: '" + release + "'\n"
	}
	censusSources := func(pod corev1.PodSpec) []corev1.VolumeProjection {
		for _, volume := range pod.Volumes {
			if volume.Name == "claim-readiness-census" && volume.Projected != nil {
				return volume.Projected.Sources
			}
		}
		return nil
	}

	// Off, a supplied catalogue renders nothing anywhere.
	maps, pods := censusRender(t, withRelease(false, catalogue))
	if len(maps) != 0 || censusSources(pods["user-management"]) != nil {
		t.Fatalf("census off rendered a catalogue: %+v", maps)
	}
	// On without a catalogue, the volume is the token, CA and namespace alone.
	maps, pods = censusRender(t, withRelease(true, ""))
	if len(maps) != 0 || len(censusSources(pods["user-management"])) != 3 {
		t.Fatalf("census without a catalogue rendered one: %+v", maps)
	}

	maps, pods = censusRender(t, withRelease(true, catalogue))
	if len(maps) != 1 {
		t.Fatalf("want one catalogue ConfigMap, got %d", len(maps))
	}
	cm := maps[0]
	if cm.Immutable == nil || !*cm.Immutable || cm.Namespace == "" || !reflect.DeepEqual(cm.Data, map[string]string{"release.json": catalogue}) ||
		cm.Name != "dc-devicechain-claim-readiness-release-"+fmt.Sprintf("%x", sha256.Sum256([]byte(catalogue)))[:20] {
		t.Fatalf("unexpected catalogue ConfigMap: %+v", cm)
	}
	sources := censusSources(pods["user-management"])
	if len(sources) != 4 || sources[3].ConfigMap == nil || sources[3].ConfigMap.Name != cm.Name ||
		sources[3].ConfigMap.Optional == nil || !*sources[3].ConfigMap.Optional ||
		!reflect.DeepEqual(sources[3].ConfigMap.Items, []corev1.KeyToPath{{Key: "release.json", Path: "release.json"}}) {
		t.Fatalf("catalogue is not projected into the census volume: %+v", sources)
	}
	for area, pod := range pods {
		if area == "user-management" {
			continue
		}
		for _, volume := range pod.Volumes {
			if volume.ConfigMap != nil && volume.ConfigMap.Name == cm.Name {
				t.Fatalf("%s mounts the census catalogue", area)
			}
			if volume.Projected != nil {
				for _, source := range volume.Projected.Sources {
					if source.ConfigMap != nil && source.ConfigMap.Name == cm.Name {
						t.Fatalf("%s projects the census catalogue", area)
					}
				}
			}
		}
	}

	// Another catalogue is another object, so the user-management template changes with it.
	otherMaps, otherPods := censusRender(t, withRelease(true, other))
	if len(otherMaps) != 1 || otherMaps[0].Name == cm.Name || censusSources(otherPods["user-management"])[3].ConfigMap.Name != otherMaps[0].Name {
		t.Fatalf("a changed catalogue reused the ConfigMap name %s", cm.Name)
	}
}

func TestOwnerEnrolmentProjections(t *testing.T) {
	const enrol = "claimReadinessCensus:\n  enabled: true\n  release: catalogue\n"
	for _, preview := range []string{"", "fleetSnapshotScalePreview", "buildingsPreview"} {
		input := buildingChartFiles + enrol
		dm := "dc-devicechain-owner-device-management"
		if preview != "" {
			input += preview + ":\n  enabled: true\n"
			dm = "dc-devicechain-snapshot-scale"
		}
		_, pods := censusRender(t, input)
		owners := map[string]string{"device-management": dm, "command-delivery": "dc-devicechain-owner-command-delivery"}
		for area, account := range owners {
			p := pods[area]
			if p.ServiceAccountName != account || p.AutomountServiceAccountToken == nil || *p.AutomountServiceAccountToken {
				t.Fatalf("wrong account for %s", area)
			}
		}
		for area, p := range pods {
			found := false
			for _, v := range p.Volumes {
				if v.Name != "owner-enrolment" {
					continue
				}
				found = true
				if area == "user-management" {
					if v.Secret == nil || v.Secret.SecretName != "dc-devicechain-owner-tls" {
						t.Fatal("issuer TLS mount missing")
					}
					continue
				}
				if owners[area] == "" || v.Projected == nil || len(v.Projected.Sources) != 2 {
					t.Fatalf("unexpected owner projection for %s", area)
				}
				token := v.Projected.Sources[0].ServiceAccountToken
				ca := v.Projected.Sources[1].ConfigMap
				if token == nil || token.Path != "token" || token.Audience != "devicechain/claims/v2/enrol" || token.ExpirationSeconds == nil || *token.ExpirationSeconds != 600 || ca == nil || ca.Name != "dc-devicechain-owner-ca" {
					t.Fatalf("incorrect owner credential for %s", area)
				}
			}
			if found != (area == "user-management" || owners[area] != "") {
				t.Fatalf("wrong owner mount for %s", area)
			}
		}
	}
}
