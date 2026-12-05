// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The device-management half of the command-enqueue budget measurement
// (hack/enqueue-budget-measure.sh). It is a Benchmark only so that the tagged test run leaves
// it alone (hack/integration-tests.sh lists tagged benchmarks and does not run them); it
// measures nothing and tests nothing: it SERVES. It stands up the
// real schema behind the real data-plane HTTP handler (bearer verification included) over a
// real PostgreSQL built by the real migration chain, seeds three tenants, and answers
// controlAdmission until it is told to stop. The command-delivery half
// (command-delivery/verify/enqueue_budget_integration_test.go) runs in another process and
// reaches it over loopback, the way the two services reach each other in a cluster.
//
// It runs only when DC_IT_ENQUEUE_BUDGET_SERVE names a listen address:
//
//	DC_IT_ENQUEUE_BUDGET_SERVE=127.0.0.1:18080 DC_IT_PGPORT=$PORT go test -tags integration //	  -run '^$' -bench BenchmarkServeControlAdmissionForTheEnqueueBudget -benchtime=1x //	  -count=1 -timeout 0 -v ./graphql/
//
// Besides /graphql it serves what the other half needs and production gets from elsewhere:
//
//	/auth/service-token   the mint user-management serves, signing with this process's key
//	/fixture              the tenants and devices seeded, as JSON
//	/control?delayMs=N    plants a delay in front of every /graphql answer (the slow-peer control)
//	/stats                how many /graphql requests were answered
//	/stop                 ends the run
package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

// enqueueBudgetSecret is the shared service secret of this harness. Both halves are test
// code on one host; it guards nothing.
const enqueueBudgetSecret = "enqueue-budget-harness"

// enqueueBudgetFixture is what /fixture answers. Device tokens are pump-0000 .. pump-(N-1) in
// every tenant.
type enqueueBudgetFixture struct {
	// Never has never held a claim (no claim head row at all).
	Never string `json:"never"`
	// OneGroupHold holds one live hold on the published group version every device is in,
	// naming the point key PointKey.
	OneGroupHold string `json:"oneGroupHold"`
	// HundredHolds holds a hundred live device holds, on pump-0000 .. pump-0099.
	HundredHolds string `json:"hundredHolds"`
	Devices      int    `json:"devices"`
	PointKey     string `json:"pointKey"`
	Secret       string `json:"secret"`
}

func enqueueBudgetEnv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func newEnqueueBudgetApi(t testing.TB) *model.Api {
	t.Helper()
	port, err := strconv.Atoi(enqueueBudgetEnv("DC_IT_PGPORT", "5432"))
	require.NoError(t, err)
	host, user, password := enqueueBudgetEnv("DC_IT_PGHOST", "localhost"), enqueueBudgetEnv("DC_IT_PGUSER", "postgres"),
		enqueueBudgetEnv("DC_IT_PGPASSWORD", "postgres")
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), host, port, user, password, "dcenqbudgetdm", ""))
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: "dcenqbudgetdm", FunctionalArea: "device-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type:          "postgres95",
			Configuration: map[string]interface{}{"hostname": host, "port": port, "username": user, "password": password},
		},
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{},
	}
	require.NoError(t, mgr.ExecuteInitialize(context.Background()))
	t.Cleanup(func() {
		if db, err := mgr.Database.DB(); err == nil {
			_ = db.Close()
		}
	})
	api := model.NewApi(mgr)
	t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
	return api
}

// seedEnqueueBudgetTenant creates the device type and n devices. With grouped, every device
// carries region=north and the dynamic group north is published at version 1 over them.
func seedEnqueueBudgetTenant(t testing.TB, api *model.Api, tenant string, n int, grouped bool) context.Context {
	t.Helper()
	claims := &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: "operator", Authorities: []string{"*"}}
	ctx := context.WithValue(auth.WithClaims(core.WithTenant(context.Background(), tenant), claims), gqlcore.ContextApiKey, api)
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "pump"})
	require.NoError(t, err)
	north := "north"
	for i := 0; i < n; i++ {
		token := fmt.Sprintf("pump-%04d", i)
		_, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: token, DeviceTypeToken: "pump"})
		require.NoError(t, err)
		if grouped {
			_, err = api.SetEntityAttribute(ctx, &model.EntityAttributeSetRequest{
				EntityType: "device", Entity: token, Scope: string(model.AttributeScopeShared),
				AttrKey: "region", ValueType: string(model.AttributeValueString), Value: &north})
			require.NoError(t, err)
		}
	}
	if grouped {
		dynamic, selector := "dynamic", `attr["region"] == "north"`
		_, err = api.CreateEntityGroup(ctx, &model.EntityGroupCreateRequest{Token: "north",
			MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
		require.NoError(t, err)
		_, err = api.PublishEntityGroup(ctx, "north", nil, nil, "harness")
		require.NoError(t, err)
	}
	return ctx
}

func enqueueBudgetHold(scope map[string]any, points []any) map[string]any {
	return map[string]any{"r": map[string]any{"scope": scope, "points": points, "reason": "enqueue budget measurement",
		"expiresAt": time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)}}
}

// enqueueBudgetExec runs one document against the real schema and requires it to be served.
func enqueueBudgetExec(t testing.TB, ctx context.Context, query string, vars map[string]any) map[string]any {
	t.Helper()
	resp := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, query, "", vars)
	require.Empty(t, resp.Errors)
	var data map[string]any
	require.NoError(t, json.Unmarshal(resp.Data, &data))
	return data
}

// requireAdmissionOutcome asks, as command-delivery's service token would, about a person's
// command on one device and requires the outcome. It is the harness checking its own state:
// a fixture whose hold covers nothing would measure the never-held path three times.
func requireAdmissionOutcome(t testing.TB, api *model.Api, tenant, device, key, kind, outcome string) {
	t.Helper()
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: tenant, Authorities: []string{string(auth.DeviceRead)}}
	claims.Subject = "command-delivery"
	ctx := context.WithValue(auth.WithClaims(core.WithTenant(context.Background(), tenant), claims), gqlcore.ContextApiKey, api)
	data := enqueueBudgetExec(t, ctx, admissionDoc, map[string]any{"i": map[string]any{
		"deviceTokens": []any{device}, "pointKey": key, "effect": map[string]any{"originClass": "MANUAL", "kind": kind}}})
	entries := data["controlAdmission"].(map[string]any)["entries"].([]any)
	require.Len(t, entries, 1)
	entry := entries[0].(map[string]any)
	require.Equal(t, "EVALUATED", entry["state"], "%s/%s", tenant, device)
	require.Equal(t, outcome, entry["outcome"], "%s/%s %s", tenant, device, kind)
}

func BenchmarkServeControlAdmissionForTheEnqueueBudget(t *testing.B) {
	addr := os.Getenv("DC_IT_ENQUEUE_BUDGET_SERVE")
	if addr == "" {
		t.Skip("DC_IT_ENQUEUE_BUDGET_SERVE is not set: this serves device-management for hack/enqueue-budget-measure.sh and tests nothing by itself")
	}
	devices, err := strconv.Atoi(enqueueBudgetEnv("DC_IT_ENQUEUE_BUDGET_DEVICES", "1000"))
	require.NoError(t, err)
	require.GreaterOrEqual(t, devices, 100)
	lifetime, err := time.ParseDuration(enqueueBudgetEnv("DC_IT_ENQUEUE_BUDGET_LIFETIME", "45m"))
	require.NoError(t, err)

	api := newEnqueueBudgetApi(t)
	nonce := strconv.FormatInt(time.Now().UnixNano(), 36)
	fixture := enqueueBudgetFixture{Never: "g8never" + nonce, OneGroupHold: "g8one" + nonce, HundredHolds: "g8hundred" + nonce,
		Devices: devices, PointKey: "setpoint", Secret: enqueueBudgetSecret}

	seedEnqueueBudgetTenant(t, api, fixture.Never, devices, false)
	one := seedEnqueueBudgetTenant(t, api, fixture.OneGroupHold, devices, true)
	enqueueBudgetExec(t, one, placeHoldDoc, enqueueBudgetHold(map[string]any{"kind": "GROUP_VERSION", "token": "north", "version": 1},
		[]any{map[string]any{"kind": "KEY", "key": fixture.PointKey}}))
	hundred := seedEnqueueBudgetTenant(t, api, fixture.HundredHolds, devices, false)
	for i := 0; i < 100; i++ {
		enqueueBudgetExec(t, hundred, placeHoldDoc, enqueueBudgetHold(map[string]any{"kind": "DEVICE", "token": fmt.Sprintf("pump-%04d", i)},
			[]any{map[string]any{"kind": "ALL"}}))
	}
	last := fmt.Sprintf("pump-%04d", devices-1)
	requireAdmissionOutcome(t, api, fixture.Never, last, fixture.PointKey, "BULK", "ADMITTED")
	requireAdmissionOutcome(t, api, fixture.OneGroupHold, last, fixture.PointKey, "BULK", "WOULD_REFUSE")
	requireAdmissionOutcome(t, api, fixture.OneGroupHold, last, fixture.PointKey, "DIRECT", "MANUAL_OVER_HOLD")
	requireAdmissionOutcome(t, api, fixture.HundredHolds, "pump-0099", fixture.PointKey, "BULK", "WOULD_REFUSE")
	requireAdmissionOutcome(t, api, fixture.HundredHolds, last, fixture.PointKey, "BULK", "ADMITTED")

	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "enqueue-budget", 0, 0)
	gate := core.NewReadinessGate()
	validator := auth.NewValidator(&key.PublicKey)
	require.True(t, gate.MarkReady(validator))
	handler := gqlcore.NewHttpHandler(gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}),
		map[gqlcore.ContextKey]interface{}{gqlcore.ContextApiKey: api}, gate)

	var delay, answered, policyAnswered atomic.Int64
	stop := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.Contains(body, []byte("tenantControlAdmissionPolicy")) {
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			claims, err := validator.Parse(token)
			tenant := r.Header.Get(auth.ServiceTenantHeader)
			if err != nil || tenant == "" || auth.AuthorizeService(auth.WithClaims(r.Context(), claims), auth.TenantRead) != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			policyAnswered.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"tenantControlAdmissionPolicy": map[string]any{
					"tenant": tenant, "requestedMode": "INHERIT", "effectiveMode": "SHADOW", "activationRevision": "1",
				},
			}})
			return
		}
		if d := delay.Load(); d > 0 {
			select {
			case <-time.After(time.Duration(d)):
			case <-r.Context().Done():
				return
			}
		}
		handler.ServeHTTP(w, r)
		// A request its caller gave up on was not answered.
		if r.Context().Err() == nil {
			answered.Add(1)
		}
	})
	mux.HandleFunc(auth.ServiceTokenPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(auth.ServiceSecretHeader) != enqueueBudgetSecret {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var request auth.ServiceTokenRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		issued, err := issuer.IssueService(request.Subject, request.Authorities, strconv.FormatInt(time.Now().UnixNano(), 36))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: issued.Token, ExpiresAt: issued.ExpiresAt.Unix()})
	})
	mux.HandleFunc("/fixture", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(fixture) })
	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]int64{"answered": answered.Load(), "policyAnswered": policyAnswered.Load()})
	})
	mux.HandleFunc("/control", func(w http.ResponseWriter, r *http.Request) {
		ms, err := strconv.ParseFloat(r.URL.Query().Get("delayMs"), 64)
		if err != nil || ms < 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		delay.Store(int64(ms * float64(time.Millisecond)))
	})
	var stopped atomic.Bool
	mux.HandleFunc("/stop", func(http.ResponseWriter, *http.Request) {
		if stopped.CompareAndSwap(false, true) {
			close(stop)
		}
	})

	listener, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	t.Logf("serving device-management for the enqueue budget on %s", listener.Addr())
	select {
	case <-stop:
	case <-time.After(lifetime):
		t.Logf("lifetime %s over without /stop", lifetime)
	}
	_ = server.Close()
	t.Logf("answered %d controlAdmission requests", answered.Load())
}
