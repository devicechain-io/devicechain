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

	// Sent only for a proposal whose target holds oversize values, so an older device-management
	// refuses nothing else for lacking the field.
	oversizeDigestQuery = `query IntentSeamOversizeDigest($target: IntentSeamTargetInput!, $key: String!, $observationBound: Int!) {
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
    oversizeDigest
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

	permitsQuery = `query IntentPermits {
  intentPermits {
    permitId
    intentToken
    approvalDigest
    approvalRound
  }
}`

	offerMutation = `mutation OfferIntentExecution($input: IntentExecutionOfferInput!) {
  offerIntentExecution(input: $input) {
    state
    termsDigest
  }
}`

	waveMutation = `mutation RunIntentWave($permitId: String!, $stopCode: String) {
  runIntentWave(permitId: $permitId, stopCode: $stopCode) {
    code
  }
}`

	withdrawMutation = `mutation WithdrawIntentPermits($permitIds: [String!]!) {
  withdrawIntentPermits(permitIds: $permitIds)
}`
)

var (
	digestDocument          = Document{Op: OpDigest, Field: "configurationKeyStateDigest", Text: digestQuery}
	boundedDigestDocument   = Document{Op: OpDigest, Field: "configurationKeyStateDigest", Text: boundedDigestQuery}
	oversizeDigestDocument  = Document{Op: OpDigest, Field: "configurationKeyStateDigest", Text: oversizeDigestQuery}
	intersectDocument       = Document{Op: OpIntersect, Field: "groupTargetsIntersect", Text: intersectQuery}
	legacyIntersectDocument = Document{Op: OpIntersect, Field: "groupTargetsIntersect", Text: legacyIntersectQuery}
	pageDocument            = Document{Op: OpPage, Field: "configurationKeyState", Text: pageQuery}
	previewDocument         = Document{Op: OpPreview, Field: "previewIntentBulkChange", Text: previewQuery}
	standingDocument        = Document{Op: OpStanding, Field: "bulkChangeGranteeStanding", Text: standingQuery}
	readinessDocument       = Document{Op: OpReadiness, Field: "intentBulkChangeReadiness", Text: readinessQuery}
	permitsDocument         = Document{Op: OpPermits, Field: "intentPermits", Text: permitsQuery}
	offerDocument           = Document{Op: OpOffer, Field: "offerIntentExecution", Text: offerMutation}
	waveDocument            = Document{Op: OpWave, Field: "runIntentWave", Text: waveMutation}
	withdrawDocument        = Document{Op: OpWithdraw, Field: "withdrawIntentPermits", Text: withdrawMutation}
)

// Documents is the registry: every document the client sends, one per seam query device-management
// serves, plus the bounded form of the digest query and the legacy intersection document (the same
// query without the overlap size) that Intersect falls back to when an older device-management does
// not serve the size fields.
//
// Exactly three are mutations. None confers authority: device-management keeps the first until a person
// starts it, judges the second on the permit that person opened, and the third only closes permits.
func Documents() []Document {
	return []Document{digestDocument, intersectDocument, pageDocument, previewDocument, standingDocument, readinessDocument, boundedDigestDocument, oversizeDigestDocument, legacyIntersectDocument, countsDocument, outcomesDocument, inspectDocument,
		permitsDocument, offerDocument, waveDocument, withdrawDocument}
}
