// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/util/sets"
)

// A later external grant may have been lost with the tail of the archive. One statement, so an operator
// can paste it. The writer floor admits no superuser, so it runs as command-delivery's own login, which
// acts as the schema's owner. Before the area had a login of its own, both were the instance's login.
const resetCleanSQL = `DO $$ BEGIN PERFORM set_config('session_authorization', regexp_replace(o, '_cd-migrate$', '_cd-serve'), true), ` +
	`set_config('role', o, true) FROM (SELECT pg_get_userbyid(nspowner)::text o FROM pg_namespace WHERE nspname='command-delivery') n; ` +
	`UPDATE "command-delivery".control_external_route_history ` +
	`SET state='UNKNOWN', generation=generation+1 WHERE state='CLEAN'; END $$`

const historyBudget = 3 * time.Second

// Nil means no work. An empty archive means warn only, even if the run
// stops between writing "applying" and printing the warning. Otherwise
// discover once, then narrow each retry to the unfinished databases.
type historyReset struct {
	Archive   string   `json:"archive"`
	Remaining []string `json:"remaining,omitempty"`
}

func restoredHistoryFor(st *State, live clusterArchiveState, prev *InstallRecord) *historyReset {
	path := st.Values["backupServerNameRdb"]
	if !restoredArchiveSuffix.MatchString(path) {
		return nil
	}
	// Bind the reset to the destination minted before creation. Never put
	// the source (which may contain credentials) in the ConfigMap.
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
	if !live.Exists && st.Restore.RestoresRelationalStore() {
		return &historyReset{Archive: id}
	}
	if prev == nil || prev.ClusterUID != st.ClusterUID || st.ClusterUID == "" || prev.UpdatedAt.IsZero() {
		return &historyReset{}
	}
	if prev.Phase != installPhaseApplying && prev.validate(st.ClusterUID) != nil {
		return &historyReset{}
	}
	pending := prev.PendingRDBRestore
	if pending != nil && (pending.Archive != id || live.Path != path) {
		return &historyReset{}
	}
	return pending
}

// The optional reset must never renew the lease or latch a loss on the
// install's claim. Use only the renewal loop's local evidence.
func canResetHistory(ctx context.Context, claim *Claim) bool {
	if ctx.Err() != nil || claim == nil || claim.Lost() {
		return false
	}
	age := claim.heldFor()
	return age >= 0 && age < claimLeaseDuration-historyBudget
}

func (rec *InstallRecord) resetRestoredHistory(ctx context.Context, claim *Claim, q instanceDBQuerier,
	run func(context.Context, string, string) error,
) {
	pending := rec.PendingRDBRestore
	if pending == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, historyBudget)
	defer cancel()
	if pending.Archive == "" {
		out(ctx).printf("\nwarning: cannot confirm the relational restore. "+
			"If needed, run this in each restored database where the table exists: %s\n", resetCleanSQL)
		rec.PendingRDBRestore = nil
		return
	}
	if canResetHistory(ctx, claim) && pending.resetDatabases(ctx, claim, q, run) {
		rec.PendingRDBRestore = nil
		return
	}
	out(ctx).printf("\nwarning: could not reset all restored command-delivery history. "+
		"Re-run dcctl install to retry unfinished databases. To reset manually where the table exists, run this: %s\n", resetCleanSQL)
}

func (pending *historyReset) resetDatabases(ctx context.Context, claim *Claim, q instanceDBQuerier, run func(context.Context, string, string) error) bool {
	var names []string
	err := q.QueryRow(ctx, `SELECT ARRAY(
		SELECT d.datname FROM pg_database d JOIN pg_roles r ON r.oid=d.datdba
		WHERE d.datname=r.rolname AND EXISTS (
			SELECT FROM pg_auth_members m WHERE m.roleid=r.oid AND m.admin_option
			AND m.member=current_user::regrole)
		ORDER BY d.datname)`).Scan(&names)
	if err != nil {
		return false
	}
	// The record says what remains. Discovery says what we may reset.
	eligible := sets.New(names...)
	if len(pending.Remaining) > 0 {
		names = pending.Remaining
	}
	pending.Remaining = nil
	for i, db := range names {
		if !canResetHistory(ctx, claim) {
			pending.Remaining = append(pending.Remaining, names[i:]...)
			break
		}
		// psql -d also accepts connection strings. Only pass instance names.
		if ValidateInstanceName(db) != nil {
			pending.Remaining = append(pending.Remaining, db)
			continue
		}
		if !eligible.Has(db) {
			// Losing provisioner membership also hides an existing database.
			store, err := readInstanceStore(ctx, q, db)
			if err != nil || store.State != storeStateAbsent {
				pending.Remaining = append(pending.Remaining, db)
			}
			continue
		}
		sql := `SET LOCAL lock_timeout='100ms'; SET LOCAL statement_timeout='1s'; ` + resetCleanSQL
		// Pod exec can block in kubeconfig loading or transport setup.
		// Only the primary call can outlive cancellation, never the shared
		// provisioner session. Do not start another database after timeout.
		done := make(chan error, 1)
		go func() { done <- run(ctx, db, sql) }()
		select {
		case <-ctx.Done():
			pending.Remaining = append(pending.Remaining, names[i:]...)
			return false
		case err := <-done:
			if err != nil {
				pending.Remaining = append(pending.Remaining, db)
			}
		}
	}
	return len(pending.Remaining) == 0
}
