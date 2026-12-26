// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const fleetWireCreate = `mutation ($request: BulkChangeCreateRequest!) {
  createBulkChange(request: $request) {
    token name kind dispatch evidence targetCount planDigest contractDigest contractVersion contract initiator
    safety { maxPostsPerSecond effectivePostsPerSecond settleDeadlineSeconds failureThreshold }
    progress { planned refused posted }
    evidenceCapability { reportLog brokerFailClosed }
    executor
  }
}`

const fleetWirePlan = `query ($request: BulkChangeCreateRequest!) {
  planBulkChange(request: $request) {
    admittedCount refusedCount requestDigest planDigest contractDigest
    refusals { ordinal token code } refusalCounts { code count }
  }
}`

func fleetWireRequest(token string, devices ...string) map[string]any {
	toks := make([]any, len(devices))
	for i, d := range devices {
		toks[i] = d
	}
	return map[string]any{"request": map[string]any{
		"token": token, "name": "Move " + token, "kind": "config.set",
		"configSet":    map[string]any{"key": "site", "value": "north", "valueType": "STRING"},
		"deviceTokens": toks,
	}}
}

// fleetWireCtx is a database on a shared-cache DSN, so the create transaction and the reads that
// follow it see one database, with devices d1 and d2 in tenant acme.
func fleetWireCtx(t *testing.T, claims *auth.Claims) (context.Context, *model.Api) {
	t.Helper()
	db := sqlitetest.OpenDSN(t, sqlitetest.MemoryDSN(t), nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.EntityGroupFacetRef{}, &model.Device{}, &model.DeviceESIM{}, &model.DeviceAlias{}, &model.DeviceType{}, &model.DeviceProfile{},
		&model.DeviceProfileVersion{}, &model.AutomationReviewPolicy{}, &model.AutomationReviewPolicyChange{}, &model.AutomationReviewBreakGlass{},
		&model.DeviceProfileActivation{}, &model.DeviceCredential{}, &model.DeviceReplacement{}, &model.ProvisioningProfile{},
		&model.FleetOperation{}, &model.AgentProposal{}, &model.FleetOperationRuntime{}, &model.FleetOperationContract{}, &model.FleetOperationLine{}, &model.FleetOperationEvent{},
		&model.EntityAttribute{}, &model.AttributeGeneration{}, &model.DeviceConfigurationState{}))
	api := keyedApi(db)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	for _, tok := range []string{"d1", "d2"} {
		_, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: tok, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
	return auth.WithClaims(ctx, claims), api
}

func person(authorities ...auth.Authority) *auth.Claims {
	strs := make([]string, 0, len(authorities))
	for _, a := range authorities {
		strs = append(strs, string(a))
	}
	return &auth.Claims{Username: "alice@example.com", TokenType: auth.TokenTypeAccess, Authorities: strs}
}

func fleetSchema() *gqlcore.Schema {
	return gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
}

func execFleet(t *testing.T, ctx context.Context, query string, vars map[string]any) (json.RawMessage, []string) {
	t.Helper()
	res := fleetSchema().Exec(ctx, query, "", vars)
	codes := []string{}
	for _, e := range res.Errors {
		code := ""
		if e.Extensions != nil {
			code, _ = e.Extensions["code"].(string)
		}
		codes = append(codes, code+"|"+e.Message)
	}
	return res.Data, codes
}

func withEngine(t *testing.T) {
	t.Helper()
	restore := model.OpenFleetKindsForTest(func(string) bool { return true })
	t.Cleanup(restore)
}

// bulkChangeSection is the served schema's bulk-change type definitions, from their marker to the end.
func bulkChangeSection(t *testing.T) string {
	t.Helper()
	_, section, found := strings.Cut(SchemaContent, "\n# Bulk changes\n")
	require.True(t, found, "the bulk-change section marker is missing from schema.graphql")
	require.Contains(t, section, "enum BulkChangeDispatch")
	return section
}

func TestBulkChangeFragmentNames(t *testing.T) {
	fragment := strings.ReplaceAll(strings.ToLower(bulkChangeSection(t)), "fleet:operate", "")
	for _, forbidden := range []string{"fleet", "ledger"} {
		require.False(t, strings.Contains(fragment, forbidden), "bulk-change section contains %q", forbidden)
	}
}

// Bulk changes are served: the operations are in the schema the service mounts. That each is
// described as Preview is checked on the SDL by docsgql's sdldesc tests.
func TestBulkChangesAreServed(t *testing.T) {
	require.True(t, ledger.Served)
	// graphql-go itself, not the served wrapper: the service disables introspection.
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := schema.Exec(context.Background(), `{ q: __type(name: "Query") { fields { name } } m: __type(name: "Mutation") { fields { name } } }`, "", nil)
	require.Empty(t, res.Errors)
	var out struct {
		Q, M struct {
			Fields []struct{ Name string }
		}
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))
	got := map[string]bool{}
	for _, f := range append(out.Q.Fields, out.M.Fields...) {
		got[f.Name] = true
	}
	for _, name := range []string{
		"bulkChange", "bulkChanges", "bulkChangeLines", "planBulkChange", "previewBulkChangeResume", "previewBulkChangeReversal",
		"createBulkChange", "startBulkChange", "pauseBulkChange", "resumeBulkChange", "abortBulkChange",
		"reverseBulkChange", "resolveAmbiguousBulkChangeLines",
	} {
		require.True(t, got[name], "%s is not served", name)
	}
	require.Equal(t, []string{model.FleetKindConfigSet, model.FleetKindDevicesSetEnabled, model.FleetKindFacetsSet}, ledger.ExecutableKinds())
}

func TestPlanAndCreateOverTheWire(t *testing.T) {
	withEngine(t)
	ctx, _ := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))

	data, errs := execFleet(t, ctx, fleetWirePlan, fleetWireRequest("op1", "d1", "ghost", "d2"))
	require.Empty(t, errs)
	var plan struct {
		P struct {
			AdmittedCount, RefusedCount int
			PlanDigest, ContractDigest  string
			Refusals                    []struct {
				Ordinal     int
				Token, Code string
			}
			RefusalCounts []struct {
				Code  string
				Count int
			}
		} `json:"planBulkChange"`
	}
	require.NoError(t, json.Unmarshal(data, &plan))
	require.Equal(t, 2, plan.P.AdmittedCount)
	require.Equal(t, 1, plan.P.RefusedCount)
	require.Equal(t, "ghost", plan.P.Refusals[0].Token)
	require.Equal(t, "TARGET_NOT_FOUND", plan.P.RefusalCounts[0].Code)

	data, errs = execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1", "ghost", "d2"))
	require.Empty(t, errs)
	var created struct {
		Op struct {
			Token, Dispatch, Evidence, PlanDigest, ContractDigest, Contract, Initiator, Executor string
			TargetCount, ContractVersion                                                         int
			Safety                                                                               struct {
				MaxPostsPerSecond, EffectivePostsPerSecond, SettleDeadlineSeconds int
				FailureThreshold                                                  *int
			}
			Progress struct{ Planned, Refused, Posted int }
		} `json:"createBulkChange"`
	}
	require.NoError(t, json.Unmarshal(data, &created))
	op := created.Op
	require.Equal(t, "READY", op.Dispatch)
	require.Equal(t, "OPEN", op.Evidence)
	require.Equal(t, "alice@example.com", op.Initiator, "the initiator is the sign-in name")
	require.Equal(t, 3, op.TargetCount)
	require.Equal(t, plan.P.PlanDigest, op.PlanDigest, "what was previewed is what was created")
	require.Equal(t, plan.P.ContractDigest, op.ContractDigest)
	require.Equal(t, 10, op.Safety.MaxPostsPerSecond)
	require.Nil(t, op.Safety.FailureThreshold)
	require.Equal(t, 2, op.Progress.Planned)
	require.Equal(t, 1, op.Progress.Refused)
	require.Equal(t, "IDLE", op.Executor)
	require.True(t, strings.Contains(op.Contract, op.PlanDigest), "the contract body binds the plan")

	// A replay returns the original; a different request under the token is a CONFLICT with its code.
	_, errs = execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d2", "ghost", "d1"))
	require.Empty(t, errs)
	_, errs = execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1"))
	require.Len(t, errs, 1)
	require.True(t, strings.HasPrefix(errs[0], "CONFLICT|"), errs[0])

	// Reads need only device:read (see the authorization matrix).
	data, errs = execFleet(t, ctx, `{ bulkChange(token: "op1") { token dispatch } bulkChanges(criteria: {pageNumber: 1, pageSize: 10}) { results { token } pagination { totalRecords } }
	  bulkChangeLines(token: "op1", criteria: {pageNumber: 1, pageSize: 10}) { results { ordinal targetToken posting code } } missing: bulkChange(token: "nope") { token } }`, nil)
	require.Empty(t, errs)
	var reads struct {
		Op    *struct{ Token, Dispatch string }          `json:"bulkChange"`
		Ops   struct{ Results []struct{ Token string } } `json:"bulkChanges"`
		Lines struct {
			Results []struct {
				Ordinal                    int
				TargetToken, Posting, Code *string
			}
		} `json:"bulkChangeLines"`
		Missing *struct{} `json:"missing"`
	}
	require.NoError(t, json.Unmarshal(data, &reads))
	require.Equal(t, "op1", reads.Op.Token)
	require.Len(t, reads.Ops.Results, 1)
	require.Len(t, reads.Lines.Results, 3)
	require.Equal(t, "d1", *reads.Lines.Results[0].TargetToken)
	require.Nil(t, reads.Lines.Results[1].TargetToken, "a refused input has no token to show")
	require.Equal(t, "TARGET_NOT_FOUND", *reads.Lines.Results[1].Code)
	require.Nil(t, reads.Missing)
}

func TestEnabledBulkRequiresExplicitBooleanAndReportsServerEvidence(t *testing.T) {
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	t.Cleanup(model.OpenFleetActivationForTest(func(*gorm.DB) error { return nil }))
	vars := fleetWireRequest("disable", "d1")
	req := vars["request"].(map[string]any)
	req["kind"] = "devices.setEnabled"
	delete(req, "configSet")
	for _, input := range []any{nil, map[string]any{}, map[string]any{"enabled": nil}, map[string]any{"enabled": "false"}} {
		req["devicesSetEnabled"] = input
		_, errs := execFleet(t, ctx, fleetWireCreate, vars)
		require.NotEmpty(t, errs, "%v", input)
	}
	req["devicesSetEnabled"] = map[string]any{"enabled": false}
	_, errs := execFleet(t, ctx, fleetWirePlan, vars)
	require.Empty(t, errs)
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Empty(t, errs)
	op, err := api.FleetOperationByToken(ctx, "disable")
	require.NoError(t, err)
	require.Equal(t, `{"enabled":false}`, op.Intent)
	req["devicesSetEnabled"] = map[string]any{"enabled": true}
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], model.FleetCodeConflict)
	// Complete report history for the target: without the kind's exemption the capability would read true.
	var dev model.Device
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "d1").First(&dev).Error)
	require.NoError(t, api.RDB.DB(ctx).Create(&model.DeviceConfigurationState{DeviceId: dev.ID,
		CaptureCompleteSince: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true}}).Error)
	data, errs := execFleet(t, ctx, `{ bulkChange(token:"disable") { evidenceCapability { reportLog note } } }`, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{"bulkChange":{"evidenceCapability":{"reportLog":false,
		"note":"The platform records the committed device enabled-state change as SERVER_APPLIED. This verdict requires no device report."}}}`, string(data))
}

func TestFacetBulkAcceptsItsOwnArmAndServesTerminalVerdict(t *testing.T) {
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.FacetKey{}))
	_, err := api.SetFacetKey(ctx, &model.FacetKeySetRequest{MemberType: "device", Key: "site", ValueType: "STRING"})
	require.NoError(t, err)
	restore := model.OpenFleetActivationForTest(func(*gorm.DB) error { return nil })
	t.Cleanup(restore)
	vars := fleetWireRequest("facet", "d1")
	request := vars["request"].(map[string]any)
	request["kind"] = model.FleetKindFacetsSet
	request["facetsSet"] = map[string]any{"key": "site", "value": " north ", "valueType": "STRING"}
	_, errs := execFleet(t, ctx, fleetWirePlan, vars)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0], model.FleetCodeInvalidRequest)
	delete(request, "configSet")
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Empty(t, errs)

	// Verify the served vocabulary and accounting independently of posting.
	var operation model.FleetOperation
	require.NoError(t, db.Where("token = ?", "facet").First(&operation).Error)
	require.NoError(t, db.Model(&model.FleetOperationLine{}).Where("operation_id = ?", operation.ID).
		Updates(map[string]any{"posting": "POSTED", "settlement": "SERVER_APPLIED"}).Error)
	data, errs := execFleet(t, ctx, `{
		bulkChange(token: "facet") { progress { posted confirmed serverApplied awaitingEvidence } evidenceCapability { reportLog note } }
		bulkChangeLines(token: "facet", criteria: {pageNumber: 1, pageSize: 10, settlement: "SERVER_APPLIED"}) {
			results { settlement postedRevision settleBy }
		}
	}`, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{
		"bulkChange": {"progress": {"posted":1,"confirmed":0,"serverApplied":1,"awaitingEvidence":0},
			"evidenceCapability": {"reportLog":false,"note":"The platform records the committed facet write as SERVER_APPLIED. This verdict requires no device report."}},
		"bulkChangeLines": {"results":[{"settlement":"SERVER_APPLIED","postedRevision":null,"settleBy":null}]}
	}`, string(data))
}

// TestBulkChangeAuthorizationMatrix also carries a recorded consequence: every operation's contract
// is HUMAN_DIRECT, and a fleet line's write is stamped MANUAL from it (model
// TestAFleetLineStampsTheOperationsContractNotTheDriver). That is true only because the agent,
// service-account and service rows below are refused.
func TestBulkChangeAuthorizationMatrix(t *testing.T) {
	withEngine(t)
	type tc struct {
		name   string
		claims *auth.Claims
		read   bool // may read
		write  bool // may plan and create
		code   string
	}
	for _, c := range []tc{
		{"writer holding fleet:operate", person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate), true, true, ""},
		{"reader", person(auth.DeviceRead), true, false, "FORBIDDEN"},
		{"writer without fleet:operate", person(auth.DeviceRead, auth.DeviceWrite), true, false, "FORBIDDEN"},
		{"fleet:operate without device:write", person(auth.DeviceRead, auth.FleetOperate), true, false, "FORBIDDEN"},
		{"nothing", person(), false, false, "FORBIDDEN"},
		{"agent origin (a client id)", func() *auth.Claims {
			c := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
			c.ClientId = "agent-1"
			return c
		}(), false, false, model.FleetCodeAgentNotPermitted},
		{"agent origin (a scope)", func() *auth.Claims {
			c := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
			c.Scope = "mcp"
			return c
		}(), false, false, model.FleetCodeAgentNotPermitted},
		{"service token", func() *auth.Claims {
			c := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
			c.TokenType = auth.TokenTypeService
			return c
		}(), false, false, model.FleetCodeAgentNotPermitted},
		// A tenant service account's token is an access token, refused through the client id
		// IssueServiceAccountAccess always gives it.
		{"service account", func() *auth.Claims {
			c := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
			c.Username = auth.ServiceAccountSubjectPrefix + "robot"
			c.ClientId = "robot"
			return c
		}(), false, false, model.FleetCodeAgentNotPermitted},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, _ := fleetWireCtx(t, c.claims)
			_, errs := execFleet(t, ctx, `{ bulkChanges(criteria: {pageNumber: 1, pageSize: 5}) { results { token } } }`, nil)
			if c.read {
				require.Empty(t, errs)
			} else {
				require.Len(t, errs, 1)
				require.True(t, strings.HasPrefix(errs[0], c.code+"|"), errs[0])
			}
			for name, q := range map[string]string{"plan": fleetWirePlan, "create": fleetWireCreate} {
				_, errs := execFleet(t, ctx, q, fleetWireRequest("m-"+strings.ReplaceAll(c.name, " ", "-")+name, "d1"))
				if c.write {
					require.Empty(t, errs, name)
				} else {
					require.Len(t, errs, 1, name)
					require.True(t, strings.HasPrefix(errs[0], c.code+"|"), name+": "+errs[0])
				}
			}
		})
	}
	t.Run("no claims", func(t *testing.T) {
		bare := importWireCtx(t) // an API and a tenant, and no claims
		_, errs := execFleet(t, bare, `{ bulkChanges(criteria: {pageNumber: 1, pageSize: 5}) { results { token } } }`, nil)
		require.NotEmpty(t, errs)
	})
}

func TestAScopedMemberIsRefusedEverywhere(t *testing.T) {
	withEngine(t)
	scoped := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
	scoped.ScopeAnchors = []string{"customer:acme"}
	ctx, _ := fleetWireCtx(t, scoped)
	for name, q := range map[string]string{
		"list":   `{ bulkChanges(criteria: {pageNumber: 1, pageSize: 5}) { results { token } } }`,
		"one":    `{ bulkChange(token: "x") { token } }`,
		"lines":  `{ bulkChangeLines(token: "x", criteria: {pageNumber: 1, pageSize: 5}) { results { ordinal } } }`,
		"plan":   fleetWirePlan,
		"create": fleetWireCreate,
	} {
		var vars map[string]any
		if name == "plan" || name == "create" {
			vars = fleetWireRequest("scoped", "d1")
		}
		_, errs := execFleet(t, ctx, q, vars)
		require.Len(t, errs, 1, name)
		require.True(t, strings.HasPrefix(errs[0], "FORBIDDEN|"), name+": "+errs[0])
	}
}

func TestCreateOverTheWireRefusesAKindTheBuildCannotExecute(t *testing.T) {
	// The kind is shut, as on a build that does not register it: create must say so with its code
	// and write nothing.
	t.Cleanup(model.OpenFleetKindsForTest(func(string) bool { return false }))
	ctx, api := fleetWireCtx(t, person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate))
	_, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("op1", "d1"))
	require.Len(t, errs, 1)
	require.True(t, strings.HasPrefix(errs[0], "KIND_NOT_EXECUTABLE|"), errs[0])
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&model.FleetOperation{}).Count(&n).Error)
	require.Zero(t, n)
	// Planning is still allowed: it is how an operator learns what a kind would do.
	_, errs = execFleet(t, ctx, fleetWirePlan, fleetWireRequest("op1", "d1"))
	require.Empty(t, errs)
}

func TestAScopedMemberIsRefusedEvenWhenNoAuthorityIsAsked(t *testing.T) {
	scoped := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
	scoped.ScopeAnchors = []string{"customer:acme"}
	ctx, _ := fleetWireCtx(t, scoped)
	_, err := fleetCaller(ctx)
	require.ErrorIs(t, err, auth.ErrScopeUnsupported)
	// Negative control: the same caller unscoped passes with no authority asked.
	ok, _ := fleetWireCtx(t, person())
	_, err = fleetCaller(ok)
	require.NoError(t, err)
}

const fleetWireControlFields = `token dispatch pauseReason executionEpoch grantee safety { effectivePostsPerSecond maxPostsPerSecond }`

func withGuard(t *testing.T) {
	t.Helper()
	t.Cleanup(model.OpenFleetActivationForTest(func(*gorm.DB) error { return nil }))
}

func TestControlTransitionsOverTheWire(t *testing.T) {
	withEngine(t)
	withGuard(t)
	ctx, _ := fleetWireCtx(t, person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate))
	data, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("c1", "d1", "d2"))
	require.Empty(t, errs)
	var created struct {
		Op struct{ ContractDigest string } `json:"createBulkChange"`
	}
	require.NoError(t, json.Unmarshal(data, &created))
	digest := created.Op.ContractDigest

	type op struct {
		Token, Dispatch string
		PauseReason     *string
		ExecutionEpoch  int
		Grantee         *string
		Safety          struct{ EffectivePostsPerSecond, MaxPostsPerSecond int }
	}
	call := func(q string, vars map[string]any, field string) (op, []string) {
		data, errs := execFleet(t, ctx, q, vars)
		var out map[string]op
		if len(errs) == 0 {
			require.NoError(t, json.Unmarshal(data, &out))
		}
		return out[field], errs
	}
	startQ := `mutation ($t: String!, $d: String!) { startBulkChange(token: $t, contractDigest: $d) { ` + fleetWireControlFields + ` } }`
	pauseQ := `mutation ($t: String!) { pauseBulkChange(token: $t) { ` + fleetWireControlFields + ` } }`
	resumeQ := `mutation ($t: String!, $d: String!, $s: BulkChangeSafetyInput) { resumeBulkChange(token: $t, contractDigest: $d, safety: $s) { ` + fleetWireControlFields + ` } }`
	abortQ := `mutation ($t: String!) { abortBulkChange(token: $t) { ` + fleetWireControlFields + ` } }`

	_, errs = call(startQ, map[string]any{"t": "c1", "d": "sha256:nope"}, "startBulkChange")
	require.Len(t, errs, 1)
	require.True(t, strings.HasPrefix(errs[0], "CONTRACT_DIGEST_MISMATCH|"), errs[0])

	started, errs := call(startQ, map[string]any{"t": "c1", "d": digest}, "startBulkChange")
	require.Empty(t, errs)
	require.Equal(t, "RUNNING", started.Dispatch)
	require.Equal(t, "alice@example.com", *started.Grantee)
	require.Equal(t, 1, started.ExecutionEpoch)

	paused, errs := call(pauseQ, map[string]any{"t": "c1"}, "pauseBulkChange")
	require.Empty(t, errs)
	require.Equal(t, "PAUSED", paused.Dispatch)
	require.Equal(t, "USER", *paused.PauseReason)

	prev, errs2 := execFleet(t, ctx, `query ($t: String!, $s: BulkChangeSafetyInput) { previewBulkChangeResume(token: $t, safety: $s) { withinContract contractDigest stepUpRequired thresholdStillExceeded } }`,
		map[string]any{"t": "c1", "s": map[string]any{"maxPostsPerSecond": 50}})
	require.Empty(t, errs2)
	require.Contains(t, string(prev), `"withinContract":false`)

	_, errs = call(resumeQ, map[string]any{"t": "c1", "d": digest, "s": map[string]any{"maxPostsPerSecond": 50}}, "resumeBulkChange")
	require.Len(t, errs, 1)
	require.True(t, strings.HasPrefix(errs[0], "CONTRACT_WIDENED|"), errs[0])

	resumed, errs := call(resumeQ, map[string]any{"t": "c1", "d": digest, "s": map[string]any{"maxPostsPerSecond": 4}}, "resumeBulkChange")
	require.Empty(t, errs)
	require.Equal(t, "RUNNING", resumed.Dispatch)
	require.Equal(t, 4, resumed.Safety.EffectivePostsPerSecond)
	require.Equal(t, 10, resumed.Safety.MaxPostsPerSecond)

	aborted, errs := call(abortQ, map[string]any{"t": "c1"}, "abortBulkChange")
	require.Empty(t, errs)
	require.Equal(t, "ABORTED", aborted.Dispatch)
	_, errs = call(abortQ, map[string]any{"t": "c1"}, "abortBulkChange")
	require.Len(t, errs, 1)
	require.True(t, strings.HasPrefix(errs[0], "ILLEGAL_TRANSITION|"), errs[0])
}

func TestBulkChangeActivationCodeOverTheWire(t *testing.T) {
	withEngine(t)
	ctx, _ := fleetWireCtx(t, person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate))
	data, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("inactive", "d1"))
	require.Empty(t, errs)
	var created struct {
		Op struct{ ContractDigest string } `json:"createBulkChange"`
	}
	require.NoError(t, json.Unmarshal(data, &created))
	t.Cleanup(model.OpenFleetActivationForTest(func(*gorm.DB) error { return model.ErrFleetOperationNotActivated }))
	_, errs = execFleet(t, ctx, `mutation ($digest: String!) { startBulkChange(token: "inactive", contractDigest: $digest) { dispatch } }`,
		map[string]any{"digest": created.Op.ContractDigest})
	require.Len(t, errs, 1)
	require.True(t, strings.HasPrefix(errs[0], "BULK_CHANGES_NOT_ACTIVATED|"), errs[0])
}

func TestStoppingNeedsOnlyDeviceWriteButStartingAndResumingNeedFleetOperate(t *testing.T) {
	withEngine(t)
	withGuard(t)
	owner, api := fleetWireCtx(t, person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate))
	data, errs := execFleet(t, owner, fleetWireCreate, fleetWireRequest("m1", "d1"))
	require.Empty(t, errs)
	var created struct {
		Op struct{ ContractDigest string } `json:"createBulkChange"`
	}
	require.NoError(t, json.Unmarshal(data, &created))
	digest := created.Op.ContractDigest

	asWriter := auth.WithClaims(owner, person(auth.DeviceRead, auth.DeviceWrite)) // lost fleet:operate
	asReader := auth.WithClaims(owner, person(auth.DeviceRead))
	asAgent := func() context.Context {
		c := person(auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
		c.ClientId = "agent-1"
		return auth.WithClaims(owner, c)
	}()
	start := `mutation ($t: String!, $d: String!) { startBulkChange(token: $t, contractDigest: $d) { dispatch } }`
	pause := `mutation ($t: String!) { pauseBulkChange(token: $t) { dispatch } }`
	abort := `mutation ($t: String!) { abortBulkChange(token: $t) { dispatch } }`
	resume := `mutation ($t: String!, $d: String!) { resumeBulkChange(token: $t, contractDigest: $d) { dispatch } }`
	preview := `query ($t: String!) { previewBulkChangeResume(token: $t) { withinContract } }`

	// Without fleet:operate: cannot start, resume or preview a resume.
	for name, q := range map[string]string{"start": start, "resume": resume, "preview": preview} {
		_, errs := execFleet(t, asWriter, q, map[string]any{"t": "m1", "d": digest})
		require.Len(t, errs, 1, name)
		require.True(t, strings.HasPrefix(errs[0], "FORBIDDEN|"), name+errs[0])
	}
	// Nobody who is not a writer may stop it, an agent included.
	for name, c := range map[string]context.Context{"reader": asReader, "agent": asAgent} {
		for op, q := range map[string]string{"pause": pause, "abort": abort} {
			_, errs := execFleet(t, c, q, map[string]any{"t": "m1"})
			require.Len(t, errs, 1, name+" "+op)
		}
	}
	// Negative control: the owner starts it, and a writer who lost fleet:operate can still stop it.
	_, errs = execFleet(t, owner, start, map[string]any{"t": "m1", "d": digest})
	require.Empty(t, errs)
	_, errs = execFleet(t, asWriter, pause, map[string]any{"t": "m1"})
	require.Empty(t, errs, "an administrator who lost fleet:operate can still stop an operation")
	_, errs = execFleet(t, asWriter, abort, map[string]any{"t": "m1"})
	require.Empty(t, errs)
	var n int64
	require.NoError(t, api.RDB.DB(owner).Model(&model.FleetOperationEvent{}).Where("kind IN ?", []string{"PAUSE", "ABORT"}).Count(&n).Error)
	require.Equal(t, int64(2), n)
}

func membershipWireRequest() map[string]any {
	return map[string]any{"request": map[string]any{
		"token": "join", "name": "Join north", "kind": "groups.membership", "deviceTokens": []any{"d1"},
		"groupsMembership": map[string]any{"groupToken": "north", "action": "ADD"},
	}}
}

// Registration is process-wide and irreversible. Run the opted-in case in a
// fresh copy of this test binary so the default registry stays under test.
func membershipPreviewProcess(t *testing.T) bool {
	t.Helper()
	if os.Getenv("DC_TEST_MEMBERSHIP_CHILD") == "1" {
		t.Setenv("DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED", "true")
		require.NoError(t, model.ConfigureFleetMembershipPreview(os.Getenv))
		require.True(t, ledger.Executable(model.FleetKindGroupsMembership))
		return true
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "DC_TEST_MEMBERSHIP_CHILD=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	return false
}

func TestMembershipPreviewOverTheWire(t *testing.T) {
	if !membershipPreviewProcess(t) {
		return
	}
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate, auth.DeviceRead))
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.EntityGroup{}, &model.EntityRelationship{},
		&model.EntityRelationshipType{}, &model.StaticMembershipGeneration{}))
	db := api.RDB.DB(ctx)
	group := &model.EntityGroup{MembershipMode: "static", MemberType: "device"}
	group.Token = "north"
	require.NoError(t, db.Create(group).Error)
	withGuard(t)

	agent := person(auth.DeviceWrite, auth.FleetOperate)
	agent.ClientId = "agent"
	service := person(auth.DeviceWrite, auth.FleetOperate)
	service.TokenType = auth.TokenTypeService
	scoped := person(auth.DeviceWrite, auth.FleetOperate)
	scoped.ScopeAnchors = []string{"customer:acme"}
	for _, query := range []string{fleetWirePlan, fleetWireCreate} {
		for _, tc := range []struct {
			claims *auth.Claims
			code   string
		}{
			{person(auth.DeviceWrite), "FORBIDDEN"}, {person(auth.FleetOperate), "FORBIDDEN"},
			{scoped, "FORBIDDEN"}, {agent, model.FleetCodeAgentNotPermitted}, {service, model.FleetCodeAgentNotPermitted},
		} {
			_, errs := execFleet(t, auth.WithClaims(ctx, tc.claims), query, membershipWireRequest())
			require.Len(t, errs, 1)
			require.True(t, strings.HasPrefix(errs[0], tc.code+"|"), errs)
		}
		vars := membershipWireRequest()
		req := vars["request"].(map[string]any)
		for _, intent := range []any{nil, map[string]any{"groupToken": "north"}, map[string]any{"action": "ADD"},
			map[string]any{"groupToken": " ", "action": "ADD"}, map[string]any{"groupToken": "north", "action": "SET"}} {
			req["groupsMembership"] = intent
			_, errs := execFleet(t, ctx, query, vars)
			require.NotEmpty(t, errs, "%v", intent)
		}
		req["groupsMembership"] = map[string]any{"groupToken": "north", "action": "REMOVE"}
		_, errs := execFleet(t, ctx, fleetWirePlan, vars)
		require.Empty(t, errs)
		req["devicesSetEnabled"] = map[string]any{"enabled": true}
		_, errs = execFleet(t, ctx, query, vars)
		require.Len(t, errs, 1)
		require.Contains(t, errs[0], model.FleetCodeInvalidRequest)
	}

	vars := membershipWireRequest()
	_, errs := execFleet(t, ctx, fleetWirePlan, vars)
	require.Empty(t, errs)
	_, errs = execFleet(t, ctx, fleetWireCreate, vars)
	require.Empty(t, errs)
	op, err := api.FleetOperationByToken(ctx, "join")
	require.NoError(t, err)
	require.Equal(t, `{"action":"ADD","groupToken":"north"}`, op.Intent)
	_, errs = execFleet(t, ctx, `mutation($digest: String!) {
		startBulkChange(token:"join", contractDigest:$digest) { dispatch }
	}`, map[string]any{"digest": op.ContractDigest})
	require.Empty(t, errs)
	op, err = api.FleetOperationByToken(ctx, "join")
	require.NoError(t, err)
	var line model.FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).First(&line).Error)
	result, err := api.PostFleetLine(ctx, op.ID, line.ID, model.FleetLease{
		Epoch: op.ExecutionEpoch, Grantee: "alice@example.com", Deadline: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)
	require.Equal(t, model.FleetPosted, result.Outcome)
	data, errs := execFleet(t, ctx, `{
		bulkChange(token:"join") { progress { posted serverApplied awaitingEvidence } evidenceCapability { reportLog note } }
		bulkChangeLines(token:"join", criteria:{pageNumber:1, pageSize:10}) { results { settlement postedRevision settleBy } }
	}`, nil)
	require.Empty(t, errs)
	require.JSONEq(t, `{
		"bulkChange":{"progress":{"posted":1,"serverApplied":1,"awaitingEvidence":0},
			"evidenceCapability":{"reportLog":false,"note":"The platform records the committed static group membership change as SERVER_APPLIED. This verdict requires no device report."}},
		"bulkChangeLines":{"results":[{"settlement":"SERVER_APPLIED","postedRevision":null,"settleBy":null}]}
	}`, string(data))
}

func TestUnsupportedBulkChangeKindsAreDormantOnServedPaths(t *testing.T) {
	require.Error(t, model.ConfigureFleetMembershipPreview(func(string) string { return "yes" }))
	require.NoError(t, model.ConfigureFleetMembershipPreview(func(string) string { return "" }))
	ctx, api := fleetWireCtx(t, person(auth.DeviceWrite, auth.FleetOperate))
	for _, kind := range []string{"groups.membership", "unknown.kind"} {
		vars := fleetWireRequest(kind, "d1")
		vars["request"].(map[string]any)["kind"] = kind
		if kind == model.FleetKindGroupsMembership {
			vars = membershipWireRequest()
			vars["request"].(map[string]any)["token"] = kind
		}
		for _, query := range []string{fleetWirePlan, fleetWireCreate} {
			_, errs := execFleet(t, ctx, query, vars)
			require.Len(t, errs, 1)
			require.True(t, strings.HasPrefix(errs[0], model.FleetCodeKindNotExecutable+"|"), errs)
		}
		op, err := api.FleetOperationByToken(ctx, kind)
		require.NoError(t, err)
		require.Nil(t, op)
	}
	_, errs := execFleet(t, ctx, fleetWireCreate, fleetWireRequest("legacy", "d1"))
	require.Empty(t, errs)
}

func TestMembershipEvidenceOnPreviewOffReplica(t *testing.T) {
	ctx, api := fleetWireCtx(t, person(auth.DeviceRead))
	op := &model.FleetOperation{Kind: model.FleetKindGroupsMembership, Token: "peer",
		Dispatch: "DISPATCHED", Evidence: "CLOSED", DriverProtocol: 2, TargetKind: "DEVICE_LIST"}
	require.NoError(t, api.RDB.DB(ctx).Create(op).Error)
	data, errs := execFleet(t, ctx, `{ bulkChange(token:"peer") { evidenceCapability { reportLog note } } }`, nil)
	require.Empty(t, errs)
	require.Contains(t, string(data), `"reportLog":false`)
	require.Contains(t, string(data), "SERVER_APPLIED")
}
