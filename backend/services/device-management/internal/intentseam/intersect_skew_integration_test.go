// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type intersectCapture struct {
	logger.Interface
	queries []string
}

func (c *intersectCapture) LogMode(logger.LogLevel) logger.Interface { return c }

func (c *intersectCapture) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	q, _ := fc()
	if strings.HasPrefix(q, "WITH ta AS MATERIALIZED") {
		c.queries = append(c.queries, q)
	}
}

func intersectPlanChildren(n map[string]any) []map[string]any {
	var out []map[string]any
	if plans, ok := n["Plans"].([]any); ok {
		for _, p := range plans {
			if child, ok := p.(map[string]any); ok {
				out = append(out, child)
			}
		}
	}
	return out
}

// Unlike rowsExamined, this judge includes materialized CTEs and intermediate joins. Reject
// a nested loop between the two sets even without ANALYZE: it compares every member of one
// with every member of the other. Membership joins inside either CTE are unrelated.
func checkIntersectComparisons(n map[string]any, bound float64) error {
	cteNames := func(root map[string]any) map[string]bool {
		out := map[string]bool{}
		var walk func(map[string]any)
		walk = func(node map[string]any) {
			if name, ok := node["CTE Name"].(string); ok {
				out[name] = true
			}
			for _, p := range intersectPlanChildren(node) {
				walk(p)
			}
		}
		walk(root)
		return out
	}
	var work float64
	var walk func(map[string]any) error
	walk = func(node map[string]any) error {
		if node["Node Type"] == "Nested Loop" {
			names := cteNames(node)
			if names["ta"] && names["tb"] {
				return fmt.Errorf("nested loop repeatedly compares materialized ta and tb")
			}
		}
		if node["Node Type"] == "CTE Scan" {
			if num(node, "Actual Loops") > 1 {
				return fmt.Errorf("CTE %v rescanned %.0f times", node["CTE Name"], num(node, "Actual Loops"))
			}
			work += (num(node, "Actual Rows") + num(node, "Rows Removed by Filter")) * num(node, "Actual Loops")
		}
		work += num(node, "Rows Removed by Join Filter") * num(node, "Actual Loops")
		for _, p := range intersectPlanChildren(node) {
			if err := walk(p); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(n); err != nil {
		return err
	}
	if work > bound {
		return fmt.Errorf("CTE/intermediate comparison work %.0f exceeds %.0f", work, bound)
	}
	return nil
}

// cteScanRows is how many rows the CTE scans of an executed plan read, rescans included: for
// the previous IN form's nested loop, the pairs it compared.
func cteScanRows(n map[string]any) float64 {
	var rows float64
	if n["Node Type"] == "CTE Scan" {
		rows += (num(n, "Actual Rows") + num(n, "Rows Removed by Filter")) * num(n, "Actual Loops")
	}
	for _, p := range intersectPlanChildren(n) {
		rows += cteScanRows(p)
	}
	return rows
}

// intersectSkewDevices sizes the fixture: the acceptance fixture's skew (four targets at a fifth
// of the tenant, twenty-one sharing the rest) at 1/50th of its 500,000 devices.
//
// The regression is a PLAN SHAPE, not a scale. A materialized CTE carries the planner's row
// estimate of its selector, and when that estimate is near one row while the target holds
// thousands, the previous `ta.id IN (SELECT tb.id FROM tb)` plans a nested-loop semi join that
// rescans one target once per member of the other. At the acceptance scale an underestimate of
// that size came from the statistics of a 3.5-million-row attribute table; here it comes from
// the cheapest reliable source, two attributes that always agree (a device's slot and its
// region): the planner multiplies their selectivities as if independent, so a target selected on
// both is estimated at about one device. Each target is still selected by the real selector
// lowering, from published group versions, through the seam's real query and settings.
//
// The full scale only multiplied the pairs (4,761 x 100,000) and, in CI's PostgreSQL container,
// exhausted /dev/shm in VACUUM's parallel index pass. The negative control below proves on every
// run that this fixture still reproduces the nested loop with the previous form.
const intersectSkewDevices = 10_000

// intersectSkewManager gives this test an instance database of its own. The plan depends on the
// table statistics, so the package's shared database, where earlier tests leave their tenants'
// rows, would make the planner's choice, and with it the control, depend on test order.
func intersectSkewManager(t *testing.T) *rdb.RdbManager {
	t.Helper()
	port, err := strconv.Atoi(itEnv("DC_IT_PGPORT", "5432"))
	if err != nil {
		t.Fatalf("DC_IT_PGPORT must be numeric: %v", err)
	}
	host, user, pass := itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGUSER", "postgres"), itEnv("DC_IT_PGPASSWORD", "postgres")
	instance := fmt.Sprintf("dcskew%d", time.Now().UnixNano())
	if err := rdbtest.EnsureDatabase(context.Background(), host, port, user, pass, instance, ""); err != nil {
		t.Fatalf("creating the instance database: %v", err)
	}
	m := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "device-management"},
		Migrations:   schema.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type:          "postgres95",
			Configuration: map[string]interface{}{"hostname": host, "port": port, "username": user, "password": pass},
		},
	}
	if err := m.ExecuteInitialize(context.Background()); err != nil {
		t.Fatalf("device-management on a real PostgreSQL: %v", err)
	}
	t.Cleanup(func() {
		if pool, err := m.Database.DB(); err == nil {
			_ = pool.Close()
		}
		if err := seamManager(t).Database.Exec(`DROP DATABASE "` + instance + `" WITH (FORCE)`).Error; err != nil {
			t.Errorf("dropping %s: %v", instance, err)
		}
	})
	return m
}

func TestIntersectSkewAvoidsRepeatedCTEComparisons(t *testing.T) {
	start := time.Now()
	api := model.NewApi(intersectSkewManager(t))
	f := newFleet(t, api, "intersect-skew")
	// The design's acceptance shape (4 targets of a fifth of the tenant, 21 of the rest), fixed
	// here rather than derived from the shipped ceiling: at the launch ceiling the acceptance's
	// targets are all one size, and the regression needs one target far smaller than the other.
	p, err := spreadProfile(intersectSkewDevices, 25, 4, intersectSkewDevices/5)
	f.must(err, "skew profile")
	f.must(seedAcceptanceTenant(api, f.ctx, f.tenant, p), "seed skew")
	smallSlot := len(p.sizes) - 1
	small, large := p.sizes[smallSlot], p.sizes[0]
	if small*10 > large {
		t.Fatalf("skew fixture changed: %v", p.sizes)
	}
	// Every device's region agrees with its slot.
	f.must(api.RDB.Database.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('devicechain.attr_protocol', '1', true)").Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
			SELECT now(), now(), tenant_id, entity_type, entity_id, scope, 'region', value_type, 'r-' || substr(value, 3), now()
			FROM entity_attributes WHERE tenant_id = ? AND attr_key = 'slot' AND deleted_at IS NULL`, f.tenant).Error
	}), "seed regions")
	dynamic := "dynamic"
	for _, slot := range []int{smallSlot, 0} {
		token, sel := fmt.Sprintf("skew-%02d", slot), fmt.Sprintf(`attr["slot"] == "s-%02d" && attr["region"] == "r-%02d"`, slot, slot)
		_, err := api.CreateEntityGroup(f.ctx, &model.EntityGroupCreateRequest{Token: token, MemberType: "device", MembershipMode: &dynamic, Selector: &sel})
		f.must(err, "create "+token)
		_, err = api.PublishEntityGroup(f.ctx, token, nil, nil, "skew")
		f.must(err, "publish "+token)
	}
	// Plain ANALYZE: statistics are all the plan needs, and it allocates no parallel-vacuum
	// shared memory.
	f.must(api.RDB.Database.Exec("ANALYZE devices").Error, "analyze devices")
	f.must(api.RDB.Database.Exec("ANALYZE entity_attributes").Error, "analyze attributes")
	t.Logf("fixture of %d devices seeded and analyzed in %s", p.n, time.Since(start))
	for _, slot := range []int{smallSlot, 0} {
		var count int64
		f.must(api.RDB.Database.Raw(`SELECT count(*) FROM entity_attributes WHERE tenant_id = ?
 AND deleted_at IS NULL AND attr_key = 'region' AND value = ?`, f.tenant, fmt.Sprintf("r-%02d", slot)).Scan(&count).Error, "count fixture")
		if count != int64(p.sizes[slot]) {
			t.Fatalf("region %d has %d members; want %d", slot, count, p.sizes[slot])
		}
	}
	capture := &intersectCapture{Interface: logger.Discard}
	db := api.RDB.Database.Session(&gorm.Session{Logger: capture})
	observed := model.NewApi(&rdb.RdbManager{Database: db})
	// Published versions from the real API, through the actual seam query and its settings.
	answer, err := observed.GroupTargetsIntersect(f.ctx,
		model.IntentSeamTarget{GroupToken: fmt.Sprintf("skew-%02d", smallSlot), Version: 1},
		model.IntentSeamTarget{GroupToken: "skew-00", Version: 1})
	f.must(err, "skew intersection")
	if answer.Rejected || answer.Intersects || answer.OverlapCount != 0 || answer.OverlapCountCapped {
		t.Fatalf("disjoint skew targets: %+v", answer)
	}
	if len(capture.queries) != 1 {
		t.Fatalf("captured %d seam queries; want one", len(capture.queries))
	}
	q := capture.queries[0]
	explainPlan := func(statement string) map[string]any {
		t.Helper()
		var raw string
		f.must(api.IntentSeam.Run(f.ctx, api.RDB.DB(f.ctx), intentseam.OpIntersect, func(tx *gorm.DB) (bool, error) {
			return false, tx.Raw("EXPLAIN (ANALYZE, BUFFERS, TIMING OFF, FORMAT JSON) " + statement).Row().Scan(&raw)
		}), "explain actual seam query")
		var doc []struct {
			Plan map[string]any `json:"Plan"`
		}
		f.must(json.Unmarshal([]byte(raw), &doc), "decode plan")
		if len(doc) != 1 {
			t.Fatalf("unexpected plan: %s", raw)
		}
		t.Logf("%s", raw)
		return doc[0].Plan
	}
	bound := 4.0 * float64(small+large)
	plan := explainPlan(q)
	f.must(checkIntersectComparisons(plan, bound), "linear CTE comparisons")
	t.Logf("INTERSECT: CTE scans read %.0f rows (bound %.0f)", cteScanRows(plan), bound)
	const current = "SELECT ta.id FROM ta INTERSECT SELECT tb.id FROM tb"
	// The previous form keeps the id column the enclosing overlap CTE selects (shared.id), so the
	// substituted statement differs from the shipped one only in how the two sets are compared.
	const previous = "SELECT ta.id FROM ta WHERE ta.id IN (SELECT tb.id FROM tb)"
	if strings.Count(q, current) != 1 {
		t.Fatalf("the actual seam query no longer contains the set comparison: %s", q)
	}
	// The negative control EXECUTES the previous form (small x large pairs is cheap at this size),
	// so it is judged on the work it did, not only on the plan it chose.
	control := explainPlan(strings.Replace(q, current, previous, 1))
	if err := checkIntersectComparisons(control, bound); err == nil {
		t.Fatal("negative control: the previous IN plan escaped the repeated-CTE-comparison judge")
	} else {
		t.Logf("previous IN form rejected: %v", err)
	}
	if pairs := cteScanRows(control); pairs <= bound {
		t.Fatalf("negative control: the previous IN form read only %.0f CTE rows (bound %.0f); the fixture no longer reproduces the underestimate", pairs, bound)
	} else {
		t.Logf("previous IN form: CTE scans read %.0f rows, %.0fx the bound", pairs, pairs/bound)
	}
	t.Logf("done in %s", time.Since(start))
}
