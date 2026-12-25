// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/graphql"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/golang-jwt/jwt/v5"
	gogql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	seamTenant = "acme"
	seamPerson = "jane@acme.test"
)

func seamTenantCtx() context.Context {
	ctx := core.WithTenant(context.Background(), seamTenant)
	return auth.WithClaims(ctx, &auth.Claims{Tenant: seamTenant, Username: seamPerson, TokenType: auth.TokenTypeAccess})
}

// deviceManagementClient is what wirePeers builds for device-management, with the same query
// option, except that it mints through the shared-secret fake: an area-bound credential cannot be
// mounted in a test.
func deviceManagementClient(t *testing.T, dm *seamtest.DeviceManagement) *svcclient.Seam {
	t.Helper()
	return deviceManagementClientAt(t, dm.URL)
}

func deviceManagementClientAt(t *testing.T, url string) *svcclient.Seam {
	t.Helper()
	mint := seamtest.MintServer(t)
	host, portStr, err := net.SplitHostPort(mint.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)
	c := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		seamtest.Secret, "automation-wiring-test", []string{string(auth.DeviceRead)}, deviceManagementQuery)
	return &svcclient.Seam{Client: c, URL: url}
}

func sqliteManager(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	return &rdb.RdbManager{Database: db}
}

func seamSpec(group, value string) string {
	return fmt.Sprintf(`{"target":{"groupToken":%q,"groupVersion":3},"point":{"configKey":"dim"},`+
		`"value":{"valueType":"LONG","value":%q},"class":"SCHEDULE","ceiling":{"maxDevices":2000},`+
		`"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`,
		group, value)
}

func versionCount(t *testing.T, m *rdb.RdbManager) int64 {
	t.Helper()
	var n int64
	require.NoError(t, m.Database.WithContext(seamTenantCtx()).Model(&model.IntentVersion{}).Count(&n).Error)
	return n
}

// 🔴 THE INTENT STORE THIS AREA SERVES ASKS DEVICE-MANAGEMENT. intentStore is what
// afterMicroserviceInitialized hands the resolver; given the client wirePeers builds, a publish
// through it reaches the seam over HTTP, with the registered documents, and writes a version. An
// overlap device-management reports is refused, and an older device-management (a rolling upgrade
// from v1.10) is refused DEPENDENCY_UNAVAILABLE with nothing written. The control is the same
// store with no client, which refuses every publish, loudly and without a panic.
func TestTheServedIntentStoreAsksDeviceManagement(t *testing.T) {
	var intersects atomic.Bool
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		if r.Field() == "configurationKeyStateDigest" {
			return seamtest.Accepted(3, 5)
		}
		return seamtest.Intersects(intersects.Load())
	})
	m := sqliteManager(t)
	api := intentStore(m, &wiring{device: deviceManagementClient(t, dm)})
	ctx := seamTenantCtx()

	first, err := api.Create(ctx, model.CreateRequest{Token: "first", Name: "first", Spec: seamSpec("quay-lamps", "40")}, seamPerson)
	require.NoError(t, err)
	_, err = api.Publish(ctx, first.Token, first.DraftDigest.String, seamPerson)
	require.NoError(t, err)
	require.Equal(t, int64(1), versionCount(t, m))
	reqs := dm.Requests()
	require.Len(t, reqs, 1, "one digest; no candidate yet")
	require.Equal(t, seamclient.Documents()[0].Text, reqs[0].Query)
	require.Equal(t, seamTenant, reqs[0].Tenant)

	// A second intent on the same key and class: device-management decides the overlap.
	second, err := api.Create(ctx, model.CreateRequest{Token: "second", Name: "second", Spec: seamSpec("pier-lamps", "41")}, seamPerson)
	require.NoError(t, err)
	intersects.Store(true)
	_, err = api.Publish(ctx, second.Token, second.DraftDigest.String, seamPerson)
	require.Equal(t, model.CodeOverlappingIntent, model.CodeOf(err), "%v", err)
	require.Equal(t, int64(1), versionCount(t, m))

	// A pod of the previous release answers the intersection.
	dm.Respond(func(r seamtest.Request) seamtest.Reply {
		if r.Field() == "configurationKeyStateDigest" {
			return seamtest.Accepted(3, 5)
		}
		return seamtest.OldPod("groupTargetsIntersect")
	})
	_, err = api.Publish(ctx, second.Token, second.DraftDigest.String, seamPerson)
	require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
	require.Equal(t, int64(1), versionCount(t, m), "nothing written on no answer")

	t.Run("control: with no device-management client every publish is refused", func(t *testing.T) {
		bare := intentStore(m, &wiring{})
		before := len(dm.Requests())
		_, err := bare.Publish(ctx, second.Token, second.DraftDigest.String, seamPerson)
		require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
		require.Len(t, dm.Requests(), before)
	})
}

// A client that could not be built is NO seam, an untyped nil, so PhaseA refuses instead of
// calling through a nil pointer.
func TestNoDeviceManagementClientIsNoSeam(t *testing.T) {
	require.True(t, seamOf(nil) == nil)
	require.True(t, seamOf(&svcclient.Seam{}) == nil)
	require.True(t, intentStore(nil, &wiring{}).Seam == nil)
	require.NotNil(t, seamOf(&svcclient.Seam{Client: &svcclient.Client{}, URL: "http://dm"}))
}

// The served resolver's store is intentStore over the device-management client wirePeers built,
// and intentStore is the only place this binary builds the Api. Read from the source, since the
// serving path needs a mounted area credential.
func TestMainServesTheIntentStoreOverTheWiredSeam(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)
	var newApi []string
	served := false
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := fun.X.(*ast.Ident); ok && x.Name == "model" && fun.Sel.Name == "NewApi" {
					newApi = append(newApi, fn.Name.Name)
					require.Len(t, call.Args, 2)
					arg, ok := call.Args[1].(*ast.CallExpr)
					require.True(t, ok, "NewApi's seam is seamOf(...)")
					require.Equal(t, "seamOf", arg.Fun.(*ast.Ident).Name)
					sel, ok := arg.Args[0].(*ast.SelectorExpr)
					require.True(t, ok)
					require.Equal(t, "w", sel.X.(*ast.Ident).Name)
					require.Equal(t, "device", sel.Sel.Name)
				}
			case *ast.Ident:
				if fun.Name == "intentStore" && fn.Name.Name == "afterMicroserviceInitialized" {
					require.Len(t, call.Args, 2)
					arg, ok := call.Args[1].(*ast.Ident)
					require.True(t, ok)
					require.Equal(t, "w", arg.Name)
					served = true
				}
			}
			return true
		})
	}
	require.Equal(t, []string{"intentStore"}, newApi)
	require.True(t, served, "afterMicroserviceInitialized serves intentStore(m.Rdb, w)")
}

func TestServedPromotionUsesWiredStanding(t *testing.T) {
	const (
		subject  = "automation-wiring-test"
		reviewer = "reviewer@acme.test"
		sid      = "11111111-1111-4111-8111-111111111111"
	)
	dir := filepath.Join("..", "user-management", "graphql")
	sdl, served, err := schemaplane.SDLAt(dir, schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served)
	reviewField := regexp.MustCompile("(?m)^    \"\"\"[^\\r\\n]*\"\"\"\\r?\\n    intentReviewStanding\\([^)]*\\): \\[PrincipalSessionStanding!\\]!\\r?\\n")
	require.NotEmpty(t, reviewField.FindString(sdl))
	// Removing the new query reproduces the previous generation's response.
	// Its remaining principal-standing types and operations are unchanged.
	oldSDL := reviewField.ReplaceAllString(sdl, "")
	currentSchema, err := gogql.ParseSchema(sdl, nil)
	require.NoError(t, err)
	oldSchema, err := gogql.ParseSchema(oldSDL, nil)
	require.NoError(t, err)
	var old atomic.Bool
	var standingCalls atomic.Int32
	um := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == auth.ServiceTokenPath {
			var mint auth.ServiceTokenRequest
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&mint)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			assert.Equal(t, seamtest.Secret, r.Header.Get(auth.ServiceSecretHeader))
			assert.Equal(t, subject, mint.Subject)
			assert.Equal(t, []string{string(auth.TenantRead)}, mint.Authorities)
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "minted-standing-token", ExpiresAt: 1 << 40})
			return
		}
		standingCalls.Add(1)
		assert.Equal(t, "Bearer minted-standing-token", r.Header.Get("Authorization"))
		assert.Equal(t, seamTenant, r.Header.Get(auth.ServiceTenantHeader))
		var req struct {
			Query     string
			Variables map[string]json.RawMessage
		}
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		assert.JSONEq(t, fmt.Sprintf(`[{"principal":%q,"sid":%q}]`, reviewer, sid), string(req.Variables["sessions"]))
		peer := currentSchema
		if old.Load() {
			peer = oldSchema
		}
		var validation []string
		for _, e := range peer.Validate(req.Query) {
			if e.Rule != "VariablesOfCorrectType" {
				validation = append(validation, e.Rule)
			}
		}
		if old.Load() {
			assert.Contains(t, validation, "FieldsOnCorrectTypeRule")
			_, _ = fmt.Fprint(w, `{"errors":[{"message":"unknown field intentReviewStanding"}]}`)
			return
		}
		assert.Empty(t, validation)
		_, _ = fmt.Fprintf(w, `{"data":{"intentReviewStanding":[{"principal":%q,"sid":%q,"qualifies":true}]}}`, reviewer, sid)
	}))
	defer um.Close()
	host, portText, err := net.SplitHostPort(um.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	infra := config.InfrastructureConfiguration{
		UserManagement: config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		ServiceAuth:    config.ServiceAuthConfiguration{Secret: seamtest.Secret},
	}
	// Production uses the area credential, which a unit test cannot mount.
	// Keep wirePeers, the production peer transport and the mint exchange.
	peers := svcclient.NewPeers(infra, subject)
	dm := seamtest.NewDeviceManagement(t, func(seamtest.Request) seamtest.Reply { return seamtest.Accepted(3, 1) })
	ms, _ := probedService(t)
	w := wirePeers(ms, peers, config.ServiceEndpoint{}, nil, nil)
	w.device = deviceManagementClient(t, dm)
	w.lifecycle = &graphql.Lifecycle{Strict: func(string) bool { return false }}
	m := sqliteManager(t)
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(m.Database))
	require.NoError(t, schema.NewIntentStatusEpochSchema().Migrate(m.Database))
	require.NoError(t, schema.NewShadowStorageSchema().Migrate(m.Database))
	api := intentStore(m, w)
	api.PromotionInstallation = func() (string, error) { return "test-installation", nil }
	resolver := newResolver(w, nil, api)
	resolver.BoundaryHeld = func() bool { return true }
	servedSchema := gqlcore.MustParseSchema(graphql.SchemaContent, resolver)

	ctx := seamTenantCtx()
	in, err := api.Create(ctx, model.CreateRequest{Token: "approve", Name: "approve", Spec: seamSpec("quay-lamps", "40")}, seamPerson)
	require.NoError(t, err)
	in, err = api.Publish(ctx, in.Token, in.DraftDigest.String, seamPerson)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	api.Now = func() time.Time { return now.Add(time.Second) }
	db := m.Database.WithContext(ctx)
	since := now.Add(-25 * time.Hour)
	require.NoError(t, db.Exec("UPDATE intents SET created_at = ?, shadow_since = ? WHERE id = ?", since, since, in.ID).Error)
	spec, err := intent.Parse([]byte(in.DraftSpec.String))
	require.NoError(t, err)
	bucket, err := intent.InstantBucket(spec, now)
	require.NoError(t, err)
	obs := fmt.Sprintf("sha256:%064x", 42)
	inputs, err := intent.InputsDigest(in.DraftDigest.String, obs, bucket, intent.CompilerBuild)
	require.NoError(t, err)
	plan := model.IntentPlan{
		TenantId: seamTenant, IntentId: int64(in.ID), Version: 1, Epoch: in.Epoch, ClaimGen: 1,
		Mode: string(intent.LifecycleShadow), EvaluatedAt: now, InputsDigest: inputs,
		ObservationDigest: obs, CompilerBuild: intent.CompilerBuild, TargetCount: 1, Counts: "{}",
	}
	require.NoError(t, db.Create(&plan).Error)
	members, err := intent.EncodeMemberSet([]int64{1})
	require.NoError(t, err)
	runtime := model.IntentRuntime{
		TenantId: seamTenant, IntentId: int64(in.ID), Health: string(intent.HealthOK),
		StatusEpoch: sql.NullInt64{Int64: in.Epoch, Valid: true}, LastPlanId: sql.NullInt64{Int64: int64(plan.ID), Valid: true},
		LastInputsDigest: inputs, LastMemberIds: members, ObservedAt: sql.NullTime{Time: now, Valid: true},
		OwnerQualifies: sql.NullBool{Bool: true, Valid: true},
	}
	require.NoError(t, db.Create(&runtime).Error)
	_, err = api.SetIntentActuationPolicy(ctx, true, seamPerson)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, in.Token, 1)
	require.NoError(t, err)
	request, err := api.RequestIntentActivation(ctx, in.Token, 1, preview.Digest, seamPerson, false)
	require.NoError(t, err)
	caller := auth.WithClaims(ctx, &auth.Claims{
		Tenant: seamTenant, Username: reviewer, TokenType: auth.TokenTypeAccess, SessionID: auth.SessionID(sid),
		Authorities: []string{string(auth.IntentRead), string(auth.DeviceRead), string(auth.DeviceWrite), string(auth.FleetOperate)},
		Amr:         []string{auth.AmrOTP}, MfaTime: jwt.NewNumericDate(now),
	})
	vote := func() *gogql.Response {
		return servedSchema.Exec(caller, `mutation($d:String!) {
			approveIntentActivation(token:"approve", version:1, approvalDigest:$d, round:1) { state standingCheckedAt }
		}`, "", map[string]any{"d": request.Digest})
	}
	old.Store(true)
	refused := vote()
	require.Len(t, refused.Errors, 1)
	require.Equal(t, model.CodeInvalidStanding, refused.Errors[0].Extensions["code"])
	read, err := api.IntentApproval(ctx, in.Token, 1, request.Digest)
	require.NoError(t, err)
	require.Empty(t, read.Reviewers)
	require.EqualValues(t, 1, standingCalls.Load(), "the refusal comes from the old peer")

	old.Store(false)
	accepted := vote()
	require.Empty(t, accepted.Errors)
	require.JSONEq(t, fmt.Sprintf(`{"approveIntentActivation":{"state":"APPROVED","standingCheckedAt":%q}}`, now.Add(time.Second).Format(time.RFC3339Nano)), string(accepted.Data))
	read, err = api.IntentApproval(ctx, in.Token, 1, request.Digest)
	require.NoError(t, err)
	require.Equal(t, []string{reviewer}, read.Reviewers)
	require.EqualValues(t, 2, standingCalls.Load())
}
