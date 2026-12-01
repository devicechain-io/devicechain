// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
)

// testAttributeStamp is the origin stamp tests hand applyAttributePatchTx directly. A test that is
// ABOUT the stamp builds its own.
var testAttributeStamp = control.Stamp{Class: control.ClassManual, Writer: control.WriterPrincipalPrefix + "test"}

// attributeTestTenant is a tenant context carrying a person's access token. A device SHARED
// attribute write records its writer, so a fixture that makes one needs a token naming somebody.
func attributeTestTenant(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant),
		&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: "tester"})
}
