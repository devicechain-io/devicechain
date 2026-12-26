// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/unitswap"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// replaceDevice's guarantees split across layers, and these are the ones only the
// REAL SCHEMA can show:
//
//   - the input carries no device identity field, so a caller cannot express a
//     token/externalId/device-type move. The model test cannot see that, because
//     the Go struct simply has no such field to set — it is the SDL that has to
//     refuse it on the way in.
//   - the mutation's whole round trip actually executes: resolver → model →
//     resolvers, over a real database.
//   - the write-only rule on credentialValue survives being returned through a NEW
//     result type. The existing assertion covers the credential QUERIES; a fresh
//     door onto the same resolver is exactly where that rule gets reinstated by
//     accident.
//
// The storage-side behaviour (what is retired, what the journal records, the
// transaction) lives in model/api_device_replacement_test.go.

func newReplacementWireCtx(t *testing.T, authorities ...auth.Authority) context.Context {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatalf("register tenant scoping: %v", err)
	}
	// The token grammar is registered unconditionally in production, and
	// replaceDevice MINTS a credential token — a fixture without it could not tell a
	// valid minted token from an invalid one.
	if err := rdb.RegisterTokenGrammar(db); err != nil {
		t.Fatalf("register token grammar: %v", err)
	}
	if err := db.AutoMigrate(&rdb.PurgedTenant{}, &model.EntityGroupFacetRef{}, &model.DeviceType{}, &model.Device{}, &model.DeviceESIM{},
		&model.DeviceCredential{}, &model.DeviceReplacement{}, &model.UnitReplacement{}, &model.DeviceConfigurationRevision{}, &model.DeviceClaim{}, &model.DeviceCertificateReset{}, &model.DeviceAlias{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	ctx := core.WithTenant(context.Background(), "acme")
	ctx = withAuthorities(ctx, authorities...)
	ctx = auth.WithClaims(ctx, &auth.Claims{
		Username:    "tech@acme.example",
		Authorities: authorityStrings(authorities),
	})
	api := keyedApi(db)
	api.Replacement = wireBoundary{}
	return context.WithValue(ctx, gqlcore.ContextApiKey, api)
}

type wireBoundary struct {
	clear func()
	admit error
}

func (wireBoundary) Exchange(_ context.Context, owner string, b unitswap.Binding, g uint) (unitswap.Receipt, error) {
	return unitswap.NewReceipt(b, owner, g), nil
}
func (w wireBoundary) Admit(*gorm.DB) (control.PolicyStamp, error) {
	return control.PolicyStamp{Epoch: 1, Revision: 1}, w.admit
}
func (wireBoundary) Drain(context.Context, unitswap.Binding, string, control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	return nil, nil
}
func (w wireBoundary) ClearMQTT(context.Context, unitswap.Binding, string, func(context.Context) error) error {
	if w.clear != nil {
		w.clear()
	}
	return nil
}
func (wireBoundary) ClosedRoutes(*gorm.DB, string, bool) (bool, bool, error)       { return true, true, nil }
func (wireBoundary) Qualify(*gorm.DB, unitswap.Binding, control.PolicyStamp) error { return nil }

func TestReplaceDeviceBusyRefusal(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	api.Replacement = wireBoundary{clear: func() {
		result := serve(t, ctx, `mutation { replaceDevice(request:{deviceToken:"dozer-01"}) { device { token } } }`, nil)
		require.Len(t, result.errs, 1)
		require.Equal(t, model.ErrReplacementBusy.Error(), result.errs[0].Message)
		require.Contains(t, result.errs[0].Message, "try again")
		// A resume by operation is refused before it looks the operation up.
		resumed := serve(t, ctx, `mutation { resumeDeviceReplacement(operation:"none", request:{deviceToken:"dozer-01"}) { replacement { id } } }`, nil)
		require.Len(t, resumed.errs, 1)
		require.Equal(t, model.ErrReplacementBusy.Error(), resumed.errs[0].Message)
	}}
	_, err := api.ReplaceDevice(ctx, &model.DeviceReplaceRequest{DeviceToken: "dozer-01"}, "tech", time.Now())
	require.NoError(t, err)
}

// What this installation lacks reaches the caller word for word, and nothing is prepared.
func TestReplaceDeviceAnswersWhatTheInstallationLacks(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	refusal := fmt.Errorf("%w: this instance does not run the writer census", unitswap.ErrUnavailable)
	api.Replacement = wireBoundary{admit: refusal}
	result := serve(t, ctx, `mutation { replaceDevice(request:{deviceToken:"dozer-01", confirmation:{reason:"swap"}}) { device { token } } }`, nil)
	require.Len(t, result.errs, 1)
	require.Equal(t, refusal.Error(), result.errs[0].Message)
	var rows int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.UnitReplacement{}).Count(&rows).Error)
	require.Zero(t, rows)
}

func TestReplaceDeviceRequiresQualifiedOwners(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	const mutation = `mutation { replaceDevice(request:{deviceToken:"dozer-01"}) { device { token } } }`
	result := serve(t, ctx, mutation, nil)
	require.Len(t, result.errs, 1)
	require.Contains(t, result.errs[0].Message, "maxOpenConnections")
	var rows int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.UnitReplacement{}).Count(&rows).Error)
	require.Zero(t, rows)

	api.Replacement = nil
	result = serve(t, ctx, mutation, nil)
	// Exactly the message: the harborpulse scenario recognizes the withheld refusal by it.
	if len(result.errs) != 1 || result.errs[0].Message != unitswap.ErrUnavailable.Error() {
		t.Fatalf("expected replacement to fail closed, got %v", result.errs)
	}
	// Reading does not need the replacement services: the upgrade drill reads every query with
	// the feature off and takes an error for a failure.
	read := serve(t, ctx, `{ deviceReplacementOperation(deviceToken: "dozer-01") { operation } }`, nil)
	require.Empty(t, read.errs)
	require.Equal(t, map[string]any{"deviceReplacementOperation": nil}, any(read.data))
	api.RDB = nil // Resuming must stop before accessing storage.
	run := serve(t, ctx, `mutation { resumeDeviceReplacement(operation:"unavailable", request:{deviceToken:"dozer-01"}) { replacement { id } } }`, nil)
	require.Len(t, run.errs, 1)
	require.Equal(t, unitswap.ErrUnavailable.Error(), run.errs[0].Message)
}

func authorityStrings(authorities []auth.Authority) []string {
	strs := make([]string, 0, len(authorities))
	for _, a := range authorities {
		strs = append(strs, string(a))
	}
	return strs
}

// seedReplacementWireDevice creates a device plus one live credential carrying a
// stored secret, so the write-only assertion has something that could leak.
func seedReplacementWireDevice(t *testing.T, ctx context.Context) {
	t.Helper()
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)

	deviceType := &model.DeviceType{}
	deviceType.Token = "excavator"
	if err := api.RDB.DB(ctx).Create(deviceType).Error; err != nil {
		t.Fatalf("seed device type: %v", err)
	}
	if _, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{
		Token: "dozer-01", DeviceTypeToken: "excavator",
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	value := "stored-secret-0123456789"
	if _, err := api.CreateDeviceCredential(ctx, &model.DeviceCredentialCreateRequest{
		Token:           "dozer-01-cred",
		DeviceToken:     "dozer-01",
		CredentialType:  string(model.CredentialMqttBasic),
		CredentialId:    "dozer-01",
		CredentialValue: &value,
		Enabled:         true,
	}); err != nil {
		t.Fatalf("seed credential: %v", err)
	}
}

const replaceDeviceMutation = `mutation($request: DeviceReplaceRequest!) {
  replaceDevice(request: $request) {
    device { token externalId }
    replacement { actor reason unitIdentifier retiredCredentialTokens newCredentialToken newCredentialType }
    newCredential { token credentialType credentialId credentialValue }
    retiredCredentialTokens
  }
}`

// The whole mutation executes over a real schema and a real database, and the
// result reports the swap.
func TestReplaceDeviceRoundTrips(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)

	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := schema.Exec(ctx, replaceDeviceMutation, "", map[string]any{
		"request": map[string]any{
			"deviceToken":    "dozer-01",
			"reason":         "water ingress",
			"unitIdentifier": "SN-88213",
		},
	})
	if len(res.Errors) != 0 {
		t.Fatalf("replaceDevice failed: %v", res.Errors)
	}

	var doc struct {
		ReplaceDevice struct {
			Device      struct{ Token string }
			Replacement struct {
				Actor                   string
				Reason                  string
				UnitIdentifier          string
				RetiredCredentialTokens []string
				NewCredentialToken      string
				NewCredentialType       string
			}
			NewCredential struct {
				Token           string
				CredentialType  string
				CredentialId    string
				CredentialValue *string
			}
			RetiredCredentialTokens []string
		}
	}
	if err := json.Unmarshal(res.Data, &doc); err != nil {
		t.Fatalf("decode result: %v", err)
	}

	got := doc.ReplaceDevice
	if got.Device.Token != "dozer-01" {
		t.Errorf("device token = %q, want dozer-01: the surviving identity moved", got.Device.Token)
	}
	if got.Replacement.Actor != "tech@acme.example" {
		t.Errorf("actor = %q, want the authenticated subject", got.Replacement.Actor)
	}
	if got.Replacement.Reason != "water ingress" || got.Replacement.UnitIdentifier != "SN-88213" {
		t.Errorf("annotations not recorded: reason=%q unit=%q",
			got.Replacement.Reason, got.Replacement.UnitIdentifier)
	}
	if len(got.RetiredCredentialTokens) != 1 || got.RetiredCredentialTokens[0] != "dozer-01-cred" {
		t.Errorf("retiredCredentialTokens = %v, want [dozer-01-cred]", got.RetiredCredentialTokens)
	}
	if len(got.Replacement.RetiredCredentialTokens) != 1 ||
		got.Replacement.RetiredCredentialTokens[0] != "dozer-01-cred" {
		t.Errorf("the record's retired list = %v, want [dozer-01-cred]",
			got.Replacement.RetiredCredentialTokens)
	}
	if got.Replacement.NewCredentialToken != got.NewCredential.Token {
		t.Errorf("record names credential %q but the result minted %q",
			got.Replacement.NewCredentialToken, got.NewCredential.Token)
	}
	if got.Replacement.NewCredentialType != "ACCESS_TOKEN" {
		t.Errorf("newCredentialType = %q, want the ACCESS_TOKEN default", got.Replacement.NewCredentialType)
	}
	// The one moment the incoming unit's material is readable — the operation is
	// useless without it.
	if got.NewCredential.CredentialId == "" {
		t.Error("replaceDevice returned no credential id: the new unit cannot be programmed")
	}
}

// unenforcedWireBoundary serves a tenant that does not enforce claims, with one firmware message open.
type unenforcedWireBoundary struct{ wireBoundary }

func (unenforcedWireBoundary) Admit(*gorm.DB) (control.PolicyStamp, error) {
	return control.PolicyStamp{}, nil
}
func (unenforcedWireBoundary) Drain(context.Context, unitswap.Binding, string, control.PolicyStamp) ([]unitswap.OpenUpdate, error) {
	return []unitswap.OpenUpdate{{Ticket: "t-1", PodUID: "pod-1"}}, nil
}

func TestReplaceDeviceConfirmationRoundTrips(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	api.Replacement = unenforcedWireBoundary{}
	if err := api.RDB.DB(ctx).Model(&model.DeviceType{}).Where("token = ?", "excavator").Update("command_channel", model.CommandChannelHTTPPull).Error; err != nil {
		t.Fatal(err)
	}
	const fields = `{ guarantee confirmationReason openUpdates { ticket podUid } coveredRoutes }`
	res := gql.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, `mutation($request: DeviceReplaceRequest!) {
		replaceDevice(request: $request) { replacement `+fields+` } }`, "", map[string]any{"request": map[string]any{"deviceToken": "dozer-01",
		"confirmation": map[string]any{"reason": "burnt out", "openUpdates": []any{"t-1"}}}})
	const want = `{"replaceDevice":{"replacement":{"guarantee":"OPERATOR_CONFIRMED","confirmationReason":"burnt out",` +
		`"openUpdates":[{"ticket":"t-1","podUid":"pod-1"}],"coveredRoutes":["HTTP_PULL"]}}}`
	if len(res.Errors) != 0 || string(res.Data) != want {
		t.Fatalf("got %s %v, want %s", res.Data, res.Errors, want)
	}
}

// credentialValue stays write-only through the NEW result type. The existing
// assertion covers the three credential queries; this is a fresh door onto the same
// resolver, and the write-only rule is exactly the kind that gets reinstated by
// accident when one is added.
func TestReplaceDeviceDoesNotReturnACredentialValue(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)

	secret := "the-new-password"
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := schema.Exec(ctx, replaceDeviceMutation, "", map[string]any{
		"request": map[string]any{
			"deviceToken":     "dozer-01",
			"credentialType":  "MQTT_BASIC",
			"credentialId":    "dozer-01-replacement",
			"credentialValue": secret,
		},
	})
	if len(res.Errors) != 0 {
		t.Fatalf("replaceDevice failed: %v", res.Errors)
	}
	if strings.Contains(string(res.Data), secret) {
		t.Errorf("the submitted credentialValue was echoed back in the result: %s", res.Data)
	}
}

// The input carries no device identity field, so moving a device's token,
// externalId or type through a replacement is UNREPRESENTABLE rather than refused.
// The rejection comes from the unknown-input-field guard, which graphql-go
// (v1.10.3 and later) supplies for variables; without it these would be silently dropped and
// the caller told their replacement succeeded.
func TestReplaceDeviceCannotMoveTheIdentity(t *testing.T) {
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})

	for _, field := range []string{"token", "externalId", "deviceTypeToken", "name"} {
		t.Run(field, func(t *testing.T) {
			ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
			seedReplacementWireDevice(t, ctx)

			res := schema.Exec(ctx, replaceDeviceMutation, "", map[string]any{
				"request": map[string]any{"deviceToken": "dozer-01", field: "moved"},
			})
			if len(res.Errors) == 0 {
				t.Fatalf("a %q field on the replace input was accepted; a replacement must not be "+
					"able to move the identity it exists to preserve", field)
			}
		})
	}
}

// A read-only tenant member cannot replace a device. The gate matters more than it
// looks: the result carries the new credential's id, which for an ACCESS_TOKEN is
// the device's bearer, so a weaker gate here would be the same impersonation
// escalation the credential queries were raised to device:write to close.
func TestReplaceDeviceRefusesTheViewerBaseline(t *testing.T) {
	ctx := newReplacementWireCtx(t, viewerBaseline...)
	seedReplacementWireDevice(t, ctx)

	r := &SchemaResolver{}
	_, err := r.ReplaceDevice(ctx, struct {
		Request model.DeviceReplaceRequest
	}{Request: model.DeviceReplaceRequest{DeviceToken: "dozer-01"}})
	if err != auth.ErrForbidden {
		t.Errorf("replaceDevice answered a read-only caller with %v, want ErrForbidden", err)
	}
}

// The journal is readable at device:READ, deliberately unlike the credential
// queries next door. It names credentials only by entity token, so there is no
// bearer in it to protect — and a maintenance history an operator cannot read
// answers nobody's question.
func TestDeviceReplacementsReadableAtDeviceRead(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)

	r := &SchemaResolver{}
	if _, err := r.ReplaceDevice(ctx, struct {
		Request model.DeviceReplaceRequest
	}{Request: model.DeviceReplaceRequest{DeviceToken: "dozer-01"}}); err != nil {
		t.Fatalf("replace device: %v", err)
	}

	readOnly := withAuthorities(ctx, viewerBaseline...)
	found, err := r.DeviceReplacements(readOnly, struct {
		Criteria model.DeviceReplacementSearchCriteria
	}{Criteria: model.DeviceReplacementSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10},
	}})
	if err != nil {
		t.Fatalf("deviceReplacements refused a read-only caller: %v", err)
	}
	if len(found.Results()) != 1 {
		t.Fatalf("expected 1 replacement, got %d", len(found.Results()))
	}

	// The counterweight: it is still gated. An unauthenticated caller is refused, so
	// "device:read is enough" does not mean "no authority is enough".
	anonymous := context.WithValue(context.Background(), gqlcore.ContextApiKey,
		ctx.Value(gqlcore.ContextApiKey))
	anonymous = core.WithTenant(anonymous, "acme")
	if _, err := r.DeviceReplacements(anonymous, struct {
		Criteria model.DeviceReplacementSearchCriteria
	}{Criteria: model.DeviceReplacementSearchCriteria{
		Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10},
	}}); err != auth.ErrUnauthenticated {
		t.Errorf("deviceReplacements answered an anonymous caller with %v, want ErrUnauthenticated", err)
	}
}

// The mutation's response and the query must describe the SAME journal row. They
// reach it by different routes — the mutation returns the record it just built in
// memory, the query re-reads it and Preloads the association — and only the second
// one used to carry the device. The SDL declares `device: Device!`, so the gap did
// not surface as null or as an error: the resolver substituted a zero-valued Device
// and the field answered with an empty token, which reads at a call site exactly
// like a device whose token happens to be blank.
//
// Both selections are executed over the real schema rather than compared at the
// resolver, because the substitution happens IN the resolver and a check that called
// it directly would be asking the thing under test whether it is right.
func TestReplaceDeviceAndDeviceReplacementsAgreeOnTheDevice(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)

	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := schema.Exec(ctx, `mutation($request: DeviceReplaceRequest!) {
  replaceDevice(request: $request) {
    replacement { device { token } }
  }
}`, "", map[string]any{
		"request": map[string]any{"deviceToken": "dozer-01"},
	})
	if len(res.Errors) != 0 {
		t.Fatalf("replaceDevice failed: %v", res.Errors)
	}
	var mutated struct {
		ReplaceDevice struct {
			Replacement struct {
				Device struct{ Token string }
			}
		}
	}
	if err := json.Unmarshal(res.Data, &mutated); err != nil {
		t.Fatalf("decode mutation result: %v", err)
	}

	res = schema.Exec(ctx, `query($criteria: DeviceReplacementSearchCriteria!) {
  deviceReplacements(criteria: $criteria) {
    results { device { token } }
  }
}`, "", map[string]any{
		"criteria": map[string]any{"pageNumber": 1, "pageSize": 10, "device": "dozer-01"},
	})
	if len(res.Errors) != 0 {
		t.Fatalf("deviceReplacements failed: %v", res.Errors)
	}
	var read struct {
		DeviceReplacements struct {
			Results []struct {
				Device struct{ Token string }
			}
		}
	}
	if err := json.Unmarshal(res.Data, &read); err != nil {
		t.Fatalf("decode query result: %v", err)
	}
	if len(read.DeviceReplacements.Results) != 1 {
		t.Fatalf("expected 1 replacement, got %d", len(read.DeviceReplacements.Results))
	}

	// Each side is asserted against the SEEDED LITERAL before they are compared to
	// each other. A test that only compared the two responses would pass if both
	// went empty, which is the failure this exists to catch.
	if got := mutated.ReplaceDevice.Replacement.Device.Token; got != "dozer-01" {
		t.Errorf("replaceDevice's replacement.device.token = %q, want dozer-01", got)
	}
	if got := read.DeviceReplacements.Results[0].Device.Token; got != "dozer-01" {
		t.Errorf("deviceReplacements' device.token = %q, want dozer-01", got)
	}
	if mutated.ReplaceDevice.Replacement.Device.Token !=
		read.DeviceReplacements.Results[0].Device.Token {
		t.Errorf("the mutation and the query disagree about the same row: %q vs %q",
			mutated.ReplaceDevice.Replacement.Device.Token,
			read.DeviceReplacements.Results[0].Device.Token)
	}
}

// Once the pre-commit proof succeeds, the old broad kicker must not run.
func TestReplaceDeviceReturnsClearanceWithoutPostCommitKick(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	api.SessionKicker = &wireKicker{} // any call fails
	result := serve(t, ctx, `mutation { replaceDevice(request:{deviceToken:"dozer-01"}) {
		newCredential { credentialId } sessionsEnded
	} }`, nil)
	require.Empty(t, result.errs)
	swap := result.data["replaceDevice"].(map[string]any)
	require.NotEmpty(t, swap["newCredential"].(map[string]any)["credentialId"])
	require.Equal(t, true, swap["sessionsEnded"])
}

func TestUnitCredentialMoveRefusalCode(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	_, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "destination", DeviceTypeToken: "excavator"})
	require.NoError(t, err)
	_, err = api.ReplaceDevice(ctx, &model.DeviceReplaceRequest{DeviceToken: "destination"}, "operator", time.Now())
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceCredential{}).Where("token = ?", "dozer-01-cred").UpdateColumn("replacement_generation", nil).Error)
	const move = `mutation { updateDeviceCredential(token:"dozer-01-cred", request:{deviceToken:"destination"}) {token} }`
	result := serve(t, ctx, move, nil)
	require.Len(t, result.errs, 1)
	require.Equal(t, "INVALID_VALUE", result.errs[0].Extensions["code"])
	// A unit test can deliberately bypass the startup guard. Even when
	// qualification data exists the off branch must still execute main's move.
	api.Replacement = nil
	require.Empty(t, serve(t, ctx, move, nil).errs)
}

type waitingUpdatesBoundary struct{ wireBoundary }

func (b waitingUpdatesBoundary) Exchange(ctx context.Context, owner string, binding unitswap.Binding, generation uint) (unitswap.Receipt, error) {
	if owner == unitswap.Updates {
		return unitswap.Receipt{}, unitswap.ErrUnavailable
	}
	return b.wireBoundary.Exchange(ctx, owner, binding, generation)
}

func TestResumeDeviceReplacementWire(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	require.NoError(t, api.RDB.Database.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterAuditJournal(api.RDB.Database))
	api.Replacement = waitingUpdatesBoundary{}
	run := serve(t, ctx, replaceDeviceMutation, map[string]any{"request": map[string]any{"deviceToken": "dozer-01"}})
	require.Len(t, run.errs, 1)

	const status = `{ deviceReplacementOperation(deviceToken:"dozer-01") { operation actor committed reason } }`
	run = serve(t, ctx, status, nil)
	require.Empty(t, run.errs)
	pending, ok := run.data["deviceReplacementOperation"].(map[string]any)
	require.True(t, ok, "prepared swap must be visible: %v", run)
	require.Equal(t, false, pending["committed"])
	require.Equal(t, "tech@acme.example", pending["actor"])
	require.Contains(t, pending["reason"], "Waiting for the update service")
	operation, ok := pending["operation"].(string)
	require.True(t, ok)
	require.NotEmpty(t, operation)

	api.Replacement = wireBoundary{}
	resume := func(c context.Context, request map[string]any) served {
		t.Helper()
		return serve(t, c, `mutation($op: String!, $request: DeviceReplaceRequest!) {
			resumeDeviceReplacement(operation: $op, request: $request) {
				replacement { id newCredentialToken retiredCredentialTokens }
				newCredential { token credentialId credentialValue }
			}
		}`, map[string]any{"op": operation, "request": request})
	}
	request := map[string]any{"deviceToken": "dozer-01", "credentialType": "MQTT_BASIC"}
	run = resume(ctx, request)
	require.Len(t, run.errs, 1)
	require.Contains(t, run.errs[0].Message, "credentialId is required")
	request["credentialId"] = "replacement-unit"
	request["credentialValue"] = "replacement-test-password"
	run = resume(withAuthorities(ctx, auth.DeviceRead), request)
	require.Len(t, run.errs, 1)
	require.Equal(t, auth.ErrForbidden.Error(), run.errs[0].Message)
	as := func(c context.Context, username string, authorities ...auth.Authority) context.Context {
		return auth.WithClaims(c, &auth.Claims{Username: username, Authorities: authorityStrings(authorities)})
	}
	run = resume(as(ctx, "", auth.DeviceWrite), request)
	require.Len(t, run.errs, 1)
	require.Contains(t, run.errs[0].Message, "named operator")
	run = resume(as(core.WithTenant(ctx, "globex"), "other@globex.example", auth.DeviceRead, auth.DeviceWrite), request)
	require.Len(t, run.errs, 1)
	require.Contains(t, run.errs[0].Message, "not found for this device")
	resumed := func() (n int64) {
		require.NoError(t, api.RDB.DB(ctx).Model(&rdb.AuditEvent{}).
			Where("table_name = ? AND operation = ? AND actor = ?", "unit_replacements", "update", "second@acme.example").
			Count(&n).Error)
		return n
	}
	require.Zero(t, resumed())

	second := as(ctx, "second@acme.example", auth.DeviceRead, auth.DeviceWrite)
	run = resume(second, request)
	require.Empty(t, run.errs)
	committed := run.data["resumeDeviceReplacement"].(map[string]any)
	credential := committed["newCredential"].(map[string]any)
	require.Equal(t, "replacement-unit", credential["credentialId"])
	require.Nil(t, credential["credentialValue"])

	// The journal names who resumed; the operation still names who prepared.
	require.Positive(t, resumed())
	var journal model.DeviceReplacement
	require.NoError(t, api.RDB.DB(ctx).Take(&journal).Error)
	require.Equal(t, "second@acme.example", journal.Actor)
	run = serve(t, ctx, status, nil)
	require.Equal(t, "tech@acme.example", run.data["deviceReplacementOperation"].(map[string]any)["actor"])

	// A retry after commit by a third operator is recorded too.
	before := resumed()
	run = resume(second, map[string]any{"deviceToken": "dozer-01"})
	require.Empty(t, run.errs)
	require.Greater(t, resumed(), before)

	run = resume(ctx, map[string]any{"deviceToken": "dozer-01", "credentialType": "invalid"})
	require.Empty(t, run.errs)
	replayed := run.data["resumeDeviceReplacement"].(map[string]any)
	require.Equal(t, committed["replacement"], replayed["replacement"])
	require.Nil(t, replayed["newCredential"])
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.DeviceCredential{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestReplaceDeviceRefusesPreUnitHistory(t *testing.T) {
	ctx := newReplacementWireCtx(t, auth.DeviceRead, auth.DeviceWrite)
	seedReplacementWireDevice(t, ctx)
	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	db := api.RDB.DB(ctx)
	var device model.Device
	require.NoError(t, db.Where("token = ?", "dozer-01").Take(&device).Error)
	old := model.DeviceReplacement{DeviceId: device.ID, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, db.Create(&old).Error)

	run := serve(t, ctx, replaceDeviceMutation, map[string]any{"request": map[string]any{"deviceToken": device.Token}})
	require.Len(t, run.errs, 1)
	require.Contains(t, run.errs[0].Message, "cannot be replaced again yet")
	var count int64
	require.NoError(t, db.Model(&model.UnitReplacement{}).Count(&count).Error)
	require.Zero(t, count)
}
