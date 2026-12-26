// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/version"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"

	"github.com/devicechain-io/dc-fleet/commitpoint"
	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/settings"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

const maxOperations = 50

// operations requests, approves and reads changes to managed instances. It holds no cluster
// credential: what it knows of a cluster is what the observer stored, and an approved change is
// sent by Delivery, in the process that has the cluster's kubeconfig.
type operations struct {
	store   Store
	scope   opjournal.Scope // binds a transaction to one project's rows
	db      *gorm.DB
	journal *opjournal.Store
	commit  *commitpoint.Committer
	maxAge  time.Duration
	now     func() time.Time
}

func newOperations(store Store, db *gorm.DB, issuer string, standing BrowserStanding, maxAge time.Duration) *operations {
	// Any other store binds no project, and row security then shows it no operation.
	scope := func(*gorm.DB, string) error { return nil }
	if s, ok := store.(*PostgresStore); ok {
		scope = s.bindAdoptionProject
	}
	return &operations{store: store, scope: scope, db: db, journal: opjournal.New(db).WithScope(scope),
		commit: commitpoint.New(db, issuer, standing).WithScope(scope), maxAge: maxAge, now: time.Now}
}

// journalFor is the journal for a change actor makes under permission. Each of its transactions
// holds the grant until it ends: one revoked since the request was admitted changes nothing.
func (o *operations) journalFor(actor Actor, permission string) *opjournal.Store {
	return o.journal.WithScope(func(tx *gorm.DB, project string) error {
		if err := requireGrant(tx, project, actor, permission); err != nil {
			return err
		}
		return o.scope(tx, project)
	})
}

// changeRequest is one change as a person asks for it. The binding comes from the inventory.
type changeRequest struct {
	Action     string               `json:"action"`
	Release    string               `json:"release,omitempty"`
	AreaChange *api.AreaChangeInput `json:"areaChange,omitempty"`
}

// asked reports whether op is this same change. An area change does not choose the release its
// request carries.
func (c changeRequest) asked(op opjournal.Operation) (bool, error) {
	body, err := decodeRequesterBody(op.Request)
	if err != nil {
		return false, err
	}
	prior := changeRequest{Action: op.Action, Release: body.Release, AreaChange: body.AreaChange}
	if c.AreaChange != nil {
		c.Release, prior.Release = "", ""
	}
	want, err := json.Marshal(c)
	if err != nil {
		return false, err
	}
	got, err := json.Marshal(prior)
	return bytes.Equal(want, got), err
}

// Problem is one reason a change cannot be requested now. Detail is the executor's own wording.
type Problem struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Preflight is what is known before anything is asked of the cluster. The runner still rehearses
// the change against the live instance before it changes anything.
type Preflight struct {
	Ready          bool     `json:"ready"`
	CurrentRelease string   `json:"currentRelease"`
	Releases       []string `json:"releases"`
	// EnableAreas and DisableAreas are what an area change may name on this instance.
	EnableAreas  []string  `json:"enableAreas"`
	DisableAreas []string  `json:"disableAreas"`
	Problems     []Problem `json:"problems"`
}

type Progress struct {
	Phase      string     `json:"phase,omitempty"`
	Step       string     `json:"step,omitempty"`
	Message    string     `json:"message,omitempty"`
	ReportedAt *time.Time `json:"reportedAt,omitempty"`
	// Attention says why delivery stopped and a person has to look. The outcome is unknown.
	Attention string `json:"attention,omitempty"`
}

// PendingApproval is what an approver of a waiting change needs. Digest covers the whole request.
type PendingApproval struct {
	Digest string `json:"digest"`
	// The requester may approve only as the sole approver, after SelfAfter, by typing SelfPhrase.
	SelfAfter  time.Time `json:"selfAfter"`
	SelfPhrase string    `json:"selfPhrase"`
}

type OperationEvent struct {
	State string    `json:"state"`
	By    string    `json:"by,omitempty"`
	At    time.Time `json:"at"`
}

type Operation struct {
	ID string `json:"id"`
	changeRequest
	State       string           `json:"state"`
	Reason      string           `json:"reason,omitempty"`
	RequestedBy string           `json:"requestedBy"`
	RequestedAt time.Time        `json:"requestedAt"`
	UpdatedAt   time.Time        `json:"updatedAt"`
	ExpiresAt   *time.Time       `json:"expiresAt,omitempty"`
	Progress    *Progress        `json:"progress,omitempty"`
	Approval    *PendingApproval `json:"approval,omitempty"`
	Events      []OperationEvent `json:"events,omitempty"`
}

// refusal is an answer to the caller: an HTTP status and a stable code.
type refusal struct {
	status   int
	code     string
	problems []Problem
}

func (r refusal) Error() string { return r.code }

type clusterFacts struct {
	enrollment *api.ExecutorEnrollment
	delivered  *time.Time
}

func (o *operations) facts(ctx context.Context, project, cluster string) (clusterFacts, error) {
	var rows []struct {
		Executor   *string
		DeliveryAt *time.Time
	}
	if err := o.db.WithContext(ctx).Raw(`SELECT executor::text AS executor, delivery_at FROM provider_clusters
		WHERE project_id = ? AND id = ?`, project, cluster).Scan(&rows).Error; err != nil {
		return clusterFacts{}, err
	}
	if len(rows) != 1 {
		return clusterFacts{}, ErrNotFound
	}
	f := clusterFacts{delivered: rows[0].DeliveryAt}
	if rows[0].Executor != nil {
		f.enrollment = &api.ExecutorEnrollment{}
		if err := json.Unmarshal([]byte(*rows[0].Executor), f.enrollment); err != nil {
			return clusterFacts{}, err
		}
	}
	return f, nil
}

// preflight checks change against the last observation, and returns the request to journal when
// nothing stands in its way.
func (o *operations) preflight(ctx context.Context, project, id string, change changeRequest) (Preflight, json.RawMessage, error) {
	record, err := o.store.Get(ctx, project, id)
	if err != nil {
		return Preflight{}, nil, err
	}
	managed, err := o.store.Management(ctx, project, id)
	if err != nil {
		return Preflight{}, nil, err
	}
	facts, err := o.facts(ctx, project, record.Binding.ClusterID)
	if err != nil {
		return Preflight{}, nil, err
	}
	active, unfinished, err := o.inFlight(ctx, project, id)
	if err != nil {
		return Preflight{}, nil, err
	}
	out, body := o.check(record, managed, facts, active, unfinished, change)
	return out, body, nil
}

func (o *operations) check(record InventoryRecord, managed Management, facts clusterFacts, active, unfinished bool, change changeRequest) (Preflight, json.RawMessage) {
	now := o.now()
	out := Preflight{CurrentRelease: record.Spec.ImageVersion, Releases: []string{}, EnableAreas: []string{}, DisableAreas: []string{}, Problems: []Problem{}}
	problem := func(code, detail string) { out.Problems = append(out.Problems, Problem{code, detail}) }
	if facts.enrollment != nil {
		for _, r := range facts.enrollment.Spec.ApprovedReleases {
			out.Releases = append(out.Releases, r.Release)
		}
	}
	if facts.enrollment != nil {
		out.EnableAreas, out.DisableAreas = areaChoices(record, facts.enrollment.Spec.ApprovedReleases)
	}
	if managed.State != ManagementActive {
		problem("NotManaged", "")
	}
	switch {
	case facts.enrollment == nil || !record.current(now, o.maxAge) || record.Deleting:
		problem("StaleObservation", "")
	case currentReady(record.Status, record.Generation) != metav1.ConditionTrue && !unfinished:
		problem("InstanceNotReady", "")
	}
	if facts.delivered == nil || now.Sub(*facts.delivered) > o.maxAge {
		problem("DeliveryOff", "")
	}
	if active {
		problem("OperationActive", "")
	}
	action, err := requesterAction(stepapproval.Action(change.Action))
	if err != nil || action == api.ActionBootstrap {
		problem("ActionUnsupported", "")
		return out, nil
	}
	if facts.enrollment != nil && (facts.enrollment.Status.Capability == nil ||
		!slices.Contains(facts.enrollment.Status.Capability.ExecutableActions, action)) {
		problem("RunnerOffline", "")
	}
	release := change.Release
	if action == api.ActionAreaChange {
		release = record.Spec.ImageVersion // an area change never moves the release
		if c := change.AreaChange; c != nil && (c.Disable != "" && !slices.Contains(out.DisableAreas, string(c.Disable)) ||
			slices.ContainsFunc(c.Enable, func(a api.AreaName) bool { return !slices.Contains(out.EnableAreas, string(a)) })) {
			problem("AreaNotAvailable", "")
		}
	} else if from, to := semver(record.Spec.ImageVersion), semver(release); from != nil && to != nil && to.LessThan(from) {
		problem("OlderRelease", "")
	}
	body, err := json.Marshal(requesterBody{Version: 1, ProtocolVersion: api.ExecutorProtocolVersion, Action: change.Action,
		Binding: record.Binding, Release: release, AreaChange: change.AreaChange})
	if err != nil {
		problem("InvalidRequest", "")
		return out, nil
	}
	canonical, digest, err := opjournal.CanonicalRequest(body)
	if err != nil {
		problem("InvalidRequest", "")
		return out, nil
	}
	requested, err := requestedOperation(opjournal.Operation{ID: "preflight", Project: record.Project, Cluster: record.Binding.ClusterID,
		Instance: record.ID, Action: change.Action, Request: canonical, RequestDigest: digest,
		Requester: opjournal.Actor{Subject: "preflight"}, CreatedAt: now})
	if err != nil {
		problem("InvalidRequest", "")
		return out, nil
	}
	if len(out.Problems) == 0 {
		instance := &api.Instance{ObjectMeta: metav1.ObjectMeta{Name: record.Binding.InstanceName, UID: types.UID(record.Binding.InstanceUID)}}
		op := opjournal.Operation{Project: record.Project, Cluster: record.Binding.ClusterID, Instance: record.ID}
		var refused clusterRefusal
		if _, err := requested.build(op, record, facts.enrollment, instance); errors.As(err, &refused) {
			problem(refused.reason, refused.message)
		} else if err != nil {
			problem("StaleObservation", "")
		}
	}
	out.Ready = len(out.Problems) == 0
	return out, canonical
}

// areaChoices are the areas that could be enabled, which the approved release has an image for, and
// those that could be disabled: areas added to the profile that keep their data by themselves.
// A run writes the declaration first, so one that was interrupted leaves it ahead of what is
// deployed. Both directions then stay available, so the same change can be requested again.
func areaChoices(record InventoryRecord, approved []api.ApprovedRelease) (enable, disable []string) {
	enable, disable = []string{}, []string{}
	declared := record.Spec.ExtraFunctionalAreas
	present := map[string]bool{} // only the areas the status reports on
	for _, area := range record.Status.Areas {
		if area.Present != nil {
			present[area.Name] = *area.Present
		}
		if auth.IsAreaBoundCaller(area.Name) && present[area.Name] && area.Enabled != nil && !*area.Enabled {
			disable = append(disable, area.Name)
		}
	}
	for _, area := range declared {
		if auth.IsAreaBoundCaller(area) && !slices.Contains(disable, area) {
			disable = append(disable, area)
		}
	}
	on, err := functionalarea.ResolveProfileAreas(record.Spec.Profile, declared)
	i := slices.IndexFunc(approved, func(r api.ApprovedRelease) bool { return r.Release == record.Spec.ImageVersion })
	if err != nil || i < 0 {
		return enable, disable
	}
	for _, image := range approved[i].Images {
		there, reported := present[image.Name]
		missing := reported && !there && slices.Contains(declared, image.Name)
		if functionalarea.Known(functionalarea.FunctionalArea(image.Name)) && (missing || !slices.Contains(on, image.Name)) {
			enable = append(enable, image.Name)
		}
	}
	slices.Sort(enable)
	return enable, disable
}

func semver(release string) *version.Version {
	v, err := version.ParseSemantic(release)
	if err != nil {
		return nil
	}
	return v
}

// inFlight says whether instance has a change under way, and whether its last run failed after it
// had started. Such a run may have left the instance not ready, which only another change repairs.
func (o *operations) inFlight(ctx context.Context, project, instance string) (active, unfinished bool, err error) {
	ops, err := o.journal.List(ctx, project, instance, maxOperations)
	if err != nil {
		return false, false, err
	}
	sent, err := o.deliveries(ctx, ops)
	if err != nil {
		return false, false, err
	}
	last := opjournal.State("") // of the newest change that a runner started and that has ended
	for _, op := range ops {
		switch op.State {
		case opjournal.StateRequested, opjournal.StateApproved, opjournal.StateDispatched:
			active = active || !o.overdue(op)
		case opjournal.StateSucceeded, opjournal.StateFailed:
			switch api.OperationPhase(sent[op.ID].Phase) {
			case api.OperationRunning, api.OperationSucceeded, api.OperationFailed:
				if last == "" {
					last = op.State
				}
			}
		}
	}
	return active, last == opjournal.StateFailed, nil
}

func (o *operations) overdue(op opjournal.Operation) bool {
	return op.State == opjournal.StateRequested && op.ExpiresAt != nil && !o.now().Before(*op.ExpiresAt)
}

func (a Actor) session() opjournal.Actor {
	return opjournal.Actor{Issuer: a.Issuer, Subject: a.Subject, Incarnation: a.Incarnation, Sid: a.Sid}
}

func (o *operations) request(ctx context.Context, project, id, requestID string, actor Actor, change changeRequest) (Operation, error) {
	journal := o.journalFor(actor, PermissionRequest)
	// A retry finds what it already asked for, whatever has changed since.
	ops, err := journal.List(ctx, project, id, maxOperations)
	if err != nil {
		return Operation{}, err
	}
	for _, op := range ops {
		if op.RequestID == requestID && op.Requester == actor.session() {
			if same, err := change.asked(op); err != nil {
				return Operation{}, err
			} else if !same {
				return Operation{}, opjournal.ErrRequestReused
			}
			return o.view(ctx, op, false)
		}
		if o.overdue(op) {
			_, err := journal.Transition(ctx, opjournal.Change{Project: project, Operation: op.ID,
				From: opjournal.StateRequested, To: opjournal.StateExpired, Reason: string(approval.CodeEnvelopeExpired)})
			if err != nil && !errors.Is(err, opjournal.ErrStale) {
				return Operation{}, err
			}
		}
	}
	checked, body, err := o.preflight(ctx, project, id, change)
	if err != nil {
		return Operation{}, err
	}
	if !checked.Ready {
		return Operation{}, refusal{status: 409, code: "PreflightFailed", problems: checked.Problems}
	}
	expires := o.now().Add(o.effective().Get(settings.ApprovalWaitMax))
	op, err := journal.Request(ctx, opjournal.NewOperation{Project: project, Instance: id, Action: change.Action,
		Request: body, Requester: actor.session(), RequestID: requestID, ExpiresAt: &expires})
	if err != nil {
		return Operation{}, err
	}
	return o.view(ctx, op, false)
}

// effective are the compiled timers: nothing stores a change to them yet.
func (o *operations) effective() settings.Effective { return settings.Resolve(nil, nil) }

func (o *operations) terms(op opjournal.Operation) (approval.Terms, string, error) {
	requested, err := requestedOperation(op)
	if err != nil {
		return approval.Terms{}, "", err
	}
	terms, err := stepapproval.Terms(requested.step(op), o.effective())
	if err != nil {
		return approval.Terms{}, "", err
	}
	digest, err := approval.Digest(terms)
	return terms, digest, err
}

// approve records one approval and lets the change go when it is enough. The caller proved a
// fresh second factor by signing in again: stepUp is when.
func (o *operations) approve(ctx context.Context, project, instance, id string, actor Actor, digest, phrase string) (Operation, approval.Decision, error) {
	var none approval.Decision
	op, err := o.find(ctx, project, instance, id)
	if err != nil {
		return Operation{}, none, err
	}
	eff := o.effective()
	if age := o.now().Sub(time.Unix(actor.stepUp, 0)); actor.stepUp == 0 || age > eff.Get(settings.StepUpMaxAge) {
		return Operation{}, none, refusal{status: 403, code: "StepUpRequired"}
	}
	terms, want, err := o.terms(op)
	if err != nil {
		return Operation{}, none, err
	}
	if digest != want {
		return Operation{}, none, refusal{status: 409, code: "TermsChanged"}
	}
	stepUp := time.Unix(actor.stepUp, 0).UTC()
	given := commitpoint.Approval{Approver: actor.session(), TermsDigest: want, StepUpAt: &stepUp}
	if actor.Subject == op.Requester.Subject {
		// Checked before it is recorded: this sign-in can approve these terms only once.
		if o.now().Before(op.CreatedAt.Add(approval.CoolingOff)) {
			return Operation{}, none, refusal{status: 409, code: "CoolingOff"}
		}
		if phrase != approval.ExpectedConfirmation(terms) {
			return Operation{}, none, refusal{status: 409, code: "PhraseMismatch"}
		}
		given.SelfApproved, given.Confirmation = true, phrase
	}
	if op.State == opjournal.StateRequested {
		if err := o.commit.Approve(ctx, project, id, given); err != nil && !errors.Is(err, commitpoint.ErrAlreadyApproved) {
			return Operation{}, none, err
		}
	}
	result, err := o.commit.Commit(ctx, project, id, terms, eff)
	if err != nil {
		return Operation{}, none, err
	}
	if op, err = o.journal.Get(ctx, project, id); err != nil {
		return Operation{}, none, err
	}
	view, err := o.view(ctx, op, true)
	return view, result.Decision, err
}

// end cancels a change nobody approved yet, or closes one whose outcome delivery cannot learn.
func (o *operations) end(ctx context.Context, project, instance, id string, actor Actor, closing bool) (Operation, error) {
	op, err := o.find(ctx, project, instance, id)
	if err != nil {
		return Operation{}, err
	}
	permission := PermissionRequest
	change := opjournal.Change{Project: project, Operation: id, From: opjournal.StateRequested, To: opjournal.StateCancelled,
		Reason: "Cancelled", Actor: actor.session()}
	if closing {
		d, err := o.deliveries(ctx, []opjournal.Operation{op})
		if err != nil {
			return Operation{}, err
		}
		if d[id].Quarantine == "" {
			return Operation{}, refusal{status: 409, code: "NotStuck"}
		}
		permission = PermissionApprove
		change.From, change.To, change.Reason = opjournal.StateDispatched, opjournal.StateFailed, "ClosedUnknownOutcome"
	}
	if op, err = o.journalFor(actor, permission).Transition(ctx, change); err != nil {
		return Operation{}, err
	}
	return o.view(ctx, op, true)
}

// find reads one operation of the instance the caller named.
func (o *operations) find(ctx context.Context, project, instance, id string) (opjournal.Operation, error) {
	op, err := o.journal.Get(ctx, project, id)
	if err == nil && op.Instance != instance {
		return opjournal.Operation{}, ErrNotFound
	}
	return op, err
}

func (o *operations) list(ctx context.Context, project, instance string) ([]Operation, error) {
	if _, err := o.store.Get(ctx, project, instance); err != nil {
		return nil, err
	}
	ops, err := o.journal.List(ctx, project, instance, maxOperations)
	if err != nil {
		return nil, err
	}
	sent, err := o.deliveries(ctx, ops)
	if err != nil {
		return nil, err
	}
	out := make([]Operation, 0, len(ops))
	for _, op := range ops {
		view, err := o.viewOf(op, sent[op.ID])
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func (o *operations) view(ctx context.Context, op opjournal.Operation, events bool) (Operation, error) {
	sent, err := o.deliveries(ctx, []opjournal.Operation{op})
	if err != nil {
		return Operation{}, err
	}
	out, err := o.viewOf(op, sent[op.ID])
	if err != nil || !events {
		return out, err
	}
	history, err := o.journal.OperationEvents(ctx, op.Project, op.ID)
	if err != nil {
		return Operation{}, err
	}
	for _, e := range history {
		out.Events = append(out.Events, OperationEvent{State: string(e.Type), By: e.Actor.Subject, At: e.At})
	}
	return out, nil
}

func (o *operations) viewOf(op opjournal.Operation, d delivery) (Operation, error) {
	body, err := decodeRequesterBody(op.Request)
	if err != nil {
		return Operation{}, err
	}
	out := Operation{ID: op.ID, changeRequest: changeRequest{Action: op.Action, Release: body.Release, AreaChange: body.AreaChange},
		State: string(op.State), Reason: op.StateReason, RequestedBy: op.Requester.Subject, RequestedAt: op.CreatedAt,
		UpdatedAt: op.LastProgressAt}
	if d.Phase+d.Step+d.Message+d.Quarantine != "" {
		out.Progress = &Progress{Phase: d.Phase, Step: d.Step, Message: d.Message, ReportedAt: d.ReportedAt, Attention: d.Quarantine}
	}
	switch {
	case o.overdue(op): // the write that needs it records it
		out.State, out.Reason = string(opjournal.StateExpired), string(approval.CodeEnvelopeExpired)
	case op.State == opjournal.StateRequested:
		out.ExpiresAt = op.ExpiresAt
		terms, digest, err := o.terms(op)
		if err != nil {
			return Operation{}, err
		}
		out.Approval = &PendingApproval{Digest: digest, SelfAfter: op.CreatedAt.Add(approval.CoolingOff),
			SelfPhrase: approval.ExpectedConfirmation(terms)}
	}
	return out, nil
}

func (o *operations) deliveries(ctx context.Context, ops []opjournal.Operation) (map[string]delivery, error) {
	out := make(map[string]delivery, len(ops))
	if len(ops) == 0 {
		return out, nil
	}
	ids := make([]string, len(ops)) // at most maxOperations
	for i, op := range ops {
		ids[i] = op.ID
	}
	var rows []struct {
		OperationID string
		Row         delivery `gorm:"embedded"` // named: gorm skips an embedded unexported type
	}
	if err := o.journal.Within(ctx, ops[0].Project, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT operation_id, `+deliveryColumns+`
			FROM provider_instance_operation_deliveries WHERE operation_id IN ?`, ids).Scan(&rows).Error
	}); err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.OperationID] = r.Row
	}
	return out, nil
}

// validRequestID bounds a caller's idempotency key to what the journal can keep.
func validRequestID(id string) bool {
	return len(id) >= 8 && len(id) <= 64 && !strings.ContainsFunc(id, func(r rune) bool {
		return r != '-' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	})
}
