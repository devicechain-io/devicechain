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

// A rotation or detach keeps the last upgrade's release scope, observer
// image and earlier requests independently of the new operation.
type providerUpgradeLineage struct {
	Request  string
	Observer fleetImage
	Previous []string
}

// The last completed upgrade, from the operation itself or carried through
// later operations. Nil when the install was never upgraded.
func (s providerReceipt) lastUpgrade() *providerUpgradeLineage {
	if u := s.Operation.Upgrade; s.Operation.Kind == "upgrade" && u != nil {
		if s.Operation.Phase != completedPhase {
			return nil
		}
		return &providerUpgradeLineage{Request: s.Operation.Request, Observer: u.Observer, Previous: slices.Clone(u.Previous)}
	}
	return s.Lineage
}

// Every request the lineage has used: the install, earlier upgrades,
// rotations and the current operation.
func (s providerReceipt) usedRequest(request string) bool {
	if request == s.installID() || request == s.Operation.Request || slices.Contains(s.UsedRequests, request) {
		return true
	}
	if u := s.Operation.Upgrade; u != nil && slices.Contains(u.Previous, request) {
		return true
	}
	if l := s.Lineage; l != nil && (l.Request == request || slices.Contains(l.Previous, request)) {
		return true
	}
	return false
}

// A new operation that is not a rotation leaves the finished rotation
// behind. Once a rotation has given the receipt its own record of used
// requests, the request it replaces joins that record.
func (s providerReceipt) begin(op providerOperation) providerReceipt {
	if s.InstallRequest != "" && !slices.Contains(s.UsedRequests, s.Operation.Request) {
		s.UsedRequests = append(slices.Clone(s.UsedRequests), s.Operation.Request)
	}
	if op.Kind != "rotate" {
		s.Rotation, s.Lineage = nil, nil
	}
	s.Operation = op
	return s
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
	if u == nil || s.retainedLineage() || !fleetNamespaceRE.MatchString(u.Install) ||
		!validUpgradeHistory(u.Install, op.Request, u.Observer, u.Previous) ||
		u.Base < 2 || s.Revision < u.Base || u.Migrated < 0 || u.Migrated > 2 ||
		s.Revision > u.Base && u.Migrated != 2 {
		return false
	}
	from, ok := parseRelease(u.From)
	to, valid := parseRelease(u.To)
	if !ok || !valid || from.compare(to) > 0 {
		return false
	}
	switch op.Phase {
	case completedPhase:
		return s.Version == u.To && u.Migrated == 2 && s.Revision >= u.Base+2 && op.Withdrawal == nil && op.Pending == "" && op.NextPhase == ""
	case "withdrawing", "publishing", "private":
		return s.Version == u.From && (s.Revision != u.Base || op.Phase == "withdrawing")
	}
	return false
}

func validUpgradeHistory(install, request string, observer fleetImage, previous []string) bool {
	if _, ok := parseRelease(observer.Tag); !ok || observer.Registry == "" || !imageDigestRE.MatchString(observer.Digest) ||
		!fleetNamespaceRE.MatchString(request) || request == install {
		return false
	}
	for i, id := range previous {
		if !fleetNamespaceRE.MatchString(id) || id == install || id == request || slices.Contains(previous[:i], id) {
			return false
		}
	}
	return true
}

// Reconstruct a completed upgrade without enabling the two-release
// reconciliation or migration paths of an upgrade in progress.
func (r *providerRollout) inheritUpgrade(last *providerUpgradeLineage) {
	r.upgradeRequest = last.Request
	if last.Observer != r.img.operator {
		r.img.observer = last.Observer
	}
}

func (s providerReceipt) acceptUpgrade(want providerOperation, version string) error {
	op := s.Operation
	if op.Phase != completedPhase && (op.Kind != "upgrade" || op.Request != want.Request) {
		return s.conflict()
	}
	if s.ReservationUID == "" || op.Target != want.Target || s.EscrowFingerprint == "" ||
		op.Kind != "install" && op.Kind != "upgrade" && op.Kind != "rotate" || want.Request == s.installID() {
		return errReceipt
	}
	if op.Kind == "upgrade" && op.Request == want.Request {
		if op.Upgrade == nil || op.Upgrade.To != version {
			return errors.New("provider upgrade request already bound to another operation or release")
		}
		return nil
	}
	if s.usedRequest(want.Request) {
		return errors.New("provider upgrade request already bound to another operation or release")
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

var qualifiedProviderPairs = providerPairs{
	{"v2.0.0", "v2.1.0"}: {
		images: providerImages{
			operator: fleetImage{Registry: "ghcr.io/devicechain-io", Tag: "v2.0.0", Digest: "sha256:0d0e0a67c478c6abab79aeb1a270993bd193e3a1189765bea9dc808851f391fb"},
			provider: "sha256:e7c8fdd153a073cbed20844320ea5f74bacc2a1a777f29487d5a509f3baa562b",
			identity: "sha256:da779e06aaabfc84c79ce8e14d3eb395b63be0eba2c592cdd7bde54016d3c77b",
			broker:   "sha256:5459967a0f78f2aa019c4922e6f42c7fa1ea755be51798646b69fd1244c076a0",
			ui:       "sha256:bd7fab7c5a596142a917ce6eea9d9965acf6491102e90f9bf72e5847ba0018e3",
		},
		schemas: providerSchemasFromV20,
		running: providerRunningV20,
	},
}

// providerRunningV20 holds the linux/amd64 and linux/arm64 images of each v2.0.0 index, from
// the manifest stamped into the published v2.0.0 dcctl.
var providerRunningV20 = map[string][]string{
	"dc-nats-server": {
		"sha256:28901efb32dcb1fec7fdd974d9593685e34383ac47cbebf5bfd6a515c9c418d0",
		"sha256:d6530cdf8336b75183152cb016e64f522edfe22817a89c26417d12cf0c9dc9ce",
	},
	"fleet-provider": {
		"sha256:414c49cac4481578ee525fc4abc469b8cc2091f3ce3e8993bad39245d4058e68",
		"sha256:8411cc9565e886d0964aba3d71a00032537e46a9c806cba80f0a02b9bc16a71e",
	},
	"frontend": {
		"sha256:816c665d74127b643e220f4182394856d7a6654de7d66b9935ae450c1535ed59",
		"sha256:d69ebd6e9b8740f93ce91ef22a4ee2e0b8514c807b9f7b3be8b0d901a1f82b8b",
	},
	"user-management": {
		"sha256:150d1bcb69c94133fa592f5e04a461813eb5876116b2c98bce01210f70791224",
		"sha256:cdf188a6768da48a455035d166c9b059a0f80d7e362129a3d0613b0a99da4329",
	},
}

// Within a major a source is at most one minor behind. Into the next major
// only its first minor is reachable, and only the pair table knows which minor
// was the last one before it.
func providerStep(from, to releaseVersion) bool {
	if from.core[0] == to.core[0] {
		return to.core[1]-from.core[1] <= 1
	}
	return to.core[0] == from.core[0]+1 && to.core[1] == 0
}

func (pairs providerPairs) source(from string, target providerImages) (providerPair, error) {
	to := target.operator.Tag
	a, ok := parseRelease(from)
	b, valid := parseRelease(to)
	if !ok || !valid || a.core[0] < 2 || b.core[0] > 3 || len(a.pre)+len(b.pre) != 0 ||
		from != fmt.Sprintf("v%d.%d.%d", a.core[0], a.core[1], a.core[2]) ||
		to != fmt.Sprintf("v%d.%d.%d", b.core[0], b.core[1], b.core[2]) ||
		a.compare(b) > 0 || !providerStep(a, b) {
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
	u := &providerUpgradeReceipt{Install: s.installID(), From: s.Version, To: r.img.operator.Tag, Base: s.Revision}
	if op := s.Operation; op.Kind == "upgrade" && op.Upgrade != nil && op.Request == request && op.Phase != completedPhase {
		u = op.Upgrade
	} else if last := s.lastUpgrade(); last != nil {
		u.Observer = last.Observer
		u.Previous = append(slices.Clone(last.Previous), last.Request)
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
	// The source revision carries the scope of the last completed upgrade,
	// whether a rotation followed it or not.
	if n := len(u.Previous); n > 0 {
		r.source.upgradeRequest = u.Previous[n-1]
	}
	// Rotated Secrets keep their generation names across the upgrade.
	r.refs, r.source.refs = s.Generations, s.Generations
	if len(s.Generations) != 0 {
		if err = r.source.render(r.source.chart); err != nil {
			return nil, err
		}
	}
	if u.Observer != r.img.operator {
		r.img.observer = u.Observer
	}
	if u.Observer != r.img.operator || len(s.Generations) != 0 {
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
