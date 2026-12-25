// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package jsonschema

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/devicechain-io/dc-docsgql/apicompat/decl"
	"go.yaml.in/yaml/v3"
)

const InstanceCRD = "core.devicechain.io_instances.yaml"
const instanceSurface = InstanceCRD + "#v1"

// InstanceV1 captures the installed schema and the public strings carried outside it.
type InstanceV1 struct {
	Resource   map[string]any    `json:"resource" yaml:"resource"`
	Version    crdVersion        `json:"version" yaml:"version"`
	Vocabulary map[string]string `json:"vocabulary" yaml:"vocabulary"`
}

func ReadInstanceV1(root string) (*InstanceV1, error) {
	path := filepath.Join(root, "backend", "k8s", "config", "crd", "bases", InstanceCRD)
	doc, err := readCRD(path)
	if err != nil {
		return nil, err
	}
	var version *crdVersion
	for i := range doc.Spec.Versions {
		v := &doc.Spec.Versions[i]
		if v.Name != "v1" {
			continue
		}
		if version != nil {
			return nil, fmt.Errorf("%s declares v1 more than once", path)
		}
		version = v
	}
	if version == nil {
		return nil, fmt.Errorf("%s is missing the Instance v1 version", path)
	}
	vocabulary, err := instanceVocabulary(filepath.Join(root, "backend", "k8s", "api"))
	if err != nil {
		return nil, err
	}
	conversion := doc.Spec.Conversion
	if conversion == nil {
		conversion = map[string]any{"strategy": "None"}
	}
	return &InstanceV1{
		Resource: map[string]any{
			"apiVersion":            doc.APIVersion,
			"name":                  doc.Metadata.Name,
			"group":                 doc.Spec.Group,
			"names":                 doc.Spec.Names,
			"scope":                 doc.Spec.Scope,
			"preserveUnknownFields": doc.Spec.PreserveUnknownFields,
			"conversion":            conversion,
		},
		Version:    *version,
		Vocabulary: vocabulary,
	}, nil
}

func instanceVocabulary(apiDir string) (map[string]string, error) {
	values := map[string]string{}
	// The alert-routing annotation still uses the same public strings for both versions.
	for _, file := range []string{"v1/instance_types.go", "v1/recovery_types.go", "v1beta1/alert_routing.go"} {
		path := filepath.Join(apiDir, filepath.FromSlash(file))
		src, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, declaration := range src.Decls {
			group, ok := declaration.(*ast.GenDecl)
			if !ok || group.Tok != token.CONST {
				continue
			}
			for _, spec := range group.Specs {
				value := spec.(*ast.ValueSpec)
				for i, ident := range value.Names {
					name := ident.Name
					if !strings.HasPrefix(name, "Condition") && !strings.HasPrefix(name, "Reason") &&
						!strings.HasPrefix(name, "Annotation") && !strings.HasPrefix(name, "Phase") &&
						!strings.HasPrefix(name, "Finalizer") && !strings.HasPrefix(name, "Alert") &&
						name != "BootstrapUnfinished" {
						continue
					}
					if i >= len(value.Values) {
						return nil, fmt.Errorf("%s: %s needs an explicit string literal", path, name)
					}
					literal, ok := value.Values[i].(*ast.BasicLit)
					if !ok || literal.Kind != token.STRING {
						return nil, fmt.Errorf("%s: %s needs a string literal", path, name)
					}
					s, err := strconv.Unquote(literal.Value)
					if err != nil {
						return nil, fmt.Errorf("%s: %s: %w", path, name, err)
					}
					if _, exists := values[name]; exists {
						return nil, fmt.Errorf("%s: duplicate vocabulary entry %s", path, name)
					}
					values[name] = s
				}
			}
		}
	}
	return values, nil
}

func LoadInstanceSnapshot(path string) (*InstanceV1, error) {
	snapshot, err := readSchemaYAML[InstanceV1](path)
	if err != nil {
		return nil, err
	}
	schema := snapshot.Version.Schema.OpenAPIV3Schema
	props, _ := schema["properties"].(map[string]any)
	if snapshot.Version.Name != "v1" || !snapshot.Version.Served || !snapshot.Version.Storage ||
		len(snapshot.Resource) == 0 || len(snapshot.Vocabulary) == 0 ||
		len(snapshot.Version.AdditionalPrinterColumns) == 0 || snapshot.Version.Subresources["status"] == nil ||
		schema["type"] != "object" || props["spec"] == nil || props["status"] == nil {
		return nil, fmt.Errorf("%s is not a complete served Instance v1 snapshot", path)
	}
	return snapshot, nil
}

func (contract *InstanceV1) Snapshot() ([]byte, error) {
	return yaml.Marshal(contract)
}

func CompareInstanceV1(base, head *InstanceV1) []decl.Change {
	changes := Compare(instanceSurface, base.Version.Schema.OpenAPIV3Schema, head.Version.Schema.OpenAPIV3Schema)
	for i := range changes {
		switch changes[i].Kind {
		case "type-widened", "format-removed", "items-unconstrained":
			// A previously published type stays fixed even if the API server would
			// accept a wider set of inputs. Readers also rely on the old type.
			changes[i].Severity = decl.Breaking
		case "required-removed":
			if strings.HasPrefix(changes[i].Coord, "$.status.") {
				// Status readers rely on the required members of a present object,
				// such as the type and transition time of a condition.
				changes[i].Severity = decl.Breaking
			}
		}
	}
	check := func(coord string, old, current any) {
		if !reflect.DeepEqual(old, current) {
			changes = append(changes, decl.Change{
				Surface: instanceSurface, Coord: coord, Kind: "contract-changed", Severity: decl.Breaking,
				Detail: fmt.Sprintf("%s -> %s", brief(old), brief(current)),
			})
		}
	}
	for _, key := range sortedKeys(base.Resource) {
		check("resource."+key, base.Resource[key], head.Resource[key])
	}
	check("v1.served", base.Version.Served, head.Version.Served)
	check("v1.storage", base.Version.Storage, head.Version.Storage)
	check("v1.subresources", base.Version.Subresources, head.Version.Subresources)
	baseColumns, headColumns := base.Version.AdditionalPrinterColumns, head.Version.AdditionalPrinterColumns
	check("v1.additionalPrinterColumns.length", len(baseColumns), len(headColumns))
	for i := range min(len(baseColumns), len(headColumns)) {
		check("v1.additionalPrinterColumns."+str(baseColumns[i]["name"]), baseColumns[i], headColumns[i])
	}
	for name, old := range base.Vocabulary {
		check("vocabulary."+name, old, head.Vocabulary[name])
	}
	decl.Sort(changes)
	return changes
}
