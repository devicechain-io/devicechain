// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package v1_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	extensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// The API-server suite also exercises these transitions over HTTP. Use the
// Kubernetes CEL validator here so the transition judge can run without envtest.
func TestOptionalIdentityFieldRemovalFailsCEL(t *testing.T) {
	for version, entry := range versionsOf(t, loadCRD(t)) {
		t.Run(version, func(t *testing.T) {
			raw, err := json.Marshal(entry["schema"])
			if err != nil {
				t.Fatal(err)
			}
			var validation extensionsv1.CustomResourceValidation
			if err := json.Unmarshal(raw, &validation); err != nil {
				t.Fatal(err)
			}
			spec := validation.OpenAPIV3Schema.Properties["spec"]
			var internal apiextensions.JSONSchemaProps
			if err := extensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(&spec, &internal, nil); err != nil {
				t.Fatal(err)
			}
			structural, err := schema.NewStructural(&internal)
			if err != nil {
				t.Fatal(err)
			}
			validator := cel.NewValidator(structural, false, 1_000_000)
			old := map[string]interface{}{"provider": "local", "managed": false, "cluster": "kind-dc", "sharding": "scale"}
			errs, _ := validator.Validate(t.Context(), field.NewPath("spec"), structural, maps.Clone(old), old, 1_000_000)
			if len(errs) != 0 {
				t.Fatalf("unchanged identity was rejected: %v", errs)
			}
			for _, key := range []string{"cluster", "sharding"} {
				updated := maps.Clone(old)
				delete(updated, key)
				errs, _ := validator.Validate(t.Context(), field.NewPath("spec"), structural, updated, old, 1_000_000)
				if len(errs) != 1 || !strings.Contains(errs[0].Detail, key+" is immutable") {
					t.Errorf("removing %s must fail its immutability rule, got %v", key, errs)
				}
			}
		})
	}
}
