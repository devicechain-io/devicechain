// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/golang-jwt/jwt/v5"
)

// Letting an intent act, stopping it and turning the tenant's switch are a person's decisions, and each
// needs every authority it names. The resolver here has no model, so a caller who got past the
// check would panic instead of being refused.
func TestOnlyAPersonWithEveryAuthorityDecidesWhetherAnIntentActs(t *testing.T) {
	r := &SchemaResolver{}
	for name, op := range map[string]struct {
		needs []auth.Authority
		call  func(context.Context) error
	}{
		"start": {[]auth.Authority{auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate}, func(ctx context.Context) error {
			_, err := r.StartIntentExecution(ctx, struct{ IntentToken, TermsDigest string }{"lights", "d"})
			return err
		}},
		"stop": {[]auth.Authority{auth.DeviceWrite}, func(ctx context.Context) error {
			_, err := r.StopIntentExecution(ctx, struct{ IntentToken string }{"lights"})
			return err
		}},
		"start outcome": {[]auth.Authority{auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate}, func(ctx context.Context) error {
			_, err := r.StartOutcomeExecution(ctx, struct{ ReviewDigest, TermsDigest string }{"r", "d"})
			return err
		}},
		"stop outcome": {[]auth.Authority{auth.DeviceWrite}, func(ctx context.Context) error {
			_, err := r.StopOutcomeExecution(ctx, struct{ ReviewDigest string }{"r"})
			return err
		}},
		"switch": {[]auth.Authority{auth.IntentActuationPolicy}, func(ctx context.Context) error {
			_, err := r.SetIntentExecutionPolicy(ctx, struct{ Enabled bool }{true})
			return err
		}},
	} {
		scoped := seamClaims("ana", auth.TokenTypeAccess, op.needs...)
		scoped.ScopeAnchors = []string{"customer:acme-east"}
		agent := seamClaims("ana", auth.TokenTypeAccess, op.needs...)
		agent.Audience = jwt.ClaimStrings{"https://mcp.example.invalid"}
		callers := map[string]*auth.Claims{
			"the automation service": seamClaims("automation", auth.TokenTypeService, op.needs...),
			"a scoped member":        scoped,
			"an agent":               agent,
		}
		for i, missing := range op.needs {
			callers["without "+string(missing)] = seamClaims("ana", auth.TokenTypeAccess, slices.Delete(slices.Clone(op.needs), i, i+1)...)
		}
		for who, claims := range callers {
			t.Run(name+"/"+who, func(t *testing.T) {
				if err := op.call(auth.WithClaims(core.WithTenant(context.Background(), "acme"), claims)); err == nil {
					t.Fatal("not refused")
				}
			})
		}
	}
}
