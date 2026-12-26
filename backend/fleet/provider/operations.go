// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/version"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/auth"

	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

const maxOperations = 50

// operations says whether a managed instance can be changed. It holds no cluster credential: what
// it knows of a cluster is what the observer stored.
type operations struct {
	store   Store
	db      *gorm.DB
	journal *opjournal.Store
	maxAge  time.Duration
	now     func() time.Time
}

func newOperations(store Store, db *gorm.DB, maxAge time.Duration) *operations {
	// Any other store binds no project, and row security then shows it no operation.
	scope := func(*gorm.DB, string) error { return nil }
	if s, ok := store.(*PostgresStore); ok {
		scope = s.bindAdoptionProject
	}
	return &operations{store: store, db: db, journal: opjournal.New(db).WithScope(scope), maxAge: maxAge, now: time.Now}
}

// changeRequest is one change as a person asks for it. The binding comes from the inventory.
type changeRequest struct {
	Action     string               `json:"action"`
	Release    string               `json:"release,omitempty"`
	AreaChange *api.AreaChangeInput `json:"areaChange,omitempty"`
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
	active, err := o.active(ctx, project, id)
	if err != nil {
		return Preflight{}, nil, err
	}
	out, body := o.check(record, managed, facts, active, change)
	return out, body, nil
}

func (o *operations) check(record InventoryRecord, managed Management, facts clusterFacts, active bool, change changeRequest) (Preflight, json.RawMessage) {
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
	case currentReady(record.Status, record.Generation) != metav1.ConditionTrue:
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
func areaChoices(record InventoryRecord, approved []api.ApprovedRelease) (enable, disable []string) {
	enable, disable = []string{}, []string{}
	for _, area := range record.Spec.ExtraFunctionalAreas {
		if auth.IsAreaBoundCaller(area) {
			disable = append(disable, area)
		}
	}
	on, err := functionalarea.ResolveProfileAreas(record.Spec.Profile, record.Spec.ExtraFunctionalAreas)
	i := slices.IndexFunc(approved, func(r api.ApprovedRelease) bool { return r.Release == record.Spec.ImageVersion })
	if err != nil || i < 0 {
		return enable, disable
	}
	for _, image := range approved[i].Images {
		if functionalarea.Known(functionalarea.FunctionalArea(image.Name)) && !slices.Contains(on, image.Name) {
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

// active reports whether the instance has a change that is not over. One whose wait for approval
// ended is over, whether or not that is recorded yet.
func (o *operations) active(ctx context.Context, project, instance string) (bool, error) {
	ops, err := o.journal.List(ctx, project, instance, maxOperations)
	if err != nil {
		return false, err
	}
	for _, op := range ops {
		if o.overdue(op) {
			continue
		}
		if op.State == opjournal.StateRequested || op.State == opjournal.StateApproved || op.State == opjournal.StateDispatched {
			return true, nil
		}
	}
	return false, nil
}

func (o *operations) overdue(op opjournal.Operation) bool {
	return op.State == opjournal.StateRequested && op.ExpiresAt != nil && !o.now().Before(*op.ExpiresAt)
}
