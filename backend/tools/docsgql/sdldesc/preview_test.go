// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sdldesc_test

import (
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-docsgql/sdldesc"
)

func TestPreviewSurfaceDescriptionsAreComplete(t *testing.T) {
	// Check each operation and its arguments, and each dedicated type and its members.
	// Shared pagination stays covered even where a Preview operation uses it.
	surfaces := map[string][]string{
		"ai-inference-admin":        {"Query.tenantInferenceUsage", "TenantInferenceUsageDay"},
		"outbound-connectors-admin": {"Query.tenantConnectorUsage", "TenantConnectorUsageDay"},
		"device-management": {
			"Query.previewDelegatedAlarmAck", "Query.delegatedAlarmAckReceipt",
			"Query.delegatedAlarmAckReceipts", "Query.delegatedAlarmAckForReview",
			"Mutation.submitDelegatedAlarmAck", "Mutation.approveDelegatedAlarmAck",
			"Mutation.rejectDelegatedAlarmAck", "DelegatedAlarmAckInput", "DelegatedAlarmAckTarget",
			"DelegatedAlarmAckPreview", "DelegatedAlarmAckReceipt", "DelegatedAlarmAckReceiptPage",
			"PaginationInput", "SearchResultsPagination",
		},
	}
	served, err := sdldesc.LoadServed("../../../services")
	if err != nil {
		t.Fatal(err)
	}
	schemas := make(map[string][]sdldesc.Element)
	for _, schema := range served {
		schemas[schema.Name] = schema.Elements
	}
	for name, roots := range surfaces {
		for _, root := range roots {
			want := root != "PaginationInput" && root != "SearchResultsPagination"
			found := false
			for _, e := range schemas[name] {
				if e.Coord == root {
					found = true
				} else if !strings.HasPrefix(e.Coord, root+".") && !strings.HasPrefix(e.Coord, root+"(") {
					continue
				}
				preview := strings.HasPrefix(e.Desc, "Preview.") || strings.HasPrefix(e.Desc, "(Preview:")
				if preview != want {
					t.Errorf("%s %s: want Preview=%t, got %q", name, e.Coord, want, e.Desc)
				}
			}
			if !found {
				t.Errorf("%s: missing %s", name, root)
			}
		}
	}

	for _, dir := range []string{
		"docs",
		"i18n/es/docusaurus-plugin-content-docs/current",
		"i18n/zh-CN/docusaurus-plugin-content-docs/current",
	} {
		for _, page := range []string{"deployment/versioning-policy.md", "reference/graphql-api.md"} {
			path := "../../../../docs/" + dir + "/" + page
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			for _, roots := range surfaces {
				for _, root := range roots {
					if _, op, ok := strings.Cut(root, "."); ok && !strings.Contains(body, "`"+op+"`") {
						t.Errorf("%s: missing Preview operation %s", path, op)
					}
				}
			}
		}
	}
}
