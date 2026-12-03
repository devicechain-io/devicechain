// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
)

// PublishDeadline is Phase A's one deadline: the digest and every intersection share it. A tenant
// with many same-subject intents on a slow database cannot publish within it, and is refused
// DEPENDENCY_UNAVAILABLE with nothing written; that is the designed outcome, not a fault.
const PublishDeadline = 60 * time.Second

// WithPublishDeadline returns ctx bounded by PublishDeadline. PhaseA refuses a context with no
// deadline, so the bound cannot be forgotten.
func WithPublishDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, PublishDeadline)
}

// QuotaEntry is one of the tenant's intents as the quotas see it: its lifecycle and, once it has
// been published, the spec document of its current published version.
type QuotaEntry struct {
	IntentID      int64
	Token         string
	Lifecycle     intent.Lifecycle
	PublishedSpec []byte
}

var observingLifecycles = []intent.Lifecycle{intent.LifecycleShadow, intent.LifecycleSuspended, intent.LifecycleActive}

// observed reports whether an intent in lifecycle l counts against the observed-devices budget:
// every published lifecycle that is not RETIRED. ACTIVE is unreachable in this build; it is
// counted rather than skipped, because an intent found in it would be observed.
func observed(l intent.Lifecycle) bool { return slices.Contains(observingLifecycles, l) }

// CheckCreate refuses a create that would give the tenant more than intent.MaxIntentsPerTenant
// intents that are not RETIRED.
func CheckCreate(entries []QuotaEntry) error {
	var live int64
	for _, e := range entries {
		if e.Lifecycle != intent.LifecycleRetired {
			live++
		}
	}
	if live >= intent.MaxIntentsPerTenant {
		e := refuse(CodeQuotaExceeded, "the tenant already holds %d intents that are not retired; at most %d are allowed",
			live, intent.MaxIntentsPerTenant)
		e.Quota = QuotaIntents
		return e
	}
	return nil
}

// ObservedDevicesAfterPublish is the sum of ceiling.maxDevices over the tenant's observed intents
// once selfID publishes next: every other observed intent's current published spec, plus next.
// The intent's own current version is left out, so a republish does not count itself twice. A
// stored spec that fails this build's Validate is STORED_SPEC_INVALID, never skipped.
func ObservedDevicesAfterPublish(entries []QuotaEntry, selfID int64, next intent.Spec) (int64, error) {
	return storedSpecParser(nil).observedDevicesAfterPublish(entries, selfID, next)
}

func (parse storedSpecParser) observedDevicesAfterPublish(entries []QuotaEntry, selfID int64, next intent.Spec) (int64, error) {
	if err := next.Validate(); err != nil {
		return 0, refuse(CodeInvalidSpec, "%v", err)
	}
	total := next.Ceiling.MaxDevices
	for _, e := range entries {
		if e.IntentID == selfID || !observed(e.Lifecycle) {
			continue
		}
		s, err := parse.read(e.PublishedSpec)
		if err != nil {
			r := refuse(CodeStoredSpecInvalid, "intent %s's published spec is not valid in this build: %v", e.Token, err)
			r.OtherIntentToken = e.Token
			return 0, r
		}
		total += s.Ceiling.MaxDevices
	}
	return total, nil
}

// CheckObservedDevices refuses a publish that would take the tenant over
// intent.MaxObservedDevicesPerTenant.
func CheckObservedDevices(entries []QuotaEntry, selfID int64, next intent.Spec) error {
	return storedSpecParser(nil).checkObservedDevices(entries, selfID, next)
}

func (parse storedSpecParser) checkObservedDevices(entries []QuotaEntry, selfID int64, next intent.Spec) error {
	total, err := parse.observedDevicesAfterPublish(entries, selfID, next)
	if err != nil {
		return err
	}
	if total > intent.MaxObservedDevicesPerTenant {
		e := refuse(CodeQuotaExceeded, "publishing would have the tenant observe up to %d devices; at most %d are allowed",
			total, intent.MaxObservedDevicesPerTenant)
		e.Quota = QuotaObservedDevices
		return e
	}
	return nil
}

// Admission is the per-tenant, in-pod concurrency limit of one publish at a time. A second
// publish in the same tenant is refused CONFLICT at once rather than queued, so Phase A's cost
// per tenant is bounded by one deadline. It is not the cross-pod guard: Phase B's lock and
// re-read are.
type Admission struct {
	mu   sync.Mutex
	held map[string]bool
}

// Enter takes tenant's slot, or refuses CONFLICT when it is held. The returned release frees it;
// calling it more than once is harmless.
func (a *Admission) Enter(tenant string) (release func(), err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.held[tenant] {
		return nil, refuse(CodeConflict, "another publish is running in this tenant; retry when it finishes")
	}
	if a.held == nil {
		a.held = map[string]bool{}
	}
	a.held[tenant] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			delete(a.held, tenant)
			a.mu.Unlock()
		})
	}, nil
}
