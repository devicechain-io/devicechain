// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

const intentFields = `token name description owner lifecycle epoch draftSpec draftDigest publishedVersion shadowSince suspendCode createdAt updatedAt stateChangedBy stateChangedAt`

const listQuery = `query DCCTLIntents($criteria: IntentSearchCriteria!) {
 intents(criteria: $criteria) { results { ` + intentFields + ` } pagination { pageStart pageEnd totalRecords } }
}`

const getQuery = `query DCCTLIntent($token: String!) {
 intent(token: $token) { ` + intentFields + ` }
}`

const versionsQuery = `query DCCTLIntentVersions($token: String!, $criteria: IntentVersionSearchCriteria!) {
 intentVersions(token: $token, criteria: $criteria) {
  results { version spec specDigest compilerBuild publishedBy createdAt }
  pagination { pageStart pageEnd totalRecords }
 }
}`

const createMutation = `mutation DCCTLCreateIntent($request: IntentCreateRequest!) {
 createIntent(request: $request) { ` + intentFields + ` }
}`

const replaceDraftMutation = `mutation DCCTLReplaceIntentDraft($token: String!, $spec: String!, $expectedDraftDigest: String!) {
 replaceIntentDraft(token: $token, spec: $spec, expectedDraftDigest: $expectedDraftDigest) { ` + intentFields + ` }
}`

const publishMutation = `mutation DCCTLPublishIntent($token: String!, $draftDigest: String!) {
 publishIntent(token: $token, draftDigest: $draftDigest) { ` + intentFields + ` }
}`

const rollbackMutation = `mutation DCCTLRollbackIntent($token: String!, $version: Int!) {
 rollbackIntent(token: $token, version: $version) { ` + intentFields + ` }
}`

const suspendMutation = `mutation DCCTLSuspendIntent($token: String!, $note: String) {
 suspendIntent(token: $token, note: $note) { ` + intentFields + ` }
}`

const resumeMutation = `mutation DCCTLResumeIntent($token: String!) {
 resumeIntent(token: $token) { ` + intentFields + ` }
}`

const retireMutation = `mutation DCCTLRetireIntent($token: String!) {
 retireIntent(token: $token) { ` + intentFields + ` }
}`

const previewQuery = `query DCCTLPreviewIntent($spec: String!, $token: String) {
 previewIntent(spec: $spec, token: $token) { eligibility reason targetCode otherIntentToken memberCount declarations { declaredValueType count } presentCount oversizeCount }
}`

const statusQuery = `query DCCTLIntentStatus($token: String!) {
 intent(token: $token) { epoch status { state code evaluatedAt } }
}`

const plansQuery = `query DCCTLIntentPlans($token: String!, $criteria: IntentPlanSearchCriteria!) {
 intentPlans(token: $token, criteria: $criteria) {
  results {
   version epoch shadow evaluatedAt targetRejectedCode ceilingExceeded memberCount inSyncCount driftedCount
   keyUndeclaredCount declaredTypeMismatchCount plannedLines joinedCount leftCount backlogReconciles bulkChangeReady
  }
  pagination { pageStart pageEnd totalRecords }
 }
}`

const shadowReportQuery = `query DCCTLIntentShadowReport($token: String!, $from: String!, $to: String) {
 intentShadowReport(token: $token, from: $from, to: $to) {
  from to journalRetainedFrom plansRecorded wouldBeBulkChanges wouldBeLines
  refusals { code count }
  statusTimes { state code seconds }
  ownerStandingChanges { code count }
  shadowDwellSeconds
 }
}`
