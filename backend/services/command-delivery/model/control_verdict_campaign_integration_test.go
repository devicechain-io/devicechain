// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func verdictCampaign(t *testing.T, instance string, size int) ([]*Api, *gorm.DB, Command) {
	t.Helper()
	replicas, db := verdictReplicas(t, instance)
	require.NoError(t, db.Exec(`INSERT INTO commands
		(tenant_id, created_at, token, device_token, name, status, origin_class, control_kind)
		SELECT 'acme', now(), 'a-' || lpad(n::text, 6, '0'), 'lamp-' || n, 'dim', 'QUEUED', 'MANUAL', 'BULK'
		FROM generate_series(1, ?::int) n`, size).Error)
	tail := scaleCommands(t, replicas[0], "acme", 1, CommandQueued)[0]
	enforceVerdictReplicas(t, db, replicas)
	return replicas, db, tail
}

// Count work below the sort. A LIMIT on a top-N sort alone still
// reads every command and checks every verdict.
func TestPostgresVerdictCampaignWindow(t *testing.T) {
	replicas, db, _ := verdictCampaign(t, "dcverdictwindow", 5*dispatchFloorCapacity)
	_, plan := explainVerdictDiscovery(t, replicas[0], db, "acme", "")
	scans := regexp.MustCompile(`Scan .*on commands .*actual rows=(\d+) loops=(\d+)`).FindAllStringSubmatch(plan, -1)
	require.NotEmpty(t, scans)
	var work int
	for _, scan := range scans {
		rows, _ := strconv.Atoi(scan[1])
		loops, _ := strconv.Atoi(scan[2])
		work += rows * loops
	}
	require.LessOrEqual(t, work, dispatchFloorCapacity+2, "one eligibility probe, one high key and one bounded page")
}

// A terminal-only window must move even with no turn to acknowledge.
// The saved key survives deletion of its original row.
func TestPostgresVerdictCampaignResume(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcverdictresume")
	cmds := scaleCommands(t, replicas[0], "acme", 3, CommandCancelled)
	tail := pgCommand(t, replicas[0], core.WithTenant(t.Context(), "acme"), "tail", "other", CommandQueued, time.Time{}, time.Time{}, "")
	enforceVerdictReplicas(t, db, replicas)
	cursor := controljournal.DispatchVerdictCursor{Turn: 2}
	page := func() []controljournal.DispatchCommandLocator {
		t.Helper()
		got, err := replicas[0].ControlJournal.EnforcingDispatchLocators(t.Context(), 0, "", 2, allActive, verdictKeep(time.Now()), &cursor)
		require.NoError(t, err)
		return got
	}
	require.Empty(t, page())
	require.NoError(t, db.Exec("UPDATE commands SET deleted_at=now() WHERE id=?", cmds[1].ID).Error)
	require.Equal(t, []controljournal.DispatchCommandLocator{{TenantId: "acme", ID: tail.ID}}, page())
	// Leaving the pass mid-sweep must discard the previous position.
	require.NoError(t, db.Exec("UPDATE command_control_floors SET synced_at=NULL").Error)
	require.Empty(t, page())
	require.NoError(t, db.Exec("UPDATE command_control_floors SET synced_at=now()").Error)
	require.Empty(t, page(), "restart from the first two remaining terminal commands")
	require.Len(t, page(), 1)
}

// Preserve GORM log messages as well as the SQL, including lock clauses,
// on the routed pool and the auxiliary pools it supplies.
type verdictTrace struct {
	sqlRecorder
	logs []string
}

func (r *verdictTrace) Info(_ context.Context, msg string, args ...any) {
	r.logs = append(r.logs, "info "+fmt.Sprintf(msg, args...))
}
func (r *verdictTrace) Warn(_ context.Context, msg string, args ...any) {
	r.logs = append(r.logs, "warn "+fmt.Sprintf(msg, args...))
}
func (r *verdictTrace) Error(_ context.Context, msg string, args ...any) {
	r.logs = append(r.logs, "error "+fmt.Sprintf(msg, args...))
}

// Compare a normal tick with main's SHADOW scan and expiry directly.
// A previous-release writer wins while the first observation is in flight.
func TestPostgresVerdictCampaignDormant(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcverdictdormant")
	cmd := scaleCommands(t, replicas[0], "acme", 1, CommandQueued)[0]
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, db.Exec("INSERT INTO command_control_floors VALUES ('acme',0,0,'PRESENT',7,4,0,?,?)", now, now).Error)
	ctx := core.WithTenant(t.Context(), "acme")
	peer := replicas[1].RDB.DB(ctx)
	type observation struct {
		sql, logs []string
		trace     shadowTrace
	}
	run := func(tick bool) observation {
		t.Helper()
		require.NoError(t, peer.Exec("DELETE FROM command_control_verdicts WHERE tenant_id='acme'").Error)
		require.NoError(t, peer.Exec("UPDATE commands SET status='QUEUED', dispatch_nonce=NULL WHERE id=?", cmd.ID).Error)
		api := NewApi(replicas[0].RDB)
		require.False(t, api.checksControl())
		var got observation
		recorder := &verdictTrace{sqlRecorder: sqlRecorder{captured: &got.sql}}
		old := api.RDB.Database.Logger
		api.RDB.Database.Logger = recorder
		defer func() { api.RDB.Database.Logger = old }()
		scaleJournal(t, api)
		api.dispatchNow = func() time.Time { return now }
		api.ControlEvidence = shadowReader{api.ControlEvidence, &got.trace, now, func() {
			if len(got.trace.requests) == 1 {
				res := peer.Exec("UPDATE commands SET status='SENT', dispatch_nonce='v118' WHERE id=? AND status='QUEUED'", cmd.ID)
				require.NoError(t, res.Error)
				require.EqualValues(t, 1, res.RowsAffected)
			}
		}}
		var scan dispatchScan
		for range 2 {
			if tick {
				api.syncDispatchEvidence(t.Context(), 0, &scan)
			} else {
				api.syncShadowVerdicts(t.Context(), 0, &scan, allActive, now)
				api.expireDispatchVerdicts(t.Context(), 0, now)
			}
		}
		require.NoError(t, api.ControlJournal.Close(t.Context()))
		got.logs = recorder.logs
		require.NotEmpty(t, got.sql)
		require.Len(t, got.trace.requests, 2)
		require.NoError(t, peer.Find(&got.trace.verdicts).Error)
		require.Len(t, got.trace.verdicts, 1)
		require.Equal(t, "v118", got.trace.verdicts[0].DispatchNonce.String)
		require.Equal(t, control.OutcomeAdmitted, got.trace.verdicts[0].Decision.Result)
		return got
	}
	require.Equal(t, run(false), run(true))
}
