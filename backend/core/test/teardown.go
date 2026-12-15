// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"fmt"
	"runtime/debug"
	"time"
)

// BoundedTeardown runs fn, a TestMain's shutdown work after m.Run, and panics with every
// goroutine's stack if fn has not returned within limit. It returns fn's error. The need and
// the exceptions are in the package documentation's Pattern block.
func BoundedTeardown(what string, limit time.Duration, fn func() error) error {
	defer GuardTeardown(what, limit)()
	return fn()
}

// GuardTeardown arms the watchdog BoundedTeardown uses and returns the function that
// disarms it, for a teardown made of several steps: defer GuardTeardown(...)() or call
// the result when the last step returns. See BoundedTeardown for the pattern.
func GuardTeardown(what string, limit time.Duration) (disarm func()) {
	return guardTeardown(what, limit, func(msg string) {
		debug.SetTraceback("all")
		panic(msg)
	})
}

// guardTeardown is GuardTeardown with the expiry action injected, so a test can observe it
// without taking the process down.
func guardTeardown(what string, limit time.Duration, expire func(msg string)) func() {
	t := time.AfterFunc(limit, func() {
		expire(fmt.Sprintf("test teardown %q exceeded %s after the last test finished: all goroutine stacks follow", what, limit))
	})
	return func() { t.Stop() }
}
