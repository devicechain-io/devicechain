// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"fmt"
	"runtime/debug"
	"time"
)

// BoundedTeardown runs fn, a TestMain's shutdown work after m.Run, and panics with every
// goroutine's stack if fn has not returned within limit. It returns fn's error.
//
// Pattern: a shared test resource that is torn down AFTER m.Run must not hang silently.
//
//	Need:         go test's -timeout is disarmed the moment m.Run returns. A TestMain that
//	              then stops a shared JetStream/NATS server, an embedded Postgres or a
//	              container runs with no deadline at all: a stuck Shutdown() leaves every
//	              test PASSED and the package silent until the CI job itself is killed, with
//	              no goroutine dump to say where.
//	Helper:       dctest.BoundedTeardown (this function), or dctest.GuardTeardown when the
//	              teardown is not a single call.
//	Replaces:     a hand-rolled
//	                  wd := time.AfterFunc(30*time.Second, func() {
//	                      debug.SetTraceback("all")
//	                      panic("... shutdown exceeded 30s")
//	                  })
//	                  err := stop()
//	                  wd.Stop()
//	Example:
//	                  func TestMain(m *testing.M) {
//	                      code := m.Run()
//	                      if err := dctest.BoundedTeardown("shared broker shutdown", 30*time.Second, stopSharedBroker); err != nil {
//	                          fmt.Fprintln(os.Stderr, err)
//	                          code = 1
//	                      }
//	                      os.Exit(code)
//	                  }
//	Do NOT use:   for work inside a test (that is go test's own -timeout, and t.Cleanup runs
//	              before it is disarmed), for a teardown that is allowed to take minutes
//	              (raise limit instead of skipping the guard), or as a retry or a way to
//	              abandon a hung call: the only outcome of expiry is a panic with a dump.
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
