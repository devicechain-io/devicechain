// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

var errInconclusive = errors.New("incomplete publisher or broker census")

type nodeStatus struct {
	Metadata struct {
		Name, UID         string
		DeletionTimestamp *string
	}
	Spec   struct{ Taints []struct{ Key string } }
	Status struct {
		Conditions []struct {
			Type, Status      string
			LastHeartbeatTime time.Time
		}
	}
}

func (r ownerReviewer) readyNode(ctx context.Context, name, uid string) error {
	var n nodeStatus
	if !podName.MatchString(name) || uid == "" || r.api(ctx, "/api/v1/nodes/"+name, nil, &n) != nil ||
		n.Metadata.Name != name || n.Metadata.UID != uid || n.Metadata.DeletionTimestamp != nil {
		return errReview
	}
	for _, t := range n.Spec.Taints {
		if t.Key == "node.kubernetes.io/unreachable" || t.Key == "node.kubernetes.io/not-ready" {
			return errReview
		}
	}
	ready := false
	for _, c := range n.Status.Conditions {
		if c.Type != "Ready" {
			continue
		}
		// With node leases kubelet may post unchanged status only every five minutes.
		// Reject future timestamps and an old True left behind by a lost node.
		age := time.Since(c.LastHeartbeatTime)
		if ready || c.Status != "True" || age < -cj.OwnerClockSkew || age > 5*time.Minute+cj.OwnerClockSkew {
			return errReview
		}
		ready = true
	}
	if !ready {
		return errReview
	}
	return nil
}

// renewed returns the time of the kubelet's last lease renewal. The Ready
// heartbeat above can stay unchanged for five minutes, so two looks could read
// the same one after the node was lost. The kubelet renews this lease about
// every ten seconds, and a node recreated under the same name has another UID.
func (r ownerReviewer) renewed(ctx context.Context, name, uid string) (time.Time, error) {
	var l struct {
		Metadata struct {
			Name, Namespace   string
			OwnerReferences   []podOwner
			DeletionTimestamp *string
		}
		Spec struct {
			HolderIdentity       string
			LeaseDurationSeconds int
			RenewTime            time.Time
		}
	}
	if !podName.MatchString(name) || uid == "" ||
		r.api(ctx, "/apis/coordination.k8s.io/v1/namespaces/"+nodeLeases+"/leases/"+name, nil, &l) != nil ||
		l.Metadata.Name != name || l.Metadata.Namespace != nodeLeases || l.Metadata.DeletionTimestamp != nil || l.Spec.HolderIdentity != name ||
		len(l.Metadata.OwnerReferences) != 1 {
		return time.Time{}, errReview
	}
	o := l.Metadata.OwnerReferences[0]
	// A cluster can set a longer lease, but a renewal older than the wait
	// between looks could not advance by the second one.
	valid := time.Duration(min(l.Spec.LeaseDurationSeconds, 60)) * time.Second
	age := time.Since(l.Spec.RenewTime)
	if o.APIVersion != "v1" || o.Kind != "Node" || o.Name != name || o.UID != uid || valid <= 0 || age < -cj.OwnerClockSkew || age > valid+cj.OwnerClockSkew {
		return time.Time{}, errReview
	}
	return l.Spec.RenewTime.UTC(), nil
}

const nodeLeases = "kube-node-lease"

type brokerSet struct {
	Metadata struct {
		Name, UID, Namespace string
		Generation           int64
		DeletionTimestamp    *string
	}
	Spec struct {
		Replicas int
		Ordinals struct{ Start int }
	}
	Status struct {
		ObservedGeneration                                                           int64
		Replicas, CurrentReplicas, UpdatedReplicas, ReadyReplicas, AvailableReplicas int
		CurrentRevision, UpdateRevision                                              string
	}
}

type membership struct {
	uid, revision string
	generation    int64
	pods          map[string]string
	containers    map[string]brokerContainer
}

// brokerContainer changes when the server restarts inside the same pod. The
// pod UID, the revision and the readiness can all look the same afterwards.
type brokerContainer struct {
	id      string
	started time.Time
}

func (a membership) same(b membership) bool {
	return a.uid == b.uid && a.generation == b.generation && a.revision == b.revision && maps.Equal(a.pods, b.pods) && maps.Equal(a.containers, b.containers)
}

func runningBroker(p pod) (brokerContainer, bool) {
	var found brokerContainer
	for _, s := range p.Status.ContainerStatuses {
		if s.Name != "nats" {
			continue
		}
		if found.id != "" || s.ContainerID == "" || s.State.Running == nil || s.State.Running.StartedAt.IsZero() || s.State.Terminated != nil || s.State.Waiting != nil {
			return brokerContainer{}, false
		}
		found = brokerContainer{s.ContainerID, s.State.Running.StartedAt.UTC()}
	}
	return found, found.id != ""
}

// Keep the complete list for the publisher check, including terminal and
// deleting pods that the readiness classification may discard.
func (r ownerReviewer) rawCensus(ctx context.Context) (membership, []pod, error) {
	ns := url.PathEscape(r.namespace)
	var set brokerSet
	if err := r.api(ctx, "/apis/apps/v1/namespaces/"+ns+"/statefulsets/dc-nats", nil, &set); err != nil {
		return membership{}, nil, err
	}
	pods, err := listPods(ctx, r.client, r.base+"/api/v1/namespaces/"+ns+"/pods", r.bearer)
	if err != nil {
		return membership{}, nil, err
	}
	m, err := set.members(r.namespace, pods)
	return m, pods, err
}

func (set brokerSet) members(namespace string, pods []pod) (membership, error) {
	meta, n, s := set.Metadata, set.Spec.Replicas, set.Status
	if meta.Name != "dc-nats" || meta.Namespace != namespace || meta.UID == "" || meta.DeletionTimestamp != nil ||
		meta.Generation < 1 || s.ObservedGeneration != meta.Generation || s.CurrentRevision == "" || s.CurrentRevision != s.UpdateRevision ||
		n < 1 || set.Spec.Ordinals.Start != 0 || s.Replicas != n || s.CurrentReplicas != n || s.UpdatedReplicas != n || s.ReadyReplicas != n || s.AvailableReplicas != n {
		return membership{}, errInconclusive
	}
	m := membership{meta.UID, s.CurrentRevision, meta.Generation, map[string]string{}, map[string]brokerContainer{}}
	seen := map[string]bool{}
	for _, p := range pods {
		name, uid := p.Metadata.Name, p.Metadata.UID
		owns, controllers := false, 0
		for _, o := range p.Metadata.OwnerReferences {
			if o.Controller {
				controllers++
				owns = o.Kind == "StatefulSet" && o.APIVersion == "apps/v1" && o.UID == meta.UID && o.Name == meta.Name
			}
		}
		// The chart's nats-box Deployment also shares the release prefix.
		// Only numeric ordinals and pods owned by this set are candidates.
		ordinal, prefixed := strings.CutPrefix(name, "dc-nats-")
		if !owns && (!prefixed || ordinal == "" || strings.Trim(ordinal, "0123456789") != "") {
			continue
		}
		if !owns || controllers != 1 || p.Metadata.Namespace != namespace || uid == "" || seen[uid] || m.pods[name] != "" ||
			p.Metadata.DeletionTimestamp != nil || p.Status.Phase != "Running" || p.Metadata.Labels["controller-revision-hash"] != s.CurrentRevision ||
			!slices.ContainsFunc(p.Status.Conditions, func(c podCondition) bool { return c.Type == "Ready" && c.Status == "True" }) {
			return membership{}, errInconclusive
		}
		c, ok := runningBroker(p)
		if !ok {
			return membership{}, errInconclusive
		}
		seen[uid], m.pods[name], m.containers[name] = true, uid, c
	}
	if len(m.pods) != n {
		return membership{}, errInconclusive
	}
	for i := range n {
		if m.pods[fmt.Sprintf("dc-nats-%d", i)] == "" {
			return membership{}, errInconclusive
		}
	}
	return m, nil
}

// ShadowSources holds the callbacks for the future owner transport. No readiness
// query or operator-supplied verdict can drive a review.
type ShadowSources struct {
	Brokers   func(context.Context, cj.ShadowLook, map[string]string) (cj.ShadowBrokerObservation, error)
	Successor func(context.Context, string) (keyID, accountUID string, endorsement []byte, err error)
	Challenge func(context.Context, string, cj.PublisherRestart) ([]byte, error)
	Keys      cj.KeyLookup
}

// registrationBrokers brackets a fresh direct server inventory with the
// same stable Kubernetes membership as a look. A starting publisher may
// already be connected. Only clearance asks for connection absence.
func (r ownerReviewer) registrationBrokers(ctx context.Context, b cj.OwnerBoot, src ShadowSources) (cj.BrokerPin, error) {
	if src.Brokers == nil || b.KeyID == "" || b.Namespace != r.namespace {
		return "", errInconclusive
	}
	m, _, err := r.rawCensus(ctx)
	if err != nil {
		return "", err
	}
	l := cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: b.KeyID, PodName: b.PodName, PodUID: b.PodUID}, LookID: rand.Text()}
	o, err := src.Brokers(ctx, l, maps.Clone(m.pods))
	if err != nil {
		return "", errInconclusive
	}
	after, _, err := r.rawCensus(ctx)
	if err != nil || !m.same(after) {
		return "", errInconclusive
	}
	g := cj.BrokerGeneration{StatefulSetUID: m.uid, Generation: m.generation, Revision: m.revision}
	for i := range len(m.pods) {
		name := fmt.Sprintf("dc-nats-%d", i)
		c := m.containers[name]
		g.Ordinals = append(g.Ordinals, cj.BrokerOrdinal{PodUID: m.pods[name], ContainerID: c.id, ContainerStartedAt: c.started})
	}
	return o.Pin(l, g)
}

// ObservePublisher collects one look without modifying the registry.
func ObservePublisher(ctx context.Context, instance string, look cj.ShadowLook, sources ShadowSources) (cj.ShadowCensusObservation, error) {
	access, err := readCluster(censusMount)
	if err != nil {
		return cj.ShadowCensusObservation{}, err
	}
	client, err := clusterClient(access.ca)
	if err != nil {
		return cj.ShadowCensusObservation{}, err
	}
	defer client.CloseIdleConnections()
	r := ownerReviewer{client, access.base, access.namespace, access.token, instance, map[string]string{cj.CommandDelivery: os.Getenv("DC_OWNER_CD_ACCOUNT")}, loadCatalogue(censusMount)}
	return r.observe(ctx, look, sources)
}

func (r ownerReviewer) observe(ctx context.Context, l cj.ShadowLook, src ShadowSources) (cj.ShadowCensusObservation, error) {
	var none cj.ShadowCensusObservation
	if !l.Registered.Complete() || l.PodUID == "" || l.PodName == "" || l.BootID == "" || l.LookID == "" || src.Brokers == nil ||
		r.readyNode(ctx, l.NodeName, l.Registered.NodeUID) != nil {
		return none, errInconclusive
	}
	before, pods, err := r.rawCensus(ctx)
	if err != nil {
		return none, err
	}
	e, err := r.publisherState(ctx, l, pods, src)
	if err != nil {
		return none, err
	}
	result, err := src.Brokers(ctx, l, maps.Clone(before.pods))
	if err != nil {
		return none, err
	}
	if err = result.Check(l, before.pods); err != nil {
		return none, err
	}
	after, current, err := r.rawCensus(ctx)
	if err != nil || !before.same(after) ||
		r.readyNode(ctx, l.NodeName, l.Registered.NodeUID) != nil {
		return none, errInconclusive
	}
	// A second restart or disappearance during CONNZ also invalidates the look.
	if !r.confirmPublisher(ctx, e, current) {
		return none, errInconclusive
	}
	// Last, so that the node was still reporting after everything above.
	renewed, err := r.renewed(ctx, l.NodeName, l.Registered.NodeUID)
	if err != nil {
		return none, errInconclusive
	}
	e.NodeUID, e.NodeReady, e.NodeRenewedAt = l.Registered.NodeUID, true, renewed
	e.StatefulSetUID, e.Replicas, e.BrokerPods, e.Broker = before.uid, len(before.pods), before.pods, result
	return e, nil
}

func (r ownerReviewer) confirmPublisher(ctx context.Context, e cj.ShadowCensusObservation, current []pod) bool {
	if e.PodState == "POD_TERMINATED" {
		_, err := r.publisherState(ctx, e.ShadowLook, current, ShadowSources{})
		return err == nil
	}
	p, ok := publisherPod(e.ShadowLook, current)
	if !ok || p.Metadata.Namespace != r.namespace || p.Metadata.DeletionTimestamp != nil {
		return false
	}
	s := p.Status.ContainerStatuses[0]
	return s.ContainerID == e.ContainerID && s.State.Running != nil && s.State.Running.StartedAt.Equal(e.ContainerStartedAt) &&
		s.State.Terminated == nil && s.State.Waiting == nil
}

func publisherPod(l cj.ShadowLook, pods []pod) (pod, bool) {
	var found pod
	for _, p := range pods {
		if p.Metadata.UID != l.PodUID {
			continue
		}
		if found.Metadata.UID != "" || p.Metadata.Name != l.PodName || p.Spec.NodeName != l.NodeName || p.Status.Reason == "NodeLost" ||
			len(p.Status.ContainerStatuses) != 1 || p.Status.ContainerStatuses[0].Name != cj.CommandDelivery ||
			slices.ContainsFunc(p.Status.Conditions, func(c podCondition) bool { return c.Reason == "DeletionByPodGC" }) {
			return pod{}, false
		}
		found = p
	}
	return found, found.Metadata.UID != ""
}

func (r ownerReviewer) publisherState(ctx context.Context, l cj.ShadowLook, pods []pod, src ShadowSources) (cj.ShadowCensusObservation, error) {
	var none cj.ShadowCensusObservation
	p, ok := publisherPod(l, pods)
	// No authenticated runtime observer exists. An absent UID (including
	// force deletion) can never establish container death from the API.
	if !ok || p.Metadata.Namespace != r.namespace {
		return none, errInconclusive
	}
	s := p.Status.ContainerStatuses[0]
	e := cj.ShadowCensusObservation{ShadowLook: l, ContainerID: s.ContainerID}
	if t := s.State.Terminated; t != nil {
		// Kubernetes writes ContainerStatusUnknown when the kubelet can no longer
		// find the container, which is not a report that the process ended.
		if t.Reason == "ContainerStatusUnknown" || (p.Status.Phase != "Running" && p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed") {
			return none, errInconclusive
		}
		if s.State.Running != nil || s.State.Waiting != nil || s.ContainerID != l.Registered.ContainerID || t.ContainerID != s.ContainerID ||
			!t.StartedAt.Equal(l.Registered.ContainerStartedAt) || t.FinishedAt.Before(t.StartedAt) || !l.Registered.Ended(t.FinishedAt) {
			return none, errInconclusive
		}
		e.PodState, e.ContainerStartedAt, e.ContainerFinishedAt = "POD_TERMINATED", t.StartedAt.UTC(), t.FinishedAt.UTC()
		return e, nil
	}
	if s.State.Running == nil || s.State.Waiting != nil || s.RestartCount < 1 || s.ContainerID == l.Registered.ContainerID ||
		!s.State.Running.StartedAt.After(l.Registered.ContainerStartedAt) || !s.State.Running.StartedAt.After(l.Registered.ProcessStartedAt) || src.Successor == nil || src.Challenge == nil || src.Keys == nil ||
		p.Spec.ServiceAccountName != r.accounts[cj.CommandDelivery] || p.Metadata.Labels["devicechain.io/instance"] != r.instance ||
		p.Metadata.Labels["devicechain.io/functional-area"] != cj.CommandDelivery || len(p.Spec.Containers) != 1 || p.Spec.Containers[0].Name != cj.CommandDelivery ||
		len(p.Spec.InitContainers)+len(p.Spec.EphemeralContainers) != 0 {
		return none, errInconclusive
	}
	if origins, ok := attestPod(r.catalogue, p); !ok || !origins[cj.CommandDelivery] {
		return none, errInconclusive
	}
	id, accountUID, endorsement, err := src.Successor(ctx, p.Status.PodIP)
	if err != nil || id == l.BootID {
		return none, errInconclusive
	}
	_, digest := splitRef(s.ImageID)
	b := cj.OwnerBoot{Instance: r.instance, Namespace: r.namespace, ServiceAccount: p.Spec.ServiceAccountName, AccountUID: accountUID,
		PodName: l.PodName, PodUID: l.PodUID, Area: cj.CommandDelivery, Release: r.catalogue.Release, ImageDigest: digest,
		ContainerID: s.ContainerID, StartedAt: s.State.Running.StartedAt.UTC(), KeyID: id}
	owner, err := cj.VerifyOwnerEndorsement(b, endorsement, src.Keys, time.Now())
	if err != nil {
		return none, err
	}
	q := cj.PublisherRestart{Look: l, Nonce: rand.Text(), Live: b}
	proof, err := src.Challenge(ctx, p.Status.PodIP, q)
	if err != nil || !q.Verify(owner.PublicKey, proof) || !time.Now().Before(owner.ValidUntil) {
		return none, errInconclusive
	}
	e.PodState, e.LiveKeyID, e.ContainerStartedAt, e.Restarts = "RESTARTED", id, b.StartedAt, s.RestartCount
	return e, nil
}
