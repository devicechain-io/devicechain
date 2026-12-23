// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

// The served control hold, driven through the real schema, resolvers, store and scope callback.
// The fixture is the group-scoped one: tenant t1, acme-pump (customer acme, and the only member
// of the published group north@1, which is an access scope) and globex-pump (customer globex).

const controlClaimFields = `token enforced purpose class holderKind holder reason
  scope { kind deviceToken groupToken groupVersion } points { kind key }
  acquiredAt expiresAt latestExpiry acquiredGeneration
  releasedAt releasedBy releaseReason releasedGeneration createdBy`

const (
	placeHoldDoc   = `mutation($r: ControlHoldPlaceRequest!) { placeControlHold(request: $r) { ` + controlClaimFields + ` } }`
	renewHoldDoc   = `mutation($t: String!, $e: String!) { renewControlHold(token: $t, expiresAt: $e) { ` + controlClaimFields + ` } }`
	releaseHoldDoc = `mutation($t: String!) { releaseControlHold(token: $t) { ` + controlClaimFields + ` } }`
	claimDoc       = `query($t: String!) { controlClaim(token: $t) { ` + controlClaimFields + ` } }`
	claimsDoc      = `query($c: ControlClaimSearchCriteria!) { controlClaims(criteria: $c) { results { ` + controlClaimFields + ` } pagination { totalRecords } } }`
)

func newControlHoldFixture(t *testing.T) scopeFixture {
	t.Helper()
	f := newGroupScopeFixture(t)
	require.NoError(t, f.db.AutoMigrate(&model.ControlClaimHead{}))
	return f
}

// person is an unscoped caller named name holding exactly these authorities.
func (f scopeFixture) person(name string, authorities ...auth.Authority) context.Context {
	return f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Username: name,
		Authorities: authorityStrings(authorities)})
}

// holdMember is a member limited to anchors who holds control:hold and the viewer's device:read.
func (f scopeFixture) holdMember(name string, anchors ...string) context.Context {
	return f.withClaims(&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Username: name,
		Authorities:  []string{string(auth.DeviceRead), string(auth.ControlHold)},
		ScopeAnchors: anchors})
}

func inAnHour() string { return time.Now().UTC().Add(time.Hour).Format(time.RFC3339) }

func deviceHoldRequest(device string) map[string]any {
	return map[string]any{"r": map[string]any{
		"scope":  map[string]any{"kind": "DEVICE", "token": device},
		"points": []any{map[string]any{"kind": "ALL"}}, "reason": "pump service", "expiresAt": inAnHour()}}
}

func groupHoldRequest(group string, version int) map[string]any {
	return map[string]any{"r": map[string]any{
		"scope":  map[string]any{"kind": "GROUP_VERSION", "token": group, "version": version},
		"points": []any{map[string]any{"kind": "KEY", "key": "setpoint"}, map[string]any{"kind": "KEY", "key": "mode"}},
		"reason": "site work", "expiresAt": inAnHour()}}
}

func placeHold(t *testing.T, ctx context.Context, vars map[string]any) map[string]any {
	t.Helper()
	out := serve(t, ctx, placeHoldDoc, vars)
	requireServed(t, out, "placeControlHold")
	return out.data["placeControlHold"].(map[string]any)
}

func requireCode(t *testing.T, out served, code, what string) {
	t.Helper()
	if len(out.errs) == 0 {
		t.Fatalf("%s was served: %v", what, out.data)
	}
	for _, e := range out.errs {
		if e.Extensions["code"] != code {
			t.Fatalf("%s: want %s, got %v", what, code, out.errs)
		}
	}
}

// claimTokens lists the tokens a caller's controlClaims answers, sorted.
func claimTokens(t *testing.T, ctx context.Context, criteria map[string]any) []string {
	t.Helper()
	if criteria == nil {
		criteria = map[string]any{}
	}
	criteria["pageNumber"], criteria["pageSize"] = 1, 100
	out := serve(t, ctx, claimsDoc, map[string]any{"c": criteria})
	requireServed(t, out, "controlClaims")
	return tokensAt(t, out.data, "controlClaims", "results")
}

// storedClaims reads every claim row of the tenant, past any scope.
func (f scopeFixture) storedClaims(t *testing.T) []model.ControlClaim {
	t.Helper()
	var rows []model.ControlClaim
	require.NoError(t, f.db.WithContext(f.operator()).Order("id").Find(&rows).Error)
	return rows
}

// Every control-hold operation needs control:hold. Reading or editing devices, and even the
// bulk-change authority, do not imply it; a refused caller reaches no row and changes none.
func TestControlHoldOperationsRequireTheAuthority(t *testing.T) {
	f := newControlHoldFixture(t)
	existing := placeHold(t, f.operator(), deviceHoldRequest("acme-pump"))
	token := existing["token"].(string)
	before := f.storedClaims(t)

	callers := map[string]context.Context{
		"device read and write": f.person("editor", auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate, auth.AlarmWrite),
		"a scoped viewer":       f.member("customer:acme"),
		"no authority at all":   f.person("nobody"),
	}
	for name, ctx := range callers {
		t.Run(name, func(t *testing.T) {
			for what, out := range map[string]served{
				"placeControlHold":   serve(t, ctx, placeHoldDoc, deviceHoldRequest("acme-pump")),
				"renewControlHold":   serve(t, ctx, renewHoldDoc, map[string]any{"t": token, "e": inAnHour()}),
				"releaseControlHold": serve(t, ctx, releaseHoldDoc, map[string]any{"t": token}),
				"controlClaim":       serve(t, ctx, claimDoc, map[string]any{"t": token}),
				"controlClaims":      serve(t, ctx, claimsDoc, map[string]any{"c": map[string]any{"pageNumber": 1, "pageSize": 10}}),
			} {
				requireCode(t, out, "FORBIDDEN", what)
				if strings.Contains(strings.ToLower(asText(out.data)), token) {
					t.Fatalf("%s answered a refused caller with the claim: %v", what, out.data)
				}
			}
		})
	}
	require.Equal(t, before, f.storedClaims(t), "a refused caller changed a claim")

	// The counterweight: the authority alone, with nothing else, is enough to read and release.
	holder := f.person("supervisor", auth.ControlHold)
	require.Equal(t, []string{token}, claimTokens(t, holder, nil))
	requireServed(t, serve(t, holder, releaseHoldDoc, map[string]any{"t": token}), "release with control:hold alone")
}

func asText(v any) string {
	var b strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case string:
			b.WriteString(x + " ")
		}
	}
	walk(v)
	return b.String()
}

// The whole served life of a hold, on a device and on a group version: every field answers what
// the store recorded, and enforced is false at every step.
func TestControlHoldWireLifecycle(t *testing.T) {
	f := newControlHoldFixture(t)
	ctx := f.operator()

	device := placeHold(t, ctx, deviceHoldRequest("acme-pump"))
	require.Equal(t, false, device["enforced"])
	require.Equal(t, "HOLD", device["purpose"])
	require.Equal(t, "MANUAL", device["class"])
	require.Equal(t, "PRINCIPAL", device["holderKind"])
	require.Equal(t, "principal:operator", device["holder"])
	require.Equal(t, "operator", device["createdBy"])
	require.Equal(t, "pump service", device["reason"])
	require.Equal(t, map[string]any{"kind": "DEVICE", "deviceToken": "acme-pump", "groupToken": nil, "groupVersion": nil}, device["scope"])
	require.Equal(t, []any{map[string]any{"kind": "ALL", "key": nil}}, device["points"])
	require.Equal(t, "1", device["acquiredGeneration"], "the generation is a decimal string")
	for _, unset := range []string{"releasedAt", "releasedBy", "releaseReason", "releasedGeneration"} {
		require.Nil(t, device[unset], unset)
	}
	acquired, err := time.Parse(time.RFC3339Nano, device["acquiredAt"].(string))
	require.NoError(t, err)
	latest, err := time.Parse(time.RFC3339Nano, device["latestExpiry"].(string))
	require.NoError(t, err)
	require.Equal(t, model.MaxControlHoldDuration, latest.Sub(acquired))

	group := placeHold(t, ctx, groupHoldRequest("north", 1))
	require.Equal(t, false, group["enforced"])
	require.Equal(t, map[string]any{"kind": "GROUP_VERSION", "deviceToken": nil, "groupToken": "north", "groupVersion": float64(1)}, group["scope"])
	require.Equal(t, []any{map[string]any{"kind": "KEY", "key": "mode"}, map[string]any{"kind": "KEY", "key": "setpoint"}}, group["points"])
	require.Equal(t, "2", group["acquiredGeneration"])

	deviceToken, groupToken := device["token"].(string), group["token"].(string)
	both := []string{deviceToken, groupToken}
	sort.Strings(both)

	read := serve(t, ctx, claimDoc, map[string]any{"t": deviceToken})
	requireServed(t, read, "controlClaim")
	require.Equal(t, device, read.data["controlClaim"])
	missing := serve(t, ctx, claimDoc, map[string]any{"t": "no-such-claim"})
	requireServed(t, missing, "controlClaim for an unknown token")
	require.Nil(t, missing.data["controlClaim"])

	require.Equal(t, both, claimTokens(t, ctx, nil))
	require.Equal(t, []string{deviceToken}, claimTokens(t, ctx, map[string]any{"scope": map[string]any{"kind": "DEVICE", "token": "acme-pump"}}))
	require.Equal(t, []string{groupToken}, claimTokens(t, ctx, map[string]any{"scope": map[string]any{"kind": "GROUP_VERSION", "token": "north", "version": 1}}))
	require.Empty(t, claimTokens(t, ctx, map[string]any{"scope": map[string]any{"kind": "DEVICE", "token": "globex-pump"}}))
	require.Empty(t, claimTokens(t, ctx, map[string]any{"scope": map[string]any{"kind": "DEVICE", "token": "no-such-device"}}))

	later := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
	renewed := serve(t, ctx, renewHoldDoc, map[string]any{"t": deviceToken, "e": later.Format(time.RFC3339)})
	requireServed(t, renewed, "renewControlHold")
	renewedClaim := renewed.data["renewControlHold"].(map[string]any)
	expires, err := time.Parse(time.RFC3339Nano, renewedClaim["expiresAt"].(string))
	require.NoError(t, err)
	require.True(t, expires.Equal(later), "expiresAt = %v, want %v", expires, later)
	require.Equal(t, false, renewedClaim["enforced"])
	require.Equal(t, device["latestExpiry"], renewedClaim["latestExpiry"], "a renewal does not move the latest expiry")

	released := serve(t, ctx, releaseHoldDoc, map[string]any{"t": deviceToken})
	requireServed(t, released, "releaseControlHold")
	releasedClaim := released.data["releaseControlHold"].(map[string]any)
	require.Equal(t, false, releasedClaim["enforced"])
	require.NotNil(t, releasedClaim["releasedAt"])
	require.Equal(t, "operator", releasedClaim["releasedBy"])
	require.Equal(t, "RELEASED", releasedClaim["releaseReason"])
	require.Equal(t, "4", releasedClaim["releasedGeneration"])
	again := serve(t, ctx, releaseHoldDoc, map[string]any{"t": deviceToken})
	requireServed(t, again, "a second release")
	require.Equal(t, releasedClaim, again.data["releaseControlHold"], "releasing a released hold changes nothing")

	require.Equal(t, both, claimTokens(t, ctx, nil), "a released claim stays readable")
	require.Equal(t, []string{groupToken}, claimTokens(t, ctx, map[string]any{"liveOnly": true}))
	requireCode(t, serve(t, ctx, renewHoldDoc, map[string]any{"t": deviceToken, "e": inAnHour()}), "INVALID_VALUE", "renewing a released hold")
}

// The bounds and scope kinds are the store's, and the wire reaches them: nothing the store
// refuses is stored because it arrived over GraphQL.
func TestControlHoldWireRefusalsAreTheStores(t *testing.T) {
	f := newControlHoldFixture(t)
	ctx := f.operator()
	with := func(edit func(r map[string]any)) map[string]any {
		vars := deviceHoldRequest("acme-pump")
		edit(vars["r"].(map[string]any))
		return vars
	}
	for name, c := range map[string]struct {
		vars map[string]any
		code string
	}{
		"an expiry that is no timestamp": {with(func(r map[string]any) { r["expiresAt"] = "tomorrow" }), "INVALID_VALUE"},
		"an expiry in the past": {with(func(r map[string]any) {
			r["expiresAt"] = time.Now().Add(-time.Minute).Format(time.RFC3339)
		}), "INVALID_VALUE"},
		"more than seven days": {with(func(r map[string]any) {
			r["expiresAt"] = time.Now().Add(model.MaxControlHoldDuration + time.Hour).Format(time.RFC3339)
		}), "INVALID_VALUE"},
		"no reason": {with(func(r map[string]any) { r["reason"] = "  " }), "INVALID_VALUE"},
		"a reason over the bound": {with(func(r map[string]any) {
			r["reason"] = strings.Repeat("x", model.MaxControlHoldReasonBytes+1)
		}), "INVALID_VALUE"},
		"no points": {with(func(r map[string]any) { r["points"] = []any{} }), "INVALID_VALUE"},
		"ALL beside a key": {with(func(r map[string]any) {
			r["points"] = []any{map[string]any{"kind": "ALL"}, map[string]any{"kind": "KEY", "key": "k"}}
		}), "INVALID_VALUE"},
		"a key with no name": {with(func(r map[string]any) { r["points"] = []any{map[string]any{"kind": "KEY"}} }), "INVALID_VALUE"},
		"a device scope with a version": {with(func(r map[string]any) {
			r["scope"] = map[string]any{"kind": "DEVICE", "token": "acme-pump", "version": 1}
		}), "INVALID_VALUE"},
		"a group scope with no version": {with(func(r map[string]any) {
			r["scope"] = map[string]any{"kind": "GROUP_VERSION", "token": "north"}
		}), "INVALID_VALUE"},
		"a device that does not exist":             {deviceHoldRequest("no-such-device"), "REFERENCE_VIOLATION"},
		"a group version that was never published": {groupHoldRequest("north", 9), "REFERENCE_VIOLATION"},
	} {
		t.Run(name, func(t *testing.T) {
			requireCode(t, serve(t, ctx, placeHoldDoc, c.vars), c.code, name)
		})
	}
	// A scope kind or point kind this release does not place is not in the schema at all.
	for _, kind := range []string{"AREA", "ASSET", "TENANT"} {
		out := serve(t, ctx, placeHoldDoc, with(func(r map[string]any) { r["scope"] = map[string]any{"kind": kind, "token": "floor-acme"} }))
		require.NotEmpty(t, out.errs, "scope kind %s was accepted", kind)
	}
	out := serve(t, ctx, placeHoldDoc, with(func(r map[string]any) { r["points"] = []any{map[string]any{"kind": "FAMILY", "key": "hvac"}} }))
	require.NotEmpty(t, out.errs, "the FAMILY point pattern was accepted")
	require.Empty(t, f.storedClaims(t), "a refused placement stored a claim")
}

// Only a person signed in directly holds control. An agent, a service account and a service are
// refused by the store even when their token carries the authority, and nothing is stored.
func TestOnlyAPersonPlacesRenewsOrReleasesAHold(t *testing.T) {
	f := newControlHoldFixture(t)
	held := placeHold(t, f.operator(), deviceHoldRequest("acme-pump"))["token"].(string)
	before := f.storedClaims(t)
	all := []string{string(auth.ControlHold), string(auth.DeviceRead), string(auth.DeviceWrite)}
	for name, claims := range map[string]*auth.Claims{
		"an agent":          {TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Username: "operator", ClientId: "agent-1", Authorities: all},
		"a service account": {TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Username: auth.ServiceAccountSubjectPrefix + "bot", Authorities: all},
		"a service":         {TokenType: auth.TokenTypeService, Tenant: scopeTenant, Authorities: all},
		"a nameless token":  {TokenType: auth.TokenTypeAccess, Tenant: scopeTenant, Authorities: all},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := f.withClaims(claims)
			requireCode(t, serve(t, ctx, placeHoldDoc, deviceHoldRequest("globex-pump")), "INVALID_VALUE", "placeControlHold")
			requireCode(t, serve(t, ctx, renewHoldDoc, map[string]any{"t": held, "e": inAnHour()}), "INVALID_VALUE", "renewControlHold")
			requireCode(t, serve(t, ctx, releaseHoldDoc, map[string]any{"t": held}), "INVALID_VALUE", "releaseControlHold")
		})
	}
	require.Equal(t, before, f.storedClaims(t), "a caller that is no person changed a claim")
}

// A member whose access is limited to a customer, holding control:hold, places a hold on its own
// device and on nothing else: another customer's device does not resolve for it, exactly as a
// missing one, and a whole group version is outside its scope. (What a scoped member may READ,
// renew and release is decided by the claim's anchor predicate, which is PostgreSQL's: see
// TestScopedMemberHoldsOnlyInsideItsScopeOnPostgres.)
func TestScopedMemberPlacesOnlyInsideItsScope(t *testing.T) {
	f := newControlHoldFixture(t)
	acme := f.holdMember("acme-user", "customer:acme")

	own := placeHold(t, acme, deviceHoldRequest("acme-pump"))
	require.Equal(t, "principal:acme-user", own["holder"])
	require.Equal(t, false, own["enforced"])
	require.Equal(t, "acme-pump", own["scope"].(map[string]any)["deviceToken"])

	hidden := serve(t, acme, placeHoldDoc, deviceHoldRequest("globex-pump"))
	requireCode(t, hidden, "REFERENCE_VIOLATION", "a hold on another customer's device")
	absent := serve(t, acme, placeHoldDoc, deviceHoldRequest("no-such-pump"))
	requireCode(t, absent, "REFERENCE_VIOLATION", "a hold on a missing device")
	require.Equal(t, strings.ReplaceAll(hidden.errs[0].Message, "globex-pump", "X"), strings.ReplaceAll(absent.errs[0].Message, "no-such-pump", "X"),
		"a hidden device must read as a missing one")
	require.NotEmpty(t, serve(t, acme, placeHoldDoc, groupHoldRequest("north", 1)).errs, "a customer's member held a whole group version")

	rows := f.storedClaims(t)
	require.Len(t, rows, 1, "a refused placement stored a claim")
	require.Equal(t, own["token"], rows[0].Token)
	// The control: the operator can hold what the member could not.
	placeHold(t, f.operator(), deviceHoldRequest("globex-pump"))
	placeHold(t, f.operator(), groupHoldRequest("north", 1))
}

// Release follows access, not who placed the hold: a colleague with control:hold and nothing
// else renews and releases the operator's hold. The record keeps both names.
func TestReleaseFollowsAccessNotThePlacer(t *testing.T) {
	f := newControlHoldFixture(t)
	first := placeHold(t, f.operator(), deviceHoldRequest("acme-pump"))["token"].(string)

	colleague := f.person("colleague", auth.ControlHold)
	renewed := serve(t, colleague, renewHoldDoc, map[string]any{"t": first, "e": time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)})
	requireServed(t, renewed, "a colleague renewing the operator's hold")
	out := serve(t, colleague, releaseHoldDoc, map[string]any{"t": first})
	requireServed(t, out, "a colleague releasing the operator's hold")
	released := out.data["releaseControlHold"].(map[string]any)
	require.Equal(t, "colleague", released["releasedBy"])
	require.Equal(t, "operator", released["createdBy"])
	require.Equal(t, "principal:operator", released["holder"])
}

// 🔴 INERTNESS. A live hold covering every point of a device, and another on the group version
// the device belongs to, refuse NOTHING: the same effects, run on the held device and on an
// unheld twin by callers the arbitration table would refuse were it enforced (a service at a
// lower class) and by another person, succeed alike and store alike.
func TestALiveHoldRefusesNoEffect(t *testing.T) {
	require.False(t, control.Enforced, "this release records only")
	f := newControlHoldFixture(t)
	operator := f.operator()
	hold := placeHold(t, operator, deviceHoldRequest("acme-pump"))
	groupHold := placeHold(t, operator, map[string]any{"r": map[string]any{
		"scope":  map[string]any{"kind": "GROUP_VERSION", "token": "north", "version": 1},
		"points": []any{map[string]any{"kind": "ALL"}}, "reason": "site work", "expiresAt": inAnHour()}})
	// The hold is real: live, covering, on the device the effects below target, held by someone else.
	live := claimTokens(t, operator, map[string]any{"liveOnly": true, "scope": map[string]any{"kind": "DEVICE", "token": "acme-pump"}})
	require.Equal(t, []string{hold["token"].(string)}, live)
	require.NotEmpty(t, groupHold["token"])
	require.Empty(t, claimTokens(t, operator, map[string]any{"liveOnly": true, "scope": map[string]any{"kind": "DEVICE", "token": "globex-pump"}}),
		"the twin must be unheld")

	const setDoc = `mutation($r: EntityAttributeSetRequest!) { setEntityAttribute(request: $r) { attrKey scope valueType value } }`
	const validateDoc = `query($d: String!) { validateCommandEnqueue(deviceToken: $d, commandKey: "reboot") { allowed code reason } }`
	const batchDoc = `query($d: [String!]!) { validateCommandEnqueueBatch(deviceTokens: $d, commandKey: "reboot") { deviceToken code } }`
	const updateDoc = `mutation($t: String!) { updateDevice(token: $t, request: {name: "renamed"}) { name } }`
	service := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: scopeTenant,
		Authorities: []string{string(auth.DeviceRead), string(auth.DeviceWrite)}}
	service.Subject = "event-processing"
	callers := map[string]context.Context{
		"another person": f.person("colleague", auth.DeviceRead, auth.DeviceWrite),
		"a service":      f.withClaims(service),
	}
	for name, ctx := range callers {
		t.Run(name, func(t *testing.T) {
			effects := func(device string) map[string]any {
				t.Helper()
				out := map[string]any{}
				for _, scope := range []string{"SHARED", "SERVER"} {
					value := "21.5"
					set := serve(t, ctx, setDoc, map[string]any{"r": map[string]any{"entityType": "device", "entity": device,
						"scope": scope, "attrKey": "setpoint-" + strings.ReplaceAll(name, " ", "-"), "valueType": "DOUBLE", "value": value}})
					requireServed(t, set, "setEntityAttribute "+scope+" on "+device)
					out["set "+scope] = set.data["setEntityAttribute"]
				}
				verdict := serve(t, ctx, validateDoc, map[string]any{"d": device})
				requireServed(t, verdict, "validateCommandEnqueue on "+device)
				out["verdict"] = verdict.data["validateCommandEnqueue"]
				batch := serve(t, ctx, batchDoc, map[string]any{"d": []any{device}})
				requireServed(t, batch, "validateCommandEnqueueBatch on "+device)
				out["batch"] = batch.data["validateCommandEnqueueBatch"]
				update := serve(t, ctx, updateDoc, map[string]any{"t": device})
				requireServed(t, update, "updateDevice on "+device)
				out["update"] = update.data["updateDevice"]
				return out
			}
			held, unheld := effects("acme-pump"), effects("globex-pump")
			// The baseline is real: the unheld twin's effects succeeded and were admitted.
			require.Equal(t, map[string]any{"allowed": true, "code": nil, "reason": nil}, unheld["verdict"])
			require.Equal(t, []any{}, unheld["batch"])
			require.Equal(t, "21.5", unheld["set SHARED"].(map[string]any)["value"])
			if !reflect.DeepEqual(held, unheld) {
				t.Fatalf("a hold changed an effect's outcome:\n held   %v\n unheld %v", held, unheld)
			}
			// And the held device's write is in the store, not merely answered.
			var stored int64
			require.NoError(t, f.db.WithContext(operator).Model(&model.EntityAttribute{}).
				Where("attr_key = ?", "setpoint-"+strings.ReplaceAll(name, " ", "-")).Count(&stored).Error)
			require.Equal(t, int64(4), stored, "both scopes on both devices")
		})
	}
	// No refusal channel carries a control code, and the hold is still live and untouched.
	after := serve(t, operator, claimDoc, map[string]any{"t": hold["token"]})
	requireServed(t, after, "the hold after the effects")
	require.Equal(t, hold, after.data["controlClaim"])
}

type shadowAttributeFacts struct{ calls int }

func (f *shadowAttributeFacts) PublishDeviceAttribute(context.Context, *model.DeviceAttributeEvent) {
	f.calls++
}

// Pin the served answer and statement count for a write covered by another person's hold.
func TestShadowAttributeWriteWireAndCost(t *testing.T) {
	require.False(t, control.Enforced)
	f := newControlHoldFixture(t)
	placeHold(t, f.operator(), deviceHoldRequest("acme-pump"))
	counter := rdbtest.NewStatementCounter("control_writer_")
	f.db.Logger = counter
	facts := &shadowAttributeFacts{}
	f.api.DeviceAttributePublisher = facts
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	resp := schema.Exec(f.person("colleague", auth.DeviceRead, auth.DeviceWrite),
		`mutation($r: EntityAttributeSetRequest!) { setEntityAttribute(request: $r) { attrKey scope valueType value } }`, "",
		map[string]any{"r": map[string]any{"entityType": "device", "entity": "acme-pump", "scope": "SHARED",
			"attrKey": "setpoint", "valueType": "DOUBLE", "value": "21.5"}})
	require.Empty(t, resp.Errors)
	require.Equal(t, `{"setEntityAttribute":{"attrKey":"setpoint","scope":"SHARED","valueType":"DOUBLE","value":"21.5"}}`, string(resp.Data))
	all, writer := counter.Counts()
	require.Zero(t, writer)
	require.EqualValues(t, 11, all)
	require.Equal(t, 1, facts.calls)
}
