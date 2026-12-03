// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"testing"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

func TestOverlapCountDocumentIsServedWithinShippedCost(t *testing.T) {
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	doc := `query Overlap($a: IntentSeamTargetInput!, $b: IntentSeamTargetInput!) {
  groupTargetsIntersect(a: $a, b: $b) { rejected code reason intersects overlapCount overlapCountCapped }
}`
	vars := intentSeamDocuments["groupTargetsIntersect"].vars
	if errs := schema.ValidateWithVariables(doc, vars); len(errs) != 0 {
		t.Fatalf("overlap size is not served: %v", errs)
	}
	if err := schema.CheckWork(doc, vars); err != nil {
		t.Fatalf("overlap size exceeds shipped cost: %v", err)
	}
}
