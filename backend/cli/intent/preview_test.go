// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"os"
	"testing"

	"github.com/graph-gophers/graphql-go"
)

// The preview document must be valid against the schema the automation area serves,
// with and without the optional token.
func TestPreviewDocumentIsValidAgainstTheServedSchema(t *testing.T) {
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := graphql.ParseSchema(string(raw), nil, graphql.UseStringDescriptions())
	if err != nil {
		t.Fatal(err)
	}
	for _, vars := range []map[string]any{
		{"spec": "{}"},
		{"spec": "{}", "token": "harbor-mode"},
	} {
		if errs := schema.ValidateWithVariables(previewQuery, vars); len(errs) != 0 {
			t.Fatalf("preview document invalid against the served schema: %v", errs)
		}
	}
}
