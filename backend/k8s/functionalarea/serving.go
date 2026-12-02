// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package functionalarea

import (
	"bytes"
	"fmt"
	"strings"
)

// Serving is how many pods of an area may SERVE at once. It is a property of the
// workload — what the process keeps to itself, what it binds, what it announces —
// and not of how the area is rolled out: an area that cannot run two serving pods
// cannot run them on a scale-up or a rollout alike, and an area that can is not
// made single by choosing strategy Recreate.
//
// 🔴 The zero value is NOT a classification. A manifest that leaves Serving unset
// is refused (TestEveryAreaClassifiesItsServing, and SingleServingAreas errors), so
// a new area cannot inherit either answer by omission: defaulting to ScaleOut lets
// a singleton be scaled into a silent failure, and defaulting to Single forbids an
// operator a warm standby the area supports.
//
// Nor does a lease decide it. event-processing holds a partition lease and
// warm-standbys correctly, while mcp holds none and still cannot run a second
// serving pod. The classification is stated per area, with the reason.
type Serving int

const (
	servingUnclassified Serving = iota
	// ServingScaleOut areas may run any number of serving replicas.
	ServingScaleOut
	// ServingSingle areas can only ever have ONE serving pod; the chart refuses
	// replicas above 1 for them, quoting the manifest's ServingReason.
	ServingSingle
)

// SingleServingAreas is every ServingSingle area and the operator-facing reason
// for it. It fails — rather than answering — when any catalog area is
// unclassified, or when a reason is missing where it is required or present
// where it is not, so the chart guard generated from it can never be built from a
// half-classified catalog.
func SingleServingAreas() (map[FunctionalArea]string, error) {
	out := map[FunctionalArea]string{}
	for _, area := range sortedCatalogAreas() {
		m := catalog[area]
		switch m.Serving {
		case ServingScaleOut:
			if m.ServingReason != "" {
				return nil, fmt.Errorf("functional area %q is ServingScaleOut but carries a ServingReason; a reason belongs only to a single-serving area", area)
			}
		case ServingSingle:
			if strings.TrimSpace(m.ServingReason) == "" {
				return nil, fmt.Errorf("functional area %q is ServingSingle but has no ServingReason; the chart prints it to the operator who set replicas", area)
			}
			out[area] = m.ServingReason
		default:
			return nil, fmt.Errorf("functional area %q does not classify its serving topology (Serving %d); every area must be ServingScaleOut or ServingSingle", area, m.Serving)
		}
	}
	return out, nil
}

// SingleServingTemplatePath is the chart file ServingTemplate generates, relative
// to the repository root.
const SingleServingTemplatePath = "deploy/helm/devicechain/templates/_single_serving_areas.tpl"

// ServingTemplate renders the chart's single-serving area table from the catalog:
// the named template `devicechain.singleServingAreas`, which yields a JSON object
// of area → reason for deployment.yaml to read with fromJson. The committed file
// is held to this output by TestSingleServingTemplateIsGenerated; regenerate it
// with
//
//	go test ./functionalarea -run TestSingleServingTemplateIsGenerated -update-serving-template
func ServingTemplate() ([]byte, error) {
	single, err := SingleServingAreas()
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(`{{/*
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
*/}}
{{/*
GENERATED from the functional-area catalog (backend/k8s/functionalarea, Manifest.Serving
and Manifest.ServingReason) — DO NOT EDIT. Change the catalog and regenerate:

  cd backend/k8s && go test ./functionalarea -run TestSingleServingTemplateIsGenerated -update-serving-template

devicechain.singleServingAreas: the areas that can only ever have ONE serving pod, whatever
the rollout strategy, as a JSON object of area → the reason for THAT area. deployment.yaml
refuses replicas above 1 for each, printing its reason: an operator who set replicas reads
exactly one of these, and it has to be about the area they named.
*/}}
{{- define "devicechain.singleServingAreas" -}}
{{- dict`)
	for _, area := range sortedCatalogAreas() {
		reason, ok := single[area]
		if !ok {
			continue
		}
		// A Helm raw string cannot hold a backtick, and a newline would put the
		// message to the operator over several lines.
		if strings.ContainsAny(reason, "`\r\n") {
			return nil, fmt.Errorf("functional area %q: ServingReason must be one line with no backtick", area)
		}
		fmt.Fprintf(&b, "\n    %q `%s`", string(area), reason)
	}
	b.WriteString("\n  | toJson -}}\n{{- end -}}\n")
	return b.Bytes(), nil
}

func sortedCatalogAreas() []FunctionalArea {
	areas := make([]FunctionalArea, 0, len(catalog))
	for area := range catalog {
		areas = append(areas, area)
	}
	sortAreas(areas)
	return areas
}
