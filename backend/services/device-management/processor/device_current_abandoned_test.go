// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"

	"github.com/stretchr/testify/require"
)

// stubbornRead is a currentTokensRead whose first call IGNORES its context: it blocks until
// released and then answers every ID with "tok" and no error, as a statement that cannot be
// cancelled and finishes late would. Later calls read live from held.
type stubbornRead struct {
	mu      sync.Mutex
	calls   int
	first   chan struct{} // closed to let the first call return
	held    map[uint]string
	entered chan int // each call's number, as it starts
}

func newStubbornRead() *stubbornRead {
	return &stubbornRead{first: make(chan struct{}), held: map[uint]string{1: "tok"}, entered: make(chan int, 16)}
}

func (s *stubbornRead) read(_ context.Context, _ string, ids []uint) (map[uint]model.CurrentDeviceToken, error) {
	s.mu.Lock()
	s.calls++
	n := s.calls
	s.mu.Unlock()
	s.entered <- n
	if n == 1 {
		<-s.first // the context is not consulted
		out := map[uint]model.CurrentDeviceToken{}
		for _, id := range ids {
			out[id] = model.CurrentDeviceToken{Token: "tok"}
		}
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[uint]model.CurrentDeviceToken{}
	for _, id := range ids {
		if token, ok := s.held[id]; ok {
			out[id] = model.CurrentDeviceToken{Token: token}
		}
	}
	return out, nil
}

func waitEntered(t *testing.T, s *stubbornRead, n int) {
	t.Helper()
	select {
	case got := <-s.entered:
		require.Equal(t, n, got)
	case <-time.After(10 * time.Second):
		t.Fatalf("read %d never started", n)
	}
}

// 🔴 A READ THAT IGNORES ITS CANCELLATION DOES NOT HOLD THE TENANT'S QUEUE, IS NOT JOINED BY
// ANOTHER STATEMENT WHILE IT RUNS, AND ITS LATE ANSWER ANSWERS NOBODY. The first read stalls and
// ignores its cancelled context. At the bound its check fails (never "current"). A check queued
// behind it fails at once with no statement of its own, while the abandoned read still runs. The
// device is deleted during the stall; the abandoned read then returns late with "tok, no error",
// and the next check is answered "not current" by a fresh read. Once the abandoned read has
// returned, nothing is left running.
func TestAReadThatIgnoresItsDeadlineIsAbandonedAndItsLateAnswerDiscarded(t *testing.T) {
	baseline := runtime.NumGoroutine()
	stubborn := newStubbornRead()
	reads := newDeviceCurrentReads(stubborn.read)
	reads.maxPerTenant = 1
	reads.timeout = 50 * time.Millisecond
	handed := make(chan struct{}, 4)
	reads.afterRead = func() { handed <- struct{}{} }
	released := false
	t.Cleanup(func() {
		if !released {
			close(stubborn.first)
		}
	})

	a := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	waitEntered(t, stubborn, 1)
	stubborn.mu.Lock()
	delete(stubborn.held, 1) // the delete commits while the first read is stalled
	stubborn.mu.Unlock()
	b := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))

	got := recv(t, a)
	require.ErrorIs(t, got.err, errDeviceCurrentReadTimedOut, "the stalled read's check fails at the bound")
	require.False(t, got.current)
	got = recv(t, b)
	require.ErrorIs(t, got.err, errDeviceCurrentReadsStalled, "no second statement while the abandoned one runs")
	require.False(t, got.current)
	stubborn.mu.Lock()
	require.Equal(t, 1, stubborn.calls, "the tenant has one statement in flight, stuck or not")
	stubborn.mu.Unlock()

	released = true
	close(stubborn.first) // the abandoned read returns late: "tok", no error
	select {
	case <-handed:
	case <-time.After(10 * time.Second):
		t.Fatal("the abandoned read never returned")
	}
	require.Equal(t, checkResult{current: false}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))),
		"a fresh read answers once the abandoned one has returned; its late answer answered nobody")
	waitEntered(t, stubborn, 2)

	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines left running, %d before", runtime.NumGoroutine(), baseline)
		}
		runtime.Gosched()
	}
}

// The bound is decided by the clock, not by the read's context, whose error is set by a timer
// that can fire late: a result in hand once the deadline has passed is not used, even while
// the context still reports no error. The drain is held (beforeWait) until the read has handed
// on a matching result, and the clock is then moved past the deadline; the context's own
// deadline is an hour away. The control does not move the clock.
func TestAResultInHandAfterTheDeadlineIsNotUsed(t *testing.T) {
	for _, late := range []bool{true, false} {
		read := func(_ context.Context, _ string, ids []uint) (map[uint]model.CurrentDeviceToken, error) {
			return map[uint]model.CurrentDeviceToken{ids[0]: {Token: "tok"}}, nil
		}
		reads := newDeviceCurrentReads(read)
		reads.timeout = time.Hour
		clock := time.Now()
		var mu sync.Mutex
		reads.now = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return clock
		}
		handed := make(chan struct{})
		reads.afterRead = func() { close(handed) }
		reads.beforeWait = func() {
			<-handed
			if late {
				mu.Lock()
				clock = clock.Add(time.Hour)
				mu.Unlock()
			}
		}
		ok, err := reads.checkToken(context.Background(), tenantDevice("acme", 1, "tok"))
		if late {
			require.ErrorIs(t, err, errDeviceCurrentReadTimedOut)
			require.False(t, ok)
		} else {
			require.NoError(t, err)
			require.True(t, ok, "control: a result in hand before the deadline is used")
		}
	}
}

// Abandoned reads across tenants are capped: with maxReads of them still running, every
// tenant's checks fail at once without a statement, and the first abandoned read to return
// lets the next tenant read again.
func TestAbandonedReadsAcrossTenantsAreCapped(t *testing.T) {
	release := map[string]chan struct{}{"t1": make(chan struct{}), "t2": make(chan struct{})}
	var mu sync.Mutex
	called := map[string]int{}
	read := func(_ context.Context, tenant string, ids []uint) (map[uint]model.CurrentDeviceToken, error) {
		mu.Lock()
		called[tenant]++
		mu.Unlock()
		if ch, stall := release[tenant]; stall {
			<-ch // ignores its context
		}
		return map[uint]model.CurrentDeviceToken{ids[0]: {Token: "tok"}}, nil
	}
	reads := newDeviceCurrentReads(read)
	reads.timeout = 20 * time.Millisecond
	reads.maxReads = 2
	handed := make(chan struct{}, 4)
	reads.afterRead = func() { handed <- struct{}{} }
	defer func() {
		for _, ch := range release {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
	}()

	for _, tenant := range []string{"t1", "t2"} {
		got := recv(t, reads.asyncCheck(context.Background(), tenantDevice(tenant, 1, "tok")))
		require.ErrorIs(t, got.err, errDeviceCurrentReadTimedOut, tenant)
	}
	got := recv(t, reads.asyncCheck(context.Background(), tenantDevice("t3", 1, "tok")))
	require.ErrorIs(t, got.err, errDeviceCurrentReadsStalled, "at the cap no tenant starts a statement")
	mu.Lock()
	require.Zero(t, called["t3"])
	mu.Unlock()

	close(release["t1"])
	select {
	case <-handed:
	case <-time.After(10 * time.Second):
		t.Fatal("the abandoned read never returned")
	}
	require.Equal(t, checkResult{current: true}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("t3", 1, "tok"))),
		"below the cap again, the next tenant reads")
}
