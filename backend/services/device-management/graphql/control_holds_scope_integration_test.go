// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
)

// controlHoldPG is the served control hold on a real server, through the real migration chain,
// where the claim's anchor predicate runs. A fresh tenant holds acme-pump (customer acme, and
// the only member of the published access-scope group north@1) and globex-pump (customer
// globex).
type controlHoldPG struct {
	api    *model.Api
	tenant string
}

func newControlHoldPG(t *testing.T) controlHoldPG {
	t.Helper()
	f := controlHoldPG{api: newReadinessPostgresApi(t), tenant: fmt.Sprintf("hold%d", time.Now().UnixNano())}
	ctx := f.operator()
	_, err := f.api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "pump"})
	require.NoError(t, err)
	ct, err := f.api.CreateCustomerType(ctx, &model.CustomerTypeCreateRequest{Token: "retail"})
	require.NoError(t, err)
	assigned, err := f.api.EnsureAssignmentType(ctx)
	require.NoError(t, err)
	for _, c := range []string{"acme", "globex"} {
		_, err := f.api.CreateCustomer(ctx, &model.CustomerCreateRequest{Token: c, CustomerTypeToken: ct.Token})
		require.NoError(t, err)
		_, err = f.api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: c + "-pump", DeviceTypeToken: "pump"})
		require.NoError(t, err)
		_, err = f.api.CreateEntityRelationship(ctx, &model.EntityRelationshipCreateRequest{
			Token: c + "-pump-to-" + c, SourceType: "device", Source: c + "-pump",
			TargetType: "customer", Target: c, RelationshipType: assigned.Token})
		require.NoError(t, err)
	}
	north := "north"
	_, err = f.api.SetEntityAttribute(ctx, &model.EntityAttributeSetRequest{
		EntityType: "device", Entity: "acme-pump", Scope: string(model.AttributeScopeShared),
		AttrKey: "region", ValueType: string(model.AttributeValueString), Value: &north})
	require.NoError(t, err)
	dynamic, selector := "dynamic", `attr["region"] == "north"`
	_, err = f.api.CreateEntityGroup(ctx, &model.EntityGroupCreateRequest{Token: "north",
		MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
	require.NoError(t, err)
	_, err = f.api.PublishEntityGroup(ctx, "north", nil, nil, "tester")
	require.NoError(t, err)
	_, err = f.api.SetEntityGroupAccessScope(ctx, "north", true)
	require.NoError(t, err)
	return f
}

func (f controlHoldPG) withClaims(c *auth.Claims) context.Context {
	c.Tenant = f.tenant
	ctx := auth.WithClaims(core.WithTenant(context.Background(), f.tenant), c)
	return context.WithValue(ctx, gqlcore.ContextApiKey, f.api)
}

func (f controlHoldPG) operator() context.Context {
	return f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "operator", Authorities: []string{"*"}})
}

func (f controlHoldPG) holdMember(name string, anchors ...string) context.Context {
	return f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: name,
		Authorities:  []string{string(auth.DeviceRead), string(auth.ControlHold)},
		ScopeAnchors: anchors})
}

func (f controlHoldPG) unreleased(t *testing.T) []string {
	t.Helper()
	var tokens []string
	require.NoError(t, f.api.RDB.DB(f.operator()).Model(&model.ControlClaim{}).
		Where("released_at IS NULL").Order("token").Pluck("token", &tokens).Error)
	return tokens
}

// A member whose access is limited to a customer or a group, holding control:hold, acts on the
// holds inside that part of the tenant and on nothing else. The operator's holds on globex's
// device and on the group are in the same store (the negative control: the operator lists all
// of them), and the member can neither read, list, renew nor release them, nor tell one from a
// claim that does not exist.
func TestScopedMemberHoldsOnlyInsideItsScopeOnPostgres(t *testing.T) {
	f := newControlHoldPG(t)
	operator := f.operator()
	acme := f.holdMember("acme-user", "customer:acme")

	own := placeHold(t, acme, deviceHoldRequest("acme-pump"))
	require.Equal(t, "principal:acme-user", own["holder"])
	require.Equal(t, false, own["enforced"])
	ownToken := own["token"].(string)

	hidden := serve(t, acme, placeHoldDoc, deviceHoldRequest("globex-pump"))
	requireCode(t, hidden, "REFERENCE_VIOLATION", "a hold on another customer's device")
	absent := serve(t, acme, placeHoldDoc, deviceHoldRequest("no-such-pump"))
	requireCode(t, absent, "REFERENCE_VIOLATION", "a hold on a missing device")
	require.Equal(t, strings.ReplaceAll(hidden.errs[0].Message, "globex-pump", "X"), strings.ReplaceAll(absent.errs[0].Message, "no-such-pump", "X"),
		"a hidden device must read as a missing one")
	require.NotEmpty(t, serve(t, acme, placeHoldDoc, groupHoldRequest("north", 1)).errs, "a customer's member held a whole group version")

	globexToken := placeHold(t, operator, deviceHoldRequest("globex-pump"))["token"].(string)
	groupToken := placeHold(t, operator, groupHoldRequest("north", 1))["token"].(string)
	everything := []string{ownToken, globexToken, groupToken}
	sort.Strings(everything)
	require.Equal(t, everything, claimTokens(t, operator, nil), "the control: the operator sees all three claims")

	require.Equal(t, []string{ownToken}, claimTokens(t, acme, nil), "the member lists a claim outside its scope")
	require.Empty(t, claimTokens(t, acme, map[string]any{"scope": map[string]any{"kind": "DEVICE", "token": "globex-pump"}}))
	mine := serve(t, acme, claimDoc, map[string]any{"t": ownToken})
	requireServed(t, mine, "the member reading its own claim")
	require.Equal(t, "acme-pump", mine.data["controlClaim"].(map[string]any)["scope"].(map[string]any)["deviceToken"])

	for _, token := range []string{globexToken, groupToken} {
		read := serve(t, acme, claimDoc, map[string]any{"t": token})
		requireServed(t, read, "controlClaim outside the scope")
		require.Nil(t, read.data["controlClaim"], "the member read a claim outside its scope")
		for what, pair := range map[string][2]served{
			"renew": {serve(t, acme, renewHoldDoc, map[string]any{"t": token, "e": inAnHour()}),
				serve(t, acme, renewHoldDoc, map[string]any{"t": "no-such-claim", "e": inAnHour()})},
			"release": {serve(t, acme, releaseHoldDoc, map[string]any{"t": token}),
				serve(t, acme, releaseHoldDoc, map[string]any{"t": "no-such-claim"})},
		} {
			requireCode(t, pair[0], "NOT_FOUND", what+" outside the scope")
			requireCode(t, pair[1], "NOT_FOUND", what+" of a missing claim")
			require.Equal(t, strings.ReplaceAll(pair[0].errs[0].Message, token, "X"), strings.ReplaceAll(pair[1].errs[0].Message, "no-such-claim", "X"),
				"a hidden claim must read as a missing one")
		}
	}
	require.Equal(t, everything, f.unreleased(t), "a member released a claim it cannot see")

	// Release follows access: the member renews and releases the operator's hold on its own device.
	operatorsOnAcme := placeHold(t, operator, deviceHoldRequest("acme-pump"))["token"].(string)
	requireServed(t, serve(t, acme, renewHoldDoc, map[string]any{"t": operatorsOnAcme, "e": time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)}),
		"a scoped member renewing the operator's hold in its scope")
	out := serve(t, acme, releaseHoldDoc, map[string]any{"t": operatorsOnAcme})
	requireServed(t, out, "a scoped member releasing the operator's hold in its scope")
	require.Equal(t, "acme-user", out.data["releaseControlHold"].(map[string]any)["releasedBy"])
	require.Equal(t, "operator", out.data["releaseControlHold"].(map[string]any)["createdBy"])

	// The group's own member holds the group version, sees the operator's hold on it and the
	// holds on the device the group gives it, and still nothing of globex's.
	north := f.holdMember("north-user", "group:north")
	northGroup := placeHold(t, north, groupHoldRequest("north", 1))
	require.Equal(t, "principal:north-user", northGroup["holder"])
	seen := claimTokens(t, north, nil)
	require.Contains(t, seen, groupToken)
	require.Contains(t, seen, northGroup["token"])
	require.NotContains(t, seen, globexToken)
	requireCode(t, serve(t, north, placeHoldDoc, deviceHoldRequest("globex-pump")), "REFERENCE_VIOLATION", "the group's member holding globex's device")
	requireCode(t, serve(t, north, releaseHoldDoc, map[string]any{"t": globexToken}), "NOT_FOUND", "the group's member releasing globex's hold")

	// A member with the scope but without the authority is refused before any row is read.
	viewer := f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "viewer",
		Authorities: []string{string(auth.DeviceRead)}, ScopeAnchors: []string{"customer:acme"}})
	requireCode(t, serve(t, viewer, claimsDoc, map[string]any{"c": map[string]any{"pageNumber": 1, "pageSize": 10}}), "FORBIDDEN", "controlClaims without control:hold")
	requireCode(t, serve(t, viewer, releaseHoldDoc, map[string]any{"t": ownToken}), "FORBIDDEN", "releaseControlHold without control:hold")
}

// Another tenant's caller, holding every authority, reaches none of this tenant's claims.
func TestControlHoldsAreTenantIsolatedOnTheWireOnPostgres(t *testing.T) {
	f := newControlHoldPG(t)
	token := placeHold(t, f.operator(), deviceHoldRequest("acme-pump"))["token"].(string)
	other := controlHoldPG{api: f.api, tenant: f.tenant + "-other"}
	stranger := other.operator()
	require.Empty(t, claimTokens(t, stranger, nil))
	read := serve(t, stranger, claimDoc, map[string]any{"t": token})
	requireServed(t, read, "controlClaim from another tenant")
	require.Nil(t, read.data["controlClaim"])
	requireCode(t, serve(t, stranger, releaseHoldDoc, map[string]any{"t": token}), "NOT_FOUND", "release from another tenant")
	requireCode(t, serve(t, stranger, renewHoldDoc, map[string]any{"t": token, "e": inAnHour()}), "NOT_FOUND", "renew from another tenant")
	requireCode(t, serve(t, stranger, placeHoldDoc, deviceHoldRequest("acme-pump")), "REFERENCE_VIOLATION", "placing on another tenant's device")
	require.Equal(t, []string{token}, f.unreleased(t))
}
