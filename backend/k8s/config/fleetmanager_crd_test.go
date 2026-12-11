// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"context"
	"strings"
	"testing"

	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	extv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structural "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	celvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	apivalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/yaml"
)

func TestFleetManagerAdmission(t *testing.T) {
	data, err := overlay.ReadFile("crd/bases/core.devicechain.io_fleetmanagers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd extv1.CustomResourceDefinition
	if err := yaml.UnmarshalStrict(data, &crd); err != nil {
		t.Fatal(err)
	}
	if crd.Name != "fleetmanagers.core.devicechain.io" || crd.Spec.Names.Kind != "FleetManager" ||
		crd.Spec.Names.ListKind != "FleetManagerList" || crd.Spec.Group != "core.devicechain.io" ||
		crd.Spec.Scope != extv1.ClusterScoped || len(crd.Spec.Versions) != 1 {
		t.Fatalf("unexpected FleetManager CRD: %v", crd.Spec)
	}
	version := crd.Spec.Versions[0]
	if version.Name != "v1alpha1" || !version.Served || !version.Storage || version.Schema == nil {
		t.Fatalf("unexpected FleetManager version: %v", version)
	}

	var schema ext.JSONSchemaProps
	if err := extv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(version.Schema.OpenAPIV3Schema, &schema, nil); err != nil {
		t.Fatal(err)
	}
	s, err := structural.NewStructural(&schema)
	if err != nil {
		t.Fatal(err)
	}
	openAPI, _, err := apivalidation.NewSchemaValidator(&schema)
	if err != nil {
		t.Fatal(err)
	}
	const budget = 10_000_000
	cel := celvalidation.NewValidator(s, true, budget)
	if cel == nil {
		t.Fatal("FleetManager CRD has no CEL validator")
	}
	record := func(name, namespace string) map[string]any {
		return map[string]any{
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"namespace": namespace},
		}
	}
	base := record("cluster", "dc-fleet")
	for _, tc := range []struct {
		name             string
		obj              map[string]any
		old              map[string]any
		wantOpenAPIError bool
		wantCELMessage   string
	}{
		{name: "valid create", obj: base},
		{name: "unchanged namespace can update", obj: base, old: base},
		{name: "wrong name", obj: record("other", "dc-fleet"), wantCELMessage: "FleetManager must be named cluster"},
		{name: "namespace changed", obj: record("cluster", "other"), old: base, wantCELMessage: "namespace is immutable"},
		{name: "namespace removed", obj: map[string]any{"metadata": base["metadata"], "spec": map[string]any{}}, old: base, wantOpenAPIError: true},
		{name: "spec omitted", obj: map[string]any{"metadata": base["metadata"]}, wantOpenAPIError: true},
		{name: "namespace malformed", obj: record("cluster", "Not_a_namespace"), wantOpenAPIError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := field.NewPath("object")
			openAPIErrs := apivalidation.ValidateCustomResource(path, tc.obj, openAPI)
			if (len(openAPIErrs) != 0) != tc.wantOpenAPIError {
				t.Fatalf("OpenAPI errors = %v, want error = %t", openAPIErrs, tc.wantOpenAPIError)
			}
			if tc.wantOpenAPIError {
				return
			}
			var old any
			if tc.old != nil {
				old = tc.old
			}
			errs, _ := cel.Validate(context.Background(), path, s, tc.obj, old, budget)
			if tc.wantCELMessage == "" {
				if len(errs) != 0 {
					t.Fatalf("valid FleetManager rejected: %v", errs)
				}
			} else if len(errs) != 1 || !strings.Contains(errs[0].Detail, tc.wantCELMessage) {
				t.Fatalf("CEL errors = %v, want %q", errs, tc.wantCELMessage)
			}
		})
	}
}
