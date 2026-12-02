// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import "testing"

// The GraphQL subscription frame ceiling is fail-safe in the same never-unlimited
// sense as the stream bounds, and for a sharper reason: gorilla/websocket gates its
// own read-limit check on a POSITIVE value, so a 0 reaching it is not a small limit
// but no limit at all.
func TestApplyDefaultsGraphQLSubscriptionMessageBytes(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  int64
	}{
		{"unset", 0},
		{"negative", -1},
	} {
		cfg := &InstanceConfiguration{}
		cfg.Infrastructure.GraphQL.MaxSubscriptionMessageBytes = tc.set
		cfg.ApplyDefaults()
		if got := cfg.Infrastructure.GraphQL.MaxSubscriptionMessageBytes; got != DefaultGraphQLMaxSubscriptionMessageBytes {
			t.Errorf("%s: maxSubscriptionMessageBytes = %d, want the platform default %d — a non-positive "+
				"value reaches gorilla as UNLIMITED", tc.name, got, DefaultGraphQLMaxSubscriptionMessageBytes)
		}
	}

	cfg := &InstanceConfiguration{}
	cfg.Infrastructure.GraphQL.MaxSubscriptionMessageBytes = 999
	cfg.ApplyDefaults()
	if got := cfg.Infrastructure.GraphQL.MaxSubscriptionMessageBytes; got != 999 {
		t.Errorf("an explicit ceiling was overwritten: %d", got)
	}
}

// The per-tenant subscription allowance has the same rule: nothing an operator can leave
// out or mistype turns it off, and nothing reads as "none allowed".
func TestMaxSubscriptionsPerTenantIsNeverUnlimitedOrZero(t *testing.T) {
	for _, set := range []int{0, -1} {
		cfg := &InstanceConfiguration{}
		cfg.Infrastructure.GraphQL.MaxSubscriptionsPerTenant = set
		cfg.ApplyDefaults()
		if got := cfg.Infrastructure.GraphQL.MaxSubscriptionsPerTenant; got != DefaultGraphQLMaxSubscriptionsPerTenant {
			t.Errorf("maxSubscriptionsPerTenant %d resolved to %d, want the platform default %d",
				set, got, DefaultGraphQLMaxSubscriptionsPerTenant)
		}
	}
	cfg := &InstanceConfiguration{}
	cfg.Infrastructure.GraphQL.MaxSubscriptionsPerTenant = 42
	cfg.ApplyDefaults()
	if got := cfg.Infrastructure.GraphQL.MaxSubscriptionsPerTenant; got != 42 {
		t.Errorf("an explicit allowance was overwritten: %d", got)
	}
}
