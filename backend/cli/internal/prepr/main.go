// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command prepr supervises one hack/pre-pr.sh check.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/devicechain-io/dcctl/internal/proctree"
)

func main() {
	os.Exit(run())
}

func run() int {
	limit := 10 * time.Minute
	if value, ok := os.LookupEnv("DC_PREPR_TIMEOUT"); ok {
		var err error
		limit, err = time.ParseDuration(value)
		if err != nil || limit <= 0 {
			fmt.Fprintln(os.Stderr, "DC_PREPR_TIMEOUT must be a positive duration (e.g. 10m or 30s)")
			return 2
		}
	}

	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// Only the calling Bash holds the write end. EOF also catches a caller
	// killed without running its traps, including under Git Bash.
	go func() {
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		stop()
	}()

	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	// nil stdin gives the check EOF. Inherit files directly so Wait never
	// depends on a grandchild closing a log pipe.
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err := proctree.RunWith(ctx, cmd, proctree.Options{
		NewSession: true, EndTreeOnExit: true, Sweep: proctree.CanSweep,
	})
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return 124
	case parent.Err() != nil:
		return 130
	case err == nil:
		return 0
	}
	// Reserve 124 for our own deadline, even if a tool uses it too.
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() > 0 && exit.ExitCode() != 124 {
		return exit.ExitCode()
	}
	fmt.Fprintln(os.Stderr, err)
	return 1
}
