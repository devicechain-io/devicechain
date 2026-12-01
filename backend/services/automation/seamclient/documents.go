// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

// Document is one GraphQL document this client sends to device-management's tenant plane. The
// client sends nothing else: query takes a Document, never a string, and every Document is in
// Documents, which the registry test validates against the schema device-management serves.
type Document struct {
	// Op is the metric label for calls that send it (OpDigest, OpIntersect).
	Op string
	// Field is the one top-level Query field it selects; its answer is data[Field].
	Field string
	// Text is the document, exactly as sent.
	Text string
}

// The documents' text, as constants so the repository's document sweep (which reads Go string
// constants under backend/) validates and costs them too.
const (
	digestQuery = `query IntentSeamDigest($target: IntentSeamTargetInput!, $key: String!) {
  configurationKeyStateDigest(target: $target, key: $key) {
    rejected
    code
    reason
    resolvedVersion
    memberCount
    digest
    declarations { declaredValueType count }
    presentCount
    oversizeCount
  }
}`

	intersectQuery = `query IntentSeamIntersect($a: IntentSeamTargetInput!, $b: IntentSeamTargetInput!) {
  groupTargetsIntersect(a: $a, b: $b) {
    rejected
    code
    reason
    intersects
    overlapCount
    overlapCountCapped
  }
}`

	legacyIntersectQuery = `query IntentSeamIntersectLegacy($a: IntentSeamTargetInput!, $b: IntentSeamTargetInput!) {
  groupTargetsIntersect(a: $a, b: $b) {
    rejected
    code
    reason
    intersects
  }
}`
)

var (
	digestDocument          = Document{Op: OpDigest, Field: "configurationKeyStateDigest", Text: digestQuery}
	intersectDocument       = Document{Op: OpIntersect, Field: "groupTargetsIntersect", Text: intersectQuery}
	legacyIntersectDocument = Document{Op: OpIntersect, Field: "groupTargetsIntersect", Text: legacyIntersectQuery}
)

// Documents is the registry: every document the client sends. The other four seam queries
// (configurationKeyState, previewIntentBulkChange, bulkChangeGranteeStanding,
// intentBulkChangeReadiness) join it with the slice that first calls them.
func Documents() []Document {
	return []Document{digestDocument, intersectDocument, legacyIntersectDocument}
}
