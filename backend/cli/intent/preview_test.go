// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"os"
	"testing"

	"github.com/graph-gophers/graphql-go"
)

func TestPreviewAndShadowDocumentsAreValidAgainstTheServedSchema(t *testing.T) {
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := graphql.ParseSchema(string(raw), nil, graphql.UseStringDescriptions())
	if err != nil {
		t.Fatal(err)
	}
	const from = "2026-01-01T00:00:00Z"
	for _, tc := range []struct {
		name string
		doc  string
		vars map[string]any
	}{
		{"preview", previewQuery, map[string]any{"spec": "{}"}},
		{"preview with token", previewQuery, map[string]any{"spec": "{}", "token": "harbor-mode"}},
		{"status", statusQuery, map[string]any{"token": "harbor-mode"}},
		{"plans", plansQuery, map[string]any{"token": "harbor-mode", "criteria": map[string]any{"pageNumber": 2, "pageSize": 25}}},
		{"open report", shadowReportQuery, map[string]any{"token": "harbor-mode", "from": from}},
		{"bounded report", shadowReportQuery, map[string]any{"token": "harbor-mode", "from": from, "to": "2026-01-02T00:00:00Z"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if errs := schema.ValidateWithVariables(tc.doc, tc.vars); len(errs) != 0 {
				t.Fatalf("document invalid against the served schema: %v", errs)
			}
		})
	}
}
