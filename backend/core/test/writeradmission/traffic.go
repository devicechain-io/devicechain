// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package writeradmission

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Traffic is one kind of live transaction, repeated without a pause by Writers
// sessions until the test stops it.
type Traffic struct {
	Name    string
	Writers int
	Write   func(tx *gorm.DB, writer, n int) error
}

// Chunks is how many 500-row inserts a batch makes. DC_IT_BATCH_CHUNKS=20 measures the
// largest batch the platform accepts.
func Chunks() int {
	if n, err := strconv.Atoi(os.Getenv("DC_IT_BATCH_CHUNKS")); err == nil && n > 0 {
		return n
	}
	return 4
}

// span is one writer transaction. Its statements have run at ran; from there to end
// is its COMMIT.
type span struct{ start, ran, end time.Time }

// InstallUnderTraffic runs the real migration while every kind of traffic goes on.
// busy names the tables on which the writers overlap so tightly that a moment
// without one is rare. The installation must finish, no writer may fail, and none may
// be held up for longer than the installer's longest wait allows. It logs each kind's
// latency before and during the installation.
//
// A writer is judged on the time to run its statements, which is where a lock holds it
// up. Its COMMIT is a flush to disk and can stall for seconds on a slow one. The
// longest COMMIT seen during the installation is added to the allowance instead, since
// the installer commits to the same disk while it holds its lock. A wait that only a
// COMMIT can meet (a deferred trigger) would therefore go unnoticed.
func InstallUnderTraffic(t *testing.T, db *gorm.DB, migrate func() error, check func(*gorm.DB) error, busy []string, traffic []Traffic) {
	t.Helper()
	checkMajor(t, db)
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() { stop(); wg.Wait() }()
	var mu sync.Mutex
	spans := make([][]span, len(traffic))
	var failed error
	for i, kind := range traffic {
		for w := range kind.Writers {
			wg.Go(func() {
				for n := 0; ctx.Err() == nil; n++ {
					s := span{start: time.Now()}
					err := db.Transaction(func(tx *gorm.DB) error {
						defer func() { s.ran = time.Now() }()
						return kind.Write(tx, w, n)
					})
					s.end = time.Now()
					if s.ran.IsZero() { // BEGIN failed
						s.ran = s.end
					}
					mu.Lock()
					spans[i] = append(spans[i], s)
					if err != nil && failed == nil {
						failed = fmt.Errorf("%s: %w", kind.Name, err)
					}
					mu.Unlock()
					if err != nil {
						return
					}
				}
			})
		}
	}
	time.Sleep(time.Second)
	begin := time.Now()
	for _, table := range busy {
		held := 0
		for range 100 {
			var writers int
			require.NoError(t, db.Raw(`SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid=l.relation
 WHERE c.relname=? AND l.database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND l.granted AND l.mode='RowExclusiveLock'`, table).Scan(&writers).Error)
			held += min(writers, 1)
			time.Sleep(10 * time.Millisecond)
		}
		t.Logf("%s was being written in %d of 100 samples", table, held)
		mu.Lock()
		require.NoError(t, failed)
		mu.Unlock()
		require.GreaterOrEqual(t, held, 80, "%s is not under sustained traffic", table)
	}
	time.Sleep(time.Duration(Chunks()) * 500 * time.Millisecond) // whole batches fit in the time before

	start := time.Now()
	err := migrate()
	end := time.Now()
	time.Sleep(200 * time.Millisecond)
	stop()
	wg.Wait()
	t.Logf("installed in %s: %v", end.Sub(start).Round(time.Millisecond), err)
	var flush time.Duration
	for _, kind := range spans {
		for _, s := range kind {
			if s.end.After(start) && s.start.Before(end) {
				flush = max(flush, s.end.Sub(s.ran))
			}
		}
	}
	t.Logf("longest COMMIT during the installation: %s", flush.Round(100*time.Microsecond))
	for i, kind := range traffic {
		var before, during []time.Duration
		for _, s := range spans[i] {
			switch {
			case s.start.After(begin) && s.end.Before(start):
				before = append(before, s.ran.Sub(s.start))
			case s.end.After(start) && s.start.Before(end):
				during = append(during, s.ran.Sub(s.start))
			}
		}
		require.NotEmpty(t, before, kind.Name)
		require.NotEmpty(t, during, kind.Name)
		t.Logf("%s: before %s; during %s", kind.Name, latencies(before), latencies(during))
		// A pod's 75 s lock allowance escalates halfway through, or sooner
		// for a shorter caller deadline. Allow queued writers to drain.
		stall := 3 * time.Second
		if end.Sub(start) > 75*time.Second/2 {
			stall = 10 * time.Second
		}
		require.Less(t, slices.Max(during), 2*slices.Max(before)+stall+flush, kind.Name)
	}
	require.NoError(t, failed, "a writer failed during the installation")
	require.NoError(t, err)
	require.NoError(t, check(db))
}

func latencies(d []time.Duration) string {
	slices.Sort(d)
	at := func(p float64) time.Duration {
		return d[int(p*float64(len(d)-1))].Round(100 * time.Microsecond)
	}
	return fmt.Sprintf("n=%d p50=%s p99=%s max=%s", len(d), at(.5), at(.99), at(1))
}
