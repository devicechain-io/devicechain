// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build perf

package messaging

import (
	"errors"
	"testing"
	"time"
)

// The perf workflow overlays this file in core/messaging so it exercises the
// same store and breaker as the deterministic, per-PR call-count check.
func TestCacheBypassLatency(t *testing.T) {
	store := &scriptedStore{get: silentGet, put: okWrite, delete: okWrite}
	c, _ := breakerCache(store)
	_, _ = getOnce(c)

	start := time.Now()
	found, err := getOnce(c)
	took := time.Since(start)
	if found || !errors.Is(err, ErrCacheUnavailable) {
		t.Fatalf("not a bypassed read: (%v, %v)", found, err)
	}
	withinBudget := func(d time.Duration) bool { return d <= 5*time.Millisecond }
	if withinBudget(5*time.Millisecond + time.Nanosecond) {
		t.Fatal("latency guard accepted a read over the 5ms limit")
	}
	if !withinBudget(took) {
		t.Errorf("a bypassed Get took %s, want at most 5ms", took)
	}
}
