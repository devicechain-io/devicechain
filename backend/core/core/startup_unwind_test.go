// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// interrupted is a service that is still starting, with a root context a shutdown can cancel.
func interrupted(t *testing.T, callbacks LifecycleCallbacks) *Microservice {
	t.Helper()
	ms := starting(t, callbacks)
	ms.rootCtx, ms.cancel = context.WithCancel(context.Background())
	t.Cleanup(ms.cancel)
	return ms
}

func TestAHeldStartupUnwindsBeforeTheProcessExits(t *testing.T) {
	for name, tc := range map[string]struct {
		startup error
		codes   []int
	}{
		"undone":     {context.Canceled, []int{}},
		"not undone": {fmt.Errorf("%w: %w", ErrStartupNotUndone, context.Canceled), []int{1}},
	} {
		t.Run(name, func(t *testing.T) {
			codes := captureExit(t)
			ms := interrupted(t, NewNoOpLifecycleCallbacks())
			require.NoError(t, ms.FinishStartupBeforeExit())
			undone := false
			go func() {
				<-ms.rootCtx.Done()
				time.Sleep(50 * time.Millisecond) // the cleanup outlasts the cancellation
				undone = true
				ms.endStartup(tc.startup)
			}()
			ms.ShutDownNow()
			err := ms.reportOutcome(ms.waitForShutdown())
			assert.True(t, undone, "the process exited before startup had undone its work")
			assert.Equal(t, tc.codes, *codes)
			assert.Equal(t, len(tc.codes) != 0, err != nil)
		})
	}
}

// Every service that does not ask keeps the exit it had, however long its startup ignores the
// cancellation.
func TestAStartupThatDidNotAskIsNotWaitedFor(t *testing.T) {
	codes := captureExit(t)
	ms := interrupted(t, NewNoOpLifecycleCallbacks())
	ms.ShutDownNow() // startup never returns in this test
	assert.NoError(t, ms.reportOutcome(ms.waitForShutdown()))
	assert.Empty(t, *codes)
	assert.ErrorIs(t, ms.FinishStartupBeforeExit(), context.Canceled, "a hold after the shutdown looked must be refused")
	ms.endStartup(errors.New("too late"))
}

func TestAHeldStartupThatNeverUnwindsIsBounded(t *testing.T) {
	codes := captureExit(t)
	ms := interrupted(t, NewNoOpLifecycleCallbacks())
	ms.InstanceConfiguration.Infrastructure.Shutdown.TerminationGracePeriodSeconds = 1
	require.NoError(t, ms.FinishStartupBeforeExit())
	ms.ShutDownNow()
	assert.ErrorContains(t, ms.reportOutcome(ms.waitForShutdown()), "did not unwind")
	assert.Equal(t, []int{1}, *codes)
}

// Startup may win the race against its own cancellation. Then a whole service is running.
func TestAHeldStartupThatCompletesIsTornDown(t *testing.T) {
	captureExit(t)
	stops := 0
	callbacks := NewNoOpLifecycleCallbacks()
	callbacks.Stopper.Preprocess = func(context.Context) error { stops++; return nil }
	ms := runnable(t, callbacks)
	ms.phase.Store(phaseStarting)
	ms.rootCtx, ms.cancel = context.WithCancel(context.Background())
	require.NoError(t, ms.FinishStartupBeforeExit())
	go func() {
		<-ms.rootCtx.Done()
		ms.endStartup(nil)
	}()
	ms.ShutDownNow()
	assert.NoError(t, ms.waitForShutdown())
	assert.Equal(t, 1, stops)
}
