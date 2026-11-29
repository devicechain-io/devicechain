// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
)

// FromClaims derives the class of an effect from the verified token that caused it.
// hasServiceCause reports whether the request carried a cause (the rule or alarm it reacts to).
// It raises the class only for a platform service token: only a service may supply a cause, and
// this function does not trust its caller to have checked that.
//
// The arms run in this order, and the first that matches answers:
//
//  1. nil claims, or auth.IsAgentOrigin: OPTIMIZATION. IsAgentOrigin is deliberately a superset,
//     so a person signed in through an OAuth client is OPTIMIZATION too;
//  2. a subject or username beginning auth.ServiceAccountSubjectPrefix: OPTIMIZATION. A service
//     account's token always carries a client_id (IssueServiceAccountAccess refuses to mint one
//     without), so arm 1 already catches it; this arm is kept on purpose so that stays true if
//     arm 1 is ever narrowed;
//  3. a service token with a cause: SCHEDULE;
//  4. a service token without one: OPTIMIZATION;
//  5. an access token: MANUAL. A superuser acting in a tenant is MANUAL;
//  6. any other token type (refresh, identity, empty, unknown): OPTIMIZATION.
//
// It is total: no input panics, and no input it cannot classify answers above OPTIMIZATION.
func FromClaims(c *auth.Claims, hasServiceCause bool) Class {
	if c == nil || auth.IsAgentOrigin(c) {
		return ClassOptimization
	}
	if strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) ||
		strings.HasPrefix(c.Username, auth.ServiceAccountSubjectPrefix) {
		return ClassOptimization
	}
	switch c.TokenType {
	case auth.TokenTypeService:
		if hasServiceCause {
			return ClassSchedule
		}
		return ClassOptimization
	case auth.TokenTypeAccess:
		return ClassManual
	default:
		return ClassOptimization
	}
}

// WriterFor returns the writer reference for the principal a token names: "service:<sub>" for a
// platform service token and "principal:<username>" for every other token. The username is the
// sign-in name fleet operations already record as their actor.
//
// It returns "" when the token names nothing (nil claims, or an empty subject or username), so a
// Stamp built from it fails Validate rather than recording an anonymous writer.
func WriterFor(c *auth.Claims) string {
	if c == nil {
		return ""
	}
	if c.TokenType == auth.TokenTypeService {
		if c.Subject == "" {
			return ""
		}
		return WriterServicePrefix + c.Subject
	}
	if c.Username == "" {
		return ""
	}
	return WriterPrincipalPrefix + c.Username
}
