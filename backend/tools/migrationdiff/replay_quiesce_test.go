// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestQuiesceWaitsForTheWorkersToLeave(t *testing.T) {
	counts := []int{2, 1, 0}
	stopped, slept := 0, 0
	q := jobQuiescer{
		hasExtension: func() (bool, error) { return true, nil },
		stop:         func() error { stopped++; return nil },
		workers:      func() (int, error) { n := counts[0]; counts = counts[1:]; return n, nil },
		sleep:        func(time.Duration) { slept++ },
		wait:         time.Second,
	}
	require.NoError(t, q.quiesce())
	require.Equal(t, 1, stopped)
	require.Equal(t, 2, slept, "it must wait until the last worker is gone")
}

func TestQuiesceFailsWhenAWorkerStays(t *testing.T) {
	q := jobQuiescer{
		hasExtension: func() (bool, error) { return true, nil },
		stop:         func() error { return nil },
		workers:      func() (int, error) { return 1, nil },
		sleep:        func(time.Duration) {},
		wait:         300 * time.Millisecond,
	}
	require.ErrorContains(t, q.quiesce(), "still running")
}

func TestQuiesceLeavesADatabaseWithoutTheExtensionAlone(t *testing.T) {
	q := jobQuiescer{
		hasExtension: func() (bool, error) { return false, nil },
		stop:         func() error { t.Fatal("stopped workers in a database with no extension"); return nil },
		workers:      func() (int, error) { t.Fatal("counted"); return 0, nil },
		sleep:        func(time.Duration) {},
		wait:         time.Second,
	}
	require.NoError(t, q.quiesce())
}
