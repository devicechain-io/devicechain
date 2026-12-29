// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package graphql is the automation data plane (Preview): automationInfo (the intent layer's
// limits, its compiler build, and that it may not act) and the intent resource.
package graphql

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
)

//go:embed schema.graphql
var SchemaContent string

// Stable refusal codes (extensions.code on the GraphQL plane).
const (
	// CodeDependencyUnavailable: the tenant's standing could not be confirmed in time, because
	// user-management is not configured, did not answer, or the area holds no token to ask it.
	CodeDependencyUnavailable = "DEPENDENCY_UNAVAILABLE"
	// CodeTenantDeleted: user-management answered that the tenant has been deleted.
	CodeTenantDeleted = "TENANT_DELETED"
	// CodeBoundaryNotHeld: this pod cannot show that the broker refuses an anonymous client, so a
	// mutation that could lead an intent to act is refused (see SchemaResolver.BoundaryHeld).
	CodeBoundaryNotHeld = "BOUNDARY_NOT_HELD"
)

// RefusalError is a refusal with a machine-readable code.
type RefusalError struct {
	Code string
	Msg  string
}

func (e *RefusalError) Error() string              { return e.Msg }
func (e *RefusalError) Extensions() map[string]any { return map[string]any{"code": e.Code} }

// ActivationServed is whether this release can let an intent act. It says nothing about an instance or
// a tenant: device-management holds both of those switches, both off by default, and each intent's
// permission. Nothing in this area turns acting on.
const ActivationServed = true

// Default bounds of the lifecycle wait (see Lifecycle).
const (
	DefaultLifecycleWait = 2 * time.Second
	DefaultLifecyclePoll = 50 * time.Millisecond
)

// Lifecycle is the STRICT tenant lifecycle gate every read on this plane passes.
//
// 🔴 IT FAILS CLOSED. Strict is the fail-closed reading of the shared lifecycle cache: it reports a
// tenant gone unless a fresh, successful answer from user-management says it is active. A cold
// cache starts a refresh, so a request waits up to Wait for the answer, then refuses. A nil
// Lifecycle, or one with no Strict, is user-management not configured, and refuses every request:
// this area serves nothing for a tenant whose standing it cannot confirm.
//
// Deleted is the fail-open reading of the same cache, used only to NAME a refusal: a tenant the
// cache knows to be deleted is refused TENANT_DELETED rather than DEPENDENCY_UNAVAILABLE. It never
// admits anything.
type Lifecycle struct {
	Strict  func(tenant string) bool
	Deleted func(tenant string) bool
	Wait    time.Duration
	Poll    time.Duration
}

// admit returns nil only once Strict confirms the tenant is active.
func (l *Lifecycle) admit(ctx context.Context, tenant string) error {
	if l == nil || l.Strict == nil {
		return &RefusalError{Code: CodeDependencyUnavailable,
			Msg: "this tenant's standing cannot be confirmed: user-management is not configured for the automation area"}
	}
	wait, poll := l.Wait, l.Poll
	if wait <= 0 {
		wait = DefaultLifecycleWait
	}
	if poll <= 0 || poll > wait {
		poll = DefaultLifecyclePoll
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		if !l.Strict(tenant) {
			return nil
		}
		if l.Deleted != nil && l.Deleted(tenant) {
			return &RefusalError{Code: CodeTenantDeleted, Msg: "this tenant has been deleted"}
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			return &RefusalError{Code: CodeDependencyUnavailable,
				Msg: "this tenant's standing could not be confirmed with user-management in time; try again"}
		case <-ctx.Done():
			return &RefusalError{Code: CodeDependencyUnavailable,
				Msg: "this tenant's standing could not be confirmed with user-management before the request ended"}
		}
	}
}

// SchemaResolver is the root resolver of the automation data plane.
type SchemaResolver struct {
	Lifecycle *Lifecycle
	// IntentStore is the intent resource. Nil refuses every intent operation DEPENDENCY_UNAVAILABLE.
	IntentStore *model.Api
	// FeedCursors reloads the area's projected keyring so staged rotations reach running pods.
	FeedCursors func() (*model.FeedCursors, error)
	// BoundaryHeld reports whether the broker is known to refuse an anonymous client right now
	// (the area's broker watcher). While it is false, every mutation that could lead an intent to
	// act is refused BOUNDARY_NOT_HELD; the reads and the two mutations that only stop an intent
	// (suspend, retire) are not.
	//
	// 🔴 NIL IS NOT HELD. A plane built without a watcher cannot show the precondition, so it refuses
	// rather than assuming it: there is no always-held default.
	BoundaryHeld func() bool
}

// boundaryHeld is BoundaryHeld, with nil read as not held.
func (r *SchemaResolver) boundaryHeld() bool {
	return r.BoundaryHeld != nil && r.BoundaryHeld()
}

// intentCaller is the guard every operation on this plane passes, in this order, before it reads
// anything:
//  1. an unauthenticated request is refused;
//  2. the shared authorizer requires tenant-wide membership and the required authority;
//  3. a service token is refused: this plane is read by a person or an agent under their own token;
//  4. every additional required authority is checked;
//  5. the tenant's lifecycle must be confirmed active (Lifecycle, fail-closed).
//
// It returns the tenant.
func (r *SchemaResolver) intentCaller(ctx context.Context, required auth.Authority, additional ...auth.Authority) (string, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok || claims == nil {
		return "", auth.ErrUnauthenticated
	}
	if err := auth.Authorize(ctx, required); err != nil {
		return "", err
	}
	if claims.TokenType == auth.TokenTypeService {
		return "", auth.ErrForbidden
	}
	for _, authority := range additional {
		if err := auth.Authorize(ctx, authority); err != nil {
			return "", err
		}
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return "", auth.ErrUnauthenticated
	}
	if err := r.Lifecycle.admit(ctx, tenant); err != nil {
		return "", err
	}
	return tenant, nil
}

// AutomationInfo is what this area serves in this release.
func (r *SchemaResolver) AutomationInfo(ctx context.Context) (*AutomationInfoResolver, error) {
	if _, err := r.intentCaller(ctx, auth.IntentRead); err != nil {
		return nil, err
	}
	limits, err := newLimitsResolver(limitFields)
	if err != nil {
		return nil, err
	}
	return &AutomationInfoResolver{activationServed: ActivationServed, compilerBuild: intent.CompilerBuild, limits: limits}, nil
}

// AutomationInfoResolver resolves AutomationInfo.
type AutomationInfoResolver struct {
	activationServed bool
	compilerBuild    string
	limits           *LimitsResolver
}

func (r *AutomationInfoResolver) ActivationServed() bool  { return r.activationServed }
func (r *AutomationInfoResolver) CompilerBuild() string   { return r.compilerBuild }
func (r *AutomationInfoResolver) Limits() *LimitsResolver { return r.limits }

// LimitsResolver resolves AutomationLimits from a field-name table; every field method reads the
// table by its own name, so no field can answer anything the table does not hold.
type LimitsResolver struct {
	values map[string]int32
}

// newLimitsResolver refuses a value GraphQL's Int cannot carry, rather than answering a truncated
// number for it.
func newLimitsResolver(table map[string]int64) (*LimitsResolver, error) {
	values := make(map[string]int32, len(table))
	for name, v := range table {
		if v < math.MinInt32 || v > math.MaxInt32 {
			return nil, fmt.Errorf("automation: limit %s = %d does not fit a GraphQL Int", name, v)
		}
		values[name] = int32(v)
	}
	return &LimitsResolver{values: values}, nil
}

var errMissingLimit = errors.New("automation: a served limit is missing from the limits table")

// get fails loudly for a field the table does not hold, rather than answering zero for it.
func (r *LimitsResolver) get(name string) (int32, error) {
	v, ok := r.values[name]
	if !ok {
		return 0, fmt.Errorf("%w: %s", errMissingLimit, name)
	}
	return v, nil
}

func (r *LimitsResolver) MaxIntentsPerTenant() (int32, error)  { return r.get("maxIntentsPerTenant") }
func (r *LimitsResolver) MaxDevicesPerIntent() (int32, error)  { return r.get("maxDevicesPerIntent") }
func (r *LimitsResolver) MinIntervalSeconds() (int32, error)   { return r.get("minIntervalSeconds") }
func (r *LimitsResolver) MaxIntervalSeconds() (int32, error)   { return r.get("maxIntervalSeconds") }
func (r *LimitsResolver) MaxLinesPerReconcile() (int32, error) { return r.get("maxLinesPerReconcile") }
func (r *LimitsResolver) MaxActuationsPerDevicePerDay() (int32, error) {
	return r.get("maxActuationsPerDevicePerDay")
}
func (r *LimitsResolver) MaxManualDwellSeconds() (int32, error) {
	return r.get("maxManualDwellSeconds")
}
func (r *LimitsResolver) MaxSpecBytes() (int32, error)        { return r.get("maxSpecBytes") }
func (r *LimitsResolver) MaxTokenLen() (int32, error)         { return r.get("maxTokenLen") }
func (r *LimitsResolver) MaxIntentValueBytes() (int32, error) { return r.get("maxIntentValueBytes") }
func (r *LimitsResolver) MaxObservedDevicesPerTenant() (int32, error) {
	return r.get("maxObservedDevicesPerTenant")
}
func (r *LimitsResolver) EvaluationDutyCyclePercent() (int32, error) {
	return r.get("evaluationDutyCyclePercent")
}
func (r *LimitsResolver) MaxChunkBytes() (int32, error) { return r.get("maxChunkBytes") }
