// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"os"
	"testing"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"gorm.io/gorm/logger"
)

// logSink is where the global zerolog logger writes for the whole of this package's test
// binary. A test that asserts on a log line switches collection on with logSink.Capture(t)
// rather than installing a logger of its own; dctest.LogSink says why a per-test swap of the
// global logger is a data race.
var logSink *dctest.LogSink

// TestMain installs the sink before any test runs, the one moment writing the global logger
// is safe.
func TestMain(m *testing.M) {
	logSink = dctest.InstallLogSink()
	logger.Default = logger.Default.LogMode(logger.Silent)
	os.Exit(m.Run())
}
