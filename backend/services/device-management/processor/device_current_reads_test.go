// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// scriptedTokens is a currentTokensRead over a table the test edits. Each read is recorded
// (tenant, the context's tenant, the IDs named) and, when gate is set, waits on it after taking
// its snapshot of the table, so a test can act while a read is in flight.
type scriptedTokens struct {
	mu    sync.Mutex
	rows  map[string]map[uint]string // tenant -> id -> token
	reads []scriptedRead
	err   error
	// gate, when set, holds the reads of gateTenant ("" for any tenant).
	gate       chan struct{}
	gateTenant string
	inside     chan struct{}
}

type scriptedRead struct {
	tenant, ctxTenant string
	ids               []uint
}

func newScriptedTokens() *scriptedTokens {
	return &scriptedTokens{rows: map[string]map[uint]string{}}
}

func (s *scriptedTokens) set(tenant string, id uint, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows[tenant] == nil {
		s.rows[tenant] = map[uint]string{}
	}
	s.rows[tenant][id] = token
}

func (s *scriptedTokens) remove(tenant string, id uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows[tenant], id)
}

func (s *scriptedTokens) read(ctx context.Context, tenant string, ids []uint) (map[uint]string, error) {
	s.mu.Lock()
	ctxTenant, _ := core.TenantFromContext(ctx)
	s.reads = append(s.reads, scriptedRead{tenant: tenant, ctxTenant: ctxTenant, ids: append([]uint(nil), ids...)})
	out := map[uint]string{}
	for _, id := range ids {
		if token, ok := s.rows[tenant][id]; ok {
			out[id] = token
		}
	}
	err, gate, inside := s.err, s.gate, s.inside
	if s.gateTenant != "" && s.gateTenant != tenant {
		gate = nil
	}
	s.mu.Unlock()
	if gate != nil {
		// The snapshot is taken: what changes now is not in this read's answer.
		inside <- struct{}{}
		<-gate
	}
	return out, err
}

func (s *scriptedTokens) holdNextRead() { s.holdNextReadOf("") }

func (s *scriptedTokens) holdNextReadOf(tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate, s.gateTenant, s.inside = make(chan struct{}), tenant, make(chan struct{}, 1)
}

// release lets the held read answer, and stops holding the reads after it.
func (s *scriptedTokens) release() {
	s.mu.Lock()
	gate := s.gate
	s.gate = nil
	s.mu.Unlock()
	close(gate)
}

func (s *scriptedTokens) recorded() []scriptedRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]scriptedRead(nil), s.reads...)
}

func tenantDevice(tenant string, id uint, token string) *model.Device {
	d := &model.Device{}
	d.ID, d.TenantId, d.Token = id, tenant, token
	return d
}

type checkResult struct {
	current bool
	err     error
}

func (r *deviceCurrentReads) asyncCheck(ctx context.Context, d *model.Device) <-chan checkResult {
	out := make(chan checkResult, 1)
	go func() {
		current, err := r.check(ctx, d)
		out <- checkResult{current, err}
	}()
	return out
}

// waitQueued waits until n checks of the tenant wait behind a running read.
func (r *deviceCurrentReads) waitQueued(t *testing.T, tenant string, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r.mu.Lock()
		q := r.tenants[tenant]
		got := 0
		if q != nil {
			got = len(q.waiting)
		}
		r.mu.Unlock()
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d checks of %q queued, want %d", got, tenant, n)
		}
		runtime.Gosched()
	}
}

func recv(t *testing.T, ch <-chan checkResult) checkResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the check never answered")
		return checkResult{}
	}
}

// 🔴 THE INTERLEAVING THE REVIEW'S FINDING 2 NAMED, FOR THE DESIGN THAT REPLACES THE FENCE: a
// read is in flight with the device still holding its token in its snapshot, the delete
// commits, and THEN an event of that device is checked. The reviewed memo let that check be
// answered by what was read before the delete; here it must wait for the next read, which
// starts after it asked and sees the delete. The first check, asked before the delete, keeps
// the answer of its own read, exactly as a per-event read that ran just before the delete did.
func TestACheckAskedDuringAReadIsAnsweredOnlyByTheNextRead(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "tok")
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1

	rows.holdNextRead()
	before := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	<-rows.inside // the first read has its snapshot: the device holds its token

	rows.remove("acme", 1) // the delete commits
	after := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	reads.waitQueued(t, "acme", 1)
	rows.release()

	require.Equal(t, checkResult{current: true}, recv(t, before), "asked before the delete")
	require.Equal(t, checkResult{current: false}, recv(t, after), "asked after the delete")
	require.Len(t, rows.recorded(), 2)
}

// 🔴 THE SAVING: checks that wait together share ONE statement, each device named once. With a
// read held, five more resolvers ask (one device twice); when it ends, one read answers all of
// them.
func TestChecksWaitingTogetherShareOneStatement(t *testing.T) {
	rows := newScriptedTokens()
	for id := uint(1); id <= 6; id++ {
		rows.set("acme", id, "tok")
	}
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1
	rows.holdNextRead()
	first := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	<-rows.inside
	var waiting []<-chan checkResult
	for _, id := range []uint{2, 3, 4, 5, 6, 2} {
		waiting = append(waiting, reads.asyncCheck(context.Background(), tenantDevice("acme", id, "tok")))
	}
	reads.waitQueued(t, "acme", 6)
	rows.release()

	require.Equal(t, checkResult{current: true}, recv(t, first))
	for _, ch := range waiting {
		require.Equal(t, checkResult{current: true}, recv(t, ch))
	}
	got := rows.recorded()
	require.Len(t, got, 2, "seven checks, two statements")
	require.ElementsMatch(t, []uint{2, 3, 4, 5, 6}, got[1].ids, "each waiting device is named once")
}

func TestQueuedChecksForOneDeviceAnswerTheirOwnTokens(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "blocker")
	rows.set("acme", 2, "old")
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1
	rows.holdNextRead()
	release := sync.OnceFunc(rows.release)
	defer release()

	ctx := t.Context()
	first := reads.asyncCheck(ctx, tenantDevice("acme", 1, "blocker"))
	select {
	case <-rows.inside:
	case <-time.After(10 * time.Second):
		t.Fatal("the first read never started")
	}
	rows.set("acme", 2, "current")
	old := reads.asyncCheck(ctx, tenantDevice("acme", 2, "old"))
	reads.waitQueued(t, "acme", 1)
	current := reads.asyncCheck(ctx, tenantDevice("acme", 2, "current"))
	reads.waitQueued(t, "acme", 2)
	release()

	require.Equal(t, checkResult{current: true}, recv(t, first))
	require.Equal(t, checkResult{current: false}, recv(t, old), "the old token was replaced")
	require.Equal(t, checkResult{current: true}, recv(t, current), "the device still holds the current token")
	got := rows.recorded()
	require.Len(t, got, 2, "the waiting checks share one read")
	require.Equal(t, []uint{2}, got[1].ids, "the shared read names the device once")
}

// A tenant's checks are read with its own tenant in the context and never with another
// tenant's: a read held for one tenant does not hold another's check, which runs its own.
func TestTenantsAreNeverReadTogether(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "tok")
	rows.set("other", 2, "tok")
	reads := newDeviceCurrentReads(rows.read)
	rows.holdNextReadOf("acme")
	acme := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	<-rows.inside

	require.Equal(t, checkResult{current: true}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("other", 2, "tok"))),
		"another tenant's check does not wait on this tenant's read")
	rows.release()
	require.Equal(t, checkResult{current: true}, recv(t, acme))
	for _, r := range rows.recorded() {
		require.Equal(t, r.tenant, r.ctxTenant, "the read runs under its own tenant")
	}
	// The same ID under the wrong tenant is not that tenant's device.
	require.Equal(t, checkResult{current: false}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("other", 1, "tok"))))
}

// A device that no longer exists, or that holds another token now, does not hold this one.
func TestADeviceThatIsGoneOrRetokenedIsNotCurrent(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "renamed")
	reads := newDeviceCurrentReads(rows.read)
	ok, err := reads.check(context.Background(), tenantDevice("acme", 1, "tok"))
	require.NoError(t, err)
	require.False(t, ok, "retokened")
	ok, err = reads.check(context.Background(), tenantDevice("acme", 9, "tok"))
	require.NoError(t, err)
	require.False(t, ok, "gone")
	ok, err = reads.check(context.Background(), tenantDevice("acme", 1, "renamed"))
	require.NoError(t, err)
	require.True(t, ok)
}

// An idle pool pays one read per check, as the per-event read did, and leaves nothing behind.
func TestAnIdlePoolReadsOncePerCheck(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "tok")
	reads := newDeviceCurrentReads(rows.read)
	for i := 0; i < 3; i++ {
		ok, err := reads.check(context.Background(), tenantDevice("acme", 1, "tok"))
		require.NoError(t, err)
		require.True(t, ok)
	}
	require.Len(t, rows.recorded(), 3, "nothing is kept between checks")
	reads.mu.Lock()
	defer reads.mu.Unlock()
	require.Empty(t, reads.tenants)
}

// A failed read fails every check it was answering, never as "current", and the next read is
// made afresh.
func TestAFailedReadFailsItsChecksOnly(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "tok")
	reads := newDeviceCurrentReads(rows.read)
	boom := errors.New("boom")
	rows.err = boom
	ok, err := reads.check(context.Background(), tenantDevice("acme", 1, "tok"))
	require.ErrorIs(t, err, boom)
	require.False(t, ok)
	rows.err = nil
	ok, err = reads.check(context.Background(), tenantDevice("acme", 1, "tok"))
	require.NoError(t, err)
	require.True(t, ok)
}

// A check whose context ends stops waiting, and the queue it was in is still read and given
// up: the next check is answered.
func TestACancelledCheckDoesNotWedgeTheQueue(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "tok")
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1
	rows.holdNextRead()
	first := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	<-rows.inside
	ctx, cancel := context.WithCancel(context.Background())
	gone := reads.asyncCheck(ctx, tenantDevice("acme", 1, "tok"))
	reads.waitQueued(t, "acme", 1)
	cancel()
	require.ErrorIs(t, recv(t, gone).err, context.Canceled)
	rows.release()
	require.Equal(t, checkResult{current: true}, recv(t, first))
	require.Equal(t, checkResult{current: true}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))))
}

// The check that started a read stops waiting when its own context ends, as every other check
// does, while the read it started is still in flight; the read still answers the rest of its
// batch, and the tenant's next check is answered.
func TestTheCheckThatStartedAReadStopsWaitingWhenItsContextEnds(t *testing.T) {
	rows := newScriptedTokens()
	rows.set("acme", 1, "tok")
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1
	rows.holdNextRead()
	ctx, cancel := context.WithCancel(context.Background())
	leader := reads.asyncCheck(ctx, tenantDevice("acme", 1, "tok"))
	<-rows.inside
	follower := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	reads.waitQueued(t, "acme", 1)
	cancel()
	require.ErrorIs(t, recv(t, leader).err, context.Canceled, "the leader is not held by its read")
	rows.release()
	require.Equal(t, checkResult{current: true}, recv(t, follower))
	require.Equal(t, checkResult{current: true}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))))
}

// A failed read fails EVERY check of its batch: none of them is answered "current".
func TestAFailedReadFailsEveryCheckOfItsBatch(t *testing.T) {
	rows := newScriptedTokens()
	for id := uint(1); id <= 3; id++ {
		rows.set("acme", id, "tok")
	}
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1
	rows.holdNextRead()
	first := reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))
	<-rows.inside
	boom := errors.New("boom")
	rows.mu.Lock()
	rows.err = boom // the next read fails
	rows.mu.Unlock()
	second := reads.asyncCheck(context.Background(), tenantDevice("acme", 2, "tok"))
	third := reads.asyncCheck(context.Background(), tenantDevice("acme", 3, "tok"))
	reads.waitQueued(t, "acme", 2)
	rows.release()
	require.Equal(t, checkResult{current: true}, recv(t, first))
	for _, ch := range []<-chan checkResult{second, third} {
		got := recv(t, ch)
		require.ErrorIs(t, got.err, boom)
		require.False(t, got.current)
	}
	require.Len(t, rows.recorded(), 2)
}

// A read that stalls is ended by the read timeout: its checks fail, and the tenant's queue is
// not held by it, so the next check gets a fresh read.
func TestAStalledReadFailsItsChecksAndFreesTheQueue(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	read := func(ctx context.Context, _ string, ids []uint) (map[uint]string, error) {
		mu.Lock()
		calls++
		stall := calls == 1
		mu.Unlock()
		if stall {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return map[uint]string{ids[0]: "tok"}, nil
	}
	reads := newDeviceCurrentReads(read)
	reads.timeout = 50 * time.Millisecond
	handed := make(chan struct{}, 2)
	reads.afterRead = func() { handed <- struct{}{} }
	got := recv(t, reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok")))
	require.ErrorIs(t, got.err, errDeviceCurrentReadTimedOut)
	require.False(t, got.current)
	<-handed // the stalled read has returned, so the tenant is not held as stalled
	require.Equal(t, checkResult{current: true}, recv(t, reads.asyncCheck(context.Background(), tenantDevice("acme", 1, "tok"))))
}

// More checks than one read may name are read in batches of maxDeviceCurrentBatch, in turn,
// and every one of them is answered.
func TestMoreChecksThanOneBatchAreReadInTurn(t *testing.T) {
	const queued = maxDeviceCurrentBatch + 1
	rows := newScriptedTokens()
	for id := uint(0); id <= queued; id++ {
		rows.set("acme", id, "tok")
	}
	reads := newDeviceCurrentReads(rows.read)
	reads.maxPerTenant = 1
	rows.holdNextRead()
	first := reads.asyncCheck(context.Background(), tenantDevice("acme", 0, "tok"))
	<-rows.inside
	var waiting []<-chan checkResult
	for id := uint(1); id <= queued; id++ {
		waiting = append(waiting, reads.asyncCheck(context.Background(), tenantDevice("acme", id, "tok")))
	}
	reads.waitQueued(t, "acme", queued)
	rows.release()
	require.Equal(t, checkResult{current: true}, recv(t, first))
	for _, ch := range waiting {
		require.Equal(t, checkResult{current: true}, recv(t, ch))
	}
	got := rows.recorded()
	require.Len(t, got, 3)
	require.Len(t, got[1].ids, maxDeviceCurrentBatch)
	require.Len(t, got[2].ids, 1)
}

// The model read the resolver uses: one statement, scoped to the tenant it is given, answering
// each existing device's current token.
func TestCurrentDeviceTokensReadsOneTenantInOneStatement(t *testing.T) {
	rig := newCountingResolveRig(t, false, nil)
	other := core.WithTenant(context.Background(), "other")
	devs, err := rig.capi.DevicesByToken(rig.ctx, []string{"dev"})
	require.NoError(t, err)
	require.Len(t, devs, 1)
	foreign := &model.Device{DeviceTypeId: devs[0].DeviceTypeId}
	foreign.Token = "dev"
	mustCreate(t, rig.db.WithContext(other), foreign, "other tenant's device")

	rig.resetCounters()
	tokens, err := rig.api.CurrentDeviceTokens(rig.ctx, "acme", []uint{devs[0].ID, foreign.ID, 999999})
	require.NoError(t, err)
	require.Equal(t, map[uint]string{devs[0].ID: "dev"}, tokens, "another tenant's device and a missing one are absent")
	require.Len(t, rig.statements(), 1)
}

// spinFor busy-waits d, standing in for wall time a resolver or a statement takes. It does not
// sleep: a sleep's granularity on some platforms is coarser than the times modelled here.
func spinFor(d time.Duration) {
	for start := time.Now(); time.Since(start) < d; {
	}
}

// BenchmarkDeviceCurrentReadsPool measures the statements per event of a pool of
// resolution.workers (10, the default) resolvers, each resolving events of distinct devices
// (r40's fleet: 20,000 devices at one event every 833 ms each, so two events of one device are
// never in flight together and nothing is saved by naming a device once). Each event spends
// "work" in the rest of its resolution and then checks its device, whose statement takes
// "read". per-event-read is v1.12 (one statement per check); shared-reads is the pool as wired
// now. The times are modelled, not measured: what the benchmark reports is how many statements
// the same events cost, sqlstmts/op.
func BenchmarkDeviceCurrentReadsPool(b *testing.B) {
	for _, shape := range []struct {
		name             string
		tenants, workers int
	}{{"latency-bound", 1, 10}, {"latency-bound/5-tenants/workers=10", 5, 10}, {"latency-bound/5-tenants/workers=16", 5, 16}} {
		b.Run(shape.name+"/K=1", func(b *testing.B) {
			benchmarkLatencyBoundDeviceCurrentReads(b, shape.tenants, shape.workers, func(r *deviceCurrentReads) { r.maxPerTenant, r.immediateReads = 1, 1 })
		})
		b.Run(shape.name+"/K=2", func(b *testing.B) {
			benchmarkLatencyBoundDeviceCurrentReads(b, shape.tenants, shape.workers, armTwoReads)
		})
		b.Run(shape.name+"/eager", func(b *testing.B) {
			benchmarkLatencyBoundDeviceCurrentReads(b, shape.tenants, shape.workers, armEager)
		})
		b.Run(shape.name+"/coalesced", func(b *testing.B) {
			benchmarkLatencyBoundDeviceCurrentReads(b, shape.tenants, shape.workers, armCoalesced)
		})
	}
	const workers, fleet = 10, 20000
	for _, shape := range []struct{ work, read time.Duration }{
		{100 * time.Microsecond, 250 * time.Microsecond},
		{1 * time.Millisecond, 250 * time.Microsecond},
		{1 * time.Millisecond, 1 * time.Millisecond},
	} {
		for _, shared := range []bool{false, true} {
			arm := "per-event-read"
			if shared {
				arm = "shared-reads"
			}
			b.Run("work="+shape.work.String()+"/read="+shape.read.String()+"/"+arm, func(b *testing.B) {
				var mu sync.Mutex
				statements := 0
				read := func(_ context.Context, _ string, ids []uint) (map[uint]string, error) {
					mu.Lock()
					statements++
					mu.Unlock()
					spinFor(shape.read)
					out := make(map[uint]string, len(ids))
					for _, id := range ids {
						out[id] = "tok"
					}
					return out, nil
				}
				check := func(ctx context.Context, d *model.Device) (bool, error) {
					tokens, err := read(ctx, d.TenantId, []uint{d.ID})
					return tokens[d.ID] == d.Token, err
				}
				if shared {
					check = newDeviceCurrentReads(read).check
				}
				var next sync.Mutex
				n := 0
				take := func() (uint, bool) {
					next.Lock()
					defer next.Unlock()
					if n >= b.N {
						return 0, false
					}
					n++
					return uint(n%fleet) + 1, true
				}
				b.ResetTimer()
				var wg sync.WaitGroup
				for w := 0; w < workers; w++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						for id, ok := take(); ok; id, ok = take() {
							spinFor(shape.work)
							if current, err := check(context.Background(), tenantDevice("acme", id, "tok")); err != nil || !current {
								b.Error("check failed")
								return
							}
						}
					}()
				}
				wg.Wait()
				b.StopTimer()
				b.ReportMetric(float64(statements)/float64(b.N), "sqlstmts/op")
			})
		}
	}
}

// benchmarkLatencyBoundDeviceCurrentReads runs a saturated pod serving tenants in runs of 32
// events each. A finite connection pool and blocking, jittered statement latency let reads
// overlap as they would against a database. The CPU work represents work outside the currency
// check. It reports the statements an event costs, the events checked a second, and the reads
// running at once on average.
func benchmarkLatencyBoundDeviceCurrentReads(b *testing.B, tenants, workers int, arm tokenReadArm) {
	const poolSize = 20
	connections := make(chan struct{}, poolSize)
	var statements atomic.Int64
	var busy atomic.Int64 // nanoseconds of statements, summed
	read := func(ctx context.Context, _ string, ids []uint) (map[uint]string, error) {
		select {
		case connections <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-connections }()
		start := time.Now()
		defer func() { busy.Add(int64(time.Since(start))) }()
		stmt := statements.Add(1)
		latency := 2*time.Millisecond + time.Duration(stmt%5)*250*time.Microsecond
		timer := time.NewTimer(latency)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		tokens := make(map[uint]string, len(ids))
		for _, id := range ids {
			tokens[id] = "tok"
		}
		return tokens, nil
	}
	reads := newDeviceCurrentReads(read)
	reads.setReadCap(deviceCurrentReadCap(workers, poolSize))
	reads.askers = workers
	arm(reads)
	names := make([]string, tenants)
	for i := range names {
		names[i] = fmt.Sprintf("tenant-%d", i)
	}

	b.ResetTimer()
	var pool sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		pool.Go(func() {
			ctx := context.Background()
			for event := worker; event < b.N; event += workers {
				spinFor(10 * time.Microsecond)
				d := tenantDevice(names[(event/32)%tenants], uint(event+1), "tok")
				if current, err := reads.check(ctx, d); !current || err != nil {
					b.Errorf("current = %t, err = %v", current, err)
					return
				}
			}
		})
	}
	pool.Wait()
	b.StopTimer()
	b.ReportMetric(float64(statements.Load())/float64(b.N), "statements/event")
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "events/s")
	b.ReportMetric(float64(busy.Load())/float64(b.Elapsed()), "reads-in-flight")
}
