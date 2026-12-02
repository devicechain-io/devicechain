// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/rdb"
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
// a nested loop between the two sets even without ANALYZE: executing that negative control
// would compare 476 million pairs. Membership joins inside either CTE are unrelated.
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

func TestIntersectSkewAvoidsRepeatedCTEComparisons(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "intersect-skew")
	// The acceptance fixture that exposed the underestimate: four 100,000-member slots
	// and twenty-one 4,761/4,762-member slots, scattered across 500,000 devices. Keep its
	// other attributes too, since their statistics are part of the planner's underestimate.
	p, err := acceptanceProfile(500000)
	f.must(err, "acceptance profile")
	f.must(seedAcceptanceTenant(api, f.ctx, f.tenant, p), "seed skew")
	f.must(api.RDB.Database.Exec("VACUUM ANALYZE devices").Error, "analyze devices")
	f.must(api.RDB.Database.Exec("VACUUM ANALYZE entity_attributes").Error, "analyze attributes")
	smallSlot := len(p.sizes) - 1
	if p.sizes[smallSlot] != 4761 || p.sizes[0] != 100000 {
		t.Fatalf("skew fixture changed: %v", p.sizes)
	}
	for _, slot := range []int{smallSlot, 0} {
		var count int64
		f.must(api.RDB.Database.Raw(`SELECT count(*) FROM entity_attributes WHERE tenant_id = ?
 AND deleted_at IS NULL AND attr_key = 'slot' AND value = ?`, f.tenant, fmt.Sprintf("s-%02d", slot)).Scan(&count).Error, "count fixture")
		if count != int64(p.sizes[slot]) {
			t.Fatalf("slot %d has %d members; want %d", slot, count, p.sizes[slot])
		}
	}
	capture := &intersectCapture{Interface: logger.Discard}
	db := api.RDB.Database.Session(&gorm.Session{Logger: capture})
	observed := model.NewApi(&rdb.RdbManager{Database: db})
	// Published versions from the real API, through the actual seam query and its settings.
	small := model.IntentSeamTarget{GroupToken: fmt.Sprintf("acc-%02d", smallSlot), Version: 1}
	large := model.IntentSeamTarget{GroupToken: "acc-00", Version: 1}
	answer, err := observed.GroupTargetsIntersect(f.ctx, small, large)
	f.must(err, "skew intersection")
	if answer.Rejected || answer.Intersects {
		t.Fatalf("disjoint skew targets: %+v", answer)
	}
	if len(capture.queries) != 1 {
		t.Fatalf("captured %d seam queries; want one", len(capture.queries))
	}
	q := capture.queries[0]
	explainPlan := func(statement string, analyze bool) map[string]any {
		t.Helper()
		prefix := "EXPLAIN (FORMAT JSON) "
		if analyze {
			prefix = "EXPLAIN (ANALYZE, BUFFERS, TIMING OFF, FORMAT JSON) "
		}
		var raw string
		f.must(api.IntentSeam.Run(f.ctx, api.RDB.DB(f.ctx), intentseam.OpIntersect, func(tx *gorm.DB) (bool, error) {
			return false, tx.Raw(prefix + statement).Row().Scan(&raw)
		}), "explain actual seam query")
		var doc []struct {
			Plan map[string]any `json:"Plan"`
		}
		f.must(json.Unmarshal([]byte(raw), &doc), "decode plan")
		if len(doc) != 1 {
			t.Fatalf("unexpected plan: %s", raw)
		}
		t.Logf("analyze=%v: %s", analyze, raw)
		return doc[0].Plan
	}
	bound := 4.0 * (4761 + 100000)
	f.must(checkIntersectComparisons(explainPlan(q, true), bound), "linear CTE comparisons")
	const current = "SELECT ta.id FROM ta INTERSECT SELECT tb.id FROM tb"
	const previous = "SELECT 1 FROM ta WHERE ta.id IN (SELECT tb.id FROM tb)"
	if strings.Count(q, current) != 1 {
		t.Fatalf("the actual seam query no longer contains the set comparison: %s", q)
	}
	control := strings.Replace(q, current, previous, 1)
	if err := checkIntersectComparisons(explainPlan(control, false), bound); err == nil {
		t.Fatal("negative control: the previous IN plan escaped the repeated-CTE-comparison judge")
	} else {
		t.Logf("previous IN form rejected: %v", err)
	}
}
