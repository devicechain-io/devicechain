// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// stubbornRead is a currentTokensRead whose first call IGNORES its context: it blocks until
// released and then answers every ID with "tok" and no error, as a statement that cannot be
// cancelled and finishes late would. Later calls read live from held, the second one after
// waiting on second when that is set.
type stubbornRead struct {
	mu      sync.Mutex
	calls   int
	first   chan struct{} // closed to let the first call return
	second  chan struct{} // when non-nil, the second call waits on it before answering
	held    map[uint]string
	entered chan int // each call's number, as it starts
}

func newStubbornRead() *stubbornRead {
	return &stubbornRead{first: make(chan struct{}), held: map[uint]string{1: "tok"}, entered: make(chan int, 16)}
}

func (s *stubbornRead) read(_ context.Context, _ string, ids []uint) (map[uint]string, error) {
	s.mu.Lock()
	s.calls++
	n, second := s.calls, s.second
	s.mu.Unlock()
	s.entered <- n
	if n == 1 {
		<-s.first // the context is not consulted
		out := map[uint]string{}
		for _, id := range ids {
			out[id] = "tok"
		}
		return out, nil
	}
	if n == 2 && second != nil {
		<-second
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[uint]string{}
	for _, id := range ids {
		if token, ok := s.held[id]; ok {
			out[id] = token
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

// 🔴 A READ THAT IGNORES ITS CANCELLATION DOES NOT HOLD THE TENANT'S QUEUE, AND ITS LATE ANSWER
// ANSWERS NOBODY. The first read stalls and ignores its cancelled context. At the bound its
// check fails (never "current"), and a check queued behind it is answered by a FRESH read, made
// while the stalled one still runs. The device is deleted after the stall began; the stalled
// read then returns late with "tok, no error" before the fresh read answers, and still no check
// is answered "current". Once the stalled read has returned, nothing is left running.
func TestAReadThatIgnoresItsDeadlineIsAbandonedAndItsLateAnswerDiscarded(t *testing.T) {
	baseline := runtime.NumGoroutine()
	stubborn := newStubbornRead()
	stubborn.second = make(chan struct{})
	reads := newDeviceCurrentReads(stubborn.read)
	reads.timeout = 50 * time.Millisecond
	released := false
	t.Cleanup(func() {
		if !released {
			close(stubborn.first)
			close(stubborn.second)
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
	waitEntered(t, stubborn, 2) // B's fresh read started while the first is still stalled

	released = true
	close(stubborn.first) // the abandoned read returns late: "tok", no error
	close(stubborn.second)
	require.Equal(t, checkResult{current: false}, recv(t, b), "B is answered by its own fresh read, not the late one")
	require.Equal(t, checkResult{current: false}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))),
		"the late answer is not kept for anyone either")

	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines left running, %d before", runtime.NumGoroutine(), baseline)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A read that returns its result after the bound has passed is not used even when the result
// and the bound are both ready when the drain looks (it was descheduled past the bound): the
// check fails, never "current". beforeWait holds the drain until the read has returned a
// matching token AND the bound has passed; select would pick either at random, so the case is
// run many times.
func TestAResultReadyAtTheBoundIsNotUsed(t *testing.T) {
	for i := 0; i < 64; i++ {
		returned := make(chan struct{})
		read := func(ctx context.Context, _ string, ids []uint) (map[uint]string, error) {
			<-ctx.Done() // returns only once the bound has passed, with a matching token
			defer close(returned)
			return map[uint]string{ids[0]: "tok"}, nil
		}
		reads := newDeviceCurrentReads(read)
		reads.timeout = time.Millisecond
		reads.beforeWait = func() {
			<-returned
			time.Sleep(time.Millisecond) // let the read's send land in the buffer
		}
		ok, err := reads.check(context.Background(), tenantDevice("acme", 1, "tok"))
		require.ErrorIs(t, err, errDeviceCurrentReadTimedOut, "iteration %d", i)
		require.False(t, ok, "iteration %d", i)
	}
}
