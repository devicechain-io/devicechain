// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/opjournal"
	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rdb"
)

type operationFixture struct {
	adoptionFixture
	kube     *scriptedAPI
	delivery *Delivery
	actor    *Actor
	base     string
}

// newOperationFixture is a managed instance with a connected runner, on both sides.
func newOperationFixture(t *testing.T) operationFixture {
	t.Helper()
	return seedOperationFixture(t, pgtest.OpenArea(t, "fleet").Gorm)
}

func seedOperationFixture(t *testing.T, db *gorm.DB) operationFixture {
	t.Helper()
	f := seedAdoptionFixture(t, db)
	ctx := t.Context()
	digest := f.plan(t)
	require.NoError(t, f.AcceptPlan(ctx, "project-a", f.actor, digest, BuildCatalog("v1.14.0"), time.Minute))
	require.NoError(t, f.db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a','issuer','actor','inc1.test','management:authorize'),
		       ('project-a','issuer','actor','inc1.test','operations:request'),
		       ('project-a','issuer','bob','inc2','inventory:read'),
		       ('project-a','issuer','bob','inc2','operations:request'),
		       ('project-a','issuer','bob','inc2','operations:approve')`).Error)

	live := newRequestFixture(t, "Upgrade")
	e := live.enrollment
	e.ResourceVersion = "11"
	e.Status.Capability.ExecutableActions = []api.OperationAction{api.ActionUpgrade}
	e.Spec.ManagedInstances[0].PlanDigest = "sha256:" + digest
	e.Spec.ManagedInstances[0].ApprovedAt = metav1.Now()
	instance := &f.list.Items[0]
	instance.Status = api.InstanceStatus{ObservedGeneration: 4, Conditions: live.target.Status.Conditions}
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), e, f.list))
	require.NoError(t, f.AuthorizeManagement(ctx, "project-a", f.record.ID, digest, f.actor))

	actor := f.actor
	actor.console = true
	f.h = operationHandler(f.PostgresStore, &actor)
	kube := &scriptedAPI{enrollment: e, instance: instance}
	return operationFixture{adoptionFixture: f, kube: kube, actor: &actor, base: "/instances/" + f.record.ID,
		delivery: &Delivery{store: f.PostgresStore, project: "project-a", cluster: "cluster-1", api: kube, maxAge: time.Minute, batch: deliveryBatch}}
}

// operationHandler serves store with *actor at the console.
func operationHandler(store *PostgresStore, actor *Actor) http.Handler {
	h := &handler{store: store, areas: BuildCatalog("v1.14.0"), maxAge: time.Minute, now: time.Now,
		verify: func(context.Context, string) (Actor, error) { return *actor, nil },
		ops:    newOperations(store, store.db, "issuer", requesterStanding{}, time.Minute)}
	mux := http.NewServeMux()
	h.registerRoutes(mux.HandleFunc)
	return mux
}

func (f operationFixture) do(t *testing.T, method, path string, body any, status int) Operation {
	t.Helper()
	var op Operation
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, method, f.base+path, body, status), &op))
	return op
}

func (f operationFixture) code(t *testing.T, path string, body any, status int) string {
	t.Helper()
	var refused struct{ Code string }
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodPost, f.base+path, body, status), &refused))
	return refused.Code
}

func (f operationFixture) bob() {
	*f.actor = Actor{Issuer: "issuer", Subject: "bob", Incarnation: "inc2", Sid: "sid-bob", stepUp: time.Now().Unix(), console: true}
}

func (f operationFixture) approved(t *testing.T) Operation {
	t.Helper()
	return f.approvedAs(t, "request-one")
}

func (f operationFixture) approvedAs(t *testing.T, id string) Operation {
	t.Helper()
	op := f.do(t, http.MethodPost, "/operations", map[string]string{"requestId": id, "action": "Upgrade", "release": "v1.17.0"}, http.StatusOK)
	f.bob()
	previewRequest(t, f.h, http.MethodPost, f.base+"/operations/"+op.ID+"/approvals", map[string]string{"digest": op.Approval.Digest}, http.StatusOK)
	return f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK)
}

// Preflight and management answer from what the observer stored.
func TestFleetPGPreflight(t *testing.T) {
	f := newOperationFixture(t)
	var managed Management
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/management", nil, http.StatusOK), &managed))
	require.Equal(t, ManagementActive, managed.State)
	check := func(query string) (codes []string) {
		var out Preflight
		require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/preflight?"+query, nil, http.StatusOK), &out))
		for _, p := range out.Problems {
			codes = append(codes, p.Code)
		}
		require.Equal(t, len(codes) == 0, out.Ready)
		return codes
	}
	require.Equal(t, []string{"DeliveryOff"}, check("action=Upgrade&release=v1.17.0"), "no observer sends changes yet")
	require.NoError(t, f.db.Exec("UPDATE provider_clusters SET delivery_at = now()").Error)
	require.Empty(t, check("action=Upgrade&release=v1.17.0"))
	require.Contains(t, check("action=AreaChange&enable=mcp"), "RunnerOffline")
}

func TestFleetPGUpgradeFromTheConsole(t *testing.T) {
	f := newOperationFixture(t)
	ctx := t.Context()
	request := map[string]string{"requestId": "request-one", "action": "Upgrade", "release": "v1.17.0"}
	require.Equal(t, "PreflightFailed", f.code(t, "/operations", request, http.StatusConflict), "no observer sends changes yet")
	require.NoError(t, f.delivery.Run(ctx))
	var ready Preflight
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/preflight?action=Upgrade&release=v1.17.0", nil, http.StatusOK), &ready))
	require.True(t, ready.Ready, "%v", ready.Problems)

	op := f.do(t, http.MethodPost, "/operations", request, http.StatusOK)
	require.Equal(t, "REQUESTED", op.State)
	require.Equal(t, op.ID, f.do(t, http.MethodPost, "/operations", request, http.StatusOK).ID, "a retry finds its request")
	request["release"] = "v1.18.0"
	require.Equal(t, "RequestReused", f.code(t, "/operations", request, http.StatusConflict), "the same id for another change")
	request["requestId"], request["release"] = "request-two", "v1.17.0"
	require.Equal(t, "PreflightFailed", f.code(t, "/operations", request, http.StatusConflict), "one change at a time")
	approvals := "/operations/" + op.ID + "/approvals"
	digest := map[string]string{"digest": op.Approval.Digest}
	previewRequest(t, f.h, http.MethodPost, f.base+approvals, digest, http.StatusNotFound) // no approve grant
	require.NoError(t, f.delivery.Run(ctx))
	require.Zero(t, f.kube.creates, "nothing is sent before it is approved")

	f.bob()
	f.actor.stepUp = time.Now().Add(-time.Hour).Unix()
	require.Equal(t, "StepUpRequired", f.code(t, approvals, digest, http.StatusForbidden))
	f.bob()
	require.Equal(t, "TermsChanged", f.code(t, approvals, map[string]string{"digest": "sha256:other"}, http.StatusConflict))
	previewRequest(t, f.h, http.MethodPost, f.base+approvals, digest, http.StatusOK)
	require.Equal(t, "DISPATCHED", f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK).State)
	require.Equal(t, "OperationMoved", f.code(t, "/operations/"+op.ID+"/cancel", nil, http.StatusConflict))
	require.Equal(t, "NotStuck", f.code(t, "/operations/"+op.ID+"/close", nil, http.StatusConflict))

	require.NoError(t, f.delivery.Run(ctx))
	require.NoError(t, f.delivery.Run(ctx))
	require.Equal(t, 1, f.kube.creates)
	now := metav1.Now()
	f.kube.object.Status = api.InstanceOperationStatus{Phase: api.OperationRunning, Step: "services", ReportedAt: &now}
	require.NoError(t, f.delivery.Run(ctx))
	running := f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK)
	require.Equal(t, "DISPATCHED", running.State)
	require.Equal(t, "services", running.Progress.Step)

	f.kube.object.Status = api.InstanceOperationStatus{Phase: api.OperationSucceeded, Step: "services", Reason: "Completed",
		ObservedGeneration: 1, ExecutorProtocolVersion: api.ExecutorProtocolVersion}
	require.NoError(t, f.delivery.Run(ctx))
	done := f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK)
	require.Equal(t, "SUCCEEDED", done.State)
	require.Equal(t, "actor", done.RequestedBy)
	require.GreaterOrEqual(t, len(done.Events), 3)
	var list struct{ Items []Operation }
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/operations", nil, http.StatusOK), &list))
	require.Len(t, list.Items, 1)
	require.Equal(t, "services", list.Items[0].Progress.Step)
}

// A change whose object vanished has an unknown outcome. Only a person ends it, and it then frees
// the instance for the next change.
func TestFleetPGUnknownOutcomeIsClosedByAPerson(t *testing.T) {
	f := newOperationFixture(t)
	ctx := t.Context()
	require.NoError(t, f.delivery.Run(ctx))
	op := f.approved(t)
	require.NoError(t, f.delivery.Run(ctx))
	f.kube.object = nil
	require.ErrorIs(t, f.delivery.Run(ctx), errQuarantined)
	stuck := f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK)
	require.Equal(t, "DISPATCHED", stuck.State)
	require.Equal(t, "OperationMissing", stuck.Progress.Attention)
	require.NoError(t, f.delivery.Run(ctx), "a stuck change is not retried")
	closed := f.do(t, http.MethodPost, "/operations/"+op.ID+"/close", nil, http.StatusOK)
	require.Equal(t, "FAILED", closed.State)
	require.Equal(t, "ClosedUnknownOutcome", closed.Reason)
	require.Equal(t, 1, f.kube.creates)
}

// A run that failed half-way may leave the instance not ready. Asking for the change again is then
// the way to repair it, so the instance's readiness stands in the way only without such a run.
func TestFleetPGChangeAfterAFailedRun(t *testing.T) {
	f := newOperationFixture(t)
	ctx := t.Context()
	require.NoError(t, f.delivery.Run(ctx))
	requester := *f.actor
	op := f.approved(t)
	require.NoError(t, f.delivery.Run(ctx))
	require.NoError(t, f.db.Exec(`UPDATE provider_instances SET status = jsonb_set(status::jsonb, '{conditions}', '[]')`).Error)
	problems := func() []Problem {
		var out Preflight
		require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, f.base+"/preflight?action=Upgrade&release=v1.17.0", nil, http.StatusOK), &out))
		return out.Problems
	}
	require.Equal(t, []Problem{{Code: "InstanceNotReady"}, {Code: "OperationActive"}}, problems())
	f.kube.object.Status = api.InstanceOperationStatus{Phase: api.OperationFailed, Reason: "Interrupted",
		ObservedGeneration: 1, ExecutorProtocolVersion: api.ExecutorProtocolVersion}
	require.NoError(t, f.delivery.Run(ctx))
	require.Equal(t, "FAILED", f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK).State)
	require.Empty(t, problems())

	f.kube.instance.Status.Conditions, f.kube.object = nil, nil
	*f.actor = requester
	again := f.approvedAs(t, "request-again")
	require.NoError(t, f.delivery.Run(ctx))
	require.Equal(t, 2, f.kube.creates, "it is also sent")
	f.kube.object.Status = api.InstanceOperationStatus{Phase: api.OperationFailed, Reason: "Interrupted",
		ObservedGeneration: 1, ExecutorProtocolVersion: api.ExecutorProtocolVersion}
	require.NoError(t, f.delivery.Run(ctx))
	require.Equal(t, "FAILED", f.do(t, http.MethodGet, "/operations/"+again.ID, nil, http.StatusOK).State)
	require.NoError(t, f.db.Exec("UPDATE provider_instance_operation_deliveries SET phase = 'Refused'").Error)
	require.Equal(t, []Problem{{Code: "InstanceNotReady"}}, problems(), "a refused change touched nothing")
}

// inFlightBeside copies op as another instance's change, which has no dispatch to advance.
func (f operationFixture) inFlightBeside(t *testing.T, op, id string) {
	t.Helper()
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL session_replication_role = replica").Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO provider_instance_operations (id, project_id, cluster_id, instance_id, action, request, request_digest,
			state, requester_issuer, requester_subject, requester_incarnation, requester_sid, request_id, created_at, last_progress_at)
			SELECT ?, project_id, cluster_id, 'other', action, request, request_digest, state, requester_issuer, requester_subject,
			requester_incarnation, requester_sid, 'request-other', created_at, last_progress_at - interval '1 hour'
			FROM provider_instance_operations WHERE id = ?`, id, op).Error
	}))
}

// A change can stay in flight for as long as its cluster takes. A full batch of those must not
// keep a later change from being sent.
func TestFleetPGDeliveryReachesEveryChange(t *testing.T) {
	f := newOperationFixture(t)
	require.NoError(t, f.delivery.Run(t.Context()))
	op := f.approved(t)
	f.inFlightBeside(t, op.ID, "0older")
	f.delivery.batch = 1
	require.Error(t, f.delivery.Run(t.Context()), "the older change cannot be advanced")
	require.Equal(t, 1, f.kube.creates)
}

// stalledAPI is a cluster that answers nothing before the pass ends.
type stalledAPI struct {
	*scriptedAPI
	end context.CancelFunc
}

func (s stalledAPI) Get(ctx context.Context, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
	s.end()
	return ctx.Err()
}

// A pass that ends on a slow change leaves off there: the next one goes on with the change after
// it, and the one after that starts over.
func TestFleetPGDeliveryKeepsItsPlace(t *testing.T) {
	f := newOperationFixture(t)
	require.NoError(t, f.delivery.Run(t.Context()))
	op := f.approved(t)
	f.inFlightBeside(t, op.ID, "zz-later")
	pass := func() error {
		ctx, end := context.WithCancel(t.Context())
		defer end()
		f.delivery.api = stalledAPI{f.kube, end}
		return f.delivery.Run(ctx)
	}
	require.ErrorIs(t, pass(), context.Canceled)
	later := pass()
	require.Error(t, later, "the later change is reached, and has nothing to send")
	require.NotErrorIs(t, later, context.Canceled)
	f.delivery.api = f.kube
	require.Error(t, f.delivery.Run(t.Context()))
	require.Equal(t, 1, f.kube.creates, "the slow change gets its turn again")
}

func TestFleetPGRequesterMayWithdrawAndMustWaitToApprove(t *testing.T) {
	f := newOperationFixture(t)
	require.NoError(t, f.delivery.Run(t.Context()))
	f.bob()
	op := f.do(t, http.MethodPost, "/operations", map[string]string{"requestId": "request-one", "action": "Upgrade", "release": "v1.17.0"}, http.StatusOK)
	require.Equal(t, "CoolingOff", f.code(t, "/operations/"+op.ID+"/approvals",
		map[string]string{"digest": op.Approval.Digest, "phrase": op.Approval.SelfPhrase}, http.StatusConflict))
	require.Equal(t, "CANCELLED", f.do(t, http.MethodPost, "/operations/"+op.ID+"/cancel", nil, http.StatusOK).State)
	require.NoError(t, f.delivery.Run(t.Context()))
	require.Zero(t, f.kube.creates)
}

// The tables behind management and changes hold every project's rows, and the provider's login may
// write them all. Only the key a transaction binds says whose rows it sees and writes.
func TestFleetPGChangesStayInTheirProject(t *testing.T) {
	const keyA = "9ce95c84fda34937d8b6fd56439b3fb9c10345d5143e9a460c726cb0f3c79185"
	const keyB = "f2b6cb1f539774a8c6cdfa417f19829ccd5575deead2527b5d9657d7f4983550"
	env := pgtest.OpenArea(t, "fleet")
	f := seedOperationFixture(t, env.Gorm)
	ctx := t.Context()
	role, db, _ := chartLogin(t, env)
	hashA, hashB := sha256.Sum256([]byte(keyA)), sha256.Sum256([]byte(keyB))
	require.NoError(t, env.Gorm.Exec("INSERT INTO provider_adoption_keys (project_id, key_hash) VALUES ('project-a', ?), ('project-b', ?)",
		hashA[:], hashB[:]).Error)
	require.NoError(t, env.Gorm.Exec("ALTER TABLE provider_adoptions ENABLE ROW LEVEL SECURITY").Error)
	require.NoError(t, f.delivery.Run(ctx))

	// With its own key the login journals, approves and reads a change.
	own := NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": keyA})
	f.h = operationHandler(own, f.actor)
	op := f.approved(t)
	require.Equal(t, "DISPATCHED", op.State)
	require.Len(t, op.Events, 3)

	// Delivery under a login the policies apply to needs the key as well. It locks the adoption rows,
	// for which PostgreSQL asks an UPDATE privilege.
	require.NoError(t, env.Gorm.Exec("GRANT INSERT, UPDATE ON provider_instance_operation_deliveries, provider_clusters, "+
		"provider_adoptions, provider_management_authorizations TO "+role).Error)
	require.NoError(t, env.Gorm.Exec("UPDATE provider_clusters SET delivery_at = NULL").Error)
	blind := *f.delivery
	for _, keys := range []map[string]string{nil, {"project-a": keyB}} {
		blind.store = NewPostgresStore(db).WithAdoptionKeys(keys)
		require.ErrorContains(t, blind.Run(ctx), `project "project-a"`, "the log names the key that is missing")
		facts, err := newOperations(own, db, "issuer", requesterStanding{}, time.Minute).facts(ctx, "project-a", "cluster-1")
		require.NoError(t, err)
		require.Nil(t, facts.delivered, "it does not say that it sends changes")
	}
	require.Zero(t, f.kube.creates)
	blind.store = own
	require.NoError(t, blind.Run(ctx))
	require.Equal(t, 1, f.kube.creates)
	now := metav1.Now()
	f.kube.object.Status = api.InstanceOperationStatus{Phase: api.OperationRunning, Step: "services", ReportedAt: &now}
	require.NoError(t, blind.Run(ctx))
	require.Equal(t, string(api.OperationRunning), f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK).Progress.Phase)

	tables := []string{"provider_management_approvals", "provider_management_authorizations", "provider_instance_operations",
		"provider_instance_operation_events", "provider_instance_operation_approvals", "provider_instance_operation_dispatches",
		"provider_instance_operation_deliveries"}
	for name, store := range map[string]*PostgresStore{
		"no key":            NewPostgresStore(db),
		"another project's": NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": keyB}),
	} {
		t.Run(name, func(t *testing.T) {
			denied := func(statement string, args ...any) {
				t.Helper()
				err := store.inProject(ctx, "project-a", func(tx *gorm.DB) error { return tx.Exec(statement, args...).Error })
				require.Equal(t, "42501", rdb.SQLState(err), statement)
			}
			require.NoError(t, store.inProject(ctx, "project-a", func(tx *gorm.DB) error {
				for _, table := range tables {
					var seen int64
					require.NoError(t, tx.Raw("SELECT count(*) FROM "+table).Scan(&seen).Error)
					require.Zero(t, seen, table)
				}
				for _, statement := range []string{
					"UPDATE provider_management_approvals SET consumed_at = now()",
					"UPDATE provider_instance_operations SET state = 'FAILED'",
					"UPDATE provider_instance_operation_approvals SET consumed_at = now()",
				} {
					changed := tx.Exec(statement)
					require.NoError(t, changed.Error, statement)
					require.Zero(t, changed.RowsAffected, statement)
				}
				return nil
			}))
			denied(`INSERT INTO provider_management_authorizations (plan_digest, approval_id, actor_issuer, actor_subject,
				actor_incarnation, actor_sid, authorized_at) SELECT 'forged', 'forged', 'i', 's', 'n', 'd', now()`)
			journal := opjournal.New(db).WithScope(store.bindAdoptionProject)
			_, err := journal.Get(ctx, "project-a", op.ID)
			require.ErrorIs(t, err, opjournal.ErrNotFound)
			_, err = journal.Request(ctx, opjournal.NewOperation{Project: "project-a", Instance: f.record.ID, Action: "Upgrade",
				Request: json.RawMessage("{}"), RequestID: "forged-request",
				Requester: opjournal.Actor{Issuer: "issuer", Subject: "actor", Incarnation: "inc1.test", Sid: "sid"}})
			require.Equal(t, "42501", rdb.SQLState(err), "%v", err)
			m, err := store.Management(ctx, "project-a", f.record.ID)
			require.NoError(t, err)
			require.NotEqual(t, ManagementActive, m.State)
		})
	}
	var forced int64
	require.NoError(t, env.Gorm.Raw("SELECT count(*) FROM pg_class WHERE relrowsecurity AND NOT relforcerowsecurity AND relname IN ? AND relnamespace = current_schema()::regnamespace",
		tables).Scan(&forced).Error)
	require.EqualValues(t, len(tables), forced)
}

// A grant revoked after the request was admitted allows nothing: the journal's own transaction
// holds it.
func TestFleetPGChangesHoldTheirGrant(t *testing.T) {
	f := newOperationFixture(t)
	ctx := t.Context()
	require.NoError(t, f.delivery.Run(ctx))
	op := f.do(t, http.MethodPost, "/operations", map[string]string{"requestId": "request-one", "action": "Upgrade", "release": "v1.17.0"}, http.StatusOK)
	require.NoError(t, f.db.Exec("DELETE FROM provider_project_grants WHERE subject = 'actor' AND permission = 'operations:request'").Error)
	ops := newOperations(f.PostgresStore, f.db, "issuer", requesterStanding{}, time.Minute)
	_, err := ops.end(ctx, "project-a", f.record.ID, op.ID, *f.actor, false)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = ops.request(ctx, "project-a", f.record.ID, "request-two", *f.actor, changeRequest{Action: "Upgrade", Release: "v1.17.0"})
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, "REQUESTED", f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK).State)
}
