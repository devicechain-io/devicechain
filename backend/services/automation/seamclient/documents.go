// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

// Document is one GraphQL document this client sends to device-management's tenant plane. The
// client sends nothing else: query takes a Document, never a string, and every Document is in
// Documents, which the registry test validates against the schema device-management serves.
type Document struct {
	// Op is the metric label for calls that send it (one of Ops).
	Op string
	// Field is the one top-level field it selects; its answer is data[Field].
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

	boundedDigestQuery = `query IntentSeamDigestBounded($target: IntentSeamTargetInput!, $key: String!, $observationBound: Int!) {
  configurationKeyStateDigest(target: $target, key: $key, observationBound: $observationBound) {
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

	// The page selects no reason: a rejection is read by its code alone, so the words
	// device-management gives for it never arrive and cannot be kept.
	pageQuery = `query IntentSeamPage($target: IntentSeamTargetInput!, $key: String!, $afterId: String, $limit: Int!) {
  configurationKeyState(target: $target, key: $key, afterId: $afterId, limit: $limit) {
    rejected
    code
    resolvedVersion
    rows { deviceId token declaredValueType present valueType valueDigest }
    nextCursor
  }
}`

	// The preview selects the refusals as counts by code, never the refused tokens.
	previewQuery = `query IntentSeamPreview($kind: String!, $configSet: BulkChangeConfigSetInput!, $deviceTokens: [String!]!) {
  previewIntentBulkChange(kind: $kind, configSet: $configSet, deviceTokens: $deviceTokens) {
    admittedCount
    refusedCount
    refusalCounts { code count }
    requestDigest
    planDigest
    contractDigest
  }
}`

	standingQuery = `query IntentSeamStanding($principal: String!) {
  bulkChangeGranteeStanding(principal: $principal) {
    qualifies
  }
}`

	readinessQuery = `query IntentSeamReadiness {
  intentBulkChangeReadiness {
    ready
  }
}`

	executionQuery = `query IntentExecution($intentToken: String!) {
  intentExecution(intentToken: $intentToken) {
    state
    termsDigest
    approvalDigest
    approvalRound
  }
}`

	offerMutation = `mutation OfferIntentExecution($input: IntentExecutionOfferInput!) {
  offerIntentExecution(input: $input) {
    state
    termsDigest
    approvalDigest
    approvalRound
  }
}`

	waveMutation = `mutation RunIntentWave($input: IntentWaveInput!) {
  runIntentWave(input: $input) {
    code
  }
}`
)

var (
	digestDocument          = Document{Op: OpDigest, Field: "configurationKeyStateDigest", Text: digestQuery}
	boundedDigestDocument   = Document{Op: OpDigest, Field: "configurationKeyStateDigest", Text: boundedDigestQuery}
	intersectDocument       = Document{Op: OpIntersect, Field: "groupTargetsIntersect", Text: intersectQuery}
	legacyIntersectDocument = Document{Op: OpIntersect, Field: "groupTargetsIntersect", Text: legacyIntersectQuery}
	pageDocument            = Document{Op: OpPage, Field: "configurationKeyState", Text: pageQuery}
	previewDocument         = Document{Op: OpPreview, Field: "previewIntentBulkChange", Text: previewQuery}
	standingDocument        = Document{Op: OpStanding, Field: "bulkChangeGranteeStanding", Text: standingQuery}
	readinessDocument       = Document{Op: OpReadiness, Field: "intentBulkChangeReadiness", Text: readinessQuery}
	executionDocument       = Document{Op: OpExecution, Field: "intentExecution", Text: executionQuery}
	offerDocument           = Document{Op: OpOffer, Field: "offerIntentExecution", Text: offerMutation}
	waveDocument            = Document{Op: OpWave, Field: "runIntentWave", Text: waveMutation}
)

// Documents is the registry: every document the client sends, one per seam query device-management
// serves, plus the bounded form of the digest query and the legacy intersection document (the same
// query without the overlap size) that Intersect falls back to when an older device-management does
// not serve the size fields.
//
// Exactly two are mutations. Neither confers authority: device-management keeps the first until a
// person starts it, and judges the second on what that person started.
func Documents() []Document {
	return []Document{digestDocument, intersectDocument, pageDocument, previewDocument, standingDocument, readinessDocument, boundedDigestDocument, legacyIntersectDocument, countsDocument,
		executionDocument, offerDocument, waveDocument}
}
