// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"slices"
	"testing"

	operatorconfig "github.com/devicechain-io/dc-k8s/config"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// bootstrapCRDEnum returns the enum the InstanceOperation definition gives spec.bootstrap.<field>.
func bootstrapCRDEnum(t *testing.T, field string) []string {
	t.Helper()
	raw, err := operatorconfig.CrdFiles().ReadFile("crd/bases/core.devicechain.io_instanceoperations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd extv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	prop := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["bootstrap"].Properties[field]
	var out []string
	for _, v := range prop.Enum {
		var s string
		if err := yaml.Unmarshal(v.Raw, &s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// The executor's vocabularies and the definition's enums are one list each: a profile or size
// the definition admits and the executor refuses, or the reverse, is a drift caught here.
func TestBootstrapVocabulariesMatchTheDefinition(t *testing.T) {
	for field, ours := range map[string][]string{"profile": bootstrapProfiles, "size": bootstrapSizes} {
		got := slices.Sorted(slices.Values(ours))
		want := bootstrapCRDEnum(t, field)
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s: executor %v, definition %v", field, got, want)
		}
	}
}
