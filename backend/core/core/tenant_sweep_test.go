// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
)

func TestForEachTenant(t *testing.T) {
	broken := errors.New("tenant failed")
	stop := fmt.Errorf("broker: %w", ErrStopSweep)
	for _, tc := range []struct {
		name    string
		tenants []string
		fail    map[string]error
		cancel  bool
		want    TenantSweep
		calls   []string
		is      error
	}{
		{name: "order and isolation", tenants: []string{"B", "A", "C"}, fail: map[string]error{"A": broken}, want: TenantSweep{3, 1}, calls: []string{"B", "A", "C"}, is: ErrPassPartial},
		{name: "cancel between tenants", tenants: []string{"A", "B"}, cancel: true, want: TenantSweep{1, 0}, calls: []string{"A"}, is: context.Canceled},
		{name: "wrapped stop", tenants: []string{"A", "B"}, fail: map[string]error{"A": stop}, want: TenantSweep{1, 1}, calls: []string{"A"}, is: stop},
		{name: "empty token", tenants: []string{"", "B"}, want: TenantSweep{2, 1}, calls: []string{"B"}, is: ErrPassPartial},
		{name: "one of one", tenants: []string{"A"}, fail: map[string]error{"A": broken}, want: TenantSweep{1, 1}, calls: []string{"A"}, is: ErrPassPartial},
		{name: "all of two", tenants: []string{"A", "B"}, fail: map[string]error{"A": broken, "B": broken}, want: TenantSweep{2, 2}, calls: []string{"A", "B"}, is: broken},
		{name: "zero visited"},
		{name: "success", tenants: []string{"A"}, want: TenantSweep{1, 0}, calls: []string{"A"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(WithTenant(context.Background(), "parent"))
			defer cancel()
			var calls []string
			got, err := ForEachTenant(ctx, tc.tenants, func(tctx context.Context, tenant string) error {
				if value, ok := TenantFromContext(tctx); !ok || value != tenant {
					t.Fatalf("context tenant = %q, %v; want %q", value, ok, tenant)
				}
				calls = append(calls, tenant)
				if tc.cancel {
					cancel()
				}
				return tc.fail[tenant]
			})
			if got != tc.want || !reflect.DeepEqual(calls, tc.calls) || !errors.Is(err, tc.is) {
				t.Fatalf("got %+v, calls %v, error %v; want %+v, calls %v, error %v", got, calls, err, tc.want, tc.calls, tc.is)
			}
			if tc.name == "all of two" && errors.Is(err, ErrPassPartial) {
				t.Fatal("all of two must be a plain failure")
			}
		})
	}
}

func TestForEachTenantRefusesSystemContext(t *testing.T) {
	for _, tenants := range [][]string{nil, {"A"}} {
		called := false
		sweep, err := ForEachTenant(WithSystemContext(WithTenant(context.Background(), "parent")), tenants, func(context.Context, string) error {
			called = true
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "system context") || sweep != (TenantSweep{}) || called {
			t.Fatalf("sweep=%+v, err=%v, called=%v; want immediate system-context refusal", sweep, err, called)
		}
	}
}

func TestForEachTenantNBoundsAdmissionAndJoinsFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(WithTenant(t.Context(), "parent"))
		defer cancel()
		failures := map[string]error{"b": errors.New("first"), "a": errors.New("second")}
		entered := make(chan string, 3)
		release := make(chan struct{})
		var sweep TenantSweep
		var err error
		go func() {
			sweep, err = ForEachTenantN(ctx, []string{"b", "a", "c"}, 2, func(tctx context.Context, tenant string) error {
				if got, ok := TenantFromContext(tctx); !ok || got != tenant || IsSystemContext(tctx) {
					t.Errorf("visit %q has tenant %q or invalid authority", tenant, got)
				}
				entered <- tenant
				<-release
				return failures[tenant]
			})
		}()
		synctest.Wait()
		if len(entered) != 2 {
			t.Errorf("got %d concurrent visits, want 2", len(entered))
		}
		cancel()
		close(release)
		synctest.Wait()
		close(entered)
		var admitted []string
		for tenant := range entered {
			admitted = append(admitted, tenant)
		}
		if !reflect.DeepEqual(admitted, []string{"b", "a"}) && !reflect.DeepEqual(admitted, []string{"a", "b"}) {
			t.Errorf("admitted %v, want only the first two tenants", admitted)
		}
		if sweep != (TenantSweep{2, 2}) || !errors.Is(err, context.Canceled) || !errors.Is(err, failures["a"]) || !errors.Is(err, failures["b"]) {
			t.Fatalf("sweep=%+v, err=%v, want both failures and cancellation", sweep, err)
		}
	})
}

func TestForEachTenantNContinuesUntilStop(t *testing.T) {
	var calls []string
	stop := fmt.Errorf("broker: %w", ErrStopSweep)
	sweep, err := ForEachTenantN(t.Context(), []string{"", "b", "a", "c"}, 1, func(_ context.Context, tenant string) error {
		calls = append(calls, tenant)
		if tenant == "a" {
			return stop
		}
		return nil
	})
	if !reflect.DeepEqual(calls, []string{"b", "a"}) || sweep != (TenantSweep{3, 2}) || !errors.Is(err, ErrNoTenant) || !errors.Is(err, stop) {
		t.Fatalf("calls=%v, sweep=%+v, err=%v", calls, sweep, err)
	}
}

func TestForEachTenantNRefusesInvalidPass(t *testing.T) {
	for _, tc := range []struct {
		ctx     context.Context
		workers int
	}{
		{WithSystemContext(WithTenant(t.Context(), "parent")), 1},
		{t.Context(), 0},
		{t.Context(), -1},
	} {
		sweep, err := ForEachTenantN(tc.ctx, []string{"a"}, tc.workers, func(context.Context, string) error {
			t.Error("invalid pass visited a tenant")
			return nil
		})
		if err == nil || sweep != (TenantSweep{}) {
			t.Fatalf("sweep=%+v, err=%v, want immediate refusal", sweep, err)
		}
	}
}
