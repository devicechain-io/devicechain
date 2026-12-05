// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/intent"
	"gorm.io/gorm"
)

// The cost ACCEPTANCE of the observation seam at the shipped limits: two tenants, each holding
// intent.MaxObservedDevicesPerTenant devices, every device in exactly one intent target, the
// largest at intent.MaxDevicesPerIntent (acceptanceProfile). At the launch ceiling that is 50
// targets of 10,000 per tenant, so 100 intents observe 1,000,000 devices. TestCostGate* (cost_integration_test.go) measures each statement on one 200,000-device
// tenant; this measures all of them together, as a reconciler at the ceiling would issue them.
//
// DC_IT_INTENT_ACCEPTANCE=1 selects it at the full scale; DC_IT_INTENT_ACCEPTANCE_N=<n> runs the
// same shape with n devices per tenant (the targets scale with it). Without either it SKIPS, never
// passes: a PASS would claim a measurement nothing made (hack/silent-skip-allowlist.txt states
// the skip). DC_IT_INTENT_ACCEPTANCE_REPORT names a directory for results.jsonl and the plans.
//
// What runs, on two device-management processes (two seams, four workers each) while a
// background loop reads devices by token in both tenants:
//
//  1. every intent's UNCHANGED evaluation: standing + digest;
//  2. every intent's CHANGED evaluation: standing + digest + a walk of every page (re-hashed to
//     the digest) + a preview of up to intent.MaxLinesPerReconcile of its devices + readiness;
//  3. quiet: the publish-time overlap check of each tenant's last intent against its others
//     (and against itself, which must intersect), and EXPLAIN of a large and a small digest.
//
// Asserted at every scale: no statement fails (SEAM_BUSY is retried, as the area does), every
// digest and walk counts exactly its target, every intent is evaluated, neither process ever
// holds more than intentseam.MaxConcurrentStatements statements (MaxDigestStatements heavy), and
// no digest examines more than 4 x its tenant's devices. Asserted at the full scale and recorded
// below it: the design's time budgets and the ordinary read's p99 (accBudgets).
//
// The planted controls, which must turn it red: (a) in every run, the same burst of digests on a
// process whose bound is lifted (intentseam.Unbound) must break the bound check, and the run's
// own measurements under nanosecond budgets must break every timed row; (b) with
// DC_IT_INTENT_ACCEPTANCE_PLANT=budget or =unbound the gate itself runs planted and the test FAILS.
//
// Not covered: a churning fleet (the overload row of the design's gate, IL-5's), cold caches, and
// claiming fairness, which is the reconciler's; here both tenants' intents are interleaved on one
// queue and the per-tenant timings are recorded.

const (
	accEnv       = "DC_IT_INTENT_ACCEPTANCE"
	accNEnv      = "DC_IT_INTENT_ACCEPTANCE_N"
	accReportEnv = "DC_IT_INTENT_ACCEPTANCE_REPORT"
	accPlantEnv  = "DC_IT_INTENT_ACCEPTANCE_PLANT"
	accKey       = "setpoint" // the observed key; every device holds a 1,024-byte value (F-small)
	accOthers    = 5          // other SHARED attributes per device
	accWorkers   = 4          // evaluation workers per process
)

type accIntent struct {
	tenant  int // 0 or 1
	slot    int
	size    int
	target  model.IntentSeamTarget
	selName string
}

type accFixture struct {
	api     *model.Api
	ctx     [2]context.Context
	tenant  [2]string
	profile accProfile
	intents []*accIntent // interleaved across the tenants
}

func accSelector(slot int) string { return fmt.Sprintf(`attr["slot"] == "s-%02d"`, slot) }

func seedAcceptance(t *testing.T, p accProfile) *accFixture {
	t.Helper()
	api := newSeamApi(t)
	db := api.RDB.Database
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS public.intentseam_cost_fixture (
		scale text PRIMARY KEY, tenant_a text NOT NULL, tenant_b text NOT NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	// The layout is part of the key: a fixture seeded for other target sizes is not this one.
	key := fmt.Sprintf("acceptance-v1/%d/%d/%dx%d", p.n, accOthers, len(p.sizes), p.sizes[0])
	var found []struct{ TenantA, TenantB string }
	if err := db.Raw(`SELECT tenant_a, tenant_b FROM public.intentseam_cost_fixture WHERE scale = ?`, key).Scan(&found).Error; err != nil {
		t.Fatal(err)
	}
	f := &accFixture{api: api, profile: p}
	if len(found) == 1 {
		f.tenant = [2]string{found[0].TenantA, found[0].TenantB}
	} else {
		stamp := time.Now().UnixNano()
		f.tenant = [2]string{fmt.Sprintf("acc-a-%d", stamp), fmt.Sprintf("acc-b-%d", stamp)}
	}
	for i := range f.tenant {
		f.ctx[i] = fixtureCtx(f.tenant[i])
	}
	if len(found) == 0 {
		start := time.Now()
		for i := range f.tenant {
			if err := seedAcceptanceTenant(api, f.ctx[i], f.tenant[i], p); err != nil {
				t.Fatalf("seed %s: %v", f.tenant[i], err)
			}
		}
		for _, table := range []string{"devices", "entity_attributes"} {
			if err := db.Exec(`VACUUM ANALYZE ` + table).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Exec(`INSERT INTO public.intentseam_cost_fixture (scale, tenant_a, tenant_b) VALUES (?, ?, ?)`,
			key, f.tenant[0], f.tenant[1]).Error; err != nil {
			t.Fatal(err)
		}
		t.Logf("seeded the acceptance fixture %s in %s", key, time.Since(start).Round(time.Second))
	}
	for slot, size := range p.sizes {
		for ti := range f.tenant {
			token := fmt.Sprintf("acc-%02d", slot)
			var v []int32
			if err := db.Raw(`SELECT max(v.version) FROM entity_group_versions v JOIN entity_groups g ON g.id = v.entity_group_id
				WHERE g.tenant_id = ? AND g.token = ?`, f.tenant[ti], token).Scan(&v).Error; err != nil {
				t.Fatal(err)
			}
			if len(v) == 0 || v[0] == 0 {
				t.Fatalf("group %s of %s is missing from the fixture", token, f.tenant[ti])
			}
			f.intents = append(f.intents, &accIntent{tenant: ti, slot: slot, size: size, selName: token,
				target: model.IntentSeamTarget{GroupToken: token, Version: v[0]}})
		}
	}
	return f
}

// accStride scatters each target over the tenant: device g takes the slot of position
// ((g-1) * accStride mod n) + 1, a permutation whenever the stride is coprime with n.
const accStride = 7919

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// seedAcceptanceTenant writes one tenant set-based (INSERT ... SELECT over generate_series, the
// cost fixture's bulk path), then creates and publishes one group per target through the API.
func seedAcceptanceTenant(api *model.Api, ctx context.Context, tenant string, p accProfile) error {
	if gcd(accStride, p.n) != 1 {
		return fmt.Errorf("the stride %d shares a factor with %d; choose another tenant size", accStride, p.n)
	}
	keys := []model.ConfigurationKey{{Key: accKey, ValueType: "STRING"}}
	for pr := 1; pr <= 5; pr++ {
		token := fmt.Sprintf("prof-%d", pr)
		if _, err := api.CreateDeviceProfile(ctx, &model.DeviceProfileCreateRequest{Token: token}); err != nil {
			return err
		}
		if _, err := api.SetDeviceProfileConfigurationDeclaration(ctx, token, keys); err != nil {
			return err
		}
		if _, err := api.PublishDeviceProfile(ctx, token, nil, nil, "acceptance"); err != nil {
			return err
		}
	}
	for ty := 1; ty <= 20; ty++ {
		profile := fmt.Sprintf("prof-%d", (ty-1)%5+1)
		if _, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: fmt.Sprintf("type-%d", ty), ProfileToken: &profile}); err != nil {
			return err
		}
	}
	db := api.RDB.Database
	exec := func(q string, args ...any) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT set_config('devicechain.attr_protocol', '1', true)").Error; err != nil {
				return err
			}
			return tx.Exec(q, args...).Error
		})
	}
	if err := exec(`INSERT INTO devices (created_at, updated_at, tenant_id, token, device_type_id)
		SELECT now(), now(), ?, 'dev-' || g, (SELECT id FROM device_types WHERE tenant_id = ? AND token = 'type-' || ((g % 20) + 1))
		FROM generate_series(1, ?) g`, tenant, tenant, p.n); err != nil {
		return err
	}
	attr := func(key, valueType, valueExpr, join string) error {
		return exec(`INSERT INTO entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
			SELECT now(), now(), d.tenant_id, 'device', d.id, 'SHARED', ?, ?, `+valueExpr+`, now()
			FROM devices d, LATERAL (SELECT substr(d.token, 5)::int AS g) s `+join+`
			WHERE d.tenant_id = ? AND d.token LIKE 'dev-%'`, key, valueType, tenant)
	}
	var ranges []string
	lo := 1
	for slot, size := range p.sizes {
		ranges = append(ranges, fmt.Sprintf("(%d, %d, 's-%02d')", lo, lo+size-1, slot))
		lo += size
	}
	slotJoin := fmt.Sprintf(`JOIN (VALUES %s) r(lo, hi, slot) ON ((s.g - 1)::bigint * %d %% %d) + 1 BETWEEN r.lo AND r.hi`,
		strings.Join(ranges, ", "), accStride, p.n)
	if err := attr("slot", "STRING", `r.slot`, slotJoin); err != nil {
		return err
	}
	if err := attr(accKey, "STRING", fmt.Sprintf(`lpad(s.g::text, %d, 'x')`, intent.MaxIntentValueBytes), ""); err != nil {
		return err
	}
	for o := 1; o <= accOthers; o++ {
		if err := attr(fmt.Sprintf("other-%d", o), "STRING", `'value-' || s.g`, ""); err != nil {
			return err
		}
	}
	dynamic := "dynamic"
	for slot := range p.sizes {
		token, sel := fmt.Sprintf("acc-%02d", slot), accSelector(slot)
		if _, err := api.CreateEntityGroup(ctx, &model.EntityGroupCreateRequest{Token: token, MemberType: "device", MembershipMode: &dynamic, Selector: &sel}); err != nil {
			return err
		}
		if _, err := api.PublishEntityGroup(ctx, token, nil, nil, "acceptance"); err != nil {
			return err
		}
	}
	return nil
}

// accGauge counts one process's seam statements holding a slot, by the seam's own hooks, and
// keeps the peaks. delay holds each statement in its slot that much longer (the control's burst).
type accGauge struct {
	all, heavy, maxAll, maxHeavy atomic.Int64
	delay                        time.Duration
}

func peak(m *atomic.Int64, v int64) {
	for {
		cur := m.Load()
		if v <= cur || m.CompareAndSwap(cur, v) {
			return
		}
	}
}

func (g *accGauge) install(s *intentseam.Seam) {
	heavy := func(op string) bool { return op == intentseam.OpDigest || op == intentseam.OpIntersect }
	intentseam.SetHeldHook(s, func(op string) {
		peak(&g.maxAll, g.all.Add(1))
		if heavy(op) {
			peak(&g.maxHeavy, g.heavy.Add(1))
		}
		if g.delay > 0 {
			time.Sleep(g.delay)
		}
	})
	intentseam.SetReleaseHook(s, func(op string) {
		if heavy(op) {
			g.heavy.Add(-1)
		}
		g.all.Add(-1)
	})
}

func (g *accGauge) pod() accPod { return accPod{maxAll: g.maxAll.Load(), maxHeavy: g.maxHeavy.Load()} }

type accStanding struct{}

func (accStanding) PrincipalStanding(_ context.Context, principals, _ []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, p := range principals {
		out[p] = true
	}
	return out, nil
}

// retryBusy runs one seam call, retrying SEAM_BUSY with backoff as the area does; it returns how
// many times the call was refused busy. Any other error, a timeout included, is returned.
func retryBusy(call func() error) (int, error) {
	busy := 0
	backoff := 10 * time.Millisecond
	deadline := time.Now().Add(10 * time.Minute)
	for {
		err := call()
		var se *intentseam.Error
		if err == nil || !errors.As(err, &se) || se.Code != intentseam.CodeSeamBusy || time.Now().After(deadline) {
			return busy, err
		}
		busy++
		time.Sleep(backoff)
		backoff = min(2*backoff, 500*time.Millisecond)
	}
}

// accRun collects measurements from concurrent workers.
type accRun struct {
	mu        sync.Mutex
	m         accMeasurement
	busy      int
	perTenant [2][]time.Duration // changed evaluations
	// beforeReadiness is each changed evaluation up to its readiness answer, recorded even when
	// readiness then fails, so a readiness failure does not hide what the rest of it cost.
	beforeReadiness []time.Duration
	evaluated       map[*accIntent]int
}

func (r *accRun) add(dst *[]time.Duration, d time.Duration) {
	r.mu.Lock()
	*dst = append(*dst, d)
	r.mu.Unlock()
}

func (r *accRun) fail(format string, a ...any) {
	r.mu.Lock()
	r.m.failures = append(r.m.failures, fmt.Sprintf(format, a...))
	r.mu.Unlock()
}

func (r *accRun) busyAdd(n int) {
	r.mu.Lock()
	r.busy += n
	r.mu.Unlock()
}

// evaluate runs one intent's evaluation on one process. changed adds the walk, the preview and
// readiness to the unchanged evaluation's standing + digest.
func (r *accRun) evaluate(f *accFixture, api *model.Api, in *accIntent, changed bool) {
	ctx := f.ctx[in.tenant]
	start := time.Now()
	stand, err := timedCall(func() error {
		q, err := api.BulkChangeGranteeStanding(ctx, "acceptance-principal")
		if err == nil && (q == nil || !*q) {
			err = fmt.Errorf("standing answered %v", q)
		}
		return err
	})
	if err != nil {
		r.fail("%s/%s standing: %v", f.tenant[in.tenant], in.selName, err)
		return
	}
	r.add(&r.m.standing, stand)
	var d *intentseam.DigestAnswer
	took, err := timedCall(func() error {
		busy, err := retryBusy(func() error {
			var derr error
			d, derr = api.IntentSeam.DigestBounded(ctx, api.RDB.DB(ctx), in.target, accKey, intent.MaxDevicesPerIntent)
			return derr
		})
		r.busyAdd(busy)
		return err
	})
	if err == nil {
		err = checkLoadDigest(d, int64(in.size))
	}
	if err == nil && d.PresentCount != int64(in.size) {
		err = fmt.Errorf("the digest saw %d present values of %d", d.PresentCount, in.size)
	}
	if err != nil {
		r.fail("%s/%s digest: %v", f.tenant[in.tenant], in.selName, err)
		return
	}
	r.add(&r.m.digests, took)
	if !changed {
		r.add(&r.m.unchanged, time.Since(start))
		r.mark(in)
		return
	}
	var rows []intentseam.Row
	var after int64
	walkStart := time.Now()
	for {
		var page *intentseam.PageAnswer
		took, err := timedCall(func() error {
			busy, err := retryBusy(func() error {
				var perr error
				page, perr = api.ConfigurationKeyState(ctx, in.target, accKey, after, intentseam.MaxPageRows)
				return perr
			})
			r.busyAdd(busy)
			return err
		})
		if err == nil && page.Rejected {
			err = fmt.Errorf("page rejected %s: %s", page.Code, page.Reason)
		}
		if err != nil {
			r.fail("%s/%s page after %d: %v", f.tenant[in.tenant], in.selName, after, err)
			return
		}
		r.add(&r.m.pages, took)
		rows = append(rows, page.Rows...)
		if page.NextCursor == 0 {
			break
		}
		after = page.NextCursor
	}
	r.add(&r.m.walks, time.Since(walkStart))
	if len(rows) != in.size || rehashRows(rows) != d.Digest {
		r.fail("%s/%s: a walk of %d rows does not re-hash to the digest of %d members", f.tenant[in.tenant], in.selName, len(rows), in.size)
		return
	}
	tokens := make([]string, 0, min(len(rows), intent.MaxLinesPerReconcile))
	for _, row := range rows[:min(len(rows), intent.MaxLinesPerReconcile)] {
		tokens = append(tokens, row.Token)
	}
	var plan *model.FleetPlan
	took, err = timedCall(func() error {
		busy, err := retryBusy(func() error {
			var perr error
			plan, perr = api.PreviewIntentBulkChange(ctx, model.FleetKindConfigSet,
				&model.FleetConfigSetIntent{Key: accKey, ValueType: "STRING", Value: ptr("v")}, tokens)
			return perr
		})
		r.busyAdd(busy)
		return err
	})
	if err == nil && (plan.Admitted != len(tokens) || plan.Refused != 0) {
		err = fmt.Errorf("planned %d admitted and %d refused of %d", plan.Admitted, plan.Refused, len(tokens))
	}
	if err != nil {
		r.fail("%s/%s preview: %v", f.tenant[in.tenant], in.selName, err)
		return
	}
	r.add(&r.m.previews, took)
	r.add(&r.beforeReadiness, time.Since(start))
	took, err = timedCall(func() error {
		busy, err := retryBusy(func() error {
			ready, rerr := api.IntentBulkChangeReadiness(ctx)
			if rerr == nil && (ready == nil || !*ready) {
				rerr = fmt.Errorf("readiness answered %v; the fixture holds no orphan", ready)
			}
			return rerr
		})
		r.busyAdd(busy)
		return err
	})
	if err != nil {
		r.fail("%s/%s readiness: %v", f.tenant[in.tenant], in.selName, err)
		return
	}
	r.add(&r.m.readiness, took)
	total := time.Since(start)
	r.add(&r.m.changed, total)
	r.add(&r.perTenant[in.tenant], total)
	r.mark(in)
}

func (r *accRun) mark(in *accIntent) {
	r.mu.Lock()
	r.evaluated[in]++
	r.mu.Unlock()
}

func timedCall(f func() error) (time.Duration, error) {
	start := time.Now()
	err := f()
	return time.Since(start), err
}

// rehashRows is rehash without a *testing.T, for a worker goroutine: a row core/intent refuses
// hashes to the empty string, which no digest equals.
func rehashRows(rows []intentseam.Row) string {
	h := intent.NewObservationHasher()
	for _, r := range rows {
		if err := h.Add(intent.Row{DeviceID: r.DeviceID, Token: r.Token, DeclaredValueType: r.DeclaredValueType,
			Present: r.Present, ValueType: r.ValueType, ValueDigest: r.ValueDigest}); err != nil {
			return ""
		}
	}
	return h.Sum()
}

// phase runs one evaluation of every intent across the processes' workers.
func (r *accRun) phase(f *accFixture, pods []*model.Api, workers int, changed bool) time.Duration {
	queue := make(chan *accIntent, len(f.intents))
	for _, in := range f.intents {
		queue <- in
	}
	close(queue)
	start := time.Now()
	var wg sync.WaitGroup
	for _, pod := range pods {
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for in := range queue {
					r.evaluate(f, pod, in, changed)
				}
			}()
		}
	}
	wg.Wait()
	return time.Since(start)
}

// reader is the ordinary device read, by token, alternating tenants, until stop is closed.
func reader(f *accFixture, api *model.Api, stop <-chan struct{}, failed func(error)) []time.Duration {
	var out []time.Duration
	for i := 0; ; i++ {
		select {
		case <-stop:
			return out
		default:
		}
		ti := i % 2
		token := fmt.Sprintf("dev-%d", (i*7+1)%f.profile.n+1)
		start := time.Now()
		found, err := api.DevicesByToken(f.ctx[ti], []string{token})
		out = append(out, time.Since(start))
		if err == nil && len(found) != 1 {
			err = fmt.Errorf("device %s of %s: found %d", token, f.tenant[ti], len(found))
		}
		if err != nil {
			failed(err)
			return out
		}
	}
}

func acceptanceScale(t *testing.T) (accProfile, bool) {
	n := 0
	if os.Getenv(accEnv) != "" {
		n = intent.MaxObservedDevicesPerTenant
	}
	if v := os.Getenv(accNEnv); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil {
			t.Fatalf("%s=%q is not a number", accNEnv, v)
		}
	}
	if n == 0 {
		return accProfile{}, false
	}
	p, err := acceptanceProfile(n)
	if err != nil {
		t.Fatalf("%s: %v", accNEnv, err)
	}
	return p, true
}

func TestCostAcceptance(t *testing.T) {
	p, ok := acceptanceScale(t)
	if !ok {
		t.Skip("not measured: the cost acceptance (two tenants at the observed-device ceiling, the largest intents at the per-intent ceiling) runs only with " +
			accEnv + "=1 (or " + accNEnv + "=<devices per tenant>); the nightly intent-cost job sets it")
	}
	plant := os.Getenv(accPlantEnv)
	if plant != "" && plant != "budget" && plant != "unbound" {
		t.Fatalf("%s=%q; want budget or unbound", accPlantEnv, plant)
	}
	rep := &costReport{dir: os.Getenv(accReportEnv)}
	if err := judgeHost(t, rep, "acceptance"); err != nil && p.full {
		t.Fatal(err)
	}
	f := seedAcceptance(t, p)
	run := &accRun{evaluated: map[*accIntent]int{}}
	run.m.n, run.m.plannedIntents = p.n, len(f.intents)

	// Two processes, each its own seam; the reader is a third, whose seam is idle.
	workers := accWorkers
	var gauges []*accGauge
	var pods []*model.Api
	for range 2 {
		api := newSeamApi(t)
		api.PrincipalStanding = accStanding{}
		if plant == "unbound" {
			intentseam.Unbound(api.IntentSeam)
			workers = 2 * accWorkers
		}
		g := &accGauge{}
		g.install(api.IntentSeam)
		gauges, pods = append(gauges, g), append(pods, api)
	}
	readerApi := newSeamApi(t)

	// The quiet baseline of the ordinary read, then warm every target once (a warm gate, as the
	// cost gate is).
	window := 5 * time.Second
	if p.full {
		window = 15 * time.Second
	}
	var readErr atomic.Pointer[error]
	failedRead := func(err error) { readErr.CompareAndSwap(nil, &err) }
	stop := make(chan struct{})
	go func() { time.Sleep(window); close(stop) }()
	before := reader(f, readerApi, stop, failedRead)
	warm := &accRun{evaluated: map[*accIntent]int{}}
	warm.phase(f, pods[:1], 1, false)
	if len(warm.m.failures) > 0 {
		t.Fatalf("warming: %v", warm.m.failures)
	}
	for _, g := range gauges {
		g.maxAll.Store(0)
		g.maxHeavy.Store(0)
	}

	// The load: both phases, with the reader running throughout.
	stop = make(chan struct{})
	duringCh := make(chan []time.Duration, 1)
	go func() { duringCh <- reader(f, readerApi, stop, failedRead) }()
	unchangedWall := run.phase(f, pods, workers, false)
	changedWall := run.phase(f, pods, workers, true)
	close(stop)
	during := <-duringCh
	if e := readErr.Load(); e != nil {
		run.fail("the ordinary read failed: %v", *e)
	}
	for in, n := range run.evaluated {
		if n == 2 {
			run.m.evaluatedIntents++
		} else {
			run.fail("%s/%s was evaluated %d of 2 times", f.tenant[in.tenant], in.selName, n)
		}
	}
	for _, g := range gauges {
		run.m.pods = append(run.m.pods, g.pod())
	}
	run.m.readBefore, run.m.readDuring = p99Of(before), p99Of(during)

	// Quiet: the publish-time overlap checks and the digest plans.
	for ti := range f.tenant {
		var mine []*accIntent
		for _, in := range f.intents {
			if in.tenant == ti {
				mine = append(mine, in)
			}
		}
		last := mine[len(mine)-1]
		for _, other := range mine {
			var x *intentseam.IntersectAnswer
			took, err := timedCall(func() error {
				var ierr error
				x, ierr = pods[0].GroupTargetsIntersect(f.ctx[ti], last.target, other.target)
				return ierr
			})
			want := other == last
			if err == nil && (x.Rejected || x.Intersects != want) {
				err = fmt.Errorf("answered %+v; want intersects %v", x, want)
			}
			if err != nil {
				run.fail("%s: %s against %s: %v", f.tenant[ti], last.selName, other.selName, err)
				continue
			}
			run.m.intersects = append(run.m.intersects, took)
		}
		for _, in := range []*accIntent{mine[0], last} {
			q, args, err := intentseam.DigestSQLBounded(f.tenant[ti], accKey, accSelector(in.slot), intent.MaxDevicesPerIntent)
			if err != nil {
				t.Fatal(err)
			}
			for _, pageCost := range explainPageCosts {
				s := explain(t, f.api.RDB.Database, f.ctx[ti], q, args, pageCost)
				run.m.rowsExamined = append(run.m.rowsExamined, s.RowsExamined)
				rep.record(t, fmt.Sprintf("acceptance/plan/%c/%s/random-page-cost-%s", 'a'+ti, in.selName, pageCost), map[string]any{"members": in.size, "randomPageCost": pageCost,
					"executionMs": s.ExecutionMs, "rowsExamined": s.RowsExamined, "buffers": s.Buffers, "tempWritten": s.TempWritten}, s.Plan)
			}
		}
	}

	budgets := designBudgets()
	if plant == "budget" {
		budgets = plantedBudgets()
	}
	hard, timed := run.m.verdict(budgets)
	stats := func(ds []time.Duration) map[string]any {
		if len(ds) == 0 {
			return map[string]any{"n": 0}
		}
		s := append([]time.Duration(nil), ds...)
		sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
		return map[string]any{"n": len(s), "p50Ms": ms(s[len(s)/2]), "p99Ms": ms(s[len(s)*99/100]), "maxMs": ms(s[len(s)-1])}
	}
	worstInterval := int64(0)
	for _, d := range run.m.changed {
		worstInterval = max(worstInterval, intent.EffectiveIntervalSeconds(intent.MinIntervalSeconds, d))
	}
	rep.record(t, "acceptance/summary", map[string]any{
		"devicesPerTenant": p.n, "intents": len(f.intents), "targetSizes": p.sizes, "full": p.full, "plant": plant,
		"unchangedPhaseMs": unchangedWall.Milliseconds(), "changedPhaseMs": changedWall.Milliseconds(),
		"digest": stats(run.m.digests), "unchanged": stats(run.m.unchanged), "changed": stats(run.m.changed),
		"changedBeforeReadiness": stats(run.beforeReadiness), "changedTenantA": stats(run.perTenant[0]), "changedTenantB": stats(run.perTenant[1]),
		"page": stats(run.m.pages), "walk": stats(run.m.walks), "preview": stats(run.m.previews),
		"readiness": stats(run.m.readiness), "standing": stats(run.m.standing), "intersect": stats(run.m.intersects),
		"readBefore": stats(before), "readDuring": stats(during),
		"pods": []map[string]int64{{"maxAll": run.m.pods[0].maxAll, "maxHeavy": run.m.pods[0].maxHeavy},
			{"maxAll": run.m.pods[1].maxAll, "maxHeavy": run.m.pods[1].maxHeavy}},
		"seamBusyRetries": run.busy, "rowsExamined": run.m.rowsExamined,
		"worstEffectiveIntervalSeconds": worstInterval, "hard": hard, "timed": timed,
	}, nil)
	for _, h := range hard {
		t.Error(h)
	}
	for _, tm := range timed {
		if p.full || plant == "budget" {
			t.Error(tm)
		} else {
			t.Logf("over budget, recorded (asserted at the full scale): %s", tm)
		}
	}

	// The planted controls, in every run. (1) The budget control over this run's own numbers.
	if _, red := run.m.verdict(plantedBudgets()); len(red) != 8 {
		t.Errorf("control: nanosecond budgets flagged %d of 8 timed rows over this run's measurements: %v", len(red), red)
	}
	// (2) The bound control: the same burst of digests, each held in its slot a moment, on a
	// bounded process and on one whose bound is lifted. The bounded one must stay inside it; the
	// lifted one must break the gate's bound check, or the check cannot see the bound go.
	burst := func(unbound bool) accPod {
		api := newSeamApi(t)
		if unbound {
			intentseam.Unbound(api.IntentSeam)
		}
		g := &accGauge{delay: 200 * time.Millisecond}
		g.install(api.IntentSeam)
		small := f.intents[len(f.intents)-1]
		gate := make(chan struct{})
		var wg sync.WaitGroup
		for range 2 * intentseam.MaxConcurrentStatements {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				if _, err := retryBusy(func() error {
					ctx := f.ctx[small.tenant]
					_, err := api.IntentSeam.DigestBounded(ctx, api.RDB.DB(ctx), small.target, accKey, intent.MaxDevicesPerIntent)
					return err
				}); err != nil {
					t.Errorf("control burst: %v", err)
				}
			}()
		}
		close(gate)
		wg.Wait()
		return g.pod()
	}
	bounded, lifted := burst(false), burst(true)
	judge := func(pod accPod) []string {
		m := passingMeasurement()
		m.pods = []accPod{pod}
		h, _ := m.verdict(designBudgets())
		return h
	}
	rep.record(t, "acceptance/control-bound", map[string]any{
		"boundedMaxAll": bounded.maxAll, "boundedMaxHeavy": bounded.maxHeavy, "liftedMaxAll": lifted.maxAll, "liftedMaxHeavy": lifted.maxHeavy,
		"boundedFindings": judge(bounded), "liftedFindings": judge(lifted)}, nil)
	if h := judge(bounded); len(h) != 0 {
		t.Errorf("control: the bounded burst broke the bound: %v", h)
	}
	if h := judge(lifted); len(h) == 0 {
		t.Errorf("control: a process with its bound lifted held %d statements (%d heavy) and the gate stayed green",
			lifted.maxAll, lifted.maxHeavy)
	}
}
