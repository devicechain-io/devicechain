// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// The publisher may touch the usage ConfigMaps by name and nothing else, and only
// event-management gets the credential.
func TestUsageReportsCredentialReachesOnlyTheReportConfigMaps(t *testing.T) {
	const template, name = "devicechain/templates/usage-reports.yaml", "dc-devicechain-usage"
	base := "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	for _, enabled := range []bool{false, true} {
		input := base
		if enabled {
			input += "usageReports:\n  enabled: true\n"
		}
		files, err := renderWithRootKeyLookup(t, input, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (strings.TrimSpace(files[template]) != "") != enabled {
			t.Fatalf("usage report objects rendered with enabled=%v", enabled)
		}
		if enabled {
			checkUsageObjects(t, files[template], name)
		}
		decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(files["devicechain/templates/deployment.yaml"]), 4096)
		var checked int
		for {
			var d appsv1.Deployment
			if err := decoder.Decode(&d); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal(err)
			}
			if d.Kind != "Deployment" {
				continue
			}
			checked++
			want := enabled && d.Spec.Template.Labels["devicechain.io/functional-area"] == "event-management"
			pod := d.Spec.Template.Spec
			volume := slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool {
				return v.Name == "usage-reports" && v.Projected != nil && len(v.Projected.Sources) == 3
			})
			mount := slices.ContainsFunc(pod.Containers[0].VolumeMounts, func(v corev1.VolumeMount) bool {
				return v.Name == "usage-reports" && v.ReadOnly && v.MountPath == "/var/run/devicechain/usage-reports"
			})
			env := slices.ContainsFunc(pod.Containers[0].Env, func(e corev1.EnvVar) bool {
				return e.Name == "DC_USAGE_REPORTS" && e.Value == "true"
			})
			if volume != want || mount != want || env != want || (pod.ServiceAccountName == name) != want {
				t.Errorf("%s: volume=%v mount=%v env=%v account=%s, want all %v", d.Name, volume, mount, env, pod.ServiceAccountName, want)
			}
		}
		if checked == 0 {
			t.Fatal("no Deployment was rendered")
		}
	}
}

func checkUsageObjects(t *testing.T, manifest, name string) {
	t.Helper()
	var slots []string
	// core/usagereport's Slots and ConfigMapName, which its own test pins to the same values.
	for i := range 62 {
		slots = append(slots, fmt.Sprintf("dc-devicechain-usage-%02d", i))
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	var account corev1.ServiceAccount
	var writer, reader rbacv1.Role
	var binding rbacv1.RoleBinding
	for _, object := range []any{&account, &writer, &binding, &reader} {
		if err := decoder.Decode(object); err != nil {
			t.Fatal(err)
		}
	}
	for role, verbs := range map[*rbacv1.Role][]string{&writer: {"get", "patch"}, &reader: {"get"}} {
		if len(role.Rules) != 1 || !slices.Equal(role.Rules[0].Resources, []string{"configmaps"}) ||
			!slices.Equal(role.Rules[0].ResourceNames, slots) || !slices.Equal(role.Rules[0].Verbs, verbs) {
			t.Errorf("role %s: %+v", role.Name, role.Rules)
		}
	}
	if account.Name != name || writer.Name != name || reader.Name != name+"-reader" || binding.RoleRef.Name != name ||
		len(binding.Subjects) != 1 || binding.Subjects[0].Name != name {
		t.Errorf("account %s, roles %s and %s, binding %+v", account.Name, writer.Name, reader.Name, binding)
	}
	var got []string
	for {
		var object corev1.ConfigMap
		if err := decoder.Decode(&object); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		// Rendered data would be reset by every upgrade.
		if object.Kind != "ConfigMap" || len(object.Data)+len(object.BinaryData) != 0 {
			t.Errorf("unexpected object %s %s", object.Kind, object.Name)
		}
		got = append(got, object.Name)
	}
	if !slices.Equal(got, slots) {
		t.Errorf("ConfigMaps %v", got)
	}
}
