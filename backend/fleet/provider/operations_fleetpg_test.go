// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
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
	f := newAdoptionFixture(t)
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
	h := &handler{store: f.PostgresStore, areas: BuildCatalog("v1.14.0"), maxAge: time.Minute, now: time.Now,
		verify: func(context.Context, string) (Actor, error) { return actor, nil },
		ops:    newOperations(f.PostgresStore, f.db, "issuer", requesterStanding{}, time.Minute)}
	mux := http.NewServeMux()
	h.registerRoutes(mux.HandleFunc)
	f.h = mux
	kube := &scriptedAPI{enrollment: e, instance: instance}
	return operationFixture{adoptionFixture: f, kube: kube, actor: &actor, base: "/instances/" + f.record.ID,
		delivery: &Delivery{store: f.PostgresStore, project: "project-a", cluster: "cluster-1", api: kube, maxAge: time.Minute}}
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
	*f.actor = Actor{Issuer: "issuer", Subject: "bob", Incarnation: "inc2", Sid: "sid-bob", stepUp: time.Now().Unix()}
}

func (f operationFixture) approved(t *testing.T) Operation {
	t.Helper()
	op := f.do(t, http.MethodPost, "/operations", map[string]string{"requestId": "request-one", "action": "Upgrade", "release": "v1.17.0"}, http.StatusOK)
	f.bob()
	previewRequest(t, f.h, http.MethodPost, f.base+"/operations/"+op.ID+"/approvals", map[string]string{"digest": op.Approval.Digest}, http.StatusOK)
	return f.do(t, http.MethodGet, "/operations/"+op.ID, nil, http.StatusOK)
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
	request["requestId"] = "request-two"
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
