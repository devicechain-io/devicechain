// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-microservice/intent"
)

// The cost ACCEPTANCE of the observation seam (TestCostAcceptance, integration-tagged): 50
// intents spread over two tenants, each tenant holding exactly the per-tenant observed ceiling
// and the largest intents exactly the per-intent ceiling, all evaluated under the seam's bound
// while an ordinary device read runs beside them. This file is its arithmetic and its verdict,
// with their negative controls; they need no database, so they run everywhere.

// acceptanceMinIntentsPerTenant is the fewest intents the acceptance gives each of its two
// tenants: the design's 50 intents over two tenants. A tenant gets more when the per-intent
// ceiling needs more targets to reach the observed-device ceiling.
const acceptanceMinIntentsPerTenant = 25

// The acceptance evaluator is integration-tagged. Check its digest dispatch without Postgres.
func TestAcceptanceEvaluatorUsesBoundedDigest(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "acceptance_integration_test.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	bounded := false
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "evaluate" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if method, ok := call.Fun.(*ast.SelectorExpr); ok && method.Sel.Name == "DigestBounded" {
					bounded = true
				}
			}
			return true
		})
	}
	if !bounded {
		t.Fatal("the acceptance evaluator must exercise the explicit observation bound")
	}
}

// accProfile is one tenant's shape: n devices, every one of them in exactly one intent's target,
// the targets' sizes in sizes. At the full scale n is intent.MaxObservedDevicesPerTenant and the
// first sizes are intent.MaxDevicesPerIntent each.
type accProfile struct {
	n     int
	sizes []int
	full  bool
}

// acceptanceProfile derives a tenant of n devices from the shipped limits: as many targets at the
// per-intent ceiling (scaled to n) as leave room for the others, and the rest of the tenant spread
// as evenly as it divides over the remaining intents. A tenant holds acceptanceMinIntentsPerTenant
// intents, or as many as reaching the observed-device ceiling at the per-intent ceiling takes.
//
// At the launch ceiling of 10,000 (n = MaxObservedDevicesPerTenant = 500,000) that is 50 targets
// of 10,000 per tenant: every intent the tenant may hold, at the ceiling, 100 over both tenants.
// At the design's 100,000 it was 4 targets of 100,000 and 21 of 4,761 or 4,762 per tenant.
func acceptanceProfile(n int) (accProfile, error) {
	ceilingTargets := (intent.MaxObservedDevicesPerTenant + intent.MaxDevicesPerIntent - 1) / intent.MaxDevicesPerIntent
	perTenant := max(acceptanceMinIntentsPerTenant, ceilingTargets)
	if perTenant > intent.MaxIntentsPerTenant {
		return accProfile{}, fmt.Errorf("%d intents per tenant exceeds the platform's %d", perTenant, intent.MaxIntentsPerTenant)
	}
	if n > intent.MaxObservedDevicesPerTenant {
		return accProfile{}, fmt.Errorf("a tenant of %d devices is over the %d observed-device ceiling", n, intent.MaxObservedDevicesPerTenant)
	}
	// The ceiling-sized targets scale with n, rounded up so the remainder stays within one of them.
	perBig := int((int64(n)*intent.MaxDevicesPerIntent + intent.MaxObservedDevicesPerTenant - 1) / intent.MaxObservedDevicesPerTenant)
	p, err := spreadProfile(n, perTenant, ceilingTargets-1, perBig)
	p.full = err == nil && n == intent.MaxObservedDevicesPerTenant
	return p, err
}

// spreadProfile lays a tenant of n devices over perTenant targets: big of perBig devices, and the
// rest spread as evenly as it divides over the others, none larger than perBig.
func spreadProfile(n, perTenant, big, perBig int) (accProfile, error) {
	if big < 1 || big >= perTenant {
		return accProfile{}, fmt.Errorf("the limits leave room for %d ceiling-sized targets among %d", big, perTenant)
	}
	if n < perTenant*10 {
		return accProfile{}, fmt.Errorf("a tenant of %d devices cannot hold %d targets of at least 10", n, perTenant)
	}
	rest := n - big*perBig
	small := perTenant - big
	p := accProfile{n: n}
	for range big {
		p.sizes = append(p.sizes, perBig)
	}
	for i := range small {
		size := rest / small
		if i < rest%small {
			size++
		}
		p.sizes = append(p.sizes, size)
	}
	sum := 0
	for _, s := range p.sizes {
		if s < 1 || s > perBig {
			return accProfile{}, fmt.Errorf("a target of %d is outside 1..%d", s, perBig)
		}
		sum += s
	}
	if sum != n {
		return accProfile{}, fmt.Errorf("the targets cover %d of %d devices", sum, n)
	}
	return p, nil
}

func TestAcceptanceProfileIsTheShippedCeiling(t *testing.T) {
	p, err := acceptanceProfile(intent.MaxObservedDevicesPerTenant)
	if err != nil {
		t.Fatal(err)
	}
	if !p.full || len(p.sizes) < acceptanceMinIntentsPerTenant || len(p.sizes) > intent.MaxIntentsPerTenant {
		t.Fatalf("full profile: %+v", p)
	}
	sum, largest := 0, 0
	for _, s := range p.sizes {
		sum += s
		largest = max(largest, s)
	}
	if sum != intent.MaxObservedDevicesPerTenant || largest != intent.MaxDevicesPerIntent {
		t.Errorf("the full profile observes %d devices with a largest target of %d; want %d and %d",
			sum, largest, intent.MaxObservedDevicesPerTenant, intent.MaxDevicesPerIntent)
	}
	// The launch ceiling: every one of a tenant's 50 intents targets 10,000 devices.
	if len(p.sizes) != 50 || p.sizes[0] != 10_000 || p.sizes[49] != 10_000 {
		t.Errorf("full profile sizes %v", p.sizes)
	}
	small, err := acceptanceProfile(20_000)
	if err != nil {
		t.Fatal(err)
	}
	if small.full || small.sizes[0] != 400 || len(small.sizes) != 50 {
		t.Errorf("a 20,000-device tenant: %+v", small)
	}
	// The design's shape at 100,000 per intent, which the skew test still seeds at 10,000 devices.
	design, err := spreadProfile(intent.MaxObservedDevicesPerTenant, 25, 4, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	if design.sizes[0] != 100_000 || design.sizes[3] != 100_000 || design.sizes[4] != 4_762 || design.sizes[24] != 4_761 {
		t.Errorf("design profile sizes %v", design.sizes)
	}
	for _, n := range []int{100, intent.MaxObservedDevicesPerTenant + 1} {
		if _, err := acceptanceProfile(n); err == nil {
			t.Errorf("a %d-device tenant was accepted", n)
		}
	}
}

// accBudgets are the design's numbers for each measured step. A loaded digest gets the
// concurrency row's 10 s, not the quiet 5 s: every digest here runs beside others.
type accBudgets struct {
	digest, unchanged, changed, page, walk, intersect, preview time.Duration
	// readMoved decides whether the ordinary read's p99 moved past its budget.
	readMoved func(before, during time.Duration) bool
}

func designBudgets() accBudgets {
	return accBudgets{
		digest: 10 * time.Second, unchanged: 8 * time.Second, changed: 120 * time.Second,
		page: 500 * time.Millisecond, walk: 60 * time.Second, intersect: 5 * time.Second, preview: 20 * time.Second,
		readMoved: readP99Moved,
	}
}

// plantedBudgets is the budget control: every time budget a nanosecond and any read movement a
// breach, so a gate that compares its measurements at all must go red on every timed row.
func plantedBudgets() accBudgets {
	return accBudgets{digest: 1, unchanged: 1, changed: 1, page: 1, walk: 1, intersect: 1, preview: 1,
		readMoved: func(before, during time.Duration) bool { return during > 0 }}
}

// accPod is one device-management process's peak seam occupancy during the run.
type accPod struct {
	maxAll, maxHeavy int64
}

// accMeasurement is everything one acceptance run measured. Durations are per statement or per
// evaluation, one entry each.
type accMeasurement struct {
	n                                int // devices per tenant
	digests, unchanged, changed      []time.Duration
	pages, walks, intersects         []time.Duration
	previews, readiness, standing    []time.Duration
	readBefore, readDuring           time.Duration // p99
	pods                             []accPod
	rowsExamined                     []float64 // per explained digest
	evaluatedIntents, plannedIntents int
	failures                         []string
}

func maxOf(ds []time.Duration) time.Duration {
	var m time.Duration
	for _, d := range ds {
		m = max(m, d)
	}
	return m
}

func p99Of(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)*99/100]
}

// verdict judges a run. hard are the properties asserted at every scale: no failed statement,
// every intent evaluated, each pod's seam held to its bound, no digest reading more than 4 x the
// tenant. timed are the budgets, asserted at the full scale (and under the budget control) and
// recorded at a smaller one, as the cost gate does.
func (m *accMeasurement) verdict(b accBudgets) (hard, timed []string) {
	hard = append(hard, m.failures...)
	if m.evaluatedIntents != m.plannedIntents {
		hard = append(hard, fmt.Sprintf("%d of %d intents were evaluated", m.evaluatedIntents, m.plannedIntents))
	}
	for i, p := range m.pods {
		if p.maxAll > intentseam.MaxConcurrentStatements || p.maxHeavy > intentseam.MaxDigestStatements {
			hard = append(hard, fmt.Sprintf("pod %d held %d seam statements (%d digests or intersections) at once; the bound is %d (%d)",
				i, p.maxAll, p.maxHeavy, intentseam.MaxConcurrentStatements, intentseam.MaxDigestStatements))
		}
	}
	for _, r := range m.rowsExamined {
		if r > 4*float64(m.n) {
			hard = append(hard, fmt.Sprintf("a digest examined %.0f rows, over 4 x the tenant's %d devices", r, m.n))
		}
	}
	for _, row := range []struct {
		name   string
		ds     []time.Duration
		budget time.Duration
	}{
		{"loaded digest", m.digests, b.digest},
		{"unchanged evaluation (standing + digest)", m.unchanged, b.unchanged},
		{"changed evaluation (standing + digest + walk + preview + readiness)", m.changed, b.changed},
		{"page of 1,000 rows", m.pages, b.page},
		{"walk", m.walks, b.walk},
		{"publish-time intersection", m.intersects, b.intersect},
		{"preview", m.previews, b.preview},
	} {
		if worst := maxOf(row.ds); worst > row.budget {
			timed = append(timed, fmt.Sprintf("the slowest %s took %s; the budget is %s", row.name, worst, row.budget))
		}
	}
	if b.readMoved(m.readBefore, m.readDuring) {
		timed = append(timed, fmt.Sprintf("the ordinary read's p99 moved from %s to %s under the seam's load", m.readBefore, m.readDuring))
	}
	return hard, timed
}

// A measurement inside every budget, the starting point of the controls below.
func passingMeasurement() *accMeasurement {
	ms := time.Millisecond
	return &accMeasurement{
		n: 1000, digests: []time.Duration{900 * ms}, unchanged: []time.Duration{950 * ms}, changed: []time.Duration{9 * time.Second},
		pages: []time.Duration{40 * ms}, walks: []time.Duration{4 * time.Second}, intersects: []time.Duration{200 * ms},
		previews: []time.Duration{2 * time.Second}, readiness: []time.Duration{5 * ms}, standing: []time.Duration{0},
		readBefore: ms, readDuring: ms + ms/10, pods: []accPod{{4, 2}, {3, 2}}, rowsExamined: []float64{3000},
		evaluatedIntents: 50, plannedIntents: 50,
	}
}

func TestAcceptanceVerdictGoesRedOnEachBreach(t *testing.T) {
	hard, timed := passingMeasurement().verdict(designBudgets())
	if len(hard)+len(timed) != 0 {
		t.Fatalf("a passing measurement was judged %v %v", hard, timed)
	}
	for name, c := range map[string]struct {
		plant func(m *accMeasurement)
		hard  bool
		want  string
	}{
		"failure":          {func(m *accMeasurement) { m.failures = []string{"boom"} }, true, "boom"},
		"intent skipped":   {func(m *accMeasurement) { m.evaluatedIntents = 49 }, true, "49 of 50"},
		"bound lifted":     {func(m *accMeasurement) { m.pods[1].maxAll = 5 }, true, "pod 1 held 5"},
		"heavy lifted":     {func(m *accMeasurement) { m.pods[0].maxHeavy = 3 }, true, "pod 0 held 4"},
		"rows":             {func(m *accMeasurement) { m.rowsExamined = append(m.rowsExamined, 4001) }, true, "4001 rows"},
		"digest":           {func(m *accMeasurement) { m.digests = append(m.digests, 11*time.Second) }, false, "loaded digest"},
		"unchanged":        {func(m *accMeasurement) { m.unchanged = append(m.unchanged, 9*time.Second) }, false, "unchanged evaluation"},
		"changed":          {func(m *accMeasurement) { m.changed = append(m.changed, 121*time.Second) }, false, "changed evaluation"},
		"page":             {func(m *accMeasurement) { m.pages = append(m.pages, 501*time.Millisecond) }, false, "page of 1,000"},
		"walk":             {func(m *accMeasurement) { m.walks = append(m.walks, 61*time.Second) }, false, "slowest walk"},
		"intersect":        {func(m *accMeasurement) { m.intersects = append(m.intersects, 6*time.Second) }, false, "intersection"},
		"preview":          {func(m *accMeasurement) { m.previews = append(m.previews, 21*time.Second) }, false, "preview"},
		"read p99 starved": {func(m *accMeasurement) { m.readDuring = 5 * time.Millisecond }, false, "p99 moved"},
	} {
		t.Run(name, func(t *testing.T) {
			m := passingMeasurement()
			c.plant(m)
			hard, timed := m.verdict(designBudgets())
			got := timed
			if c.hard {
				got = hard
			}
			if len(got) != 1 || !strings.Contains(got[0], c.want) {
				t.Errorf("hard %v timed %v; want one %s finding naming %q", hard, timed,
					map[bool]string{true: "hard", false: "timed"}[c.hard], c.want)
			}
		})
	}
}

// The budget control: under the planted budgets every timed row of a passing measurement is red.
func TestAcceptancePlantedBudgetsTurnEveryTimedRowRed(t *testing.T) {
	_, timed := passingMeasurement().verdict(plantedBudgets())
	if len(timed) != 8 {
		t.Errorf("the planted budgets flagged %d of 8 timed rows: %v", len(timed), timed)
	}
}

// minJudgingCPUs is the smallest host on which the FULL-scale cost gate and acceptance judge
// their time budgets. Both put many statement streams in flight at once (the acceptance: two
// processes of four evaluation workers, the ordinary-read loop and every Postgres backend
// serving them; the cost gate's concurrency row: four digests and four walks beside the same
// read), and the read's p99 is measured against its quiet baseline. On a host with fewer CPUs
// than runnable streams the read waits for a CPU, and the gate measures the host's run queue,
// not the seam. The evidence: on 4-vCPU hosted runners the run queue stood at 5-12 and the
// read's p99 moved from ~0.7 ms to 6-7 ms in every full run, while the same code passed on a
// 14-CPU workstation; 12 covers the streams the runs keep in flight.
const minJudgingCPUs = 12

// hostTooSmallToJudge is the verdict on a host of nproc CPUs: nil when the full-scale gate can
// judge there, else the failure. A full-scale run on a smaller host must FAIL, never skip:
// a skipped nightly is green, and green would claim a measurement nothing made.
func hostTooSmallToJudge(nproc int) error {
	if nproc >= minJudgingCPUs {
		return nil
	}
	return fmt.Errorf("host too small to judge: %d CPUs, the full-scale gate needs at least %d "+
		"(fewer CPUs than statement streams in flight, so the time budgets would measure the run queue)", nproc, minJudgingCPUs)
}

func TestHostTooSmallToJudge(t *testing.T) {
	for _, c := range []struct {
		nproc int
		red   bool
	}{{1, true}, {4, true}, {minJudgingCPUs - 1, true}, {minJudgingCPUs, false}, {16, false}} {
		err := hostTooSmallToJudge(c.nproc)
		if (err != nil) != c.red {
			t.Errorf("nproc=%d: got %v, want red=%v", c.nproc, err, c.red)
		}
		if err != nil && !strings.Contains(err.Error(), "host too small to judge") {
			t.Errorf("nproc=%d: the failure must say %q: %v", c.nproc, "host too small to judge", err)
		}
	}
}
