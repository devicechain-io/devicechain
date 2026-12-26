// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/executor"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/opjournal"
)

type memoryDelivery struct {
	mu        sync.Mutex
	op        opjournal.Operation
	dispatch  commitpoint.Dispatch
	target    InventoryRecord
	targetErr error
	d         delivery
	events    []opjournal.Change
	saveErr   error
	atReserve InventoryRecord
}

func (m *memoryDelivery) load(context.Context, string, string) (opjournal.Operation, commitpoint.Dispatch, delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.op, m.dispatch, m.d, nil
}

func (m *memoryDelivery) Get(context.Context, string, string) (InventoryRecord, error) {
	return m.target, m.targetErr
}

func (m *memoryDelivery) save(_ context.Context, op opjournal.Operation, d *delivery, change *opjournal.Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	if m.op.State != opjournal.StateDispatched || m.d.Revision != d.Revision {
		return opjournal.ErrStale
	}
	if change != nil {
		if change.From != m.op.State || change.Operation != op.ID || change.Project != op.Project {
			return errors.New("bad transition")
		}
		m.events = append(m.events, *change)
		m.op.State = change.To
	}
	d.Revision++
	m.d = *d
	return nil
}

func (m *memoryDelivery) reserve(ctx context.Context, op opjournal.Operation, d *delivery, target InventoryRecord) error {
	m.mu.Lock()
	blocked := !m.atReserve.stillManaged(target)
	m.mu.Unlock()
	if blocked {
		return ErrStaleBinding
	}
	return m.save(ctx, op, d, nil)
}

var operationResource = schema.GroupResource{Group: "core.devicechain.io", Resource: "instanceoperations"}

// The API stores a private copy. Only the fake executor advances status.
type scriptedAPI struct {
	mu             sync.Mutex
	enrollment     *api.ExecutorEnrollment
	instance       *api.Instance
	object         *api.InstanceOperation
	creates, reads int
	moving         bool
	readErr        error
	createErr      error
	loseResponse   bool
	getErr         error
	beforeCreate   func(context.Context)
}

func (s *scriptedAPI) Get(_ context.Context, key client.ObjectKey, dst client.Object, _ ...client.GetOption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.readErr != nil {
		return s.readErr
	}
	if key.Namespace != "" {
		return errors.New("namespaced read")
	}
	switch out := dst.(type) {
	case *api.ExecutorEnrollment:
		if key.Name != "cluster" {
			return errors.New("wrong enrollment")
		}
		s.enrollment.DeepCopyInto(out)
		if s.moving {
			s.enrollment.ResourceVersion += "1"
		}
	case *api.Instance:
		if s.instance == nil || key.Name != s.instance.Name {
			return apierrors.NewNotFound(schema.GroupResource{Resource: "instances"}, key.Name)
		}
		s.instance.DeepCopyInto(out)
	case *api.InstanceOperation:
		if s.getErr != nil {
			return s.getErr
		}
		if s.object == nil || key.Name != s.object.Name {
			return apierrors.NewNotFound(operationResource, key.Name)
		}
		s.object.DeepCopyInto(out)
	default:
		return errors.New("unexpected resource")
	}
	return nil
}

func (s *scriptedAPI) Create(ctx context.Context, obj client.Object, _ ...client.CreateOption) error {
	if s.beforeCreate != nil {
		s.beforeCreate(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creates++
	in := obj.(*api.InstanceOperation)
	if s.createErr != nil {
		return s.createErr
	}
	if s.object != nil {
		return apierrors.NewAlreadyExists(operationResource, in.Name)
	}
	s.object = in.DeepCopy()
	s.object.UID, s.object.Generation = "operation-uid", 1
	if s.loseResponse {
		return apierrors.NewTimeoutError("lost response", 1)
	}
	s.object.DeepCopyInto(in)
	return nil
}

func (s *scriptedAPI) decide(registry executor.Registry) {
	v := executor.Decide(executor.DecideInput{
		Enrollment: s.enrollment, Verification: executor.Verification{Ready: true},
		Instance: s.instance, Operation: s.object.DeepCopy(), Registry: registry,
	})
	if v.Write {
		s.object.Status = api.InstanceOperationStatus{
			Phase: v.Phase, Reason: v.Reason, InputDigest: v.InputDigest,
			ObservedGeneration: s.object.Generation, ExecutorProtocolVersion: executor.CompiledProtocolVersion,
		}
	}
}

type deliveryFixture struct {
	*memoryDelivery
	kube *scriptedAPI
	now  time.Time
}

func newDelivery(t *testing.T, action string) *deliveryFixture {
	t.Helper()
	f := newRequestFixture(t, action)
	f.op.State = opjournal.StateDispatched
	f.enrollment.ResourceVersion = "11"
	f.enrollment.Status.Capability.ExecutableActions = []api.OperationAction{api.OperationAction(action)}
	if f.instance != nil {
		f.instance.Generation = f.target.Generation
		f.instance.Status.ObservedGeneration = f.target.Generation
		f.instance.Status.Conditions = f.target.Status.Conditions
	}
	at := f.op.CreatedAt
	record, err := json.Marshal(map[string]any{
		"operation":     f.op.ID,
		"project":       f.op.Project,
		"cluster":       f.op.Cluster,
		"instance":      f.op.Instance,
		"action":        action,
		"requestDigest": f.op.RequestDigest,
		"dispatchedAt":  at,
		"approvers":     []any{map[string]string{"subject": "bob"}},
		"termsDigest":   "sha256:" + strings.Repeat("1", 64),
	})
	require.NoError(t, err)
	dispatch := commitpoint.Dispatch{Operation: f.op.ID, DispatchedAt: at}
	dispatch.Record, dispatch.RecordDigest, err = opjournal.CanonicalRequest(record)
	require.NoError(t, err)
	f.target.Adopted, f.target.managementDigest = true, "accepted-plan"
	f.target.approvalID = "instance-approval"
	return &deliveryFixture{
		memoryDelivery: &memoryDelivery{op: f.op, target: f.target, atReserve: f.target, dispatch: dispatch},
		kube:           &scriptedAPI{enrollment: f.enrollment, instance: f.instance},
		now:            at,
	}
}

func (f *deliveryFixture) reconcile(ctx context.Context) error {
	// A fresh requester on every call, sharing only durable and cluster state.
	r := requester{store: f.memoryDelivery, api: f.kube, cluster: "cluster-1", maxAge: time.Minute, now: func() time.Time { return f.now }}
	return r.Reconcile(ctx, "project-a", "op-1")
}

func TestDeliveryRequiresCommittedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*deliveryFixture)
	}{
		{"requested", func(f *deliveryFixture) { f.op.State = opjournal.StateRequested }},
		{"approved", func(f *deliveryFixture) { f.op.State = opjournal.StateApproved }},
		{"wrong project", func(f *deliveryFixture) { f.op.Project = "other" }},
		{"wrong cluster", func(f *deliveryFixture) { f.op.Cluster = "other" }},
		{"wrong dispatch", func(f *deliveryFixture) { f.dispatch.Operation = "other" }},
		{"request digest", func(f *deliveryFixture) { f.op.Request = json.RawMessage(bootstrapRequest) }},
		{"record digest", func(f *deliveryFixture) { f.dispatch.RecordDigest = "wrong" }},
		{"checkpoint", func(f *deliveryFixture) { f.d = delivery{Revision: 1, DispatchDigest: "wrong"} }},
		{"clock", func(f *deliveryFixture) { f.now = f.now.Add(-time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDelivery(t, "Upgrade")
			tc.edit(f)
			require.Error(t, f.reconcile(t.Context()))
			require.Zero(t, f.kube.reads)
			require.Zero(t, f.kube.creates)
		})
	}
	// A well-formed dispatchedAt that is not the journal's must be refused by the
	// comparison itself, not by failing to parse. A zero time on both sides agrees
	// with itself, so only the zero check refuses it.
	for name, at := range map[string]string{
		"dispatchedAt other time":      "2031-01-02T03:04:05Z",
		"dispatchedAt zero time":       "0001-01-01T00:00:00Z",
		"dispatchedAt zero both sides": "0001-01-01T00:00:00Z",
	} {
		t.Run(name, func(t *testing.T) {
			f := newDelivery(t, "Upgrade")
			var record map[string]any
			require.NoError(t, json.Unmarshal(f.dispatch.Record, &record))
			record["dispatchedAt"] = at
			if strings.HasSuffix(name, "both sides") {
				f.dispatch.DispatchedAt = time.Time{}
			}
			raw, err := json.Marshal(record)
			require.NoError(t, err)
			f.dispatch.Record, f.dispatch.RecordDigest, err = opjournal.CanonicalRequest(raw)
			require.NoError(t, err)
			require.ErrorIs(t, f.reconcile(t.Context()), errInvalidRequest)
			require.Zero(t, f.kube.reads)
			require.Zero(t, f.kube.creates)
		})
	}
	for _, field := range []string{"operation", "project", "cluster", "instance", "action", "requestDigest", "dispatchedAt"} {
		t.Run(field, func(t *testing.T) {
			f := newDelivery(t, "Upgrade")
			var record map[string]any
			require.NoError(t, json.Unmarshal(f.dispatch.Record, &record))
			record[field] = "other"
			raw, err := json.Marshal(record)
			require.NoError(t, err)
			f.dispatch.Record, f.dispatch.RecordDigest, err = opjournal.CanonicalRequest(raw)
			require.NoError(t, err)
			require.Error(t, f.reconcile(t.Context()))
			require.Zero(t, f.kube.reads)
			require.Zero(t, f.kube.creates)
		})
	}
}

func TestDeliveryNotExecutable(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   error
	}{
		{"Teardown", errTeardownDisabled},
		{"Restore", errUnsupportedAction},
	} {
		t.Run(tc.action, func(t *testing.T) {
			f := newDelivery(t, tc.action)
			require.ErrorIs(t, f.reconcile(t.Context()), tc.want)
			require.Zero(t, f.kube.reads)
			require.Zero(t, f.kube.creates)
			require.False(t, f.d.Attempted)
			require.Zero(t, f.d.Failures)
			require.Nil(t, f.d.RetryAt)
			require.Equal(t, opjournal.StateFailed, f.op.State)
			require.Len(t, f.events, 1)
			require.Equal(t, "NotExecutableInThisBuild", f.events[0].Reason)
			require.ErrorIs(t, f.reconcile(t.Context()), opjournal.ErrStale)
		})
	}
}

func TestDeliveryNotExecutableAfterRestart(t *testing.T) {
	f := newDelivery(t, "Restore")
	next := f.now.Add(time.Minute)
	f.d = delivery{Revision: 1, DispatchDigest: f.dispatch.RecordDigest, Failures: 1, RetryAt: &next}
	// A retry scheduled by a prior build cannot hide a terminal result.
	f.saveErr = errors.New("journal unavailable")
	require.ErrorIs(t, f.reconcile(t.Context()), f.saveErr)
	require.Empty(t, f.events)
	f.saveErr = nil
	require.ErrorIs(t, f.reconcile(t.Context()), errUnsupportedAction)
	require.Nil(t, f.d.RetryAt)
	require.Equal(t, opjournal.StateFailed, f.op.State)
	require.Zero(t, f.kube.reads)

	// A write already attempted by another build may still be running.
	f = newDelivery(t, "Restore")
	f.d = delivery{Revision: 1, DispatchDigest: f.dispatch.RecordDigest, Attempted: true}
	require.ErrorIs(t, f.reconcile(t.Context()), errUnsupportedAction)
	require.Empty(t, f.events)
	require.Equal(t, opjournal.StateDispatched, f.op.State)
}

func TestDeliveryPreflight(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*deliveryFixture)
	}{
		{"disconnected", func(f *deliveryFixture) { f.target.Connected = false }},
		{"unregistered", func(f *deliveryFixture) { f.target.EnrollmentVerified = false }},
		{"deleting", func(f *deliveryFixture) { f.target.Deleting = true }},
		{"expired", func(f *deliveryFixture) { f.now = f.now.Add(2 * time.Minute) }},
		{"moving", func(f *deliveryFixture) { f.kube.moving = true }},
		{"replaced", func(f *deliveryFixture) { f.kube.enrollment.UID = "other" }},
		{"not enrolled", func(f *deliveryFixture) { f.kube.enrollment.Generation++ }},
		{"terminating", func(f *deliveryFixture) { f.kube.instance.DeletionTimestamp = &metav1.Time{} }},
		{"generation", func(f *deliveryFixture) { f.target.Generation++ }},
		{"not ready", func(f *deliveryFixture) { f.kube.instance.Status.ObservedGeneration-- }},
		{"wrong action", func(f *deliveryFixture) {
			f.kube.enrollment.Status.Capability.ExecutableActions = []api.OperationAction{api.ActionBootstrap}
		}},
		{"empty registry", func(f *deliveryFixture) {
			f.kube.enrollment.Status.Capability.ExecutableActions = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDelivery(t, "Upgrade")
			tc.edit(f)
			require.Error(t, f.reconcile(t.Context()))
			require.Zero(t, f.kube.creates)
			require.False(t, f.d.Attempted)
			require.Empty(t, f.events)
		})
	}
	repair := newDelivery(t, "Upgrade")
	repair.kube.instance.Status.Conditions, repair.target.unfinished = nil, true
	require.NoError(t, repair.reconcile(t.Context()))
	require.Equal(t, 1, repair.kube.creates, "the last run failed part-way, so another may repair the instance")
	// These the executor would refuse, so the change ends here instead of waiting.
	replaced, exists := newDelivery(t, "Upgrade"), newDelivery(t, "Bootstrap")
	replaced.kube.instance.UID = "new"
	exists.kube.instance = newRequestFixture(t, "Upgrade").instance
	for _, f := range []*deliveryFixture{replaced, exists} {
		require.NoError(t, f.reconcile(t.Context()))
		require.Zero(t, f.kube.creates)
		require.Equal(t, opjournal.StateFailed, f.op.State)
	}
}

func TestDeliveryRecoversAfterSuccessfulCreateCheckpointFailure(t *testing.T) {
	ctx := t.Context()
	f := newDelivery(t, "Upgrade")
	checkpointErr := errors.New("checkpoint unavailable")
	f.kube.beforeCreate = func(context.Context) {
		// The reservation is durable. Fail only the save of the returned UID.
		f.saveErr = checkpointErr
	}
	require.ErrorIs(t, f.reconcile(ctx), checkpointErr)
	require.NotNil(t, f.kube.object)
	uid := string(f.kube.object.UID)
	require.NotEmpty(t, uid)
	require.True(t, f.d.Attempted)
	require.Empty(t, f.d.ObservedUID)
	require.NotNil(t, f.d.RetryAt)
	require.Empty(t, f.events)

	f.saveErr, f.kube.beforeCreate = nil, nil
	f.kube.decide(executor.Registry{api.ActionUpgrade: {Release: "v1.17.0"}})
	f.kube.object.Status.Phase = api.OperationSucceeded
	f.now = f.d.RetryAt.Add(time.Second)
	reads := f.kube.reads
	require.NoError(t, f.reconcile(ctx))
	require.Equal(t, reads+1, f.kube.reads, "recover by GET of the reserved operation")
	require.Equal(t, 1, f.kube.creates)
	require.Equal(t, uid, f.d.ObservedUID)
	require.Equal(t, opjournal.StateSucceeded, f.op.State)
	require.ErrorIs(t, f.reconcile(ctx), opjournal.ErrStale)
	require.Len(t, f.events, 1)
	require.Contains(t, string(f.events[0].Detail), uid)
}

func TestDeliveryLostResponseAndVerdicts(t *testing.T) {
	for _, tc := range []struct {
		action string
		phase  api.OperationPhase
		want   opjournal.State
		reason string
	}{
		{"Bootstrap", api.OperationSucceeded, opjournal.StateSucceeded, "Ready"},
		{"Upgrade", api.OperationFailed, opjournal.StateFailed, "RolloutFailed"},
		{"Upgrade", api.OperationRefused, opjournal.StateFailed, "NotExecutableInThisBuild"},
	} {
		t.Run(string(tc.phase), func(t *testing.T) {
			ctx := t.Context()
			f := newDelivery(t, tc.action)
			f.kube.loseResponse = true
			require.NoError(t, f.reconcile(ctx))
			require.Equal(t, "operation-uid", f.d.ObservedUID)
			require.Equal(t, f.dispatch.RecordDigest, f.d.DispatchDigest)
			obj := f.kube.object
			require.Equal(t, "dcop-op-1", obj.Name)
			require.Empty(t, obj.Namespace)
			require.Empty(t, obj.Status)
			obj.Status.Phase = api.OperationPending
			require.NoError(t, f.reconcile(ctx))
			if tc.phase == api.OperationRefused {
				f.kube.decide(nil)
			} else {
				f.kube.decide(executor.Registry{obj.Spec.Action: {Release: "v1.17.0"}})
				require.Equal(t, api.OperationPending, obj.Status.Phase)
				require.NoError(t, f.reconcile(ctx))
				obj.Status.Phase, obj.Status.Reason = tc.phase, tc.reason
				if tc.action == "Bootstrap" {
					f.kube.instance = newRequestFixture(t, "Upgrade").instance
				}
			}
			require.Empty(t, f.events)
			require.NoError(t, f.reconcile(ctx))
			require.ErrorIs(t, f.reconcile(ctx), opjournal.ErrStale)
			require.Len(t, f.events, 1)
			require.Equal(t, tc.want, f.op.State)
			require.Equal(t, tc.reason, f.events[0].Reason)
			require.Contains(t, string(f.events[0].Detail), string(tc.phase))
			require.Equal(t, 1, f.kube.creates)
		})
	}
}

func TestDeliveryReplicas(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	for range 2 {
		results := make(chan error, 8)
		for range cap(results) {
			go func() { results <- f.reconcile(t.Context()) }()
		}
		for range cap(results) {
			if err := <-results; err != nil {
				require.ErrorIs(t, err, opjournal.ErrStale)
			}
		}
		require.Equal(t, 1, f.kube.creates)
		f.kube.decide(nil)
	}
	require.Len(t, f.events, 1)
	require.Equal(t, opjournal.StateFailed, f.op.State)
}

func TestDeliveryAdoptsOnlyExactOperation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*api.InstanceOperation)
	}{
		{"already exists", nil},
		{"conflict", nil},
		{"dispatch", func(obj *api.InstanceOperation) { delete(obj.Annotations, dispatchAnnotation) }},
		{"binding", func(obj *api.InstanceOperation) { obj.Spec.EnrollmentUID = "other" }},
		{"nested spec", func(obj *api.InstanceOperation) { obj.Spec.Bootstrap.Size = "compact" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDelivery(t, "Bootstrap")
			require.NoError(t, f.reconcile(t.Context()))
			other := f.kube.object.DeepCopy()
			f.d = delivery{}
			if tc.name == "conflict" {
				f.kube.createErr = apierrors.NewConflict(operationResource, other.Name, errors.New("conflict"))
			}
			if tc.edit != nil {
				tc.edit(other)
			}
			f.kube.object = other
			err := f.reconcile(t.Context())
			if tc.edit == nil {
				require.NoError(t, err)
				require.Equal(t, "operation-uid", f.d.ObservedUID)
			} else {
				require.ErrorIs(t, err, errQuarantined)
				require.Empty(t, f.d.ObservedUID)
			}
			require.Empty(t, f.events)
		})
	}
}

func TestDeliveryQuarantine(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		edit         func(*deliveryFixture)
	}{
		{"gone", "OperationMissing", func(f *deliveryFixture) { f.kube.object = nil }},
		{"deleting", "ConflictingOperation", func(f *deliveryFixture) { f.kube.object.DeletionTimestamp = &metav1.Time{} }},
		{"uid", "ConflictingOperation", func(f *deliveryFixture) { f.kube.object.UID = "substitute" }},
		{"generation", "ConflictingOperation", func(f *deliveryFixture) {
			f.kube.object.Generation++
			f.kube.object.Status.ObservedGeneration = f.kube.object.Generation
		}},
		{"stale", "StaleVerdict", func(f *deliveryFixture) { f.kube.object.Status.ObservedGeneration-- }},
		{"protocol", "StaleVerdict", func(f *deliveryFixture) { f.kube.object.Status.ExecutorProtocolVersion++ }},
		{"digest", "BootstrapDigestMismatch", func(f *deliveryFixture) { f.kube.object.Status.InputDigest = "wrong" }},
		{"unknown", "UnknownVerdict", func(f *deliveryFixture) { f.kube.object.Status.Phase = "Maybe" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDelivery(t, "Bootstrap")
			ctx := t.Context()
			require.NoError(t, f.reconcile(ctx))
			f.kube.decide(executor.Registry{api.ActionBootstrap: {Release: "v1.17.0"}})
			f.kube.object.Status.Phase = api.OperationSucceeded
			tc.edit(f)
			require.ErrorIs(t, f.reconcile(ctx), errQuarantined)
			require.Equal(t, tc.reason, f.d.Quarantine)
			require.ErrorIs(t, f.reconcile(ctx), errQuarantined)
			require.Equal(t, "operation-uid", f.d.ObservedUID)
			require.Equal(t, opjournal.StateDispatched, f.op.State)
			require.Empty(t, f.events)
			require.Equal(t, 1, f.kube.creates)
		})
	}
}

func TestDeliveryReservationOutlastsCreate(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	f.kube.createErr = apierrors.NewTooManyRequests("busy", 0)
	f.kube.beforeCreate = func(ctx context.Context) {
		end, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(end), createTimeout)
		// A peer at the write timeout must leave the reservation alone while
		// the submitting replica records the throttle.
		f.now = f.now.Add(createTimeout)
		reads := f.kube.reads
		require.NoError(t, f.reconcile(t.Context()))
		require.Equal(t, reads, f.kube.reads)
	}
	require.ErrorIs(t, f.reconcile(t.Context()), f.kube.createErr)
	require.False(t, f.d.Attempted)
	require.Empty(t, f.d.Quarantine)
	require.NotNil(t, f.d.RetryAt)
}

func TestDeliveryRetryAndRestart(t *testing.T) {
	ctx := t.Context()
	f := newDelivery(t, "Upgrade")
	f.kube.loseResponse = true
	f.kube.getErr = apierrors.NewServiceUnavailable("temporarily unavailable")
	require.ErrorIs(t, f.reconcile(ctx), f.kube.getErr)
	require.True(t, f.d.Attempted)
	require.Empty(t, f.d.ObservedUID)
	reads := f.kube.reads
	require.NoError(t, f.reconcile(ctx))
	require.Equal(t, reads, f.kube.reads)
	require.WithinRange(t, *f.d.RetryAt, f.now.Add(time.Second/2), f.now.Add(time.Second))
	f.now = *f.d.RetryAt
	f.kube.getErr = nil
	require.NoError(t, f.reconcile(ctx))
	require.Equal(t, "operation-uid", f.d.ObservedUID)
	require.Equal(t, 1, f.kube.creates)
	require.Zero(t, f.d.Failures)
	require.Nil(t, f.d.RetryAt)

	f = newDelivery(t, "Bootstrap")
	f.kube.readErr = apierrors.NewTimeoutError("read failed", 0)
	for i := range 10 {
		require.ErrorIs(t, f.reconcile(ctx), f.kube.readErr)
		upper := time.Second << min(i, 6)
		require.WithinRange(t, *f.d.RetryAt, f.now.Add(upper/2), f.now.Add(upper))
		f.now = *f.d.RetryAt
	}
	require.Zero(t, f.kube.creates)
	f.kube.readErr = nil
	f.kube.createErr = apierrors.NewTooManyRequests("busy", 0)
	require.ErrorIs(t, f.reconcile(ctx), f.kube.createErr)
	f.now = *f.d.RetryAt
	f.kube.createErr = nil
	require.NoError(t, f.reconcile(ctx))
	require.Equal(t, "operation-uid", f.d.ObservedUID)
}

func TestDeliveryNoBlindRetry(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	f.saveErr = errors.New("intent not durable")
	require.ErrorIs(t, f.reconcile(t.Context()), f.saveErr)
	require.Zero(t, f.kube.creates)
	f.saveErr = nil
	f.kube.readErr = apierrors.NewForbidden(operationResource, "dcop-op-1", errors.New("denied"))
	require.ErrorIs(t, f.reconcile(t.Context()), errQuarantined)
	require.Zero(t, f.kube.creates)

	// The API server refused the create, so nothing exists and the change failed.
	f = newDelivery(t, "Upgrade")
	f.kube.createErr = apierrors.NewForbidden(operationResource, "dcop-op-1", errors.New("denied"))
	require.NoError(t, f.reconcile(t.Context()))
	require.Equal(t, opjournal.StateFailed, f.op.State)
	require.Equal(t, "CreateDenied", f.events[0].Reason)

	// An unknown outcome is never resent, and never called a failure.
	f = newDelivery(t, "Upgrade")
	f.kube.createErr = apierrors.NewTimeoutError("unknown outcome", 0)
	require.ErrorIs(t, f.reconcile(t.Context()), errQuarantined)
	require.Equal(t, "OperationMissing", f.d.Quarantine)
	f.kube.createErr = nil
	require.ErrorIs(t, f.reconcile(t.Context()), errQuarantined)
	require.Equal(t, 1, f.kube.creates)
	require.Empty(t, f.events)
}

// What was never sent fails at the submission limit. What was sent has no limit: its runner may
// still be working, or be restarted tomorrow and report how the run ended.
func TestDeliveryLimitCoversSubmissionOnly(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	f.kube.enrollment.Status.Capability.ExecutableActions = nil // no runner is connected
	require.ErrorIs(t, f.reconcile(t.Context()), ErrStaleBinding)
	require.Equal(t, opjournal.StateDispatched, f.op.State)
	f.now = f.now.Add(submitLimit)
	require.NoError(t, f.reconcile(t.Context()))
	require.Zero(t, f.kube.creates)
	require.Equal(t, opjournal.StateFailed, f.op.State)
	require.Equal(t, "NotSubmitted", f.events[0].Reason)

	f = newDelivery(t, "Upgrade")
	require.NoError(t, f.reconcile(t.Context()))
	reported := metav1.NewTime(f.now)
	f.kube.object.Status = api.InstanceOperationStatus{Phase: api.OperationRunning, Step: "upgrading services", ReportedAt: &reported}
	f.now = f.now.Add(48 * time.Hour)
	require.NoError(t, f.reconcile(t.Context()))
	require.Equal(t, opjournal.StateDispatched, f.op.State)
	require.Equal(t, "Running", f.d.Phase)
	require.Equal(t, "upgrading services", f.d.Step)
	require.True(t, f.d.ReportedAt.Equal(reported.Time))
}

// The owner withdrew between the approval and the submission: the answer is known, so it is given.
func TestDeliveryRefusedBeforeSubmission(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	f.kube.enrollment.Spec.ManagedInstances = nil
	require.NoError(t, f.reconcile(t.Context()))
	require.Zero(t, f.kube.creates)
	require.Equal(t, opjournal.StateFailed, f.op.State)
	require.Equal(t, "NotManaged", f.events[0].Reason)
}

// Settlement reads the existing operation before anything about the target. Once the
// create is sent, the target may be deleted, disconnected, replaced or lose the
// capability, and the executor may refuse BECAUSE of that: its verdict must still be
// recorded, not stranded behind a submission check until the deadline quarantines it.
func TestDeliverySettlementOutlivesEligibility(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*deliveryFixture)
	}{
		{"deleting", func(f *deliveryFixture) { f.target.Deleting = true }},
		{"disconnected", func(f *deliveryFixture) { f.target.Connected = false }},
		{"observe only", func(f *deliveryFixture) { f.target.managementDigest = "" }},
		{"expired", func(f *deliveryFixture) { f.now = f.now.Add(2 * time.Minute) }},
		{"capability", func(f *deliveryFixture) {
			f.kube.enrollment.Status.Capability.ExecutableActions = nil
		}},
		{"instance gone", func(f *deliveryFixture) { f.kube.instance = nil }},
		{"terminating", func(f *deliveryFixture) { f.kube.instance.DeletionTimestamp = &metav1.Time{} }},
		{"replaced", func(f *deliveryFixture) { f.kube.instance.UID = "new" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newDelivery(t, "Upgrade")
			require.NoError(t, f.reconcile(ctx))
			require.Equal(t, 1, f.kube.creates)
			require.True(t, f.d.Attempted)
			f.kube.decide(nil) // refused: this build executes nothing
			tc.edit(f)
			require.NoError(t, f.reconcile(ctx))
			require.Equal(t, opjournal.StateFailed, f.op.State)
			require.Len(t, f.events, 1)
			require.Equal(t, "NotExecutableInThisBuild", f.events[0].Reason)
			require.Equal(t, 1, f.kube.creates, "settlement never submits")
		})
	}
	// Settlement still holds the live object to what was submitted.
	f := newDelivery(t, "Upgrade")
	require.NoError(t, f.reconcile(t.Context()))
	f.kube.decide(nil)
	f.kube.object.Spec.Release = "v9.9.9"
	require.ErrorIs(t, f.reconcile(t.Context()), errQuarantined)
	require.Empty(t, f.events)
}

func TestDeliveryUnreadableAuthorization(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	f.targetErr = errors.New("management authorization unreadable")
	require.ErrorIs(t, f.reconcile(t.Context()), f.targetErr)
	require.Zero(t, f.kube.reads)
	require.Zero(t, f.kube.creates)
	require.Zero(t, f.d.Revision)
}

func TestDeliveryRequiresBothDecisionsBeforeClusterRead(t *testing.T) {
	for _, action := range []string{"Upgrade", "Bootstrap"} {
		for _, edit := range []func(*InventoryRecord){
			func(r *InventoryRecord) { r.Adopted = false },
			func(r *InventoryRecord) { r.managementDigest = "" },
			func(r *InventoryRecord) { r.approvalID = "" },
		} {
			f := newDelivery(t, action)
			edit(&f.target)
			require.ErrorIs(t, f.reconcile(t.Context()), ErrStaleBinding)
			require.Zero(t, f.kube.reads)
			require.Zero(t, f.kube.creates)
		}
	}
}

// Losing either decision after the unlocked read must stop the reservation.
func TestDeliveryReservationRechecksAdoption(t *testing.T) {
	for _, edit := range []func(*InventoryRecord){
		func(r *InventoryRecord) { r.Adopted = false },
		func(r *InventoryRecord) { r.managementDigest = "" },
		func(r *InventoryRecord) { r.managementDigest = "another-plan" },
		func(r *InventoryRecord) { r.approvalID = "" },
		func(r *InventoryRecord) { r.approvalID = "replacement" },
		func(r *InventoryRecord) { r.Binding.InstanceUID = "replacement" },
		func(r *InventoryRecord) { r.Generation++ },
	} {
		f := newDelivery(t, "Upgrade")
		edit(&f.atReserve)
		require.ErrorIs(t, f.reconcile(t.Context()), ErrStaleBinding)
		require.Zero(t, f.kube.creates)
		require.Zero(t, f.d.Revision)
	}
}

func TestDeliveryReservationRechecksDeletion(t *testing.T) {
	f := newDelivery(t, "Upgrade")
	f.atReserve.Deleting = true
	require.ErrorIs(t, f.reconcile(t.Context()), ErrStaleBinding)
	require.Zero(t, f.kube.creates)
	require.False(t, f.d.Attempted)
	f.atReserve.Deleting = false
	require.NoError(t, f.reconcile(t.Context()), "counterweight: a live instance is reserved and created")
	require.Equal(t, 1, f.kube.creates)
}
