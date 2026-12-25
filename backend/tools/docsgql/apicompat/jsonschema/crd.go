// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package jsonschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"

	"go.yaml.in/yaml/v3"
)

// LoadCRD reads a CustomResourceDefinition and returns the openAPIV3Schema of each of
// its versions, keyed by version name. Each is normalized through JSON so the differ
// sees the same types it sees for a .json schema.
func LoadCRD(path string) (map[string]any, error) {
	doc, err := readCRD(path)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, v := range doc.Spec.Versions {
		if v.Schema.OpenAPIV3Schema != nil {
			out[v.Name] = v.Schema.OpenAPIV3Schema
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s declares no version with an openAPIV3Schema", path)
	}
	return out, nil
}

type crdVersion struct {
	Name                     string           `json:"name" yaml:"name"`
	Served                   bool             `json:"served" yaml:"served"`
	Storage                  bool             `json:"storage" yaml:"storage"`
	AdditionalPrinterColumns []map[string]any `json:"additionalPrinterColumns" yaml:"additionalPrinterColumns"`
	Subresources             map[string]any   `json:"subresources" yaml:"subresources"`
	Schema                   struct {
		OpenAPIV3Schema map[string]any `json:"openAPIV3Schema" yaml:"openAPIV3Schema"`
	} `json:"schema" yaml:"schema"`
}

type crdDocument struct {
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
	Kind       string `json:"kind" yaml:"kind"`
	Metadata   struct {
		Name string `json:"name" yaml:"name"`
	} `json:"metadata" yaml:"metadata"`
	Spec struct {
		Group                 string         `json:"group" yaml:"group"`
		Names                 map[string]any `json:"names" yaml:"names"`
		Scope                 string         `json:"scope" yaml:"scope"`
		PreserveUnknownFields bool           `json:"preserveUnknownFields" yaml:"preserveUnknownFields"`
		Conversion            map[string]any `json:"conversion" yaml:"conversion"`
		Versions              []crdVersion   `json:"versions" yaml:"versions"`
	} `json:"spec" yaml:"spec"`
}

func readCRD(path string) (*crdDocument, error) {
	doc, err := readSchemaYAML[crdDocument](path)
	if err != nil {
		return nil, err
	}
	if doc.Kind != "CustomResourceDefinition" {
		return nil, fmt.Errorf("%s is a %q, not a CustomResourceDefinition", path, doc.Kind)
	}
	return doc, nil
}

func readSchemaYAML[T any](path string) (*T, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc T
	decoder := yaml.NewDecoder(bytes.NewReader(b))
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%s: expected a single YAML document", path)
	}
	// Normalize YAML numbers and maps to the forms used by the JSON Schema differ.
	j, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var normalized T
	if err := json.Unmarshal(j, &normalized); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &normalized, nil
}

// SortedVersions lists a CRD's versions in a stable order.
func SortedVersions(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
