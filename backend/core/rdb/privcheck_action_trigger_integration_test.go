// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Check 11's owner-executed triggers, matched against the write a referential action makes: a
// trigger behind a foreign key's action is refused exactly when that write can fire it. Same
// fixture as privcheck_integration_test.go.
package rdb_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// fxSideTrigger is a SECURITY INVOKER trigger function that runs fxSideEffect, whatever the event.
const fxSideTrigger = `CREATE FUNCTION "fx-area".fx_side_trigger() RETURNS trigger LANGUAGE plpgsql AS ` +
	`$$ BEGIN PERFORM "fx-area".fx_side(); IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END $$`

// fxOn attaches fxSideTrigger to table as trigger fx_side, with the given timing and events, at
// the given level (ROW or STATEMENT).
func fxOn(table, when, level string) string {
	return fmt.Sprintf(`CREATE TRIGGER fx_side %s ON "fx-area".%s FOR EACH %s EXECUTE FUNCTION "fx-area".fx_side_trigger()`,
		when, table, level)
}

// TestVerifyMatchesOwnerExecutedTriggersToTheActionsWrite: a referential action runs one kind of
// write on the referencing table — ON DELETE CASCADE a DELETE, ON DELETE SET NULL / SET DEFAULT
// and every ON UPDATE action an UPDATE of the referencing columns — and only a trigger that write
// fires runs as the owner. Each case is judged twice: by the verify-only start, and by the role's
// own DELETE of the referenced row, which must fire the trigger exactly when the start was
// refused. A refusal with no firing is an over-refusal (the shipped devices pair); a
// firing with no refusal is a fail-open.
func TestVerifyMatchesOwnerExecutedTriggersToTheActionsWrite(t *testing.T) {
	type actionCase struct {
		name    string
		plant   []string // after fxSideEffect and fxSideTrigger; references fx_widgets(id) 900
		rows    []string // rows that make the role's delete of widget 900 reach the plant
		refused string   // the table the refusal names; "" when the start must pass
	}
	setNullChild := `CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, kind int, ` +
		`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL)`
	cascadeChild := `CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, kind int, ` +
		`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE CASCADE)`
	childRow := `INSERT INTO "fx-area".fx_child (id, kind, widget_id) VALUES (1, 1, 900)`
	// generatedKeyCase's BEFORE trigger runs inside the action, as the owner, so its control
	// must see the sentinel written, not merely a permission error.
	const generatedKeyCase = "SET NULL then ON UPDATE CASCADE from a key generated from the column it sets"
	cases := []actionCase{
		// The shipped pair: devices.expected_provisioning_profile_id is ON DELETE SET NULL, and
		// automation_review_guard_device_update is BEFORE UPDATE OF device_type_id on devices.
		{"SET NULL beside BEFORE UPDATE OF another column (the shipped devices pair)",
			[]string{setNullChild, fxOn("fx_child", "BEFORE UPDATE OF kind", "ROW")},
			[]string{childRow}, ""},
		{"SET NULL beside BEFORE UPDATE OF the referencing column",
			[]string{setNullChild, fxOn("fx_child", "BEFORE UPDATE OF widget_id", "ROW")},
			[]string{childRow}, "fx_child"},
		{"SET NULL beside AFTER UPDATE OF another column and the referencing one, per row",
			[]string{setNullChild, fxOn("fx_child", "AFTER UPDATE OF kind, widget_id", "ROW")},
			[]string{childRow}, "fx_child"},
		{"SET NULL beside an UPDATE trigger with no column list, per statement",
			[]string{setNullChild, fxOn("fx_child", "AFTER UPDATE", "STATEMENT")},
			[]string{childRow}, "fx_child"},
		// UPDATE OF a generated column fires when a column it is computed from is set.
		{"SET NULL beside AFTER UPDATE OF a column generated from the referencing one",
			[]string{`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, kind int, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL, ` +
				`twice bigint GENERATED ALWAYS AS (widget_id * 2) STORED)`,
				fxOn("fx_child", "AFTER UPDATE OF twice", "ROW")},
			[]string{childRow}, "fx_child"},
		{"SET DEFAULT beside BEFORE UPDATE OF the referencing column",
			[]string{`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, kind int, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET DEFAULT)`,
				fxOn("fx_child", "BEFORE UPDATE OF widget_id", "ROW")},
			[]string{childRow}, "fx_child"},
		{"SET NULL beside DELETE, INSERT and TRUNCATE triggers",
			[]string{setNullChild,
				fxOn("fx_child", "BEFORE DELETE OR INSERT", "ROW"),
				`CREATE TRIGGER fx_trunc AFTER TRUNCATE ON "fx-area".fx_child EXECUTE FUNCTION "fx-area".fx_side_trigger()`},
			[]string{childRow}, ""},
		{"CASCADE beside BEFORE DELETE, per row",
			[]string{cascadeChild, fxOn("fx_child", "BEFORE DELETE", "ROW")},
			[]string{childRow}, "fx_child"},
		{"CASCADE beside AFTER DELETE, per statement",
			[]string{cascadeChild, fxOn("fx_child", "AFTER DELETE", "STATEMENT")},
			[]string{childRow}, "fx_child"},
		{"CASCADE beside an UPDATE trigger with no column list",
			[]string{cascadeChild, fxOn("fx_child", "BEFORE UPDATE", "ROW")},
			[]string{childRow}, ""},
		{"CASCADE then SET NULL onto UPDATE OF the grandchild's referencing column",
			[]string{cascadeChild,
				`CREATE TABLE "fx-area".fx_grand (id int PRIMARY KEY, ` +
					`child_id int REFERENCES "fx-area".fx_child (id) ON DELETE SET NULL)`,
				fxOn("fx_grand", "BEFORE UPDATE OF child_id", "ROW")},
			[]string{childRow, `INSERT INTO "fx-area".fx_grand (id, child_id) VALUES (1, 1)`}, "fx_grand"},
		{"SET NULL then ON UPDATE CASCADE from the column it sets",
			[]string{`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, kind int, ` +
				`widget_id bigint UNIQUE REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL)`,
				`CREATE TABLE "fx-area".fx_grand (id int PRIMARY KEY, ` +
					`child_widget bigint REFERENCES "fx-area".fx_child (widget_id) ON UPDATE CASCADE)`,
				fxOn("fx_grand", "BEFORE UPDATE OF child_widget", "ROW")},
			[]string{childRow, `INSERT INTO "fx-area".fx_grand (id, child_widget) VALUES (1, 900)`}, "fx_grand"},
		// A key generated from the column the action sets is recomputed with it, and an ON UPDATE
		// action referencing that key follows it.
		{generatedKeyCase,
			[]string{`CREATE TABLE "fx-area".fx_child (id int PRIMARY KEY, kind int, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL, ` +
				`twice bigint GENERATED ALWAYS AS (widget_id * 2) STORED UNIQUE)`,
				`CREATE TABLE "fx-area".fx_grand (id int PRIMARY KEY, ` +
					`child_twice bigint REFERENCES "fx-area".fx_child (twice) ON UPDATE CASCADE)`,
				fxOn("fx_grand", "BEFORE UPDATE", "ROW")},
			[]string{childRow, `INSERT INTO "fx-area".fx_grand (id, child_twice) VALUES (1, 1800)`}, "fx_grand"},
		{"SET NULL then an ON UPDATE CASCADE from a column it does not set",
			[]string{setNullChild,
				`CREATE TABLE "fx-area".fx_grand (id int PRIMARY KEY, ` +
					`child_id int REFERENCES "fx-area".fx_child (id) ON UPDATE CASCADE)`,
				fxOn("fx_grand", "BEFORE UPDATE", "ROW")},
			[]string{childRow, `INSERT INTO "fx-area".fx_grand (id, child_id) VALUES (1, 1)`}, ""},
		{"SET NULL then an ON DELETE CASCADE, beside a DELETE trigger the update cannot fire",
			[]string{setNullChild,
				`CREATE TABLE "fx-area".fx_grand (id int PRIMARY KEY, ` +
					`child_id int REFERENCES "fx-area".fx_child (id) ON DELETE CASCADE)`,
				fxOn("fx_grand", "BEFORE DELETE", "ROW")},
			[]string{childRow, `INSERT INTO "fx-area".fx_grand (id, child_id) VALUES (1, 1)`}, ""},
		// SET NULL through a partitioned table moves the row into the partition that takes NULL,
		// as a DELETE and an INSERT, so the destination's INSERT trigger fires.
		{"SET NULL that moves a row between partitions, beside an INSERT trigger",
			[]string{`CREATE TABLE "fx-area".fx_child (id int, ` +
				`widget_id bigint REFERENCES "fx-area".fx_widgets (id) ON DELETE SET NULL) PARTITION BY LIST (widget_id)`,
				`CREATE TABLE "fx-area".fx_child_900 PARTITION OF "fx-area".fx_child FOR VALUES IN (900)`,
				`CREATE TABLE "fx-area".fx_child_rest PARTITION OF "fx-area".fx_child DEFAULT`,
				fxOn("fx_child_rest", "AFTER INSERT", "ROW")},
			[]string{`INSERT INTO "fx-area".fx_child (id, widget_id) VALUES (1, 900)`}, "fx_child_rest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrantFixture(t)
			require.NoError(t, f.migrate(1, fxManifest()))
			sentinel := f.otherAreaSentinel()
			_, err := f.serve(1, fxManifest())
			require.NoError(t, err, "control: verifies clean before the plant")

			fxExec(t, f.asInstance(), append([]string{fxSideEffect, fxSideTrigger}, tc.plant...)...)
			fxExec(t, f.asInstance(), append([]string{
				`INSERT INTO "fx-area".fx_widgets (id, tenant_id, name, secret) VALUES (900, 't', 'n', 's')`},
				tc.rows...)...)
			fxExec(t, f.asInstance(),
				fmt.Sprintf(`REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA "fx-area" FROM PUBLIC, %s`, rdb.QuoteIdentifier(f.role)))
			// The plant's own inserts may have run the side effect as the owner; start clean.
			fxExec(t, f.super, fmt.Sprintf(`UPDATE "device-management".entity_attributes SET value = '%s'`, fxSentinelVal))

			_, err = f.serve(1, fxManifest())
			if tc.refused == "" {
				require.NoError(t, err, "a trigger the action's write cannot fire is no refusal")
			} else {
				require.Error(t, err, "a trigger the action's write fires must refuse the start")
				assert.Equal(t, []int{11}, refusedChecks(t, err), "%v", err)
				assert.Contains(t, err.Error(), "trigger fx_side on")
				assert.Contains(t, err.Error(), tc.refused)
			}

			// The control. A BEFORE trigger the action fires runs inside the action, as the owner,
			// and writes the sentinel. An AFTER trigger's event is queued to the role's own
			// statement and runs at its end as the role, which may not execute fx_side, so its
			// firing shows as that refusal instead. Either is the trigger firing; a clean delete
			// that leaves the sentinel alone is the trigger not firing.
			delErr := f.asRole().Exec(`DELETE FROM "fx-area".fx_widgets WHERE id = 900`).Error
			if tc.refused == "" {
				require.NoError(t, delErr)
				require.Equal(t, fxSentinelVal, sentinel(),
					"control: the role's delete must not fire the trigger the start let through")
			} else if tc.name == generatedKeyCase {
				require.NoError(t, delErr)
				require.Equal(t, "pwned", sentinel(),
					"control: the action's cascade through the generated key must fire the trigger as the owner")
			} else if delErr != nil {
				require.ErrorContains(t, delErr, "permission denied for function fx_side",
					"control: the role's delete must fail only by firing the trigger the start refused")
			} else {
				require.Equal(t, "pwned", sentinel(),
					"control: the role's delete must fire the trigger the start refused")
			}
		})
	}
}
