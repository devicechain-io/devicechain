// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	dcv1 "github.com/devicechain-io/dc-k8s/api/v1"
	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/opjournal"
)

const (
	dispatchAnnotation = "core.devicechain.io/dispatch-digest"
	// submitLimit is how long an approved change may wait to be sent: for the runner to connect, or
	// for the instance to be ready again. Then it fails, having changed nothing.
	submitLimit       = 15 * time.Minute
	readTimeout       = 30 * time.Second
	createTimeout     = 30 * time.Second
	reservationMargin = 5 * time.Second
)

var errQuarantined = errors.New("requester: delivery requires reconciliation")

// Inject a direct (uncached) client for exactly one registered cluster.
// Only Delivery (requester_loop.go) constructs a requester.
type requesterClient interface {
	Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error
	Create(context.Context, client.Object, ...client.CreateOption) error
}

type requester struct {
	store   requesterStore
	cluster string
	api     requesterClient
	maxAge  time.Duration
	now     func() time.Time
}

func verifyDispatch(op opjournal.Operation, dispatch commitpoint.Dispatch) error {
	_, requestDigest, err := opjournal.CanonicalRequest(op.Request)
	if err != nil || requestDigest != op.RequestDigest {
		return errInvalidRequest
	}
	_, digest, err := opjournal.CanonicalRequest(dispatch.Record)
	if err != nil || digest != dispatch.RecordDigest || dispatch.Operation != op.ID {
		return errInvalidRequest
	}
	var id, project, cluster, instance, action, request, terms string
	var at time.Time
	var approvers []json.RawMessage
	err = requestFields(dispatch.Record, map[string]any{
		"operation": &id, "project": &project, "cluster": &cluster, "instance": &instance,
		"action": &action, "requestDigest": &request, "termsDigest": &terms,
		"dispatchedAt": &at, "approvers": &approvers,
	})
	if err != nil || id != op.ID || project != op.Project || cluster != op.Cluster ||
		instance != op.Instance || action != op.Action || request != requestDigest ||
		terms == "" || len(approvers) == 0 || at.IsZero() || !at.Equal(dispatch.DispatchedAt) {
		return errInvalidRequest
	}
	return nil
}

// Reconcile performs one due attempt. A change that was never sent fails once submitLimit passes.
// One that was sent is read for as long as it takes: only the cluster knows how it ended.
// Quarantine leaves the active journal entry in place for a person to close.
func (r requester) Reconcile(ctx context.Context, project, operationID string) error {
	op, dispatch, d, err := r.store.load(ctx, project, operationID)
	if err != nil {
		return err
	}
	if op.State != opjournal.StateDispatched {
		return opjournal.ErrStale
	}
	if op.Project != project || op.ID != operationID || op.Cluster != r.cluster || r.cluster == "" ||
		r.api == nil || r.maxAge <= 0 || r.now == nil {
		return errInvalidRequest
	}
	if err := verifyDispatch(op, dispatch); err != nil {
		return err
	}
	if d.Revision != 0 && d.DispatchDigest != dispatch.RecordDigest ||
		d.Failures < 0 || d.ObservedUID != "" && !d.Attempted {
		return errInvalidRequest
	}
	d.DispatchDigest = dispatch.RecordDigest
	if d.Quarantine != "" {
		return fmt.Errorf("%w: %s", errQuarantined, d.Quarantine)
	}
	now := r.now()
	if now.Before(dispatch.DispatchedAt) {
		return errInvalidRequest
	}
	if !d.Attempted && now.Sub(dispatch.DispatchedAt) >= submitLimit {
		return r.unsent(ctx, op, &d, "NotSubmitted", "")
	}
	requested, err := requestedOperation(op)
	if err != nil {
		// A recognized action this build cannot submit is terminal. Never
		// declare failure for a write another replica may already have sent.
		if !d.Attempted && (errors.Is(err, errUnsupportedAction) || errors.Is(err, errTeardownDisabled)) {
			if saveErr := r.unsent(ctx, op, &d, "NotExecutableInThisBuild", ""); saveErr != nil {
				return saveErr
			}
		}
		return err
	}
	if d.RetryAt != nil && now.Before(*d.RetryAt) {
		return nil
	}
	readCtx, cancelReads := context.WithTimeout(ctx, readTimeout)
	defer cancelReads()
	spec := requested.spec
	lookup := d.Attempted
	var target InventoryRecord
	// Eligibility applies only to submission. Settlement must still read a
	// refusal caused by deletion, disconnection or replacement of the target.
	if !lookup {
		target, err = r.store.Get(ctx, project, op.Instance)
		if err != nil {
			return err
		}
		if !target.managed() ||
			!target.belongsTo(project) || target.Binding.ClusterID != r.cluster ||
			(!target.PendingLaunch && !target.current(now, r.maxAge)) {
			return ErrStaleBinding
		}
		spec, err = r.liveSpec(readCtx, op, requested, target)
		if err != nil {
			var refusal clusterRefusal
			if errors.As(err, &refusal) {
				return r.unsent(ctx, op, &d, refusal.reason, refusal.message)
			}
			if errors.Is(err, errInvalidRequest) || errors.Is(err, ErrStaleBinding) {
				return err
			}
			return r.retry(ctx, op, &d, err)
		}
	}

	name := "dcop-" + op.ID
	var live api.InstanceOperation
	if !lookup {
		// Reserve the only create before sending it. If this process dies, the
		// next one can only GET until the outcome is known. Recheck deletion
		// and adoption under the instance lock. Leave time for clock skew and
		// saving the result before a peer can probe for the operation.
		until := r.now().Add(createTimeout + reservationMargin)
		d.Attempted, d.RetryAt = true, &until
		if err := r.store.reserve(ctx, op, &d, target); err != nil {
			return err
		}
		remaining := until.Sub(r.now()) - reservationMargin
		if remaining <= 0 {
			return r.quarantine(ctx, op, &d, "CreateDeadline")
		}
		live.ObjectMeta = metav1.ObjectMeta{Name: name, Annotations: map[string]string{dispatchAnnotation: d.DispatchDigest}}
		live.Spec = *spec.DeepCopy()
		writeCtx, cancel := context.WithTimeout(ctx, remaining)
		err = r.api.Create(writeCtx, &live)
		cancel()
		if apierrors.IsTooManyRequests(err) {
			// Explicit throttling rejected the write before admission.
			d.Attempted = false
			return r.retry(ctx, op, &d, err)
		}
		if denied(err) {
			return r.unsent(ctx, op, &d, "CreateDenied", "")
		}
	}
	if lookup || err != nil {
		// Includes timeout, conflict and AlreadyExists. A failed read is
		// never permission to submit another copy.
		live = api.InstanceOperation{}
		err = r.api.Get(readCtx, client.ObjectKey{Name: name}, &live)
		if apierrors.IsNotFound(err) {
			return r.quarantine(ctx, op, &d, "OperationMissing")
		}
		if err != nil {
			return r.retry(ctx, op, &d, err)
		}
	}
	if live.Name != name || live.Namespace != "" || live.UID == "" || live.Generation != 1 ||
		live.DeletionTimestamp != nil || live.Annotations[dispatchAnnotation] != d.DispatchDigest ||
		!equality.Semantic.DeepEqual(live.Spec, spec) ||
		(d.ObservedUID != "" && d.ObservedUID != string(live.UID)) {
		return r.quarantine(ctx, op, &d, "ConflictingOperation")
	}
	d.ObservedUID, d.Failures, d.RetryAt = string(live.UID), 0, nil
	status := live.Status
	d.observe(status)
	change := opjournal.Change{Project: project, Operation: op.ID, From: opjournal.StateDispatched, Reason: status.Reason}
	switch status.Phase {
	case "", api.OperationPending, api.OperationRunning:
		return r.store.save(ctx, op, &d, nil)
	case api.OperationSucceeded:
		if spec.Action == api.ActionBootstrap && status.InputDigest != spec.BootstrapDigest {
			return r.quarantine(ctx, op, &d, "BootstrapDigestMismatch")
		}
		change.To = opjournal.StateSucceeded
	case api.OperationFailed, api.OperationRefused:
		change.To = opjournal.StateFailed
	default:
		return r.quarantine(ctx, op, &d, "UnknownVerdict")
	}
	if status.ObservedGeneration != live.Generation || status.ExecutorProtocolVersion != spec.ProtocolVersion {
		return r.quarantine(ctx, op, &d, "StaleVerdict")
	}
	change.Detail, err = json.Marshal(map[string]string{"uid": d.ObservedUID, "phase": string(status.Phase),
		"reason": status.Reason, "message": d.Message, "step": d.Step})
	if err != nil {
		return err
	}
	return r.store.save(ctx, op, &d, &change)
}

// Bracket the target GET, including a confirmed absence, with the same
// enrollment resource version. Submission only: a new submission requires an
// absent Bootstrap target or a ready Upgrade target, and execution can change
// both, so settlement never calls this.
func (r requester) liveSpec(ctx context.Context, op opjournal.Operation, requested requestTranslation, target InventoryRecord) (api.InstanceOperationSpec, error) {
	var empty api.InstanceOperationSpec
	key := client.ObjectKey{Name: "cluster"}
	for range readAttempts {
		var before, after api.ExecutorEnrollment
		if err := r.api.Get(ctx, key, &before); err != nil {
			return empty, err
		}
		instance := &api.Instance{}
		err := r.api.Get(ctx, client.ObjectKey{Name: target.Binding.InstanceName}, instance)
		if apierrors.IsNotFound(err) {
			instance = nil
		} else if err != nil {
			return empty, err
		}
		if err := r.api.Get(ctx, key, &after); err != nil {
			return empty, err
		}
		if before.ResourceVersion == "" || before.ResourceVersion != after.ResourceVersion || before.UID != after.UID {
			continue
		}
		if instance != nil && (instance.DeletionTimestamp != nil || instance.Name != target.Binding.InstanceName || instance.UID == "") {
			return empty, ErrStaleBinding
		}
		built, err := requested.build(op, target, &after, instance)
		if err != nil {
			return empty, err
		}
		if !slices.Contains(after.Status.Capability.ExecutableActions, built.Spec.Action) {
			return empty, ErrStaleBinding
		}
		if instance != nil {
			status := dcv1.InstanceStatus{ObservedGeneration: instance.Status.ObservedGeneration, Conditions: instance.Status.Conditions}
			if instance.Generation != target.Generation ||
				currentReady(status, instance.Generation) != metav1.ConditionTrue && !target.unfinished {
				return empty, ErrStaleBinding
			}
		}
		return built.Spec, nil
	}
	return empty, ErrStaleBinding
}

func denied(err error) bool {
	return apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || apierrors.IsInvalid(err)
}

func (r requester) retry(ctx context.Context, op opjournal.Operation, d *delivery, cause error) error {
	if denied(cause) {
		return r.quarantine(ctx, op, d, "ReadDenied")
	}
	window := time.Second << min(d.Failures, 6)
	next := r.now().Add(window/2 + rand.N(window/2))
	d.Failures++
	d.RetryAt = &next
	if err := r.store.save(ctx, op, d, nil); err != nil {
		return err
	}
	return cause
}

// unsent ends a change that never reached the cluster, so nothing there can have changed.
func (r requester) unsent(ctx context.Context, op opjournal.Operation, d *delivery, reason, message string) error {
	d.Attempted, d.RetryAt, d.Message = false, nil, message
	detail, err := json.Marshal(map[string]string{"reason": reason, "message": message})
	if err != nil {
		return err
	}
	return r.store.save(ctx, op, d, &opjournal.Change{Project: op.Project, Operation: op.ID, From: opjournal.StateDispatched,
		To: opjournal.StateFailed, Reason: reason, Detail: detail})
}

func (r requester) quarantine(ctx context.Context, op opjournal.Operation, d *delivery, reason string) error {
	d.Quarantine, d.RetryAt = reason, nil
	if err := r.store.save(ctx, op, d, nil); err != nil {
		return err
	}
	return fmt.Errorf("%w: %s", errQuarantined, reason)
}
