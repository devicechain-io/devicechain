// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"slices"
	"testing"

	operatorconfig "github.com/devicechain-io/dc-k8s/config"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// The executor's Bootstrap block names a size from the InstanceOperation definition's enum, and
// the executor checks it against the same list; --size is the list a person picks from. They are
// one vocabulary: a size added here and not there would be one no executor request can carry.
func TestSizeNamesAreTheBootstrapBlockEnum(t *testing.T) {
	raw, err := operatorconfig.CrdFiles().ReadFile("crd/bases/core.devicechain.io_instanceoperations.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd extv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	var enum []string
	for _, v := range crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["bootstrap"].Properties["size"].Enum {
		var s string
		if err := yaml.Unmarshal(v.Raw, &s); err != nil {
			t.Fatal(err)
		}
		enum = append(enum, s)
	}
	slices.Sort(enum)
	names := slices.Sorted(slices.Values(SizeNames()))
	if len(enum) == 0 || !slices.Equal(names, enum) {
		t.Fatalf("--size %v, bootstrap block enum %v", names, enum)
	}
}
