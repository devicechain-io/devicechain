// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestACancelledPassIsNotAFailure is the reason classifyPass exists as its own function.
//
// 🔴🔴 THIS IS THE ONE ASSERTION IN THE FILE THAT IS NOT ABOUT MECHANISM. A pass interrupted
// by shutdown almost always ALSO returns an error — the context error itself, or whatever its
// first cancelled read produced — so an implementation that consulted the error before the
// context would record a FAILURE on every graceful stop that caught a pass mid-flight. Thirteen
// loops were about to get this metric; that is thirteen series an operator pages on, each
// incrementing once per deploy, forever. The table below feeds the cancelled context EVERY
// error shape a pass can return, because "cancelled wins" is only true if it wins over all
// of them, and the cheap version of this test — one nil error and one cancelled context —
// passes just as well when the precedence is inverted.
func TestACancelledPassIsNotAFailure(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for _, err := range []error{
		nil,
		context.Canceled,
		errors.New("some read failed"),
		fmt.Errorf("wrapped: %w", context.Canceled),
		ErrPassSkipped,
		ErrPassPartial,
		fmt.Errorf("3 of 9 tenants: %w", ErrPassPartial),
	} {
		got := classifyPass(cancelled, err)
		assert.Equalf(t, PassCancelled, got,
			"a cancelled context outranks every error shape, including %v", err)
	}
}

// TestAnUncancelledPassIsClassifiedByItsError is the other half: with a live context the error
// decides, and each of the four outcomes is reachable. Without this, "return cancelled always"
// would satisfy the test above.
func TestAnUncancelledPassIsClassifiedByItsError(t *testing.T) {
	live := context.Background()
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"no error", nil, PassComplete},
		{"skipped", ErrPassSkipped, PassSkipped},
		{"skipped, wrapped", fmt.Errorf("lock held: %w", ErrPassSkipped), PassSkipped},
		{"partial", ErrPassPartial, PassPartial},
		{"partial, wrapped", fmt.Errorf("3 of 9: %w", ErrPassPartial), PassPartial},
		{"anything else", errors.New("listing tenants: connection refused"), PassFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyPass(live, tc.err))
		})
	}
}

// newTaskMetrics builds the four signals on a registry the test can read back.
func newTaskMetrics(t *testing.T, name string) (*PeriodicTaskMetrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	ms := &Microservice{FunctionalArea: "test-area"}
	ms.UseMetricsRegistry(reg)
	return ms.NewPeriodicTaskMetrics(name), reg
}

// testTaskMetrics gives each task its own service registry.
func testTaskMetrics(t *testing.T) *PeriodicTaskMetrics {
	t.Helper()
	m, _ := newTaskMetrics(t, "sweep")
	return m
}

// histogramCount returns how many observations a histogram has taken. testutil.ToFloat64
// refuses a histogram and CollectAndCount counts metric FAMILIES — it answers 1 for a
// histogram with no observations at all, so an assertion built on it cannot see the
// difference this test is about.
func histogramCount(t *testing.T, reg *prometheus.Registry, name string) uint64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			return m.GetHistogram().GetSampleCount()
		}
	}
	return 0
}

// TestOnlyAPassThatDidWorkMovesTheLastSuccessGauge pins the distinction ErrPassSkipped exists
// for.
//
// 🔴 SKIPPED MUST NOT MOVE IT. A skipped pass is a replica declining because a peer holds the
// lock, and if that counted as success then an instance whose every replica was skipping — a
// lock nobody released — would report itself freshly swept forever, which is precisely the
// outage this gauge is meant to reveal. Partial DOES move it, because work was done and
// "nothing has succeeded since T" would be a false statement.
func TestOnlyAPassThatDidWorkMovesTheLastSuccessGauge(t *testing.T) {
	for _, tc := range []struct {
		outcome  string
		expectTs bool
	}{
		{PassComplete, true},
		{PassPartial, true},
		{PassSkipped, false},
		{PassFailed, false},
		{PassCancelled, false},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			m, reg := newTaskMetrics(t, "sweep")
			m.record(tc.outcome, time.Second, time.Unix(1700000000, 0))

			got := testutil.ToFloat64(m.lastSuccess)
			if tc.expectTs {
				assert.EqualValues(t, 1700000000, got)
			} else {
				// NaN, not zero: the gauge starts at NaN so `time() - X > threshold`
				// stays silent until a pass has actually succeeded. Asserting zero here
				// would pass for a gauge that had never been initialised either.
				assert.Truef(t, math.IsNaN(got),
					"%s must not be reported as a successful sweep (got %v)", tc.outcome, got)
			}
			assert.EqualValues(t, 1, testutil.ToFloat64(m.passes.WithLabelValues(tc.outcome)),
				"every outcome is counted, whether or not it moved the gauge")
			assert.EqualValues(t, map[bool]int{true: 1, false: 0}[tc.outcome != PassSkipped],
				histogramCount(t, reg, "devicechain_testarea_sweep_pass_duration_seconds"),
				"every outcome but skipped is timed")
		})
	}
}

// TestNilMetricsRecordNothingAndDoNotPanic covers the nil-safety ProcessorMetrics also has:
// direct metrics users may still use a nil receiver.
func TestNilMetricsRecordNothingAndDoNotPanic(t *testing.T) {
	var m *PeriodicTaskMetrics
	assert.NotPanics(t, func() { m.record(PassComplete, time.Second, time.Now()) })
}

// TestJitterStaysInsideItsBandAndVaries pins both halves, because each alone is satisfied by a
// mistake: returning the exact interval every time is "inside the band", and returning a random
// duration unrelated to the interval "varies".
func TestJitterStaysInsideItsBandAndVaries(t *testing.T) {
	// interval is a variable so the bounds below are computed at run time. As constants
	// they do not compile: 1.1 x 60e9 is not an exact integer in binary, so the untyped
	// float constant has no time.Duration representation.
	interval := time.Minute
	task := &PeriodicTask{interval: interval, jitter: defaultPassJitter}
	lo := time.Duration(float64(interval) * (1 - defaultPassJitter))
	hi := time.Duration(float64(interval) * (1 + defaultPassJitter))

	seen := map[time.Duration]bool{}
	for i := 0; i < 200; i++ {
		d := task.next()
		require.GreaterOrEqual(t, d, lo, "jittered interval fell below the band")
		require.LessOrEqual(t, d, hi, "jittered interval rose above the band")
		seen[d] = true
	}
	assert.Greater(t, len(seen), 100,
		"200 draws that produced fewer than 100 distinct values are not decorrelating anything")
}

// TestTheDefaultIsJittered pins that NewPeriodicTask APPLIES the default, which the test
// above does not: it builds the struct literally and so exercises next() while saying nothing
// about how a task built the normal way is configured. Found by mutation — dropping the
// jitter field from the constructor left every other test in this file green.
func TestTheDefaultIsJittered(t *testing.T) {
	task := NewPeriodicTask("test-area", "sweep", time.Minute, func(context.Context) error {
		return nil
	}, NewNoOpLifecycleCallbacks(), testTaskMetrics(t))
	assert.Equal(t, defaultPassJitter, task.jitter,
		"a task built without options must be jittered; replicas that tick in lockstep are the "+
			"reason the default is not 'exact'")

	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		seen[task.next()] = true
	}
	assert.Greater(t, len(seen), 25, "and the field must actually reach next()")
}

// TestWithoutJitterIsExact is the counterweight: a task whose spacing is its contract gets
// exactly the interval, so the option is not decorative.
func TestWithoutJitterIsExact(t *testing.T) {
	task := &PeriodicTask{interval: time.Minute}
	WithoutJitter()(task)
	for i := 0; i < 20; i++ {
		assert.Equal(t, time.Minute, task.next())
	}
}

// newTestTask builds a started task over run, and returns a stop function.
func newTestTask(t *testing.T, run func(context.Context) error, opts ...PeriodicTaskOption) *PeriodicTask {
	t.Helper()
	task := NewPeriodicTask("test-area", "sweep", 20*time.Millisecond, run, NewNoOpLifecycleCallbacks(), testTaskMetrics(t), opts...)
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	t.Cleanup(func() { _ = task.Stop(context.Background()) })
	return task
}

// TestTheImmediateFirstPassRunsBeforeTheInterval pins the option the purge coordinator needs.
// The interval here is far longer than the wait, so a pass observed at all can only have been
// the immediate one.
func TestTheImmediateFirstPassRunsBeforeTheInterval(t *testing.T) {
	var passes atomic.Int64
	task := NewPeriodicTask("test-area", "sweep", time.Hour, func(context.Context) error {
		passes.Add(1)
		return nil
	}, NewNoOpLifecycleCallbacks(), testTaskMetrics(t), WithImmediateFirstPass(), WithoutJitter())
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	defer func() { _ = task.Stop(context.Background()) }()

	assert.Eventually(t, func() bool { return passes.Load() >= 1 }, 2*time.Second, 5*time.Millisecond,
		"an hour-long interval means the only pass that can have run is the immediate one")
}

func TestPeriodicTaskDoesNotStartAPassAfterCancellation(t *testing.T) {
	for _, immediate := range []bool{true, false} {
		name := "ready"
		if immediate {
			name = "immediate"
		}
		t.Run(name, func(t *testing.T) {
			var passes atomic.Int64
			task := NewPeriodicTask("test-area", "sweep", time.Hour, func(context.Context) error {
				passes.Add(1)
				return nil
			}, NewNoOpLifecycleCallbacks(), testTaskMetrics(t), WithoutJitter())
			ctx, cancel := context.WithCancel(t.Context())
			require.NoError(t, task.Initialize(ctx))
			cancel()
			if immediate {
				WithImmediateFirstPass()(task)
				require.NoError(t, task.Start(t.Context()))
				require.NoError(t, task.Stop(t.Context()))
			} else {
				// Exercise the dispatch after the timer wins the select.
				task.once()
			}
			require.Zero(t, passes.Load(), "started a pass after cancellation")
		})
	}
}

// TestWithoutTheOptionNoPassRunsAtStart is the negative control for the test above: the option
// has to be what causes the pass, not the start.
func TestWithoutTheOptionNoPassRunsAtStart(t *testing.T) {
	var passes atomic.Int64
	task := NewPeriodicTask("test-area", "sweep", time.Hour, func(context.Context) error {
		passes.Add(1)
		return nil
	}, NewNoOpLifecycleCallbacks(), testTaskMetrics(t), WithoutJitter())
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	defer func() { _ = task.Stop(context.Background()) }()

	time.Sleep(100 * time.Millisecond)
	assert.Zero(t, passes.Load(), "with no immediate-pass option the first pass waits a full interval")
}

// TestStopWaitsForAPassInFlight pins that ExecuteStop joins rather than abandoning. A pass
// still writing when Stop returned would be writing after the database it uses was told to
// close.
func TestStopWaitsForAPassInFlight(t *testing.T) {
	entered := make(chan struct{})
	var once sync.Once
	release := make(chan struct{})
	var finished atomic.Bool
	task := NewPeriodicTask("test-area", "sweep", time.Millisecond, func(context.Context) error {
		once.Do(func() { close(entered) })
		<-release
		finished.Store(true)
		return nil
	}, NewNoOpLifecycleCallbacks(), testTaskMetrics(t), WithoutJitter())
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))

	// Stop only after the callback confirms a pass is in flight.
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("pass did not start")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- task.Stop(context.Background()) }()

	select {
	case <-stopped:
		t.Fatal("Stop returned while a pass was still running")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-stopped)
	assert.True(t, finished.Load(), "Stop must not return before the in-flight pass finishes")
}

// TestADetachedTaskSurvivesTheInitializeContext pins the divergence WithDetachedContext names.
//
// Core cancels the root context before it calls teardown, so whether a task holds that context
// decides whether its in-flight pass is cut short there or runs on until Stop. One adopter was
// already written the detached way by discarding its Initialize argument; this is what that
// choice actually does, asserted in both directions.
func TestADetachedTaskSurvivesTheInitializeContext(t *testing.T) {
	for _, tc := range []struct {
		name         string
		opts         []PeriodicTaskOption
		wantCancel   bool
		descriptions string
	}{
		{"attached", []PeriodicTaskOption{WithoutJitter()}, true,
			"a task holding the Initialize context stops when that context is cancelled"},
		{"detached", []PeriodicTaskOption{WithoutJitter(), WithDetachedContext()}, false,
			"a detached task keeps running until Stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var passes atomic.Int64
			passed := make(chan struct{}, 1)
			task := NewPeriodicTask("test-area", "sweep", 10*time.Millisecond, func(context.Context) error {
				passes.Add(1)
				select {
				case passed <- struct{}{}:
				default:
				}
				return nil
			}, NewNoOpLifecycleCallbacks(), testTaskMetrics(t), tc.opts...)

			initCtx, cancelInit := context.WithCancel(context.Background())
			defer cancelInit()
			require.NoError(t, task.Initialize(initCtx))
			require.NoError(t, task.Start(context.Background()))
			defer func() { _ = task.Stop(context.Background()) }()

			waitForPassAfter := func(before int64) {
				t.Helper()
				timer := time.NewTimer(5 * time.Second)
				defer timer.Stop()
				for passes.Load() <= before {
					select {
					case <-passed:
					case <-timer.C:
						t.Fatalf("no pass after count %d: %s", before, tc.descriptions)
					}
				}
			}
			waitForPassAfter(0)
			cancelInit()

			if tc.wantCancel {
				// Join without calling Stop: cancellation of Initialize must end the loop.
				stopped := make(chan struct{})
				go func() {
					task.wg.Wait()
					close(stopped)
				}()
				select {
				case <-stopped:
				case <-time.After(5 * time.Second):
					t.Fatal(tc.descriptions)
				}
				before := passes.Load()
				require.NoError(t, task.Stop(context.Background()))
				assert.Equal(t, before, passes.Load(), tc.descriptions)
			} else {
				before := passes.Load()
				waitForPassAfter(before)
				assert.Greater(t, passes.Load(), before, tc.descriptions)
			}
		})
	}
}

// TestTheIntervalIsTheGapBetweenPasses pins the timer.Reset-after-the-pass choice. With a
// ticker, a pass that outruns its interval leaves no gap at all: the next tick is already
// queued and fires the instant the pass returns, so a slow sweep becomes a hot loop.
func TestTheIntervalIsTheGapBetweenPasses(t *testing.T) {
	var passes atomic.Int64
	// newTestTask's interval, named here so the arithmetic below cannot drift from it.
	const interval = 20 * time.Millisecond
	const passTime = 60 * time.Millisecond // deliberately longer than the interval
	task := newTestTask(t, func(context.Context) error {
		passes.Add(1)
		time.Sleep(passTime)
		return nil
	}, WithoutJitter())
	require.NotNil(t, task)

	const window = 500 * time.Millisecond
	time.Sleep(window)
	// Each cycle costs at least interval+passTime = 80ms, so the window admits at most 6
	// (plus one for the pass already running when it ends). With ticker semantics the next
	// tick is already queued when a slow pass returns, so there is no gap at all and the
	// count runs to window/passTime = 8 and upward.
	const atMost = int64(window/(interval+passTime)) + 1
	assert.LessOrEqualf(t, passes.Load(), atMost,
		"passes are not separated by the interval; the timer is firing as fast as the pass "+
			"returns (got %d, at most %d)", passes.Load(), atMost)
}

// TestTheLoopFilesTheOutcomeItActuallySaw runs a REAL task, through its own loop, with metrics
// attached, and reads the counter back.
//
// 🔴🔴 IT EXISTS BECAUSE EVERY OTHER TEST HERE CALLS classifyPass AND record DIRECTLY, WHICH
// LEAVES THE ONE LINE THAT CONNECTS THEM UNTESTED. Two mutations survived the whole file:
// passing context.Background() to classifyPass instead of the task's own context — which files
// every shutdown-interrupted pass as a FAILURE, precisely the false alert this design was built
// to prevent — and hard-coding the outcome passed to record. Both are single-token edits on the
// only line where the classification reaches the metric, and the suite was green for both.
// Testing a function is not testing its caller.
func TestTheLoopFilesTheOutcomeItActuallySaw(t *testing.T) {
	t.Run("a pass cut short by Stop is filed as cancelled, not failed", func(t *testing.T) {
		m, _ := newTaskMetrics(t, "sweep")
		started := make(chan struct{})
		var once sync.Once
		task := NewPeriodicTask("test-area", "sweep", time.Hour, func(ctx context.Context) error {
			once.Do(func() { close(started) })
			<-ctx.Done()
			// The shape that makes this worth pinning: the pass reports an error, and
			// it is the context's own. Classified by the error alone it is a failure.
			return ctx.Err()
		}, NewNoOpLifecycleCallbacks(), m, WithImmediateFirstPass(), WithoutJitter())
		require.NoError(t, task.Initialize(context.Background()))
		require.NoError(t, task.Start(context.Background()))
		<-started
		require.NoError(t, task.Stop(context.Background()))

		assert.EqualValues(t, 1, testutil.ToFloat64(m.passes.WithLabelValues(PassCancelled)),
			"a pass interrupted by shutdown is cancelled")
		assert.Zero(t, testutil.ToFloat64(m.passes.WithLabelValues(PassFailed)),
			"and it must not also land on the series operators page on")
		assert.True(t, math.IsNaN(testutil.ToFloat64(m.lastSuccess)),
			"no pass has completed, so there is no last success to report")
	})

	t.Run("a skipped pass is filed as skipped and is not timed", func(t *testing.T) {
		m, reg := newTaskMetrics(t, "sweep")
		// Signal from the SECOND pass: the loop is sequential, so the second pass can only
		// start after the first has been filed. Signalling from inside the first pass races
		// Stop, which cancels the task context before the loop classifies the pass it just
		// ran, and classifyPass (rightly) files a pass finished under a cancelled context
		// as cancelled.
		done := make(chan struct{})
		var calls atomic.Int64
		task := NewPeriodicTask("test-area", "sweep", time.Millisecond, func(context.Context) error {
			if calls.Add(1) == 2 {
				close(done)
			}
			return ErrPassSkipped
		}, NewNoOpLifecycleCallbacks(), m, WithImmediateFirstPass(), WithoutJitter())
		require.NoError(t, task.Initialize(context.Background()))
		require.NoError(t, task.Start(context.Background()))
		<-done
		require.NoError(t, task.Stop(context.Background()))

		assert.GreaterOrEqual(t, testutil.ToFloat64(m.passes.WithLabelValues(PassSkipped)), float64(1))
		assert.True(t, math.IsNaN(testutil.ToFloat64(m.lastSuccess)),
			"declining to run is not succeeding; an instance where every replica skipped "+
				"would otherwise report itself freshly swept forever")
		// The pass running when Stop lands returns ErrPassSkipped under a cancelled context and
		// is (rightly) filed as CANCELLED, which is timed. So the histogram need not be empty;
		// what must hold is that it timed exactly the filings that were not skips.
		cancelled := testutil.ToFloat64(m.passes.WithLabelValues(PassCancelled))
		assert.EqualValues(t, cancelled, histogramCount(t, reg, "devicechain_testarea_sweep_pass_duration_seconds"),
			"a lock decline is not a pass, and timing it would swamp the histogram on a "+
				"multi-replica service")
	})

	t.Run("a completed pass is filed as complete and stamps the gauge", func(t *testing.T) {
		m, _ := newTaskMetrics(t, "sweep")
		// Signalled from the second pass for the same reason as the skipped case above.
		done := make(chan struct{})
		var calls atomic.Int64
		task := NewPeriodicTask("test-area", "sweep", time.Millisecond, func(context.Context) error {
			if calls.Add(1) == 2 {
				close(done)
			}
			return nil
		}, NewNoOpLifecycleCallbacks(), m, WithImmediateFirstPass(), WithoutJitter())
		require.NoError(t, task.Initialize(context.Background()))
		require.NoError(t, task.Start(context.Background()))
		<-done
		require.NoError(t, task.Stop(context.Background()))

		assert.GreaterOrEqual(t, testutil.ToFloat64(m.passes.WithLabelValues(PassComplete)), float64(1))
		assert.False(t, math.IsNaN(testutil.ToFloat64(m.lastSuccess)),
			"a completed pass is what the last-success gauge is for")
	})
}

// TestANonPositiveIntervalIsRefused pins the loud refusal a time.Ticker used to give for free.
//
// Every adopter built time.NewTicker(interval), which panics on a non-positive duration. This
// type schedules with a Timer, and time.NewTimer(0) fires immediately and keeps re-firing —
// measured at roughly 290,000 passes in 100ms, which is a service hammering its database
// rather than one that refuses to start. "Disabled" has to be expressed by not building it.
func TestANonPositiveIntervalIsRefused(t *testing.T) {
	for _, interval := range []time.Duration{0, -time.Second} {
		assert.Panicsf(t, func() {
			NewPeriodicTask("test-area", "sweep", interval, func(context.Context) error { return nil },
				NewNoOpLifecycleCallbacks(), testTaskMetrics(t))
		}, "an interval of %s must be refused at construction, not become a hot loop", interval)
	}
	assert.NotPanics(t, func() {
		NewPeriodicTask("test-area", "sweep", time.Nanosecond, func(context.Context) error { return nil },
			NewNoOpLifecycleCallbacks(), testTaskMetrics(t))
	}, "the guard is on non-positive, not on small")
}

// TestPassResultSeparatesABacklogFromAnOutage covers the classification directly. It was
// previously reachable only through a test in another module, which meant core could change
// the rule and stay green.
func TestPassResultSeparatesABacklogFromAnOutage(t *testing.T) {
	boom := errors.New("connection refused")

	assert.NoError(t, PassResult(0, 0, nil), "a sweep with no work is working")
	assert.NoError(t, PassResult(9, 0, nil))

	partial := PassResult(9, 3, boom)
	require.Error(t, partial)
	assert.ErrorIs(t, partial, ErrPassPartial, "some failing is a backlog")

	all := PassResult(9, 9, boom)
	require.Error(t, all)
	assert.NotErrorIs(t, all, ErrPassPartial, "all failing is one cause and belongs on the failure series")

	// 🔴 A POPULATION OF ONE LICENSES NO INFERENCE. One adopter's common case is a single
	// item — tenant purges are rare — so without this a single wedged tenant would page
	// every minute as though the whole dependency were down.
	one := PassResult(1, 1, boom)
	require.Error(t, one)
	assert.ErrorIs(t, one, ErrPassPartial,
		"one item failing is that item failing; it says nothing about a common cause")

	// Exported, so the shapes no in-tree caller produces still have to behave.
	nilErr := PassResult(4, 4, nil)
	require.Error(t, nilErr)
	assert.NotContains(t, nilErr.Error(), "%!w",
		"a nil lastErr must not render as a formatting escape, and must still wrap something")
}

// TestRecordPassOnNilMetricsStillLogs pins the nil-safety the loops that cannot adopt
// PeriodicTask rely on.
//
// 🔑 THE LOG LINE IS NOT A METRIC. Three of the five adopting loops are reachable from tests
// and fixtures that pass no metrics at all — event-sources' demote loop is called with a nil
// in four tests — and a task without instruments is still a task doing work. Classifying and
// logging must survive; only the recording is skipped.
func TestRecordPassOnNilMetricsStillLogs(t *testing.T) {
	var m *PeriodicTaskMetrics
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
	}{
		{"complete", context.Background(), nil},
		{"failed", context.Background(), errors.New("boom")},
		{"skipped", context.Background(), ErrPassSkipped},
		{"partial", context.Background(), ErrPassPartial},
		{"cancelled", cancelled, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				m.RecordPass(tc.ctx, tc.err, time.Now(), "sweep")
			})
		})
	}
}

// A task that fails every pass for the length of an outage logs once on entry, once per
// FailureLogEvery with the count it swallowed, and once when it recovers -- not once a pass.
// It drives RecordPass, the caller every loop uses, under a controlled clock.
func TestASustainedFailureLogsOnEntryPeriodicallyAndOnRecovery(t *testing.T) {
	logs := captureCoreLogs(t)
	m, _ := newTaskMetrics(t, "tick")
	clock := time.Unix(1_000_000, 0)
	m.failLog.now = func() time.Time { return clock }
	boom := errors.New("db down")
	pass := func(err error) { m.RecordPass(context.Background(), err, time.Now(), "detect-tick") }
	lines := func() []map[string]any {
		var out []map[string]any
		for _, l := range bytes.Split(bytes.TrimSpace([]byte(logs.String())), []byte("\n")) {
			if len(l) == 0 {
				continue
			}
			var e map[string]any
			require.NoError(t, json.Unmarshal(l, &e))
			out = append(out, e)
		}
		return out
	}

	for i := 0; i < 30; i++ { // thirty seconds of failure, one pass a second
		pass(boom)
		clock = clock.Add(time.Second)
	}
	got := lines()
	require.Len(t, got, 1, "thirty failed passes in half a minute logged more than the entry line")
	assert.Equal(t, "error", got[0]["level"])
	assert.EqualValues(t, 0, got[0]["suppressed"])

	for i := 0; i < 60; i++ { // cross the minute boundary
		pass(boom)
		clock = clock.Add(time.Second)
	}
	got = lines()
	require.Len(t, got, 2, "the periodic line did not appear once the minute was up")
	assert.EqualValues(t, 59, got[1]["suppressed"], "the periodic line must say how many failures it swallowed")

	pass(nil)
	got = lines()
	require.Len(t, got, 3)
	assert.Equal(t, "info", got[2]["level"], "recovery is logged once")
	assert.Contains(t, got[2]["message"], "recovered")

	pass(nil)
	assert.Len(t, lines(), 3, "a second complete pass logged a second recovery")

	pass(boom)
	got = lines()
	require.Len(t, got, 4, "a new outage must log on entry again")
	assert.EqualValues(t, 0, got[3]["suppressed"])
}

// A failure streak is per task: another task's failures neither hide nor end it.
func TestFailureLogStateIsPerTask(t *testing.T) {
	logs := captureCoreLogs(t)
	a, _ := newTaskMetrics(t, "a")
	b, _ := newTaskMetrics(t, "b")
	a.RecordPass(context.Background(), errors.New("x"), time.Now(), "a")
	b.RecordPass(context.Background(), errors.New("x"), time.Now(), "b")
	assert.Equal(t, 2, strings.Count(logs.String(), "Maintenance pass failed."))
}

// A cancelled pass neither logs nor ends a streak: shutdown is not a recovery.
func TestACancelledPassDoesNotEndAFailureStreak(t *testing.T) {
	logs := captureCoreLogs(t)
	m, _ := newTaskMetrics(t, "t")
	m.RecordPass(context.Background(), errors.New("x"), time.Now(), "t")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	m.RecordPass(cancelled, nil, time.Now(), "t")
	assert.NotContains(t, logs.String(), "recovered")
	m.RecordPass(context.Background(), nil, time.Now(), "t")
	assert.Contains(t, logs.String(), "recovered", "the streak the cancelled pass left open ends on the next complete one")
}

// Several loops filing on one series each keep their own streak through WithOwnFailureLog:
// one loop's healthy pass neither logs a false recovery nor ends another's streak, and both
// still count on the shared series.
func TestWithOwnFailureLogSharesTheSeriesButNotTheStreak(t *testing.T) {
	logs := captureCoreLogs(t)
	shared, _ := newTaskMetrics(t, "probe")
	failing, healthy := shared.WithOwnFailureLog(), shared.WithOwnFailureLog()
	pass := func(m *PeriodicTaskMetrics, err error) {
		m.RecordPass(context.Background(), err, time.Now(), "probe")
	}
	pass(failing, errors.New("x"))
	pass(healthy, nil)
	pass(failing, errors.New("x"))
	assert.Equal(t, 1, strings.Count(logs.String(), "Maintenance pass failed."),
		"the healthy loop's pass ended the failing loop's streak")
	assert.NotContains(t, logs.String(), "recovered", "a loop that never failed logged a recovery")
	assert.EqualValues(t, 2, testutil.ToFloat64(shared.passes.WithLabelValues(PassFailed)))
	assert.EqualValues(t, 1, testutil.ToFloat64(shared.passes.WithLabelValues(PassComplete)))
	assert.Nil(t, (*PeriodicTaskMetrics)(nil).WithOwnFailureLog())
}

// A task's pass counter is exported from the moment its metrics are built, not from the first
// pass. A CounterVec with no child exports nothing, so without the pre-created outcomes the
// series was absent until a pass landed: rate() over it was empty rather than zero, and a test
// asking "is it registered" raced the task's first pass.
func TestPeriodicTaskPassCounterExistsBeforeAnyPass(t *testing.T) {
	ms := &Microservice{FunctionalArea: "device-management"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	ms.NewPeriodicTaskMetrics("born_at_zero")

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() == "devicechain_devicemanagement_born_at_zero_passes_total" {
			if len(f.GetMetric()) != 5 {
				t.Fatalf("want one zero series per outcome (5), got %d", len(f.GetMetric()))
			}
			for _, m := range f.GetMetric() {
				if m.GetCounter().GetValue() != 0 {
					t.Fatalf("a series born by construction must be zero, got %v", m.GetCounter().GetValue())
				}
			}
			return
		}
	}
	t.Fatal("_passes_total is not exported before the first pass")
}

// Construction and initialization must not advertise a task that never starts.
func TestPassIntervalIsDeclaredOnlyAtStart(t *testing.T) {
	m, reg := newTaskMetrics(t, "declared")
	const interval = 1500 * time.Millisecond
	task := NewPeriodicTask("test-area", "declared", interval,
		func(context.Context) error { return nil }, NewNoOpLifecycleCallbacks(), m)
	read := func() float64 {
		t.Helper()
		families, err := reg.Gather()
		require.NoError(t, err)
		for _, family := range families {
			if family.GetName() == "devicechain_testarea_declared_pass_interval_seconds" {
				require.Len(t, family.Metric, 1)
				assert.Empty(t, family.Metric[0].Label)
				return family.Metric[0].GetGauge().GetValue()
			}
		}
		t.Fatal("declared interval gauge is not registered")
		return 0
	}
	require.True(t, math.IsNaN(read()), "constructed but never started")
	require.NoError(t, task.Initialize(context.Background()))
	require.True(t, math.IsNaN(read()), "initialized but never started")
	require.NoError(t, task.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, task.Stop(context.Background())) })
	assert.Equal(t, 1.5, read())
	copy := m.WithOwnFailureLog()
	copy.SetInterval(2250 * time.Millisecond)
	assert.Equal(t, 2.25, read(), "failure-log copies share the interval gauge")
	assert.NotPanics(t, func() { (*PeriodicTaskMetrics)(nil).SetInterval(time.Second) })
}

func TestNilPeriodicTaskMetricsAreRefused(t *testing.T) {
	assert.PanicsWithValue(t, "core: periodic task \"sweep\" needs pass metrics", func() {
		NewPeriodicTask("test-area", "sweep", time.Minute, func(context.Context) error { return nil },
			NewNoOpLifecycleCallbacks(), nil)
	})
}

// A task that declares a success interval exports it, beside (not instead of) its polling
// interval; one that does not exports no such series at all.
func TestSuccessIntervalIsExportedOnlyWhenDeclared(t *testing.T) {
	read := func(reg *prometheus.Registry, name string) (float64, bool) {
		t.Helper()
		families, err := reg.Gather()
		require.NoError(t, err)
		for _, family := range families {
			if family.GetName() == name {
				require.Len(t, family.Metric, 1)
				return family.Metric[0].GetGauge().GetValue(), true
			}
		}
		return 0, false
	}
	const series = "devicechain_testarea_polled_expected_success_interval_seconds"

	m, reg := newTaskMetrics(t, "polled")
	task := NewPeriodicTask("test-area", "polled", time.Minute,
		func(context.Context) error { return nil }, NewNoOpLifecycleCallbacks(), m,
		WithSuccessInterval(time.Hour))
	v, ok := read(reg, series)
	require.True(t, ok)
	require.True(t, math.IsNaN(v), "declared but not started")
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, task.Stop(context.Background())) })
	v, _ = read(reg, series)
	assert.Equal(t, 3600.0, v)
	v, _ = read(reg, "devicechain_testarea_polled_pass_interval_seconds")
	assert.Equal(t, 60.0, v, "the polling interval is still declared")

	m2, reg2 := newTaskMetrics(t, "polled")
	NewPeriodicTask("test-area", "polled", time.Minute,
		func(context.Context) error { return nil }, NewNoOpLifecycleCallbacks(), m2)
	_, ok = read(reg2, series)
	assert.False(t, ok, "an undeclared task exports no success-interval series")

	assert.Panics(t, func() { WithSuccessInterval(0) })
}

// A struct-literal Microservice has no registry; declaring a success interval must build the
// gauge unregistered, like every other collector, not panic.
func TestSuccessIntervalWithoutARegistryDoesNotPanic(t *testing.T) {
	ms := &Microservice{FunctionalArea: "test-area"}
	require.Nil(t, ms.MetricsRegisterer())
	m := ms.NewPeriodicTaskMetrics("polled")
	var task *PeriodicTask
	require.NotPanics(t, func() {
		task = NewPeriodicTask("test-area", "polled", time.Minute,
			func(context.Context) error { return nil }, NewNoOpLifecycleCallbacks(), m,
			WithSuccessInterval(time.Hour))
	})
	require.NoError(t, task.Initialize(context.Background()))
	require.NoError(t, task.Start(context.Background()))
	require.NoError(t, task.Stop(context.Background()))
	require.NotNil(t, m.success.gauge)
	assert.Equal(t, 3600.0, testutil.ToFloat64(m.success.gauge))
}

// WithOwnFailureLog copies must share the lazily registered gauge: declared through a copy it
// is registered once, visible in the registry, and declaring through two copies does not collide.
func TestSuccessIntervalIsSharedByFailureLogCopies(t *testing.T) {
	m, reg := newTaskMetrics(t, "polled")
	a, b := m.WithOwnFailureLog(), m.WithOwnFailureLog()
	taskA := NewPeriodicTask("test-area", "polled", time.Minute,
		func(context.Context) error { return nil }, NewNoOpLifecycleCallbacks(), a, WithSuccessInterval(time.Hour))
	require.NotPanics(t, func() {
		NewPeriodicTask("test-area", "polled", time.Minute,
			func(context.Context) error { return nil }, NewNoOpLifecycleCallbacks(), b, WithSuccessInterval(time.Hour))
		m.declareSuccessInterval()
	})
	require.NoError(t, taskA.Initialize(context.Background()))
	require.NoError(t, taskA.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, taskA.Stop(context.Background())) })
	families, err := reg.Gather()
	require.NoError(t, err)
	n := 0
	for _, f := range families {
		if f.GetName() == "devicechain_testarea_polled_expected_success_interval_seconds" {
			n++
			require.Len(t, f.Metric, 1)
			assert.Equal(t, 3600.0, f.Metric[0].GetGauge().GetValue())
		}
	}
	assert.Equal(t, 1, n)
	assert.Equal(t, 3600.0, testutil.ToFloat64(m.success.gauge), "the original shares it too")
	for _, copy := range []*PeriodicTaskMetrics{m, a, b, m.WithOwnFailureLog()} {
		copy.setSuccessInterval(2 * time.Hour)
		assert.Equal(t, 7200.0, testutil.ToFloat64(m.success.gauge), "every copy updates the shared gauge")
		m.setSuccessInterval(time.Hour)
	}
}
