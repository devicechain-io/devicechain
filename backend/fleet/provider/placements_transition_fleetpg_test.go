// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"crypto/sha256"
	"testing"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The row policy sees only the new row, so it accepts these changes. The
// placement trigger compares it with the old one.
func TestFleetPGPlacementTransitions(t *testing.T) {
	env := pgtest.OpenArea(t, "fleet")
	seedAdoptionFixture(t, env.Gorm)
	role, db, _ := chartLogin(t, env)
	const key = "placement-test"
	hash := sha256.Sum256([]byte(key))
	require.NoError(t, env.Gorm.Exec("INSERT INTO provider_adoption_keys (project_id, key_hash) VALUES ('project-a', ?)", hash[:]).Error)
	store := NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": key})
	asRole := func(q string) (int64, error) {
		var n int64
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := store.bindAdoptionProject(tx, "project-a"); err != nil {
				return err
			}
			r := tx.Exec(q)
			n = r.RowsAffected
			return r.Error
		})
		return n, err
	}
	asOwner := func(q string) (int64, error) {
		r := env.Gorm.Exec(q)
		return r.RowsAffected, r.Error
	}
	// Each case gets its own row, so one accepted change cannot alter the next.
	seed := func(t *testing.T, id string, pending bool, pinned string) {
		t.Helper()
		https, mqtt, pinnedMQTT := "https://cell.test", "mqtts://cell.test:8883", ""
		if pinned != "" {
			pinnedMQTT = "mqtts://cell.test:8883"
		}
		if pending {
			https, mqtt = "", ""
		}
		require.NoError(t, env.Gorm.Exec(`INSERT INTO provider_placements (id, project_id, token, cluster_id,
			enrollment_uid, instance_name, instance_uid, https, mqtt, registered_at, registered_by, pending, pinned_https, pinned_mqtt)
			VALUES (?, 'project-a', ?, 'cluster-1', 'enrollment-1', 'test', 'uid-1', ?, ?, now(), '{}', ?, ?, ?)`,
			id, id, https, mqtt, pending, pinned, pinnedMQTT).Error)
	}
	row := func(t *testing.T, id string) string {
		t.Helper()
		var s string
		require.NoError(t, env.Gorm.Raw("SELECT to_jsonb(p)::text FROM provider_placements p WHERE id = ?", id).Row().Scan(&s))
		return s
	}
	confirm := func(id string) string {
		return "UPDATE provider_placements SET pending = false, https = pinned_https, mqtt = pinned_mqtt, " +
			"confirmed_at = now(), confirmed_by = '{}' WHERE id = '" + id + "'"
	}
	const retire = "UPDATE provider_placements SET retired_at = now(), retired_by = '{}'"

	// The login inserts the 18 registration columns and no other: not the
	// tenant, the confirmation or the retirement.
	var inserts []string
	require.NoError(t, env.Gorm.Raw(`SELECT column_name FROM information_schema.column_privileges
		WHERE grantee = ? AND table_schema = current_schema() AND table_name = 'provider_placements'
		AND privilege_type = 'INSERT' ORDER BY column_name`, role).Scan(&inserts).Error)
	require.Equal(t, []string{"cluster_id", "enrollment_uid", "https", "id", "instance_id", "instance_name", "instance_uid",
		"mqtt", "name", "pending", "pinned_https", "pinned_mqtt", "project_id", "registered_at", "registered_by",
		"request_id", "tier", "token"}, inserts)

	// The retirement time and actor are set together. An insert does not reach
	// the trigger, so only the constraint answers here.
	for _, column := range []string{"retired_at", "retired_by"} {
		value := map[string]string{"retired_at": "now()", "retired_by": "'{}'"}[column]
		_, err := asOwner(`INSERT INTO provider_placements (id, project_id, token, cluster_id, enrollment_uid,
			instance_name, instance_uid, https, mqtt, registered_at, registered_by, ` + column + `)
			VALUES ('half', 'project-a', 'half', 'cluster-1', 'enrollment-1', 'test', 'uid-1', '', '', now(), '{}', ` + value + `)`)
		require.Equal(t, "23514", rdb.SQLState(err), "%v", err)
		require.ErrorContains(t, err, "placement_retirement_v1")
	}

	for _, c := range []struct {
		name    string
		pending bool
		pinned  string
		before  []string
		run     func(string) (int64, error)
		change  func(id string) string
	}{
		{name: "blank_live_addresses", run: asRole, change: func(id string) string {
			return "UPDATE provider_placements SET https = '', mqtt = '', confirmed_at = now(), confirmed_by = '{}' WHERE id = '" + id + "'"
		}},
		{name: "rewrite_confirmation", pending: true, pinned: "https://cell.test", before: []string{"confirm"}, run: asRole, change: func(id string) string {
			return `UPDATE provider_placements SET confirmed_at = now(), confirmed_by = '{"subject":"other"}' WHERE id = '` + id + "'"
		}},
		{name: "retire_moves_addresses", run: asRole, change: func(id string) string {
			return retire + ", https = 'https://other.test', mqtt = 'mqtts://other.test:8883' WHERE id = '" + id + "'"
		}},
		{name: "retire_clears_confirmation", pending: true, pinned: "https://cell.test", before: []string{"confirm"}, run: asRole, change: func(id string) string {
			return retire + ", confirmed_at = NULL, confirmed_by = NULL WHERE id = '" + id + "'"
		}},
		{name: "confirm_empty_addresses", pending: true, run: asRole, change: confirm},
		{name: "confirm_renames", pending: true, pinned: "https://cell.test", run: asOwner, change: func(id string) string {
			return "UPDATE provider_placements SET pending = false, https = pinned_https, mqtt = pinned_mqtt, " +
				"confirmed_at = now(), confirmed_by = '{}', token = 'other' WHERE id = '" + id + "'"
		}},
		{name: "retire_renames", run: asOwner, change: func(id string) string {
			return retire + ", token = 'renamed' WHERE id = '" + id + "'"
		}},
		{name: "revive_retired", before: []string{"retire"}, run: asOwner, change: func(id string) string {
			return "UPDATE provider_placements SET retired_at = NULL, retired_by = NULL WHERE id = '" + id + "'"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			seed(t, c.name, c.pending, c.pinned)
			for _, step := range c.before {
				q := confirm(c.name)
				if step == "retire" {
					q = retire + " WHERE id = '" + c.name + "'"
				}
				n, err := asRole(q)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			}
			before := row(t, c.name)
			_, err := c.run(c.change(c.name))
			require.Equal(t, "23001", rdb.SQLState(err), "%v", err)
			require.Equal(t, before, row(t, c.name))
		})
	}
}
