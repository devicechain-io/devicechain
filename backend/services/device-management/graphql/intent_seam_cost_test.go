// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	gqlerrors "github.com/graph-gophers/graphql-go/errors"
)

// intentSeamDocuments are the six observation-seam queries as the automation service will send
// them: every field selected, and the variables each takes at the largest value the seam accepts.
// The client lives in the automation service, which this repository does not build yet, so the
// repository-wide client-document cost sweep in core/graphql cannot find them; this is that check
// for the seam until it can.
var intentSeamDocuments = map[string]struct {
	doc  string
	vars map[string]any
}{
	"configurationKeyStateDigest": {
		doc: `query SeamDigest($target: IntentSeamTargetInput!, $key: String!) {
  configurationKeyStateDigest(target: $target, key: $key) {
    rejected code reason resolvedVersion memberCount digest presentCount oversizeCount
    declarations { declaredValueType count }
  }
}`,
		vars: map[string]any{"target": map[string]any{"groupToken": "g", "version": 1}, "key": "dim"},
	},
	"configurationKeyState": {
		doc: `query SeamPage($target: IntentSeamTargetInput!, $key: String!, $afterId: String, $limit: Int!) {
  configurationKeyState(target: $target, key: $key, afterId: $afterId, limit: $limit) {
    rejected code reason resolvedVersion nextCursor
    rows { deviceId token declaredValueType present valueType valueDigest }
  }
}`,
		vars: map[string]any{"target": map[string]any{"groupToken": "g", "version": 1}, "key": "dim", "limit": 1000},
	},
	"groupTargetsIntersect": {
		doc: `query SeamIntersect($a: IntentSeamTargetInput!, $b: IntentSeamTargetInput!) {
  groupTargetsIntersect(a: $a, b: $b) { rejected code reason intersects }
}`,
		vars: map[string]any{"a": map[string]any{"groupToken": "g", "version": 1}, "b": map[string]any{"groupToken": "h", "version": 1}},
	},
	"previewIntentBulkChange": {
		doc: `query SeamPreview($kind: String!, $configSet: BulkChangeConfigSetInput!, $deviceTokens: [String!]!) {
  previewIntentBulkChange(kind: $kind, configSet: $configSet, deviceTokens: $deviceTokens) {
    admittedCount refusedCount requestDigest planDigest contractDigest
    refusalCounts { code count }
    refusals { ordinal token code }
  }
}`,
		vars: map[string]any{"kind": "config.set", "configSet": map[string]any{"key": "dim", "value": "1"}, "deviceTokens": seamTokens(10000)},
	},
	"bulkChangeGranteeStanding": {
		doc:  `query SeamStanding($principal: String!) { bulkChangeGranteeStanding(principal: $principal) { qualifies } }`,
		vars: map[string]any{"principal": "alice@example.com"},
	},
	"intentBulkChangeReadiness": {
		doc:  `query SeamReadiness { intentBulkChangeReadiness { ready } }`,
		vars: map[string]any{},
	},
}

func seamTokens(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = fmt.Sprintf("d%d", i)
	}
	return out
}

func refusalCode(err error) string {
	var qerr *gqlerrors.QueryError
	if !errors.As(err, &qerr) {
		return ""
	}
	code, _ := qerr.Extensions["code"].(string)
	return code
}

// Every seam query, at the largest page and token list the seam accepts, is valid against the
// served schema and within its cost and alias ceilings, judged by the serving path's own check.
func TestSeamDocumentsAreWithinTheWorkCeilings(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	if len(intentSeamDocuments) != 6 {
		t.Fatalf("%d seam documents; the seam serves six queries", len(intentSeamDocuments))
	}
	for field, d := range intentSeamDocuments {
		if !strings.Contains(d.doc, field+"(") && !strings.Contains(d.doc, field+" {") {
			t.Fatalf("%s: the document does not select it", field)
		}
		if errs := schema.ValidateWithVariables(d.doc, d.vars); len(errs) > 0 {
			t.Errorf("%s: not valid against the served schema: %v", field, errs)
		}
		if err := schema.CheckWork(d.doc, d.vars); err != nil {
			t.Errorf("%s: refused by the work ceilings: %v", field, err)
		}
	}
}

// The control: the check above is not one that passes everything. The page query, made wider per
// row, is refused for its cost at the seam's largest page and admitted at a small one, which shows
// the seam's limit argument is read as the page size; and a field under more names than the alias
// ceiling is refused whatever the page.
func TestSeamDocumentCostCheckCanFail(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	page := intentSeamDocuments["configurationKeyState"]
	var wide strings.Builder
	for _, f := range []string{"deviceId", "token", "declaredValueType", "present", "valueType", "valueDigest"} {
		for i := range 20 {
			fmt.Fprintf(&wide, " %s%d: %s", f, i, f)
		}
	}
	wideDoc := strings.Replace(page.doc, "rows { deviceId token declaredValueType present valueType valueDigest }",
		"rows {"+wide.String()+" }", 1)
	if wideDoc == page.doc {
		t.Fatal("the control did not widen the row selection")
	}
	if err := schema.CheckWork(wideDoc, page.vars); refusalCode(err) != "QUERY_TOO_COSTLY" {
		t.Fatalf("a 120-field row at a 1000-row page = %v; want QUERY_TOO_COSTLY", err)
	}
	small := map[string]any{}
	for k, v := range page.vars {
		small[k] = v
	}
	small["limit"] = 10
	if err := schema.CheckWork(wideDoc, small); err != nil {
		t.Fatalf("the same document at a 10-row page = %v; want admitted", err)
	}
	var aliases strings.Builder
	for i := range 21 {
		fmt.Fprintf(&aliases, " t%d: token", i)
	}
	aliasDoc := strings.Replace(page.doc, "rows { deviceId token", "rows { deviceId"+aliases.String(), 1)
	if err := schema.CheckWork(aliasDoc, small); refusalCode(err) != "TOO_MANY_ALIASES" {
		t.Fatalf("token under 21 names = %v; want TOO_MANY_ALIASES", err)
	}
}
