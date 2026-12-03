// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package selector

import (
	"strings"
	"testing"
)

func TestLowerValueDigestDialects(t *testing.T) {
	const ea = "EXISTS (SELECT 1 FROM entity_attributes ea WHERE ea.tenant_id = ? AND ea.entity_type = ? AND ea.entity_id = devices.id AND ea.scope = ? AND ea.deleted_at IS NULL AND ea.attr_key = ? AND "
	const digest = "md5(ea.value)::uuid = md5(CAST(? AS text))::uuid AND "
	cases := []struct {
		source, predicate string
		values            []any
		digested          bool
		negated           bool
	}{
		{`attr["key"] == "arid"`, "ea.value_type = 'STRING' AND ea.value = ?", []any{"arid"}, true, false},
		{`"arid" == attr["key"]`, "ea.value_type = 'STRING' AND ea.value = ?", []any{"arid"}, true, false},
		{`attr["key"] == true`, "ea.value_type = 'BOOLEAN' AND ea.value = ?", []any{"true"}, true, false},
		{`attr["key"] == false`, "ea.value_type = 'BOOLEAN' AND ea.value = ?", []any{"false"}, true, false},
		{`!(attr["key"] == "arid")`, "ea.value_type = 'STRING' AND ea.value = ?", []any{"arid"}, true, true},
		{`attr["key"] != "arid"`, "ea.value_type = 'STRING' AND ea.value <> ?", []any{"arid"}, false, false},
		{`attr["key"] != true`, "ea.value_type = 'BOOLEAN' AND ea.value <> ?", []any{"true"}, false, false},
		{`attr["key"] == 1000`, "CASE WHEN ea.value_type IN ('LONG','DOUBLE') THEN ea.value::numeric = ? ELSE FALSE END", []any{int64(1000)}, false, false},
		{`attr["key"] > 1000`, "CASE WHEN ea.value_type IN ('LONG','DOUBLE') THEN ea.value::numeric > ? ELSE FALSE END", []any{int64(1000)}, false, false},
		{`"key" in attr`, "", nil, false, false},
	}
	for _, dialect := range []string{"postgres", "sqlite"} {
		for _, c := range cases {
			t.Run(dialect+"/"+c.source, func(t *testing.T) {
				p := pgParams()
				pred := c.predicate
				values := append([]any{}, c.values...)
				if dialect == "postgres" {
					p.ValueDigest = PostgresValueDigest
					if c.digested {
						pred = strings.Replace(pred, "ea.value = ?", digest+"ea.value = ?", 1)
						values = append(values, c.values[0])
					}
				} else {
					p.NumericCast = sqliteCast
					pred = strings.ReplaceAll(pred, "ea.value::numeric", "CAST(ea.value AS REAL)")
				}
				want := ea + pred + ")"
				if pred == "" {
					want = strings.TrimSuffix(ea, " AND ") + ")"
				}
				if c.negated {
					want = "(NOT " + want + ")"
				}
				sel, err := Compile(c.source, "device")
				if err != nil {
					t.Fatal(err)
				}
				frag, args, err := sel.Lower(p)
				if err != nil {
					t.Fatal(err)
				}
				wantArgs := append([]any{"acme", "device", "SHARED", "key"}, values...)
				if frag != want || !argsEqual(args, wantArgs) || strings.Count(frag, "?") != len(args) {
					t.Fatalf("got %s with %#v; want %s with %#v", frag, args, want, wantArgs)
				}
			})
		}
	}
}

// Force every value to have the same digest while still consuming its bound
// parameter. The real residual must reject the different value; the planted
// control without that residual must return both rows.
func TestValueDigestCollisionKeepsExactMembership(t *testing.T) {
	db, ctx := newOracleDB(t)
	wantID := seedMember(t, db, ctx, "match", oracleTenant, facetSet{"key": {"STRING", "arid"}})
	seedMember(t, db, ctx, "collision", oracleTenant, facetSet{"key": {"STRING", "humid"}})
	sel, err := Compile(`attr["key"] == "arid"`, "device")
	if err != nil {
		t.Fatal(err)
	}
	p := pgParams()
	p.ValueDigest = func(expr string) string { return "('collision' || substr(" + expr + ", 1, 0))" }
	frag, args, err := sel.Lower(p)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uint
	if err := db.WithContext(ctx).Model(&oracleMember{}).Where(frag, args...).Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if !equalIds(ids, []uint{wantID}) {
		t.Fatalf("digest collision changed membership: %v", ids)
	}
	broken := strings.Replace(frag, " AND ea.value = ?", " AND ? IS NOT NULL", 1)
	if broken == frag {
		t.Fatal("negative control did not remove the exact comparison")
	}
	ids = nil
	if err := db.WithContext(ctx).Model(&oracleMember{}).Where(broken, args...).Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("negative control must admit the colliding value: %v", ids)
	}
}
