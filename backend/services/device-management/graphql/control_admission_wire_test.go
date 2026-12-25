// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The served admission evidence, driven through the real schema, resolver, store and reader.
// The scenarios are written against admissionRig so the same ones run on SQLite here and on
// PostgreSQL through the real migration chain (control_admission_integration_test.go). Both
// rigs hold acme-pump (customer acme, the only member of the published group north@1) and
// globex-pump (customer globex).

const admissionDoc = `query($i: ControlAdmissionInput!) { controlAdmission(input: $i) {
  claimGeneration observedAt enforced entries { deviceToken state outcome wouldRefuseCode claimToken } } }`

type admissionRig struct {
	api    *model.Api
	tenant string
	// trace records the statements of a rig whose pools were opened with it already installed.
	trace *admissionSQLTrace
}

func (r admissionRig) as(c *auth.Claims) context.Context {
	c.Tenant = r.tenant
	ctx := auth.WithClaims(core.WithTenant(context.Background(), r.tenant), c)
	return context.WithValue(ctx, gqlcore.ContextApiKey, r.api)
}

func (r admissionRig) operator() context.Context {
	return r.as(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "operator", Authorities: []string{"*"}})
}

// person is an unscoped person named name holding exactly these authorities.
func (r admissionRig) person(name string, authorities ...auth.Authority) context.Context {
	return r.as(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: name, Authorities: authorityStrings(authorities)})
}

// service is command-delivery's caller: a platform service token holding device:read only.
func (r admissionRig) service() context.Context {
	c := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.DeviceRead)}}
	c.Subject = "command-delivery"
	return r.as(c)
}

// db reads and plants rows past any limited scope, inside the rig's tenant.
func (r admissionRig) db() *gorm.DB { return r.api.RDB.DB(r.operator()) }

func newAdmissionRig(t *testing.T) admissionRig {
	t.Helper()
	f := newControlHoldFixture(t)
	require.NoError(t, f.db.AutoMigrate(&model.ControlClaimEvent{}))
	return admissionRig{api: f.api, tenant: scopeTenant}
}

// effect is the effect a request asks about. An empty writer is left out of the request.
type askedEffect struct{ class, kind, writer string }

func admissionVars(devices []string, key string, e askedEffect) map[string]any {
	tokens := make([]any, 0, len(devices))
	for _, d := range devices {
		tokens = append(tokens, d)
	}
	effect := map[string]any{"originClass": e.class, "kind": e.kind}
	if e.writer != "" {
		effect["writer"] = e.writer
	}
	return map[string]any{"i": map[string]any{"deviceTokens": tokens, "pointKey": key, "effect": effect}}
}

func askAdmission(ctx context.Context, t *testing.T, devices []string, key string, e askedEffect) served {
	t.Helper()
	return serve(t, ctx, admissionDoc, admissionVars(devices, key, e))
}

// admission is a served answer: the top-level object and its entries keyed by device token.
type admission struct {
	top     map[string]any
	entries map[string]map[string]any
	order   []string
}

func mustAdmission(ctx context.Context, t *testing.T, devices []string, key string, e askedEffect) admission {
	t.Helper()
	out := askAdmission(ctx, t, devices, key, e)
	requireServed(t, out, "controlAdmission")
	top := out.data["controlAdmission"].(map[string]any)
	a := admission{top: top, entries: map[string]map[string]any{}}
	for _, raw := range top["entries"].([]any) {
		entry := raw.(map[string]any)
		token := entry["deviceToken"].(string)
		a.order = append(a.order, token)
		a.entries[token] = entry
	}
	require.Equal(t, devices, a.order, "one entry per requested token, in request order")
	require.Equal(t, false, top["enforced"], "nothing is enforced in this release")
	return a
}

// answer is an entry without its device token: nil is a JSON null.
func answer(state string, outcome, code, claim any) map[string]any {
	return map[string]any{"state": state, "outcome": outcome, "wouldRefuseCode": code, "claimToken": claim}
}

func (a admission) of(t *testing.T, device string) map[string]any {
	t.Helper()
	entry, ok := a.entries[device]
	require.True(t, ok, "no entry for %s", device)
	out := map[string]any{}
	for k, v := range entry {
		if k != "deviceToken" {
			out[k] = v
		}
	}
	return out
}

var (
	bySchedule = askedEffect{class: "SCHEDULE", kind: "DIRECT", writer: "service:event-processing"}
	byHand     = askedEffect{class: "MANUAL", kind: "DIRECT", writer: "principal:colleague"}
	byHandBulk = askedEffect{class: "MANUAL", kind: "BULK", writer: "principal:colleague"}
)

// admissionAnswerKinds drives every kind of answer the contract defines, as command-delivery's
// service caller: no claim ever, no refusal, each raw outcome, a missing device, an unresolved
// scope, an unreadable claim. It runs on SQLite and on PostgreSQL.
func admissionAnswerKinds(t *testing.T, r admissionRig) {
	operator, service := r.operator(), r.service()
	pumps := []string{"acme-pump", "no-such-pump", "globex-pump"}

	// A tenant that has never held a claim: generation "0", everything it has is admitted.
	never := mustAdmission(service, t, pumps, "setpoint", bySchedule)
	require.Equal(t, "0", never.top["claimGeneration"])
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), never.of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), never.of(t, "globex-pump"))
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), never.of(t, "no-such-pump"))
	observed, err := time.Parse(time.RFC3339Nano, never.top["observedAt"].(string))
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), observed, 5*time.Minute)

	// The operator holds every point of acme-pump.
	hold := placeHold(t, operator, deviceHoldRequest("acme-pump"))
	token := hold["token"].(string)
	held := mustAdmission(service, t, pumps, "setpoint", bySchedule)
	require.Equal(t, hold["acquiredGeneration"], held.top["claimGeneration"], "the generation the entries were judged at")
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token), held.of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), held.of(t, "globex-pump"), "a device nothing covers")
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), held.of(t, "no-such-pump"))

	// The raw outcome is what tells a person acting over another person's hold from an
	// ordinary admission: neither carries a code.
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, token),
		mustAdmission(service, t, []string{"acme-pump"}, "setpoint", byHand).of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token),
		mustAdmission(service, t, []string{"acme-pump"}, "setpoint", byHandBulk).of(t, "acme-pump"))
	// The holder's own effect is not held by its own hold.
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil),
		mustAdmission(service, t, []string{"acme-pump"}, "setpoint", askedEffect{class: "MANUAL", kind: "DIRECT", writer: "principal:operator"}).of(t, "acme-pump"))
	// A class this build does not know is judged as the lowest, and is still an evaluation.
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token),
		mustAdmission(service, t, []string{"acme-pump"}, "setpoint", askedEffect{class: "A_LATER_CLASS", kind: "DIRECT"}).of(t, "acme-pump"))

	// A hold on the group version north@1 naming one key, whose membership is then torn down
	// (what a pod of the previous release does): it may or may not cover any device.
	groupHold := placeHold(t, operator, map[string]any{"r": map[string]any{
		"scope":  map[string]any{"kind": "GROUP_VERSION", "token": "north", "version": 1},
		"points": []any{map[string]any{"kind": "KEY", "key": "setpoint"}}, "reason": "site work", "expiresAt": inAnHour()}})
	resolved := mustAdmission(service, t, pumps, "setpoint", bySchedule)
	require.Equal(t, groupHold["acquiredGeneration"], resolved.top["claimGeneration"])
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), resolved.of(t, "globex-pump"), "the control: a resolved group claim does not cover a non-member")
	require.NoError(t, r.db().Unscoped().Where("group_token = ?", "north").Delete(&model.EntityGroupFacetRef{}).Error)

	unresolved := mustAdmission(service, t, pumps, "setpoint", bySchedule)
	require.Equal(t, answer("UNRESOLVED_SCOPE", nil, nil, nil), unresolved.of(t, "globex-pump"), "zero member rows is not proof")
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token), unresolved.of(t, "acme-pump"),
		"a refusal from a resolved claim is decisive")
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil),
		mustAdmission(service, t, []string{"globex-pump"}, "another-key", bySchedule).of(t, "globex-pump"),
		"an unresolved claim that does not name the key does not affect the entry")
	// Over the resolved hold a person's direct effect is not a refusal, so the unresolved claim
	// leaves it undecided.
	require.Equal(t, answer("UNRESOLVED_SCOPE", nil, nil, nil),
		mustAdmission(service, t, []string{"acme-pump"}, "setpoint", byHand).of(t, "acme-pump"))

	// The scope state of each claim, served on the claim itself.
	const statesDoc = `query($c: ControlClaimSearchCriteria!) { controlClaims(criteria: $c) { results { token scopeState } } }`
	states := serve(t, operator, statesDoc, map[string]any{"c": map[string]any{"pageNumber": 1, "pageSize": 10}})
	requireServed(t, states, "controlClaims with scopeState")
	got := map[string]any{}
	for _, raw := range states.data["controlClaims"].(map[string]any)["results"].([]any) {
		got[raw.(map[string]any)["token"].(string)] = raw.(map[string]any)["scopeState"]
	}
	require.Equal(t, map[string]any{token: "RESOLVED", groupHold["token"].(string): "UNRESOLVED"}, got)

	// A stored claim on acme-pump that cannot be read: that entry is unavailable, the rest stand.
	require.NoError(t, r.db().Model(&model.ControlClaim{}).Where("token = ?", token).
		Update("points", datatypes.JSON(`{"not":"a list"}`)).Error)
	broken := mustAdmission(service, t, []string{"acme-pump", "no-such-pump", "globex-pump"}, "another-key", bySchedule)
	require.Equal(t, answer("UNAVAILABLE", nil, nil, nil), broken.of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), broken.of(t, "globex-pump"))
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), broken.of(t, "no-such-pump"))
}

func TestControlAdmissionAnswersEveryKind(t *testing.T) {
	admissionAnswerKinds(t, newAdmissionRig(t))
}

type admissionSQLTrace struct {
	logger.Interface
	statements []string
}

func (l *admissionSQLTrace) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	statement, _ := sql()
	if strings.HasPrefix(statement, "SET LOCAL ") {
		return
	}
	l.statements = append(l.statements, statement)
}

// traceAdmissionSQL records the statements run through the api from here on. A pool opened from the
// api later inherits the logger; one opened earlier does not.
func traceAdmissionSQL(api *model.Api) *admissionSQLTrace {
	trace := &admissionSQLTrace{Interface: logger.Default}
	api.RDB.Database = api.RDB.Database.Session(&gorm.Session{Logger: trace})
	return trace
}

func TestCommandControlEvidenceReadsNeverHeldBatchInOneStatement(t *testing.T) {
	commandControlEvidenceReadsNeverHeldBatchInOneStatement(t, newAdmissionRig(t))
}

func commandControlEvidenceReadsNeverHeldBatchInOneStatement(t *testing.T, r admissionRig) {
	t.Helper()
	trace := r.trace
	if trace == nil {
		trace = traceAdmissionSQL(r.api)
	}
	trace.statements = nil
	const doc = `query($i: ControlAdmissionInput!) { commandControlEvidence(input: $i) {
		claimGeneration observedAt entries { deviceToken outcome state }
	} }`
	vars := admissionVars([]string{"acme-pump", "missing", "globex-pump"}, "setpoint", bySchedule)
	got := serve(t, r.service(), doc, vars)
	requireServed(t, got, "commandControlEvidence")
	top := got.data["commandControlEvidence"].(map[string]any)
	require.Equal(t, "0", top["claimGeneration"])
	require.NotEmpty(t, top["observedAt"])
	require.Equal(t, []any{
		map[string]any{"deviceToken": "acme-pump", "outcome": "ADMITTED", "state": "EVALUATED"},
		map[string]any{"deviceToken": "missing", "outcome": nil, "state": "DEVICE_NOT_FOUND"},
		map[string]any{"deviceToken": "globex-pump", "outcome": "ADMITTED", "state": "EVALUATED"},
	}, top["entries"])
	require.Len(t, trace.statements, 1, "the no-head read should resolve devices and the head together: %v", trace.statements)
	trace.statements = nil
	vars = admissionVars([]string{"missing"}, "setpoint", bySchedule)
	got = serve(t, r.service(), doc, vars)
	requireServed(t, got, "commandControlEvidence")
	top = got.data["commandControlEvidence"].(map[string]any)
	require.Equal(t, "0", top["claimGeneration"])
	require.Equal(t, []any{map[string]any{"deviceToken": "missing", "outcome": nil, "state": "DEVICE_NOT_FOUND"}}, top["entries"])
	require.Len(t, trace.statements, 1)
}

func TestServedCommandControlEvidenceRequiresCommandDeliveryAndReturnsFreshness(t *testing.T) {
	servedCommandControlEvidenceRequiresCommandDeliveryAndReturnsFreshness(t, newAdmissionRig(t))
}

func servedCommandControlEvidenceRequiresCommandDeliveryAndReturnsFreshness(t *testing.T, r admissionRig) {
	t.Helper()
	const doc = `query($i: ControlAdmissionInput!) { commandControlEvidence(input: $i) {
		reason claimGeneration observedAt entries { deviceToken state outcome claimToken validUntil coverageEpoch }
	} }`
	vars := admissionVars([]string{"acme-pump"}, "setpoint", bySchedule)
	other := &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{string(auth.DeviceRead)}}
	other.Subject = "event-processing"
	for _, ctx := range []context.Context{r.operator(), r.as(other)} {
		require.NotEmpty(t, serve(t, ctx, doc, vars).errs)
	}
	initial := serve(t, r.service(), doc, vars)
	requireServed(t, initial, "commandControlEvidence")
	empty := initial.data["commandControlEvidence"].(map[string]any)
	require.Equal(t, "0", empty["claimGeneration"])
	emptyEntry := empty["entries"].([]any)[0].(map[string]any)
	require.Equal(t, "ADMITTED", emptyEntry["outcome"])

	hold := placeHold(t, r.operator(), deviceHoldRequest("acme-pump"))
	got := serve(t, r.service(), doc, vars)
	requireServed(t, got, "commandControlEvidence")
	top := got.data["commandControlEvidence"].(map[string]any)
	entry := top["entries"].([]any)[0].(map[string]any)
	require.Equal(t, hold["acquiredGeneration"], top["claimGeneration"])
	require.Equal(t, "WOULD_REFUSE", entry["outcome"])
	require.Equal(t, hold["token"], entry["claimToken"])
	require.NotEqual(t, emptyEntry["coverageEpoch"], entry["coverageEpoch"])
	observed, err := time.Parse(time.RFC3339Nano, top["observedAt"].(string))
	require.NoError(t, err)
	expires, err := time.Parse(time.RFC3339Nano, entry["validUntil"].(string))
	require.NoError(t, err)
	require.True(t, expires.After(observed))
}

func TestCommandControlEvidenceRejectsSystemTenantContext(t *testing.T) {
	r := newAdmissionRig(t)
	const doc = `query($i: ControlAdmissionInput!) { commandControlEvidence(input: $i) { reason claimGeneration } }`
	got := serve(t, core.WithSystemContext(r.service()), doc, admissionVars([]string{"acme-pump"}, "setpoint", bySchedule))
	requireServed(t, got, "commandControlEvidence")
	top := got.data["commandControlEvidence"].(map[string]any)
	require.Equal(t, string(control.ReasonClaimStoreUnavailable), top["reason"])
	require.Nil(t, top["claimGeneration"])
}

func TestCommandControlEvidenceKeepsDeviceAndHeadTenantScoped(t *testing.T) {
	commandControlEvidenceKeepsDeviceAndHeadTenantScoped(t, newAdmissionRig(t))
}

func commandControlEvidenceKeepsDeviceAndHeadTenantScoped(t *testing.T, a admissionRig) {
	t.Helper()
	b := admissionRig{api: a.api, tenant: a.tenant + "-other"}
	_, err := b.api.CreateDeviceType(b.operator(), &model.DeviceTypeCreateRequest{Token: "pump"})
	require.NoError(t, err)
	for _, token := range []string{"acme-pump", "other-pump"} {
		_, err := b.api.CreateDevice(b.operator(), &model.DeviceCreateRequest{Token: token, DeviceTypeToken: "pump"})
		require.NoError(t, err)
	}
	hold := placeHold(t, b.operator(), deviceHoldRequest("other-pump"))
	const doc = `query($i: ControlAdmissionInput!) { commandControlEvidence(input: $i) {
		claimGeneration entries { deviceToken state outcome }
	} }`
	vars := admissionVars([]string{"other-pump", "acme-pump"}, "setpoint", bySchedule)
	other := serve(t, b.service(), doc, vars)
	requireServed(t, other, "other tenant's evidence")
	require.Equal(t, hold["acquiredGeneration"], other.data["commandControlEvidence"].(map[string]any)["claimGeneration"])
	got := serve(t, a.service(), doc, vars)
	requireServed(t, got, "requesting tenant's evidence")
	top := got.data["commandControlEvidence"].(map[string]any)
	require.Equal(t, "0", top["claimGeneration"])
	require.Equal(t, []any{
		map[string]any{"deviceToken": "other-pump", "state": "DEVICE_NOT_FOUND", "outcome": nil},
		map[string]any{"deviceToken": "acme-pump", "state": "EVALUATED", "outcome": "ADMITTED"},
	}, top["entries"])
}

// admissionOriginRules: a platform service describes the effect it is about to make; everyone
// else is confined to its own origin, and a request that names another is refused rather than
// silently judged as the caller.
func admissionOriginRules(t *testing.T, r admissionRig) {
	operator, service := r.operator(), r.service()
	token := placeHold(t, operator, deviceHoldRequest("acme-pump"))["token"].(string)
	acme := []string{"acme-pump"}
	one := func(ctx context.Context, e askedEffect) map[string]any {
		t.Helper()
		return mustAdmission(ctx, t, acme, "setpoint", e).of(t, "acme-pump")
	}
	refused := func(ctx context.Context, e askedEffect, what string) {
		t.Helper()
		out := askAdmission(ctx, t, acme, "setpoint", e)
		requireCode(t, out, "INVALID_VALUE", what)
		require.Nil(t, out.data["controlAdmission"], "%s was answered: %v", what, out.data)
	}
	colleague := r.person("colleague", auth.DeviceRead, auth.ControlHold)

	// The service names any writer and class: the holder's own effect, another person's, none.
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), one(service, askedEffect{class: "MANUAL", kind: "DIRECT", writer: "principal:operator"}))
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, token), one(service, byHand))
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, token), one(service, askedEffect{class: "MANUAL", kind: "DIRECT"}),
		"a service that names no writer is never the holder")
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), one(service, askedEffect{class: "EMERGENCY", kind: "DIRECT", writer: "principal:colleague"}))
	refused(service, askedEffect{class: "MANUAL", kind: "DIRECT", writer: "operator"}, "a writer that is no writer reference")
	refused(service, askedEffect{class: "MANUAL", kind: "DIRECT", writer: "principal:" + strings.Repeat("x", control.MaxWriterBytes)}, "an over-long writer")

	// A person is judged as itself: its own writer when it names it, and when it names none.
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, token), one(colleague, byHand))
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, token), one(colleague, askedEffect{class: "MANUAL", kind: "DIRECT"}))
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), one(operator, askedEffect{class: "MANUAL", kind: "DIRECT"}),
		"the holder asking about its own effect")
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token),
		one(operator, askedEffect{class: "MANUAL", kind: "BULK"}))
	// It may ask as a lower class of its own, never as a higher one, and never as someone else:
	// naming the holder as the writer would otherwise read as the holder's own, admitted effect.
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token), one(colleague, askedEffect{class: "SCHEDULE", kind: "DIRECT"}))
	refused(colleague, askedEffect{class: "MANUAL", kind: "DIRECT", writer: "principal:operator"}, "a person naming another person as the writer")
	refused(colleague, askedEffect{class: "MANUAL", kind: "DIRECT", writer: "service:command-delivery"}, "a person naming a service as the writer")
	refused(colleague, askedEffect{class: "EMERGENCY", kind: "DIRECT"}, "a person naming a class above its own")
	refused(colleague, askedEffect{class: "SAFETY", kind: "DIRECT", writer: "principal:colleague"}, "a person naming a class above its own, as itself")

	// An agent and a service account are OPTIMIZATION origins, whatever authorities they carry.
	all := []string{string(auth.DeviceRead), string(auth.ControlHold)}
	for name, claims := range map[string]*auth.Claims{
		"an agent":          {TokenType: auth.TokenTypeAccess, Username: "operator", ClientId: "agent-1", Authorities: all},
		"a service account": {TokenType: auth.TokenTypeAccess, Username: auth.ServiceAccountSubjectPrefix + "bot", Authorities: all},
	} {
		ctx := r.as(claims)
		refused(ctx, askedEffect{class: "MANUAL", kind: "DIRECT"}, name+" naming MANUAL")
		refused(ctx, askedEffect{class: "OPTIMIZATION", kind: "DIRECT", writer: "principal:somebody-else"}, name+" naming another writer")
		if name == "a service account" {
			require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token), one(ctx, askedEffect{class: "OPTIMIZATION", kind: "DIRECT"}), name)
		}
	}
	// The operator's own agent shares the operator's writer and is still refused: a lower-class
	// origin is not exempt from its person's hold.
	agent := r.as(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "operator", ClientId: "agent-1", Authorities: all})
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token), one(agent, askedEffect{class: "OPTIMIZATION", kind: "DIRECT"}))
}

func TestControlAdmissionConfinesEveryoneButAServiceToItsOwnOrigin(t *testing.T) {
	admissionOriginRules(t, newAdmissionRig(t))
}

// A request that cannot be judged as asked is refused whole, with no data.
func TestControlAdmissionRefusesAMalformedRequest(t *testing.T) {
	r := newAdmissionRig(t)
	service := r.service()
	many := make([]string, 0, model.MaxControlAdmissionDevices+1)
	for i := 0; i <= model.MaxControlAdmissionDevices; i++ {
		many = append(many, fmt.Sprintf("pump-%d", i))
	}
	for what, out := range map[string]served{
		"no devices":         askAdmission(service, t, []string{}, "setpoint", bySchedule),
		"too many devices":   askAdmission(service, t, many, "setpoint", bySchedule),
		"a device twice":     askAdmission(service, t, []string{"acme-pump", "globex-pump", "acme-pump"}, "setpoint", bySchedule),
		"an empty token":     askAdmission(service, t, []string{"acme-pump", ""}, "setpoint", bySchedule),
		"an empty point key": askAdmission(service, t, []string{"acme-pump"}, "", bySchedule),
	} {
		requireCode(t, out, "INVALID_VALUE", what)
		require.Nil(t, out.data["controlAdmission"], what)
	}
	// The bound itself is served.
	atBound := mustAdmission(service, t, many[:model.MaxControlAdmissionDevices], "setpoint", bySchedule)
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), atBound.of(t, "pump-0"))
	// The kind is an enum: a value outside it never reaches the resolver.
	require.NotEmpty(t, askAdmission(service, t, []string{"acme-pump"}, "setpoint", askedEffect{class: "MANUAL", kind: "SIDEWAYS"}).errs)
}

// The query needs device:read and nothing else; holding a hold authority does not imply it.
func TestControlAdmissionRequiresDeviceRead(t *testing.T) {
	r := newAdmissionRig(t)
	for name, ctx := range map[string]context.Context{
		"control:hold alone":  r.person("holder", auth.ControlHold),
		"no authority at all": r.person("nobody"),
	} {
		out := askAdmission(ctx, t, []string{"acme-pump"}, "setpoint", askedEffect{class: "MANUAL", kind: "DIRECT"})
		requireCode(t, out, "FORBIDDEN", name)
		require.Nil(t, out.data["controlAdmission"], name)
	}
	viewer := mustAdmission(r.person("viewer", auth.DeviceRead), t, []string{"acme-pump"}, "setpoint", askedEffect{class: "MANUAL", kind: "DIRECT"})
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), viewer.of(t, "acme-pump"))
}

// requireAdmissionUnavailable: the whole request is an error with the one code and no data.
func requireAdmissionUnavailable(t *testing.T, out served, what string) {
	t.Helper()
	requireCode(t, out, model.CodeControlAdmissionUnavailable, what)
	require.Nil(t, out.data["controlAdmission"], "%s served data beside the error: %v", what, out.data)
	for _, e := range out.errs {
		lower := strings.ToLower(e.Message)
		for _, leak := range []string{"select", "sqlstate", "no such table", "control_claim", "protocol"} {
			require.NotContains(t, lower, leak, "%s leaked its cause", what)
		}
	}
}

// admissionUnavailableProtocol: a tenant whose claims need a newer admission protocol cannot be
// judged by this build. That is an error for the whole request, never entries, and never an
// admission.
func admissionUnavailableProtocol(t *testing.T, r admissionRig) {
	placeHold(t, r.operator(), deviceHoldRequest("acme-pump"))
	require.Equal(t, "WOULD_REFUSE", mustAdmission(r.service(), t, []string{"acme-pump"}, "setpoint", bySchedule).of(t, "acme-pump")["outcome"],
		"the control: the same request is answered before the protocol moves")
	require.NoError(t, r.db().Model(&model.ControlClaimHead{}).Where("generation > 0").Update("required_protocol", 99).Error)
	for name, ctx := range map[string]context.Context{"a service": r.service(), "the operator": r.operator()} {
		requireAdmissionUnavailable(t, askAdmission(ctx, t, []string{"acme-pump", "no-such-pump"}, "setpoint", askedEffect{class: "OPTIMIZATION", kind: "DIRECT"}), name)
	}
}

func TestControlAdmissionUnavailableIsAnErrorNotAnAnswer(t *testing.T) {
	r := newAdmissionRig(t)
	admissionUnavailableProtocol(t, r)
	// A read that fails outright is the same error.
	require.NoError(t, r.db().Migrator().DropTable(&model.ControlClaimHead{}))
	requireAdmissionUnavailable(t, askAdmission(r.service(), t, []string{"acme-pump"}, "setpoint", bySchedule), "a failed read")
}

// admissionGenerationRoundTrip: the generation is a 64-bit counter and crosses the wire as a
// decimal string. A value past 2^53 would not survive a JSON number.
func admissionGenerationRoundTrip(t *testing.T, r admissionRig) {
	placeHold(t, r.operator(), deviceHoldRequest("acme-pump"))
	const big = int64(9007199254740993) // 2^53 + 1
	require.NoError(t, r.db().Model(&model.ControlClaimHead{}).Where("generation > 0").Update("generation", big).Error)
	top := mustAdmission(r.service(), t, []string{"acme-pump"}, "setpoint", bySchedule).top
	served, isString := top["claimGeneration"].(string)
	require.True(t, isString, "claimGeneration is %T, want a string", top["claimGeneration"])
	require.Equal(t, "9007199254740993", served)
	parsed, err := strconv.ParseInt(served, 10, 64)
	require.NoError(t, err)
	require.Equal(t, big, parsed)
}

func TestControlAdmissionGenerationIsALosslessString(t *testing.T) {
	admissionGenerationRoundTrip(t, newAdmissionRig(t))
}

// admissionStore is every row the query could conceivably touch.
type admissionStore struct {
	claims  []model.ControlClaim
	heads   []model.ControlClaimHead
	events  []model.ControlClaimEvent
	members []model.EntityGroupMembership
	refs    []model.EntityGroupFacetRef
	attrs   []model.EntityAttribute
}

func (r admissionRig) store(t *testing.T) admissionStore {
	t.Helper()
	var s admissionStore
	db := r.db()
	require.NoError(t, db.Order("id").Find(&s.claims).Error)
	require.NoError(t, db.Find(&s.heads).Error)
	require.NoError(t, db.Order("id").Find(&s.events).Error)
	require.NoError(t, db.Unscoped().Order("id").Find(&s.members).Error)
	require.NoError(t, db.Unscoped().Order("id").Find(&s.refs).Error)
	require.NoError(t, db.Order("id").Find(&s.attrs).Error)
	return s
}

// admissionIsInert: 🔴 the query is a read. Asked in every shape, about a held device, a torn
// down group version and a missing device, by a service and by people, it changes no claim, no
// generation, no membership (it repairs nothing), no attribute, and counts no observation.
func admissionIsInert(t *testing.T, r admissionRig) {
	require.False(t, control.Enforced, "this release records only")
	operator := r.operator()
	placeHold(t, operator, deviceHoldRequest("acme-pump"))
	placeHold(t, operator, groupHoldRequest("north", 1))
	require.NoError(t, r.db().Unscoped().Where("group_token = ?", "north").Delete(&model.EntityGroupFacetRef{}).Error)
	require.NoError(t, r.api.FlushControlObservations(operator))
	before := r.store(t)
	require.Len(t, before.claims, 2)
	require.Len(t, before.heads, 1)
	require.Empty(t, before.refs, "the group version is torn down")

	pumps := []string{"acme-pump", "globex-pump", "no-such-pump"}
	for _, ctx := range []context.Context{r.service(), operator, r.person("colleague", auth.DeviceRead)} {
		for _, key := range []string{"setpoint", "mode", "another-key"} {
			for _, kind := range []string{"DIRECT", "BULK"} {
				out := askAdmission(ctx, t, pumps, key, askedEffect{class: "OPTIMIZATION", kind: kind})
				requireServed(t, out, "controlAdmission")
			}
		}
	}
	requireCode(t, askAdmission(operator, t, pumps, "setpoint", askedEffect{class: "EMERGENCY", kind: "DIRECT"}), "INVALID_VALUE", "a refused request")
	const statesDoc = `query($c: ControlClaimSearchCriteria!) { controlClaims(criteria: $c) { results { token scopeState } } }`
	requireServed(t, serve(t, operator, statesDoc, map[string]any{"c": map[string]any{"pageNumber": 1, "pageSize": 10}}), "scopeState")

	require.NoError(t, r.api.FlushControlObservations(operator))
	after := r.store(t)
	// The counted observations are part of the comparison: the fixture's own attribute write
	// is in them, and no admission read added to it.
	require.Equal(t, before, after, "an admission read changed the store or counted an observation")
}

func TestControlAdmissionChangesNothing(t *testing.T) {
	admissionIsInert(t, newAdmissionRig(t))
}

// A member whose access is limited to part of the tenant is answered DEVICE_NOT_FOUND for a
// device outside it, byte for byte what a missing device answers. (Which CLAIM such a member
// may be told of is the claim's anchor predicate, PostgreSQL's: see
// TestScopedAdmissionHidesWhatTheMemberCannotSeeOnPostgres.)
func TestScopedAdmissionReadsAHiddenDeviceAsMissing(t *testing.T) {
	r := newAdmissionRig(t)
	globexHold := placeHold(t, r.operator(), deviceHoldRequest("globex-pump"))["token"].(string)
	member := r.as(&auth.Claims{TokenType: auth.TokenTypeAccess, Username: "acme-user",
		Authorities: []string{string(auth.DeviceRead)}, ScopeAnchors: []string{"customer:acme"}})
	pumps := []string{"globex-pump", "no-such-pump", "acme-pump"}
	seen := mustAdmission(member, t, pumps, "setpoint", askedEffect{class: "MANUAL", kind: "BULK"})
	require.Equal(t, seen.of(t, "no-such-pump"), seen.of(t, "globex-pump"), "a hidden device must read as a missing one")
	require.Equal(t, answer("DEVICE_NOT_FOUND", nil, nil, nil), seen.of(t, "globex-pump"))
	require.Equal(t, answer("EVALUATED", "ADMITTED", nil, nil), seen.of(t, "acme-pump"))
	require.NotContains(t, asText(seen.top), globexHold)
	// The control: the operator is told of the hold on the same device.
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", globexHold),
		mustAdmission(r.person("colleague", auth.DeviceRead, auth.ControlHold), t, pumps, "setpoint", askedEffect{class: "MANUAL", kind: "BULK"}).of(t, "globex-pump"))
}

// A deciding claim's token is told only to a caller that could read the claim: without
// control:hold the outcome and the code are told, the claim is not.
func TestControlAdmissionTellsTheClaimOnlyToACallerThatCanReadIt(t *testing.T) {
	r := newAdmissionRig(t)
	token := placeHold(t, r.operator(), deviceHoldRequest("acme-pump"))["token"].(string)
	bulk := askedEffect{class: "MANUAL", kind: "BULK"}
	viewer := mustAdmission(r.person("viewer", auth.DeviceRead), t, []string{"acme-pump"}, "setpoint", bulk)
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", nil), viewer.of(t, "acme-pump"))
	require.NotContains(t, asText(viewer.top), token)
	require.Equal(t, answer("EVALUATED", "MANUAL_OVER_HOLD", nil, nil),
		mustAdmission(r.person("viewer", auth.DeviceRead), t, []string{"acme-pump"}, "setpoint", askedEffect{class: "MANUAL", kind: "DIRECT"}).of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token),
		mustAdmission(r.person("holder", auth.DeviceRead, auth.ControlHold), t, []string{"acme-pump"}, "setpoint", bulk).of(t, "acme-pump"))
	require.Equal(t, answer("EVALUATED", "WOULD_REFUSE", "CONTROL_HOLD", token),
		mustAdmission(r.service(), t, []string{"acme-pump"}, "setpoint", byHandBulk).of(t, "acme-pump"),
		"a platform service is told the claim: it holds no control:hold and reads no claim otherwise")
}

func TestControlAdmissionGenerationIsWithheldForPartialCoverage(t *testing.T) {
	for _, generation := range []int64{0, 17, 18} {
		resolver := &ControlAdmissionResolver{M: &model.ControlAdmissionEvidence{Generation: generation}}
		require.Nil(t, resolver.ClaimGeneration(), "a scoped subscriber must not infer changes to hidden claims")
	}
}
