// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"os"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
)

// logSink is where the global zerolog logger writes for this package's whole test binary. A
// test that asserts on a log line switches collection on with logSink.Capture(t) rather than
// installing a logger of its own; dctest.LogSink says why a per-test swap of the global logger
// is a data race. Its TestMain installs the sink before any test runs, the one moment writing
// the global logger is safe.
var logSink *dctest.LogSink

// CaptureLogs is logSink.Capture for the tests in package identity_test.
func CaptureLogs(t *testing.T) *dctest.LogSink { return logSink.Capture(t) }

func TestMain(m *testing.M) {
	logSink = dctest.InstallLogSink()
	code := m.Run()
	if err := dctest.BoundedTeardown("shared JetStream broker shutdown", 30*time.Second, stopIdentityBroker); err != nil {
		fmt.Fprintf(os.Stderr, "identity tests: shared JetStream broker teardown: %v\n", err)
		code = 1
	}
	os.Exit(code)
}
