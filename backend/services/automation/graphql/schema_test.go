// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

const infoQuery = `{ automationInfo { activationServed compilerBuild limits {
	maxIntentsPerTenant maxDevicesPerIntent minIntervalSeconds maxIntervalSeconds maxLinesPerReconcile
	maxActuationsPerDevicePerDay maxManualDwellSeconds maxSpecBytes maxTokenLen maxIntentValueBytes
	maxObservedDevicesPerTenant evaluationDutyCyclePercent maxChunkBytes } } }`

// activeLifecycle confirms every tenant at once.
func activeLifecycle() *Lifecycle {
	return &Lifecycle{Strict: func(string) bool { return false }, Deleted: func(string) bool { return false }}
}

func reader(tenant string, authorities ...auth.Authority) context.Context {
	grants := make([]string, len(authorities))
	for i, a := range authorities {
		grants[i] = string(a)
	}
	ctx := core.WithTenant(context.Background(), tenant)
	return auth.WithClaims(ctx, &auth.Claims{Tenant: tenant, TokenType: auth.TokenTypeAccess, Authorities: grants})
}

type infoAnswer struct {
	AutomationInfo struct {
		ActivationServed bool             `json:"activationServed"`
		CompilerBuild    string           `json:"compilerBuild"`
		Limits           map[string]int64 `json:"limits"`
	} `json:"automationInfo"`
}

func run(t *testing.T, r *SchemaResolver, ctx context.Context) (*infoAnswer, []error) {
	t.Helper()
	resp := gqlcore.MustParseSchema(SchemaContent, r).Exec(ctx, infoQuery, "", nil)
	if len(resp.Errors) > 0 {
		errs := make([]error, len(resp.Errors))
		for i, e := range resp.Errors {
			errs[i] = e
		}
		return nil, errs
	}
	var out infoAnswer
	require.NoError(t, json.Unmarshal(resp.Data, &out))
	return &out, nil
}

func code(t *testing.T, errs []error) string {
	t.Helper()
	require.Len(t, errs, 1)
	var withExt interface{ Extensions() map[string]any }
	if errors.As(errs[0], &withExt) {
		if c, ok := withExt.Extensions()["code"].(string); ok {
			return c
		}
	}
	return errs[0].Error()
}

// A person holding intent:read in an active tenant gets the answer, and it is the platform's own:
// activation is not served, the build is core/intent's, and every limit is its constant.
func TestAutomationInfoServesTheIntentLayersOwnValues(t *testing.T) {
	got, errs := run(t, &SchemaResolver{Lifecycle: activeLifecycle()}, reader("acme", auth.IntentRead))
	require.Empty(t, errs)
	require.False(t, got.AutomationInfo.ActivationServed, "activation is not served in this release")
	require.Equal(t, intent.CompilerBuild, got.AutomationInfo.CompilerBuild)
	require.Equal(t, limitFields, got.AutomationInfo.Limits)
	require.Equal(t, int64(intent.MaxChunkBytes), got.AutomationInfo.Limits["maxChunkBytes"])
	require.Equal(t, int64(intent.EvaluationDutyCyclePercent), got.AutomationInfo.Limits["evaluationDutyCyclePercent"])
}

// Every caller but that one is refused, before the lifecycle is asked: the gate below counts its
// calls, so a refusal that reached it would show.
func TestAutomationInfoRefusesEveryOtherCaller(t *testing.T) {
	var asked atomic.Int64
	counting := &Lifecycle{Strict: func(string) bool { asked.Add(1); return false }}
	r := &SchemaResolver{Lifecycle: counting}

	scoped := auth.WithClaims(core.WithTenant(context.Background(), "acme"), &auth.Claims{Tenant: "acme",
		TokenType: auth.TokenTypeAccess, Authorities: []string{string(auth.AuthorityAll)}, ScopeAnchors: []string{"customer:acme"}})
	service := auth.WithClaims(core.WithTenant(context.Background(), "acme"), &auth.Claims{Tenant: "acme",
		TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AuthorityAll)}})

	for name, tc := range map[string]struct {
		ctx  context.Context
		want error
	}{
		"unauthenticated":     {core.WithTenant(context.Background(), "acme"), auth.ErrUnauthenticated},
		"scoped member":       {scoped, auth.ErrScopeUnsupported},
		"service token":       {service, auth.ErrForbidden},
		"without intent:read": {reader("acme", auth.DeviceRead, auth.IntentWrite), auth.ErrForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			_, errs := run(t, r, tc.ctx)
			require.Len(t, errs, 1)
			require.ErrorIs(t, errs[0], tc.want)
		})
	}
	require.Zero(t, asked.Load(), "a refused caller reached the lifecycle gate")

	// The control: the same resolver admits the caller it should, and asks the gate to do it.
	_, errs := run(t, r, reader("acme", auth.IntentRead))
	require.Empty(t, errs)
	require.NotZero(t, asked.Load())
}

// 🔴 The lifecycle gate is STRICT. With no user-management (a nil gate) every request is refused;
// a tenant the cache never confirms is refused once the bounded wait runs out; a tenant the cache
// knows is deleted is refused at once and says so; and a cold tenant whose answer lands inside the
// wait is admitted.
func TestTheLifecycleGateFailsClosed(t *testing.T) {
	ctx := reader("acme", auth.IntentRead)

	_, errs := run(t, &SchemaResolver{}, ctx)
	require.Equal(t, CodeDependencyUnavailable, code(t, errs), "no gate must refuse, not admit")

	never := &Lifecycle{Strict: func(string) bool { return true }, Wait: 60 * time.Millisecond, Poll: 5 * time.Millisecond}
	start := time.Now()
	_, errs = run(t, &SchemaResolver{Lifecycle: never}, ctx)
	require.Equal(t, CodeDependencyUnavailable, code(t, errs))
	require.GreaterOrEqual(t, time.Since(start), 60*time.Millisecond, "it refused before the wait ran out")
	require.Less(t, time.Since(start), 5*time.Second, "the wait is not bounded")

	deleted := &Lifecycle{Strict: func(string) bool { return true }, Deleted: func(string) bool { return true }, Wait: time.Minute}
	start = time.Now()
	_, errs = run(t, &SchemaResolver{Lifecycle: deleted}, ctx)
	require.Equal(t, CodeTenantDeleted, code(t, errs))
	require.Less(t, time.Since(start), 5*time.Second, "a known deletion waited for the timeout")

	var calls atomic.Int64
	warming := &Lifecycle{Strict: func(string) bool { return calls.Add(1) < 3 }, Wait: 5 * time.Second, Poll: 5 * time.Millisecond}
	_, errs = run(t, &SchemaResolver{Lifecycle: warming}, ctx)
	require.Empty(t, errs, "a cold tenant confirmed inside the wait must be admitted")

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, errs = run(t, &SchemaResolver{Lifecycle: &Lifecycle{Strict: func(string) bool { return true }, Wait: time.Minute}}, cancelled)
	require.Len(t, errs, 1, "a request that ended must not be admitted")
}
