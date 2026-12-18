// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-docsgql/apicompat/jsonschema"
)

const instanceRoot = "../../../../.."
const instanceCRDPath = "backend/k8s/config/crd/bases/" + jsonschema.InstanceCRD
const instanceSnapshotPath = "../../apicompat/jsonschema/testdata/instance-v1/schema.yaml"

func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func writeFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstanceV1Contract(t *testing.T) {
	head := t.TempDir()
	crd := readFixture(t, filepath.Join(instanceRoot, instanceCRDPath))
	path := filepath.Join(head, instanceCRDPath)
	for _, file := range []string{"v1/instance_types.go", "v1/recovery_types.go", "v1beta1/alert_routing.go"} {
		file = filepath.Join("backend/k8s/api", file)
		writeFixture(t, filepath.Join(head, file), readFixture(t, filepath.Join(instanceRoot, file)))
	}
	// Exercise the real CRD and exit-code path, and derive a fresh baseline so these
	// controls keep testing a single change as optional fields land.
	writeFixture(t, path, crd)
	baseline := filepath.Join(t.TempDir(), "baseline.yaml")
	if err := exportInstanceV1(head, baseline); err != nil {
		t.Fatal(err)
	}

	const profile = "              profile:\n"
	const profileType = "                  \"telemetry\", \"ingest-only\"). Empty means the default profile.\n                type: string"
	const profileBlock = profile + "                description: |-\n                  Profile names a curated set of functional areas (\"default\", \"full\",\n" + profileType + "\n"
	const specRequired = "            - managed\n            - provider\n"
	const providerMin = "                  cluster. Immutable: an instance cannot move between providers in place.\n                minLength: 1"
	const betaServedStorage = "    served: true\n    storage: false"
	for _, tt := range []struct {
		name, old, new, want string
		code                 int
	}{
		{"identical", "", "", "0 breaking, 0 dangerous, 0 safe", 0},
		{"field removed", profileBlock, "", "$.spec.profile property-removed", 1},
		{"field renamed", profile, "              renamedProfile:\n", "FAIL " + jsonschema.InstanceCRD + "#v1: $.spec.profile property-removed", 1},
		{"field retyped", profileType, strings.Replace(profileType, "type: string", "type: boolean", 1), "$.spec.profile type-narrowed", 1},
		{"type widened", "                      format: int32\n                      type: integer", "                      format: int32\n                      type: number", "type-widened", 1},
		{"optional became required", specRequired, specRequired + "            - profile\n", "$.spec.profile required-added", 1},
		{"optional field added", profile, "              zzSelfTestOptional:\n                type: string\n" + profile, "0 breaking, 0 dangerous, 1 safe", 0},
		{"enum narrowed", "                - loadbalancer\n", "", "$.spec.mqttExposure enum-narrowed", 1},
		{"bound tightened", providerMin, strings.Replace(providerMin, "minLength: 1", "minLength: 2", 1), "$.spec.provider{minLength} bound-tightened", 1},
		{"CEL changed", "                  rule: self == oldSelf", "                  rule: self == oldSelf && self != ''", "x-kubernetes-validations", 1},
		{"status condition shape changed", "                  - lastTransitionTime\n", "", "$.status.conditions[].lastTransitionTime required-removed", 1},
		{"status subresource removed", "    subresources:\n      status: {}\n", "", "v1.subresources contract-changed", 1},
		{"printer column changed", "      name: Provider\n", "      name: ProviderName\n", "v1.additionalPrinterColumns.Provider contract-changed", 1},
		{"resource name changed", "    plural: instances\n", "    plural: installations\n", "resource.names contract-changed", 1},
		{"v1 no longer served", "    served: true\n    storage: true", "    served: false\n    storage: true", "v1.served contract-changed", 1},
		{"v1 storage disabled", "    served: true\n    storage: true", "    served: true\n    storage: false", "v1.storage contract-changed", 1},
		{"beta version ignored", betaServedStorage, "    served: false\n    storage: false", "0 breaking, 0 dangerous, 0 safe", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := crd
			if tt.old != "" {
				body = strings.Replace(crd, tt.old, tt.new, 1)
				if body == crd {
					t.Fatal("could not plant change")
				}
			}
			writeFixture(t, path, body)
			var out strings.Builder
			code, err := checkInstanceV1(baseline, head, "", &out)
			if err != nil || code != tt.code || !strings.Contains(out.String(), tt.want) {
				t.Fatalf("exit %d, error %v, output %q; want exit %d and %q", code, err, out.String(), tt.code, tt.want)
			}
		})
	}
	writeFixture(t, path, crd)
	var out strings.Builder
	if code, err := checkInstanceV1(baseline, head, head, &out); err != nil || code != 0 {
		t.Fatalf("matching snapshot provenance: exit %d, error %v, output %q", code, err, out.String())
	}
	writeFixture(t, path, strings.Replace(crd, "    name: v1\n", "    name: v2\n", 1))
	if code, err := checkInstanceV1(baseline, head, "", &out); code != 2 || err == nil || !strings.Contains(err.Error(), "missing the Instance v1") {
		t.Fatalf("missing version: exit %d, error %v", code, err)
	}
	writeFixture(t, path, crd+"\n---\nkind: CustomResourceDefinition\n")
	if code, err := checkInstanceV1(baseline, head, "", &out); code != 2 || err == nil || !strings.Contains(err.Error(), "single YAML document") {
		t.Fatalf("multiple YAML documents: exit %d, error %v", code, err)
	}
	writeFixture(t, path, crd)
	types := filepath.Join(head, "backend/k8s/api/v1/instance_types.go")
	source := readFixture(t, types)
	writeFixture(t, types, strings.Replace(source, `ConditionReady = "Ready"`, `ConditionReady = "Available"`, 1))
	if code, err := checkInstanceV1(baseline, head, "", &out); err != nil || code != 1 || !strings.Contains(out.String(), "vocabulary.ConditionReady") {
		t.Fatalf("changed condition vocabulary: exit %d, error %v, output %q", code, err, out.String())
	}
	if code, err := checkInstanceV1(baseline, head, head, &out); code != 2 || err == nil || !strings.Contains(err.Error(), "differs from its tagged") {
		t.Fatalf("changed snapshot provenance: exit %d, error %v", code, err)
	}
}

func TestCheckedInInstanceV1Snapshot(t *testing.T) {
	var out strings.Builder
	if code, err := checkInstanceV1(instanceSnapshotPath, instanceRoot, "", &out); err != nil || code != 0 {
		t.Fatalf("exit %d, error %v, output %q", code, err, out.String())
	}
	if code, err := checkInstanceV1("missing-baseline.yaml", instanceRoot, "", &out); code != 2 || err == nil {
		t.Fatalf("missing snapshot: exit %d, error %v", code, err)
	}
}
