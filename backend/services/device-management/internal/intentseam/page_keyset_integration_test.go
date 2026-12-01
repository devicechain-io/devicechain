// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/schema"
	"gorm.io/gorm"
)

// facetCursorScans returns every plan node that reads the facet member index with the page's
// cursor as part of its index condition, i.e. a range scan that starts at the cursor.
func facetCursorScans(node map[string]any, cursor int64) []map[string]any {
	var out []map[string]any
	idx, _ := node["Index Name"].(string)
	cond, _ := node["Index Cond"].(string)
	bounded := strings.Contains(cond, fmt.Sprintf("(entity_id > '%d'::bigint)", cursor)) || strings.Contains(cond, fmt.Sprintf("(entity_id > %d)", cursor))
	if idx == schema.FacetMemberIndex && bounded {
		out = append(out, node)
	}
	if kids, ok := node["Plans"].([]any); ok {
		for _, k := range kids {
			if m, ok := k.(map[string]any); ok {
				out = append(out, facetCursorScans(m, cursor)...)
			}
		}
	}
	return out
}

// A page reads its facet from the cursor on. The page is a keyset over devices.id, but its
// membership is a semi-join on entity_attributes per selector leaf, and PostgreSQL carries no
// inequality across an equi-join: with the cursor on devices alone, every page read every member
// of the facet value and sorted them (100,000 entries for a page of 1,000 on the 500,000-device
// acceptance fixture). The cursor must reach the facet index as an index condition, which needs
// both halves of the fix: the bound inside the leaf (without it the scan starts at the value's
// first member) and an index ending in entity_id (without it the bound is only a filter).
func TestAPageReadsItsFacetFromTheCursor(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "keyset-plan")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	const n = 20_000
	f.exec(`INSERT INTO devices (created_at, updated_at, tenant_id, token, device_type_id)
		SELECT now(), now(), ?, 'k-' || g, (SELECT id FROM device_types WHERE tenant_id = ? AND token = 't')
		FROM generate_series(1, ?) g`, f.tenant, f.tenant, n)
	// One device in twenty is a member, spread over the tenant's ids.
	f.exec(`INSERT INTO entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
		SELECT now(), now(), d.tenant_id, 'device', d.id, 'SHARED', k.key, 'STRING',
		CASE WHEN k.key = 'zone' AND substr(d.token, 3)::int % 20 = 7 THEN 'quay' WHEN k.key = 'zone' THEN 'east-' || (substr(d.token, 3)::int % 7) ELSE 'v' END, now()
		FROM devices d CROSS JOIN (VALUES ('zone'), ('other')) AS k(key)
		WHERE d.tenant_id = ?`, f.tenant)
	analyze(f)
	var cursor int64
	f.must(api.RDB.Database.Raw(`SELECT percentile_disc(0.5) WITHIN GROUP (ORDER BY entity_id) FROM entity_attributes
		WHERE tenant_id = ? AND attr_key = 'zone' AND value = 'quay'`, f.tenant).Scan(&cursor).Error, "the middle member")

	q, args, err := intentseam.PageSQL(f.tenant, "dim", `attr["zone"] == "quay"`, cursor, 50)
	f.must(err, "the page statement")
	s := explain(t, api.RDB.Database, f.ctx, q, args)
	var doc []struct {
		Plan map[string]any `json:"Plan"`
	}
	f.must(json.Unmarshal(s.Plan, &doc), "the plan")
	if len(facetCursorScans(doc[0].Plan, cursor)) == 0 {
		t.Fatalf("no scan of %s starts at the cursor %d; the page reads its facet from the beginning:\n%s", schema.FacetMemberIndex, cursor, s.Plan)
	}
}

// A keyset walk visits every member once whatever the selector's shape, with the cursor in every
// leaf: the pages, concatenated, hash to the digest, which is computed without it. A negated leaf
// is the one a bound could break (NOT EXISTS of a bounded leaf admits every device before the
// bound), so the shapes cover negation, presence, numeric comparison and both connectives.
//
// Then the same walks while another writer moves devices in and out of every target and adds
// devices: ids still ascend strictly across pages (no row twice), and every device the writer
// never touches is in the walk exactly when it is a member.
func TestAKeysetWalkVisitsEveryMemberOnce(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "keyset-walk")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	const stable, churn = 300, 60
	f.exec(`INSERT INTO devices (created_at, updated_at, tenant_id, token, device_type_id)
		SELECT now(), now(), ?, CASE WHEN g <= ? THEN 's-' ELSE 'c-' END || g, (SELECT id FROM device_types WHERE tenant_id = ? AND token = 't')
		FROM generate_series(1, ?) g`, f.tenant, stable, f.tenant, stable+churn)
	f.exec(`INSERT INTO entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
		SELECT now(), now(), d.tenant_id, 'device', d.id, 'SHARED', a.key, a.vt, a.v, now()
		FROM devices d, LATERAL (SELECT substr(d.token, 3)::int AS g) s,
		LATERAL (VALUES ('zone', 'STRING', CASE WHEN s.g % 3 = 0 THEN 'quay' ELSE 'east' END),
			('power', 'LONG', (s.g % 50)::text),
			('dim', 'LONG', (s.g % 9)::text),
			('tag', 'STRING', CASE WHEN s.g % 7 = 0 THEN 'rare' END)) AS a(key, vt, v)
		WHERE d.tenant_id = ? AND a.v IS NOT NULL`, f.tenant)
	analyze(f)

	selectors := map[string]string{
		"eq":       `attr["zone"] == "quay"`,
		"negated":  `!(attr["zone"] == "quay")`,
		"absent":   `!("tag" in attr)`,
		"numeric":  `attr["power"] < 20`,
		"or":       `attr["zone"] == "quay" || "tag" in attr`,
		"and-not":  `attr["power"] >= 10 && !(attr["tag"] == "rare")`,
		"ne":       `attr["zone"] != "quay"`,
		"presence": `"tag" in attr`,
	}
	versions := map[string]int32{}
	for name, sel := range selectors {
		versions[name] = f.group("g-"+name, sel)
	}

	// Quiet: the walk is the digest's member set, in order, once.
	for name := range selectors {
		rows, _ := f.walk("g-"+name, versions[name], "dim", 7)
		d := f.digest("g-"+name, versions[name], "dim")
		if d.Rejected || int64(len(rows)) != d.MemberCount || rehash(t, rows) != d.Digest {
			t.Fatalf("%s: a walk of %d rows does not hash to the digest of %d members (%+v)", name, len(rows), d.MemberCount, d.Rejection)
		}
	}

	// Who the stable devices are members of, from the selectors' own definitions above.
	var ids []struct {
		ID    int64
		Token string
	}
	f.must(api.RDB.Database.Raw(`SELECT id, token FROM devices WHERE tenant_id = ? AND token LIKE 's-%'`, f.tenant).Scan(&ids).Error, "stable ids")
	stableByID := map[int64]map[string]bool{}
	for _, r := range ids {
		var g int
		fmt.Sscanf(r.Token, "s-%d", &g)
		zone, power, tagged := "east", g%50, g%7 == 0
		if g%3 == 0 {
			zone = "quay"
		}
		stableByID[r.ID] = map[string]bool{
			"eq": zone == "quay", "negated": zone != "quay", "absent": !tagged, "numeric": power < 20,
			"or": zone == "quay" || tagged, "and-not": power >= 10 && !tagged, "ne": zone != "quay", "presence": tagged,
		}
	}

	// Loaded: a writer flips the churn devices' zone and tag and adds devices until the walks end.
	var stop atomic.Bool
	var wg sync.WaitGroup
	var writerErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; !stop.Load(); i++ {
			err := api.RDB.Database.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SELECT set_config('devicechain.attr_protocol', '1', true)").Error; err != nil {
					return err
				}
				if err := tx.Exec(`UPDATE entity_attributes SET value = CASE WHEN value = 'quay' THEN 'east' ELSE 'quay' END
					WHERE tenant_id = ? AND attr_key = 'zone' AND deleted_at IS NULL
					AND entity_id IN (SELECT id FROM devices WHERE tenant_id = ? AND token LIKE 'c-%' AND (id + ?) % 3 = 0)`, f.tenant, f.tenant, i).Error; err != nil {
					return err
				}
				if err := tx.Exec(`UPDATE entity_attributes SET deleted_at = CASE WHEN deleted_at IS NULL THEN now() END
					WHERE tenant_id = ? AND attr_key = 'tag'
					AND entity_id IN (SELECT id FROM devices WHERE tenant_id = ? AND token LIKE 'c-%' AND (id + ?) % 5 = 0)`, f.tenant, f.tenant, i).Error; err != nil {
					return err
				}
				if err := tx.Exec(`INSERT INTO devices (created_at, updated_at, tenant_id, token, device_type_id)
					SELECT now(), now(), ?, ?, (SELECT id FROM device_types WHERE tenant_id = ? AND token = 't')`, f.tenant, fmt.Sprintf("n-%d", i), f.tenant).Error; err != nil {
					return err
				}
				return tx.Exec(`INSERT INTO entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated)
					SELECT now(), now(), ?, 'device', id, 'SHARED', 'zone', 'STRING', 'quay', now() FROM devices WHERE tenant_id = ? AND token = ?`,
					f.tenant, f.tenant, fmt.Sprintf("n-%d", i)).Error
			})
			if err != nil {
				writerErr = err
				return
			}
		}
	}()
	walked := map[string][]intentseam.Row{}
	for name := range selectors {
		rows, page := f.walk("g-"+name, versions[name], "dim", 7)
		if page.Rejected {
			t.Fatalf("%s: rejected under load: %+v", name, page.Rejection)
		}
		walked[name] = rows
	}
	stop.Store(true)
	wg.Wait()
	if writerErr != nil {
		t.Fatalf("the writer: %v", writerErr)
	}
	for name, rows := range walked {
		seen := map[int64]bool{}
		for i, r := range rows {
			if i > 0 && r.DeviceID <= rows[i-1].DeviceID {
				t.Fatalf("%s: device %d follows %d; a keyset walk ascends strictly", name, r.DeviceID, rows[i-1].DeviceID)
			}
			seen[r.DeviceID] = true
		}
		for id, member := range stableByID {
			if member[name] != seen[id] {
				t.Errorf("%s: untouched device %d is a member %v but was walked %v", name, id, member[name], seen[id])
			}
		}
	}
}
