// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"gorm.io/gorm"
)

// stepClock is a clock the test advances by hand.
type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *stepClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func seamCount(op, result string) float64 {
	return testutil.ToFloat64(seamStatements.WithLabelValues(op, result))
}

// The budget fallback of Run, driven deterministically. The driver hands the context's deadline
// to the socket, so a statement can fail with an I/O timeout after the budget is spent while
// ctx.Err() is still nil (the context's timer has not fired yet). The real budget here is an hour,
// so neither the context nor the database can time out: only the controlled clock crossing
// budgetEnd can make the failure the budget's.
func TestAnIOTimeoutAfterTheBudgetIsASeamTimeout(t *testing.T) {
	ioTimeout := &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
	// parentDeadline, when set, gives the caller's context its own deadline (far earlier than
	// the hour budget); parentRef is that context, for a statement that waits for it to end.
	var parentDeadline time.Duration
	var parentRef context.Context
	run := func(t *testing.T, op string, fn func(clock *stepClock, cancelParent context.CancelFunc) error) (error, func(result string) float64) {
		t.Helper()
		db := sqlitetest.OpenMemory(t, nil)
		clock := &stepClock{t: time.Unix(1_700_000_000, 0)}
		s := NewWithBudgets(time.Second, map[string]time.Duration{op: time.Hour}, 0)
		s.now = clock.now
		var parent context.Context
		var cancelParent context.CancelFunc
		if parentDeadline > 0 {
			parent, cancelParent = context.WithTimeout(context.Background(), parentDeadline)
		} else {
			parent, cancelParent = context.WithCancel(context.Background())
		}
		parentRef = parent
		t.Cleanup(cancelParent)
		before := map[string]float64{}
		for _, r := range []string{"ok", "rejected", "timeout", "busy", "error"} {
			before[r] = seamCount(op, r)
		}
		err := s.Run(parent, db, op, func(*gorm.DB) (bool, error) { return false, fn(clock, cancelParent) })
		return err, func(result string) float64 { return seamCount(op, result) - before[result] }
	}
	isTimeout := func(err error) bool {
		var se *Error
		return errors.As(err, &se) && se.Code == CodeSeamTimeout
	}

	t.Run("after the budget", func(t *testing.T) {
		err, delta := run(t, OpPage, func(c *stepClock, _ context.CancelFunc) error {
			c.advance(time.Hour + time.Millisecond)
			return ioTimeout
		})
		if !isTimeout(err) {
			t.Fatalf("an I/O timeout past budgetEnd = %v; want SEAM_TIMEOUT", err)
		}
		if delta("timeout") != 1 || delta("error") != 0 {
			t.Errorf("counters: timeout +%v, error +%v; want +1 and +0", delta("timeout"), delta("error"))
		}
	})
	// The controls: the same I/O error is NOT the budget's when the budget is not spent, or when
	// the caller's own context ended it.
	t.Run("before the budget", func(t *testing.T) {
		err, delta := run(t, OpPage, func(c *stepClock, _ context.CancelFunc) error {
			c.advance(time.Hour - time.Millisecond)
			return ioTimeout
		})
		if err == nil || isTimeout(err) || !errors.Is(err, ioTimeout) {
			t.Fatalf("an I/O timeout inside the budget = %v; want the driver's error unchanged", err)
		}
		if delta("timeout") != 0 || delta("error") != 1 {
			t.Errorf("counters: timeout +%v, error +%v; want +0 and +1", delta("timeout"), delta("error"))
		}
	})
	t.Run("parent cancelled", func(t *testing.T) {
		err, delta := run(t, OpPage, func(c *stepClock, cancelParent context.CancelFunc) error {
			c.advance(time.Hour + time.Millisecond)
			cancelParent()
			return ioTimeout
		})
		if err == nil || isTimeout(err) || !errors.Is(err, ioTimeout) {
			t.Fatalf("a failure after the caller cancelled = %v; want it left as the caller's", err)
		}
		if delta("timeout") != 0 || delta("error") != 1 {
			t.Errorf("counters: timeout +%v, error +%v; want +0 and +1", delta("timeout"), delta("error"))
		}
	})
	// The caller's own DEADLINE, earlier than the budget, is the caller's too: even with the
	// clock past budgetEnd the failure is left as the driver's, not renamed a seam timeout.
	t.Run("parent deadline earlier than the budget", func(t *testing.T) {
		parentDeadline = 20 * time.Millisecond
		t.Cleanup(func() { parentDeadline = 0 })
		err, delta := run(t, OpPage, func(c *stepClock, _ context.CancelFunc) error {
			<-parentRef.Done()
			c.advance(time.Hour + time.Millisecond)
			return ioTimeout
		})
		if !errors.Is(parentRef.Err(), context.DeadlineExceeded) {
			t.Fatalf("the parent ended with %v; want its deadline", parentRef.Err())
		}
		if err == nil || isTimeout(err) || !errors.Is(err, ioTimeout) {
			t.Fatalf("a failure after the caller's earlier deadline = %v; want the driver's error unchanged", err)
		}
		if delta("timeout") != 0 || delta("error") != 1 {
			t.Errorf("counters: timeout +%v, error +%v; want +0 and +1", delta("timeout"), delta("error"))
		}
	})
	t.Run("no error", func(t *testing.T) {
		err, delta := run(t, OpPage, func(c *stepClock, _ context.CancelFunc) error {
			c.advance(time.Hour + time.Millisecond)
			return nil
		})
		if err != nil || delta("ok") != 1 || delta("timeout") != 0 {
			t.Errorf("a statement that succeeded = %v, ok +%v, timeout +%v", err, delta("ok"), delta("timeout"))
		}
	})
}
