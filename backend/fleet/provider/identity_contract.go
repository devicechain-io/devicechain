// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
)

// IdentityIssuerMode selects a configured trust root before a browser token is read.
// The built-in mode uses provider UM and is the only mode that accepts identity
// bearers. The external mode uses a separately configured OIDC issuer and key set.
type IdentityIssuerMode string

const (
	IdentityIssuerBuiltin  IdentityIssuerMode = "builtin"
	IdentityIssuerExternal IdentityIssuerMode = "external"

	// ExternalIdentityIncarnationPrefix is followed by the configured external
	// client ID. Built-in incarnations use auth.IdentityIncarnation instead.
	ExternalIdentityIncarnationPrefix = "oidc1."
)

// BuiltinIDTokenClaims is the signed first-party browser assertion for the
// provider profile's registered fleet client. Decode it only on that client's
// verified OIDC path. The registered subject is the immutable, opaque OIDC
// account ID. Principal is the exact canonical UM sign-in name used for fleet
// grants and standing, and equals sub on the corresponding identity bearer.
type BuiltinIDTokenClaims struct {
	jwt.RegisteredClaims
	Nonce        string            `json:"nonce"`
	AuthTime     *jwt.NumericDate  `json:"auth_time"`
	Amr          []string          `json:"amr"`
	Principal    string            `json:"dc_principal"`
	SessionEpoch auth.SessionEpoch `json:"sep"`
	SessionID    auth.SessionID    `json:"sid"`
	// MfaTime comes from actual factor verification in the named UM session.
	MfaTime *jwt.NumericDate `json:"mfa_time,omitempty"`
}

// Project API refusal codes. Authentication failures share one response and
// denied grants share the response for a missing project resource.
const (
	CodeUnauthorized             = "Unauthorized"
	CodeNotFound                 = "NotFound"
	CodeInventoryUnavailable     = "InventoryUnavailable"
	CodeNotExecutableInThisBuild = "NotExecutableInThisBuild"
)
