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
	{"v2.2.0", "v2.3.0"}: {
		images: providerImages{
			operator: fleetImage{Registry: "ghcr.io/devicechain-io", Tag: "v2.2.0", Digest: "sha256:2c97fa0b323ad8797e20efaa7ca8920226f9f966218a1cb3014a8ee5398f46e9"},
			provider: "sha256:b7a40a927a866a09a84e5e9c34abbb748c1bd88069a821d0155703d36f8f0edc",
			identity: "sha256:6bee345ccd7933101500578f649f093b732b02f68c472ce521cf731b4ee41cae",
			broker:   "sha256:132a7e4c98185c9d35d3f6209294a98657354cf51ac9b7582fa803c6f25c03fe",
			ui:       "sha256:50e5a8553cd44a3b7c97f10975428ea640322952c5f35076e9dab47771817759",
		},
		schemas: providerSchemasFromV22,
		running: providerRunningV22,
	},
}

// providerRunningV22 holds the linux/amd64 and linux/arm64 images of each v2.2.0 index, from
// the manifest stamped into the published v2.2.0 dcctl.
var providerRunningV22 = map[string][]string{
	"dc-nats-server": {
		"sha256:35e7d07b84ec4da03d1f4091dd41005b660cf5de55ae109dd66a877a17774b79",
		"sha256:3d3b762ab4d20d3e1f3cf3149c676a484e376e66066e23e929383c0bccfd08a6",
	},
	"fleet-provider": {
		"sha256:19fcccd0fcd92ee64eb0f27c3369f2053b743b2e6c12bb1cb2478ede7a91227f",
		"sha256:31a403ceb08545a16d9c2dda255a4c3a3ceb39464b3838cb87448a3459a4b697",
	},
	"frontend": {
		"sha256:000820d8387928b5c22fa9417ded13b982d0b7e5f08eec1cdb27787fe6c990e7",
		"sha256:43295f985a54c2d4351b3fb1ab461d26bacf59d539d36981d01ddccbbb50343a",
	},
	"user-management": {
		"sha256:a788f30afe9b8e3440705a54ec5ab0835ce46b84797badb2291b9e561ca76380",
		"sha256:ab3f86fbfc55a8092d7485a022ed68ffdb794f57885ee9a18d08e66eec3baafa",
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
