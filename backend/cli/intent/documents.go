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
