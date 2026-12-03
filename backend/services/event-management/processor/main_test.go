// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	dctest "github.com/devicechain-io/dc-microservice/test"
)

// logSink is where the global zerolog logger writes for this package's test binary. A test that
// asserts on a log line switches collection on with logSink.Capture(t) rather than swapping the
// global logger itself, which is a data race (see dctest.LogSink).
var logSink *dctest.LogSink

func TestMain(m *testing.M) {
	const child = "DC_REPLAY_GATE_DIAGNOSTIC_CHILD"
	if os.Getenv(child) == "1" {
		logSink = dctest.InstallLogSink()
		os.Exit(m.Run())
	}
	command := exec.Command(os.Args[0], os.Args[1:]...)
	command.Env = append(os.Environ(), child+"=1")
	output, err := command.CombinedOutput()
	if err == nil {
		os.Exit(0)
	}
	remaining := 0
	for _, line := range strings.Split(string(output), "\n") {
		if strings.Contains(line, "--- FAIL:") || strings.HasPrefix(line, "panic:") {
			remaining = 12
		}
		if remaining > 0 && !strings.HasPrefix(line, "{\"level\"") {
			fmt.Println(line)
			remaining--
		}
	}
	fmt.Println(err)
	os.Exit(1)
}
