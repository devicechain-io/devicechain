// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Public coordinates only. Request belongs to this operation. Install owns
// the immutable inputs, workload annotations and the Helm release scope.
type providerUpgradeReceipt struct {
	Install, From, To string
	Base              int
	Observer          fleetImage
	Previous          []string
	Migrated          int
}

func (op providerOperation) installRequest() string {
	if op.Upgrade != nil {
		return op.Upgrade.Install
	}
	return op.Request
}

func (s providerReceipt) validUpgrade() bool {
	op := s.Operation
	u := op.Upgrade
	if op.Kind != "upgrade" {
		return u == nil
	}
	if u == nil || !fleetNamespaceRE.MatchString(u.Install) || u.Install == op.Request ||
		u.Base < 2 || s.Revision < u.Base || u.Migrated < 0 || u.Migrated > 2 ||
		s.Revision > u.Base && u.Migrated != 2 || slices.Contains(u.Previous, op.Request) {
		return false
	}
	switch op.Phase {
	case completedPhase:
		return s.Version == u.To && u.Migrated == 2 && s.Revision > u.Base && op.Withdrawal == nil
	case "withdrawing", "publishing", "private":
		return s.Version == u.From && (s.Revision != u.Base || op.Phase == "withdrawing")
	}
	return false
}

func (s providerReceipt) acceptUpgrade(want providerOperation, version string) error {
	op := s.Operation
	if op.Phase != completedPhase && (op.Kind != "upgrade" || op.Request != want.Request) {
		return op.conflict()
	}
	if s.ReservationUID == "" || op.Target != want.Target || s.EscrowFingerprint == "" ||
		op.Kind != "install" && op.Kind != "upgrade" || want.Request == op.installRequest() {
		return errReceipt
	}
	if u := op.Upgrade; u != nil {
		if slices.Contains(u.Previous, want.Request) || op.Request == want.Request && u.To != version {
			return errors.New("provider upgrade request already bound to another operation or release")
		}
	}
	return nil
}

var errUpgradePair = errors.New("provider upgrade requires a released dcctl and an explicitly qualified forward pair or the identical release. Downgrades and skipped minors are refused")

// Add exact source pins only after overlap and interruption qualification
// with the target binary. v2.0.0 is the first installable console. No
// earlier build is an upgrade source. There is no operator override.
type providerPair struct {
	images  providerImages
	schemas [2]providerUpgradeSchema
	// running lists, per image repository, the platform digests a node may
	// report for the source's pinned image index. The source release is not
	// in this binary's stamped manifest, so these come from qualification.
	running map[string][]string
}
type providerPairs map[[2]string]providerPair

var qualifiedProviderPairs = providerPairs{}

func (pairs providerPairs) source(from string, target providerImages) (providerPair, error) {
	to := target.operator.Tag
	a, ok := parseRelease(from)
	b, valid := parseRelease(to)
	if !ok || !valid || a.core[0] != 2 || b.core[0] != 2 || len(a.pre)+len(b.pre) != 0 ||
		from != fmt.Sprintf("v%d.%d.%d", a.core[0], a.core[1], a.core[2]) ||
		to != fmt.Sprintf("v%d.%d.%d", b.core[0], b.core[1], b.core[2]) ||
		a.compare(b) > 0 || b.core[1]-a.core[1] > 1 {
		return providerPair{}, errUpgradePair
	}
	if from == to {
		return providerPair{images: target}, nil
	}
	source, ok := pairs[[2]string{from, to}]
	if !ok || source.images.operator.Tag != from {
		return providerPair{}, errUpgradePair
	}
	return source, nil
}

func (r *providerRollout) revisionScope() string {
	if r.upgradeRequest != "" {
		return r.scope() + "/upgrade/" + r.upgradeRequest
	}
	return r.scope()
}

func (r *providerRollout) sourceRevision(v int) bool {
	return r.source != nil && v <= r.sourceRevisionNumber
}

func (r *providerRollout) previousObject(key string) *unstructured.Unstructured {
	if r.source != nil {
		return r.source.phases[providerPrivatePhase].objects[key]
	}
	return r.phases[providerIdentityPhase].objects[key]
}

func (r *providerRollout) canRoll(kind, name string) bool {
	if r.source == nil {
		return name == identityService && (kind == "Deployment" || kind == "NetworkPolicy")
	}
	return kind == "StatefulSet" && name == brokerService || kind == "Deployment" && (name == identityService || name == providerService)
}

// The reconciler visits the broker, identity and console in this order.
// Also wait on an already submitted update after a lost reply.
func (r *providerRollout) waitUpgrade(ctx context.Context, kind, name string) error {
	if r.source == nil || !r.canRoll(kind, name) {
		return nil
	}
	if name == brokerService {
		return r.until(ctx, r.brokerReady)
	}
	return r.until(ctx, func(ctx context.Context) error { return r.ready(ctx, name == providerService) })
}

// Render both releases locally. The shared observer keeps its original
// image in Helm as well as in the running Deployment.
func (r *providerRollout) upgradeCharts(s providerReceipt, request string, pairs providerPairs) (*providerUpgradeReceipt, error) {
	u := &providerUpgradeReceipt{Install: s.Operation.installRequest(), From: s.Version, To: r.img.operator.Tag, Base: s.Revision}
	if last := s.Operation.Upgrade; last != nil {
		if s.Operation.Request == request && s.Operation.Phase != completedPhase {
			u = last
		} else {
			u.Observer = last.Observer
			u.Previous = append(slices.Clone(last.Previous), s.Operation.Request)
		}
	}
	pair, err := pairs.source(u.From, r.img)
	if err != nil {
		return nil, err
	}
	src := pair.images
	r.upgradeSchemas = pair.schemas
	if u.Observer.Tag == "" {
		u.Observer = src.operator
	}
	if u.Observer != src.operator {
		src.observer = u.Observer
	}
	r.o.Request = u.Install
	r.upgradeRequest = request
	r.sourceRevisionNumber = u.Base
	r.source, err = newProviderRollout(r.o, r.p, r.c, src)
	if err != nil {
		return nil, err
	}
	// Only an earlier release is judged by its qualified pins. The identical
	// release is this binary's own stamped record, child digests included.
	r.source.qualifiedSource, r.source.sourceRunning = src.operator.Tag != r.img.operator.Tag, pair.running
	if s.Operation.Kind == "upgrade" {
		r.source.upgradeRequest = s.Operation.Request
		if s.Operation.Phase != completedPhase {
			r.source.upgradeRequest = ""
			if n := len(u.Previous); n > 0 {
				r.source.upgradeRequest = u.Previous[n-1]
			}
		}
	}
	if u.Observer != r.img.operator {
		r.img.observer = u.Observer
		if err = r.render(r.chart); err != nil {
			return nil, err
		}
	}
	for key, obj := range r.phases[providerPrivatePhase].objects {
		if !r.canRoll(obj.GetKind(), obj.GetName()) && !reflect.DeepEqual(obj, r.previousObject(key)) {
			return nil, errRevision
		}
	}
	if len(r.phases[providerPrivatePhase].objects) != len(r.source.phases[providerPrivatePhase].objects) {
		return nil, errRevision
	}
	return u, nil
}
