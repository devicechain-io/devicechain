// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The negative control: a teardown that outlives its limit must reach the expiry action
// (in production a panic with every stack). A guard that never fires is worth nothing.
func TestGuardTeardownFiresWhenTheTeardownHangs(t *testing.T) {
	fired := make(chan string, 1)
	disarm := guardTeardown("stuck", 10*time.Millisecond, func(msg string) { fired <- msg })
	defer disarm()
	select {
	case msg := <-fired:
		if !strings.Contains(msg, `"stuck"`) {
			t.Fatalf("expiry message does not name the teardown: %q", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watchdog never fired for a teardown that outlived its limit")
	}
}

func TestGuardTeardownStaysQuietWhenDisarmed(t *testing.T) {
	fired := make(chan string, 1)
	guardTeardown("quick", 50*time.Millisecond, func(msg string) { fired <- msg })()
	select {
	case msg := <-fired:
		t.Fatalf("a disarmed watchdog fired: %q", msg)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestBoundedTeardownReturnsTheError(t *testing.T) {
	want := errors.New("boom")
	if got := BoundedTeardown("x", time.Minute, func() error { return want }); got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := BoundedTeardown("x", time.Minute, func() error { return nil }); got != nil {
		t.Fatalf("got %v, want nil", got)
	}
}
