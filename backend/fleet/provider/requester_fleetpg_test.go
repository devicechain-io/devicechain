// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-fleet/settings"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

type requesterStanding struct{}

func (requesterStanding) SessionStanding(_ context.Context, sessions []commitpoint.Session) ([]commitpoint.SessionStanding, error) {
	var out []commitpoint.SessionStanding
	for _, s := range sessions {
		out = append(out, commitpoint.SessionStanding{Session: s, Standing: true})
	}
	return out, nil
}

// racingInventory commits a change right after the eligibility read returns.
type racingInventory struct {
	deliveryStore
	afterGet func()
}

func (s racingInventory) Get(ctx context.Context, project, instance string) (InventoryRecord, error) {
	record, err := s.deliveryStore.Get(ctx, project, instance)
	s.afterGet()
	return record, err
}

func TestFleetPGRequesterDelivery(t *testing.T) {
	ctx := t.Context()
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	require.NoError(t, db.Exec(`INSERT INTO provider_projects (id) VALUES ('project-a')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid,
		current_enrollment_uid, connected, enrollment_verified)
		VALUES ('cluster-1', 'project-a', 'enrollment-1', 'enrollment-1', true, true)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid,
		instance_name, instance_uid, generation, observed_at)
		VALUES ('instance-1', 'project-a', 'cluster-1', 'enrollment-1', 'test', 'uid-1', 4, ?)`, time.Now()).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a', 'issuer', 'bob', 'inc2', ?)`, stepapproval.AuthorityApprove).Error)
	journal := opjournal.New(db)
	op, err := journal.Request(ctx, opjournal.NewOperation{
		Project: "project-a", Instance: "instance-1", RequestID: "request", Action: "Upgrade",
		Request: []byte(upgradeRequest), Requester: opjournal.Actor{Issuer: "issuer", Subject: "ada", Incarnation: "inc1", Sid: "one"},
	})
	require.NoError(t, err)
	f := newDelivery(t, "Upgrade")
	store := deliveryStore{NewPostgresStore(db)}
	r := requester{store: store, api: f.kube, cluster: op.Cluster, now: time.Now, maxAge: time.Minute}
	require.ErrorIs(t, r.Reconcile(ctx, op.Project, op.ID), opjournal.ErrStale)
	built, err := buildRequesterSpec(op, f.target, f.kube.enrollment, f.kube.instance)
	require.NoError(t, err)
	eff := settings.Resolve(nil, nil)
	terms, err := stepapproval.Terms(built.Step, eff)
	require.NoError(t, err)
	digest, err := approval.Digest(terms)
	require.NoError(t, err)
	c := commitpoint.New(db, "issuer", requesterStanding{})
	stepUp := time.Now().Add(-time.Second)
	require.NoError(t, c.Approve(ctx, op.Project, op.ID, commitpoint.Approval{
		Approver:    commitpoint.Session{Issuer: "issuer", Subject: "bob", Incarnation: "inc2", Sid: "two"},
		TermsDigest: digest,
		StepUpAt:    &stepUp,
	}))
	_, err = c.Commit(ctx, op.Project, op.ID, terms, eff)
	require.NoError(t, err)
	dispatch, err := c.Dispatched(ctx, op.Project, op.ID)
	require.NoError(t, err)
	require.ErrorIs(t, r.Reconcile(ctx, "project-b", op.ID), opjournal.ErrNotFound)
	require.Zero(t, f.kube.creates)

	require.ErrorIs(t, r.Reconcile(ctx, op.Project, op.ID), ErrStaleBinding, "discovery alone")
	require.NoError(t, db.Exec(`UPDATE provider_instances SET spec = '{"imageVersion":"v1.14.0","profile":"default"}' WHERE id = 'instance-1'`).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a','issuer','actor','inc1.test','adoption:plan'),
		       ('project-a','issuer','actor','inc1.test','adoption:accept'),
		       ('project-a','issuer','actor','inc1.test','management:authorize')`).Error)
	actor, _ := previewActor(ctx, "test")
	record, err := store.PostgresStore.Get(ctx, op.Project, op.Instance)
	require.NoError(t, err)
	areas := BuildCatalog("v1.14.0")
	plan, err := store.RecordPlan(ctx, record, actor, areas)
	require.NoError(t, err)
	require.NoError(t, store.AcceptPlan(ctx, op.Project, actor, plan.Digest, areas, time.Minute))
	require.ErrorIs(t, r.Reconcile(ctx, op.Project, op.ID), ErrStaleBinding, "adoption alone")
	require.Zero(t, f.kube.reads)
	require.Zero(t, f.kube.creates)
	require.ErrorIs(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor), ErrStaleBinding)
	seedManagementApproval(t, db, "first", plan.Digest)
	// An overlapping older writer cannot associate its authorization with an approval.
	require.NoError(t, db.Exec(`INSERT INTO provider_management_authorizations
		(plan_digest, actor_issuer, actor_subject, actor_incarnation, actor_sid, authorized_at)
		VALUES (?, 'issuer', 'actor', 'inc1.test', 'sid-1', clock_timestamp())`, plan.Digest).Error)
	require.ErrorIs(t, r.Reconcile(ctx, op.Project, op.ID), ErrStaleBinding)
	require.NoError(t, db.Exec("DELETE FROM provider_management_authorizations").Error)
	require.NoError(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor))

	// Make an otherwise valid decision unreadable. The database error must
	// reach the caller before even the live enrollment read.
	for _, table := range []string{"provider_management_authorizations", "provider_management_approvals"} {
		tx := db.Begin()
		require.NoError(t, tx.Exec("ALTER TABLE "+table+" RENAME TO unavailable").Error)
		r.store = deliveryStore{NewPostgresStore(tx)}
		err := r.Reconcile(ctx, op.Project, op.ID)
		require.NoError(t, tx.Rollback().Error)
		require.Equal(t, "42P01", rdb.SQLState(err), table)
		require.Zero(t, f.kube.reads)
		require.Zero(t, f.kube.creates)
	}
	r.store = store
	require.NoError(t, db.Exec("UPDATE provider_management_approvals SET revoked_at = clock_timestamp()").Error)
	require.ErrorIs(t, r.Reconcile(ctx, op.Project, op.ID), ErrStaleBinding)
	require.Zero(t, f.kube.reads)
	require.Zero(t, f.kube.creates)
	require.NoError(t, db.Exec("DELETE FROM provider_management_authorizations").Error)
	require.ErrorIs(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor), ErrStaleBinding)
	seedManagementApproval(t, db, "second", plan.Digest)
	require.NoError(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor))

	// Change the locked decision after preflight. No race may leave a reservation.
	const replace = "UPDATE provider_management_approvals SET revoked_at = clock_timestamp() WHERE revoked_at IS NULL"
	for _, change := range []string{
		"UPDATE provider_instances SET deleting = true",
		"UPDATE provider_instances SET adopted = false",
		replace,
		"DELETE FROM provider_management_authorizations",
		"DELETE FROM provider_adoptions",
	} {
		ran := false
		r.store = racingInventory{deliveryStore: store, afterGet: func() {
			require.NoError(t, db.Exec(change).Error)
			if change == replace {
				require.NoError(t, db.Exec("DELETE FROM provider_management_authorizations").Error)
				seedManagementApproval(t, db, "third", plan.Digest)
				require.NoError(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor))
			}
			ran = true
		}}
		require.ErrorIs(t, r.Reconcile(ctx, op.Project, op.ID), ErrStaleBinding)
		require.True(t, ran)
		require.Zero(t, f.kube.creates)
		var reservations int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM provider_instance_operation_deliveries WHERE operation_id = ?`, op.ID).Scan(&reservations).Error)
		require.Zero(t, reservations)
		require.NoError(t, db.Exec(`UPDATE provider_instances SET deleting = false, adopted = true WHERE id = 'instance-1'`).Error)
		if change == "DELETE FROM provider_adoptions" {
			require.NoError(t, db.Exec("UPDATE provider_instances SET adopted = false").Error)
			// The accepted plan was consumed. Adopting again takes a new one.
			require.ErrorIs(t, store.AcceptPlan(ctx, op.Project, actor, plan.Digest, areas, time.Minute), ErrStaleBinding)
			plan, err = store.RecordPlan(ctx, record, actor, areas)
			require.NoError(t, err)
			require.NoError(t, store.AcceptPlan(ctx, op.Project, actor, plan.Digest, areas, time.Minute))
		}
		if change == "DELETE FROM provider_management_authorizations" {
			require.ErrorIs(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor), ErrStaleBinding)
			require.NoError(t, db.Exec(replace).Error)
			seedManagementApproval(t, db, "fourth", plan.Digest)
		}
		if change == "DELETE FROM provider_adoptions" {
			seedManagementApproval(t, db, "new-plan", plan.Digest)
		}
		if change == "DELETE FROM provider_management_authorizations" || change == "DELETE FROM provider_adoptions" {
			require.NoError(t, store.AuthorizeManagement(ctx, op.Project, op.Instance, plan.Digest, actor))
		}
	}
	r.store = store

	for range 2 {
		results := make(chan error, 2)
		for range cap(results) {
			go func() { results <- r.Reconcile(ctx, op.Project, op.ID) }()
		}
		for range cap(results) {
			if err := <-results; !errors.Is(err, opjournal.ErrStale) {
				require.NoError(t, err)
			}
		}
		require.Equal(t, 1, f.kube.creates)
		f.kube.decide(nil)
		// Replay with a live delivery, then recover it from a fresh store.
		for _, m := range schema.Migrations {
			if m.ID == "20270219004200" {
				require.NoError(t, m.Migrate(db))
			}
		}
		r.store = deliveryStore{NewPostgresStore(db)}
		var d delivery
		require.NoError(t, db.Raw(`SELECT * FROM provider_instance_operation_deliveries WHERE operation_id = ?`, op.ID).Scan(&d).Error)
		require.Equal(t, dispatch.RecordDigest, d.DispatchDigest)
		require.Equal(t, "operation-uid", d.ObservedUID)
	}
	current, err := journal.Get(ctx, op.Project, op.ID)
	require.NoError(t, err)
	require.Equal(t, opjournal.StateFailed, current.State)
	require.Equal(t, "NotExecutableInThisBuild", current.StateReason)
	events, err := journal.Events(ctx, op.Project, op.Instance, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 4)
	require.Equal(t, opjournal.StateFailed, events[3].Type)
	var count int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM provider_instance_operation_approvals
		WHERE operation_id = ? AND consumed_at = ?`, op.ID, dispatch.DispatchedAt).Scan(&count).Error)
	require.EqualValues(t, 1, count)
}

// The migration runs without a transaction and replays from the top after a failure.
// A replay that finds the table must still install the reference a crash left out,
// and one that finds the reference must change nothing.
func TestFleetPGRequesterDeliveryMigrationReplaysPartialFailure(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	const fk = "fk_provider_instance_operation_deliveries_dispatch"
	present := func() int64 {
		var n int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM pg_constraint WHERE conname = ?
			AND conrelid = 'provider_instance_operation_deliveries'::regclass`, fk).Scan(&n).Error)
		return n
	}
	replay := func() {
		for _, m := range schema.Migrations {
			if m.ID == "20270219004200" {
				require.NoError(t, m.Migrate(db))
			}
		}
	}
	require.EqualValues(t, 1, present())
	replay()
	require.EqualValues(t, 1, present(), "a complete schema replays to itself")
	// The failure left the table without its reference.
	require.NoError(t, db.Exec(`ALTER TABLE provider_instance_operation_deliveries DROP CONSTRAINT `+fk).Error)
	require.Zero(t, present())
	replay()
	require.EqualValues(t, 1, present(), "replay must reinstall the missing reference")
	// The failure left nothing at all.
	require.NoError(t, db.Exec(`DROP TABLE provider_instance_operation_deliveries`).Error)
	replay()
	require.EqualValues(t, 1, present(), "replay must rebuild the table and its reference")
}
