// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

func publisherLook() cj.ShadowLook {
	started := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	return cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: "old", PodName: "cd", PodUID: "cd-uid"}, LookID: "look", NodeName: "node",
		Registered: cj.PublisherIdentity{NodeUID: "node-uid", ContainerID: "old", ContainerStartedAt: started, ProcessStartedAt: started.Add(time.Millisecond)}}
}

func stableBrokers() (brokerSet, pod) {
	var set brokerSet
	set.Metadata.Name, set.Metadata.Namespace, set.Metadata.UID, set.Metadata.Generation = "dc-nats", "ns", "set", 1
	set.Spec.Replicas = 1
	s := &set.Status
	s.CurrentRevision, s.UpdateRevision = "rev", "rev"
	s.ObservedGeneration, s.Replicas, s.CurrentReplicas, s.UpdatedReplicas, s.ReadyReplicas, s.AvailableReplicas = 1, 1, 1, 1, 1, 1
	var p pod
	p.Metadata.Name, p.Metadata.Namespace, p.Metadata.UID = "dc-nats-0", "ns", "broker"
	p.Metadata.OwnerReferences = []podOwner{{"apps/v1", "StatefulSet", "dc-nats", "set", true}}
	p.Metadata.Labels = map[string]string{"controller-revision-hash": "rev"}
	p.Status.Phase = "Running"
	p.Status.Conditions = []podCondition{{Type: "Ready", Status: "True"}}
	c := containerState{Name: "nats", ContainerID: "server"}
	c.State.Running = &runningState{StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	p.Status.ContainerStatuses = []containerState{{Name: "reloader", ContainerID: "side"}, c}
	return set, p
}

func TestBrokerMembership(t *testing.T) {
	for _, fault := range []string{"", "name", "ns", "uid", "deleting", "observed", "generation", "revision", "rolling", "zero", "start", "replicas", "current", "updated", "ready", "available", "pod namespace", "ordinal", "missing", "box", "extra foreign ordinal", "extra", "duplicate", "foreign", "owner name", "two owners", "uncontrolled", "kind", "old revision", "leaving", "phase", "unready", "empty uid", "no server", "two servers", "no container id", "server stopped", "server waiting", "no server start"} {
		t.Run(fault, func(t *testing.T) {
			set, p := stableBrokers()
			s := &set.Status
			owner := &p.Metadata.OwnerReferences[0]
			server := &p.Status.ContainerStatuses[1]
			var others []pod
			switch fault {
			case "name":
				set.Metadata.Name = "peer"
			case "ns":
				set.Metadata.Namespace = "other"
			case "uid":
				set.Metadata.UID = ""
			case "deleting":
				set.Metadata.DeletionTimestamp = new(string)
			case "observed":
				s.ObservedGeneration = 0
			case "generation":
				set.Metadata.Generation = 0
				s.ObservedGeneration = 0
			case "revision":
				s.CurrentRevision = ""
				s.UpdateRevision = ""
			case "rolling":
				s.UpdateRevision = "other"
			case "zero":
				set.Spec.Replicas = 0
			case "start":
				set.Spec.Ordinals.Start = 1
			case "replicas":
				s.Replicas = 0
			case "current":
				s.CurrentReplicas = 0
			case "updated":
				s.UpdatedReplicas = 0
			case "ready":
				s.ReadyReplicas = 0
			case "available":
				s.AvailableReplicas = 0
			case "pod namespace":
				p.Metadata.Namespace = "other"
			case "ordinal":
				p.Metadata.Name = "dc-nats-1"
			case "missing":
				p = pod{}
			case "box", "extra foreign ordinal":
				q := p
				q.Metadata.Name, q.Metadata.UID = "dc-nats-box-79fc6bb785-pc5kl", "utility"
				q.Metadata.OwnerReferences = []podOwner{{"apps/v1", "ReplicaSet", "dc-nats-box-79fc6bb785", "box", true}}
				if fault == "extra foreign ordinal" {
					q.Metadata.Name = "dc-nats-1"
				}
				others = []pod{q}
			case "extra":
				q := p
				q.Metadata.Name = "dc-nats-1"
				q.Metadata.UID = "extra"
				others = []pod{q}
			case "duplicate":
				others = []pod{p}
			case "foreign":
				owner.UID = "new"
			case "owner name":
				owner.Name = "other"
			case "two owners":
				p.Metadata.OwnerReferences = append(p.Metadata.OwnerReferences, *owner)
			case "uncontrolled":
				owner.Controller = false
			case "kind":
				owner.Kind = "ReplicaSet"
			case "old revision":
				p.Metadata.Labels["controller-revision-hash"] = "old"
			case "leaving":
				p.Metadata.DeletionTimestamp = new(string)
			case "phase":
				p.Status.Phase = "Failed"
			case "unready":
				p.Status.Conditions = nil
			case "empty uid":
				p.Metadata.UID = ""
			case "no server":
				server.Name = "other"
			case "two servers":
				p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, *server)
			case "no container id":
				server.ContainerID = ""
			case "server stopped":
				server.State.Running, server.State.Terminated = nil, &terminatedState{}
			case "server waiting":
				server.State.Waiting = &struct{}{}
			case "no server start":
				server.State.Running = &runningState{}
			}
			m, err := set.members("ns", append(others, p))
			if fault != "" && fault != "box" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, map[string]string{"dc-nats-0": "broker"}, m.pods)
		})
	}
}

func TestRawPublisherCensus(t *testing.T) {
	for _, fault := range []string{"", "deleting", "force deleted", "replacement", "duplicate pod", "node lost", "pod gc", "wrong node", "other name", "namespace", "running", "waiting", "container", "terminated id", "start", "finish", "missing status", "other status", "node denied", "set denied", "page denied", "missing page", "node changed", "node deleted", "stale", "future", "unreachable", "not ready", "missing ready", "ambiguous ready", "broker error", "unmarked", "server restarted during scan", "server started again during scan", "set replaced", "set changed", "revision changed", "broker replaced", "lost termination during scan", "restarted during scan", "gone during scan", "node replaced during scan", "missing pin", "no process start", "no observer", "no key in the message", "key of another process", "container of another process", "end of another container", "previous container", "same second", "status unknown", "phase unknown", "phase pending", "phase empty", "still running phase", "lease denied", "lease of another node", "lease of the old node", "unowned lease", "lease holder", "lease leaving", "lease lapsed", "long lease lapsed", "lease from the future", "lease without duration"} {
		t.Run(fault, func(t *testing.T) {
			l := publisherLook()
			set, broker := stableBrokers()
			p := releasePod(testCatalogue("v2.0.0"), "cd", cj.CommandDelivery)
			p.Metadata.Namespace, p.Spec.NodeName, p.Status.Phase = "ns", "node", "Failed"
			s := &p.Status.ContainerStatuses[0]
			s.ContainerID = "old"
			s.State.Running = nil
			s.State.Terminated = &terminatedState{ContainerID: "old", StartedAt: l.Registered.ContainerStartedAt, FinishedAt: time.Now(), Reason: "Error", Message: l.BootID}
			now := time.Now()
			heartbeat, status, uid := now, "True", "node-uid"
			renewed, duration, holder := now.Add(-20*time.Second), 40, "node"
			leaseOwner := map[string]any{"apiVersion": "v1", "kind": "Node", "name": "node", "uid": "node-uid"}
			switch fault {
			case "no process start":
				l.Registered.ProcessStartedAt = time.Time{}
			case "previous container":
				// The process registered while the API still described the container
				// before it, and that container's end was reported later.
				l.Registered.ProcessStartedAt = now.Add(time.Second)
			case "same second":
				l.Registered.ProcessStartedAt = s.State.Terminated.FinishedAt
			case "no key in the message":
				s.State.Terminated.Message = ""
			case "key of another process":
				s.State.Terminated.Message = "peer"
			case "container of another process": // it registered the ID of the container before it
				l.Registered.ContainerID = "before"
			case "end of another container":
				s.ContainerID, s.State.Terminated.ContainerID, s.State.Terminated.Message = "peer", "peer", "peer"
			case "status unknown":
				s.State.Terminated.Reason = "ContainerStatusUnknown"
			case "phase unknown":
				p.Status.Phase = "Unknown"
			case "phase pending":
				p.Status.Phase = "Pending"
			case "phase empty":
				p.Status.Phase = ""
			case "still running phase":
				p.Status.Phase = "Running" // the kubelet is about to start the container again
			case "lease of another node":
				leaseOwner["name"] = "other"
			case "lease of the old node":
				leaseOwner["uid"] = "old"
			case "lease holder":
				holder = "other"
			case "lease lapsed":
				renewed = now.Add(-46 * time.Second)
			case "long lease lapsed":
				renewed, duration = now.Add(-66*time.Second), 600
			case "lease from the future":
				renewed = now.Add(time.Minute)
			case "lease without duration":
				duration = 0
			case "missing pin":
				l.Registered.NodeUID = ""
			case "deleting":
				p.Metadata.DeletionTimestamp = new(string)
			case "replacement":
				p.Metadata.UID = "new"
			case "node lost":
				p.Status.Reason = "NodeLost"
			case "pod gc":
				p.Status.Conditions = []podCondition{{Reason: "DeletionByPodGC"}}
			case "wrong node":
				p.Spec.NodeName = "other"
			case "other name":
				p.Metadata.Name = "peer"
			case "namespace":
				p.Metadata.Namespace = "peer"
			case "running":
				s.State.Running = &runningState{}
			case "waiting":
				s.State.Waiting = &struct{}{}
			case "container":
				s.ContainerID = "peer"
			case "terminated id":
				s.State.Terminated.ContainerID = "peer"
			case "start":
				s.State.Terminated.StartedAt = now.Add(-time.Minute)
			case "finish":
				s.State.Terminated.FinishedAt = time.Time{}
			case "missing status":
				p.Status.ContainerStatuses = nil
			case "other status":
				s.Name = "other"
			case "node changed":
				uid = "new"
			case "stale":
				heartbeat = now.Add(-time.Hour)
			case "future":
				heartbeat = now.Add(time.Minute)
			case "not ready":
				status = "False"
			}
			var scanned atomic.Bool
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "Bearer bearer" || req.Method != "GET" {
					w.WriteHeader(403)
					return
				}
				enc := json.NewEncoder(w)
				switch req.URL.Path {
				case "/api/v1/nodes/node":
					if fault == "node denied" {
						w.WriteHeader(403)
						return
					}
					if scanned.Load() && fault == "node replaced during scan" {
						uid = "new"
					}
					meta := map[string]any{"name": "node", "uid": uid}
					if fault == "node deleted" {
						meta["deletionTimestamp"] = "now"
					}
					conditions := []any{map[string]any{"type": "Ready", "status": status, "lastHeartbeatTime": heartbeat}}
					if fault == "missing ready" {
						conditions = nil
					}
					if fault == "ambiguous ready" {
						conditions = append(conditions, conditions[0])
					}
					n := map[string]any{"metadata": meta, "status": map[string]any{"conditions": conditions}}
					if fault == "unreachable" {
						n["spec"] = map[string]any{"taints": []any{map[string]string{"key": "node.kubernetes.io/unreachable"}}}
					}
					_ = enc.Encode(n)
				case "/apis/coordination.k8s.io/v1/namespaces/kube-node-lease/leases/node":
					if fault == "lease denied" {
						w.WriteHeader(403)
						return
					}
					meta := map[string]any{"name": "node", "namespace": "kube-node-lease", "ownerReferences": []any{leaseOwner}}
					if fault == "unowned lease" {
						delete(meta, "ownerReferences")
					}
					if fault == "lease leaving" {
						meta["deletionTimestamp"] = "now"
					}
					_ = enc.Encode(map[string]any{"metadata": meta, "spec": map[string]any{"holderIdentity": holder, "leaseDurationSeconds": duration, "renewTime": renewed}})
				case "/apis/apps/v1/namespaces/ns/statefulsets/dc-nats":
					if fault == "set denied" {
						w.WriteHeader(403)
						return
					}
					if scanned.Load() {
						switch fault {
						case "set replaced":
							set.Metadata.UID = "new"
							broker.Metadata.OwnerReferences[0].UID = "new"
						case "set changed":
							set.Metadata.Generation++
							set.Status.ObservedGeneration++
						case "revision changed":
							set.Status.CurrentRevision = "new"
							set.Status.UpdateRevision = "new"
							broker.Metadata.Labels["controller-revision-hash"] = "new"
						}
					}
					_ = enc.Encode(set)
				case "/api/v1/namespaces/ns/pods":
					if req.URL.Query().Get("continue") == "" {
						if scanned.Load() {
							server := &broker.Status.ContainerStatuses[1]
							switch fault {
							case "broker replaced":
								broker.Metadata.UID = "new"
							case "server restarted during scan": // same pod, revision and readiness
								server.ContainerID = "restarted"
							case "server started again during scan":
								server.State.Running.StartedAt = server.State.Running.StartedAt.Add(time.Second)
							}
						}
						_ = enc.Encode(map[string]any{"items": []pod{broker}, "metadata": map[string]string{"continue": "page2"}})
						return
					}
					if fault == "page denied" {
						w.WriteHeader(403)
						return
					}
					if fault == "missing page" {
						_, _ = w.Write([]byte(`{"metadata":{"remainingItemCount":1},"items":[]}`))
						return
					}
					if scanned.Load() && fault == "lost termination during scan" {
						s.State.Terminated = nil
					}
					if scanned.Load() && fault == "restarted during scan" {
						s.ContainerID = "new"
					}
					items := []pod{p}
					if fault == "force deleted" || scanned.Load() && fault == "gone during scan" {
						items = []pod{}
					}
					if fault == "duplicate pod" {
						items = append(items, p)
					}
					_ = enc.Encode(map[string]any{"items": items})
				default:
					w.WriteHeader(404)
				}
			}))
			defer api.Close()
			r := ownerReviewer{client: api.Client(), base: api.URL, bearer: "bearer", namespace: "ns"}
			src := ShadowSources{Brokers: func(_ context.Context, q cj.ShadowLook, pods map[string]string) (cj.ShadowBrokerObservation, error) {
				scanned.Store(true)
				require.Equal(t, l, q)
				require.Equal(t, "broker", pods["dc-nats-0"])
				if fault == "broker error" {
					return cj.ShadowBrokerObservation{}, errors.New("missing server")
				}
				return cj.ShadowBrokerObservation{BootID: q.BootID, LookID: q.LookID, Direct: fault != "unmarked", Servers: map[string]cj.ShadowServerObservation{"dc-nats-0": {ID: "server", PodUID: "broker", Absent: true}}}, nil
			}}
			if fault == "no observer" {
				src.Brokers = nil
			}
			out, err := r.observe(t.Context(), l, src)
			if fault != "" && fault != "deleting" && fault != "still running phase" {
				require.Error(t, err)
				require.Empty(t, out)
				switch fault {
				case "no key in the message", "key of another process", "container of another process":
					require.ErrorIs(t, err, errInconclusive)
					require.ErrorContains(t, err, "needs an operator decision")
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, "old", out.EndedKeyID)
			require.Equal(t, fault != "still running phase", terminalPod(p))
			require.True(t, out.NodeRenewedAt.Equal(renewed))
			require.True(t, out.ContainerFinishedAt.Equal(s.State.Terminated.FinishedAt))
			require.Equal(t, "POD_TERMINATED", out.PodState)
			require.True(t, out.NodeReady)
		})
	}
}

// The kubelet moves the end of a container to LastState when it waits for or
// starts the next one. The process key there still names the one that ended.
func TestPublisherEndInLastState(t *testing.T) {
	for _, fault := range []string{"", "waiting", "other key", "no key", "other container", "other start", "ended before the process", "status unknown"} {
		t.Run(fault, func(t *testing.T) {
			l := publisherLook()
			p := releasePod(testCatalogue("v2.0.0"), "cd", cj.CommandDelivery)
			p.Metadata.Namespace, p.Spec.NodeName, p.Status.Phase = "ns", "node", "Running"
			s := &p.Status.ContainerStatuses[0]
			s.ContainerID, s.RestartCount, s.State.Running.StartedAt = "new", 1, time.Now().UTC()
			end := &terminatedState{ContainerID: "old", StartedAt: l.Registered.ContainerStartedAt, FinishedAt: time.Now().UTC(), Message: l.BootID}
			s.LastState.Terminated = end
			switch fault {
			case "waiting":
				s.ContainerID, s.State.Running, s.State.Waiting = "old", nil, &struct{}{}
			case "other key":
				end.Message = "peer"
			case "no key":
				end.Message = ""
			case "other container":
				end.ContainerID = "peer"
			case "other start":
				end.StartedAt = end.StartedAt.Add(time.Second)
			case "ended before the process":
				end.FinishedAt = l.Registered.ProcessStartedAt
			case "status unknown":
				end.Reason = "ContainerStatusUnknown"
			}
			r := ownerReviewer{namespace: "ns"}
			out, err := r.publisherState(t.Context(), l, []pod{p}, ShadowSources{}) // no successor can be asked
			if fault != "" && fault != "waiting" {
				require.ErrorIs(t, err, errInconclusive)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "POD_TERMINATED", out.PodState)
			require.Equal(t, "old", out.ContainerID)
			require.Equal(t, l.BootID, out.EndedKeyID)
			require.True(t, r.confirmPublisher(t.Context(), out, []pod{p}))
		})
	}
}

func TestPublisherRestart(t *testing.T) {
	for _, fault := range []string{"", "same container", "old start", "before the process", "no restart", "waiting", "old key", "no key", "other area", "other pod", "previous container", "other live start", "gone", "missing source"} {
		t.Run(fault, func(t *testing.T) {
			l := publisherLook()
			p := releasePod(testCatalogue("v2.0.0"), "cd", cj.CommandDelivery)
			p.Metadata.Namespace, p.Spec.NodeName = "ns", "node"
			s := &p.Status.ContainerStatuses[0]
			s.ContainerID, s.RestartCount, s.State.Running.StartedAt = "new", 1, time.Now().UTC().Add(-time.Minute)
			b := cj.OwnerBoot{Area: cj.CommandDelivery, PodName: "cd", PodUID: l.PodUID, KeyID: "next"}
			switch fault {
			case "same container":
				s.ContainerID = "old"
			case "before the process":
				l.Registered.ProcessStartedAt = s.State.Running.StartedAt
			case "old start":
				s.State.Running.StartedAt = l.Registered.ContainerStartedAt
			case "no restart":
				s.RestartCount = 0
			case "waiting":
				s.State.Waiting = &struct{}{}
			case "old key":
				b.KeyID = l.BootID
			case "no key":
				b.KeyID = ""
			case "other area":
				b.Area = cj.DeviceManagement
			case "other pod":
				b.PodUID = "peer"
			}
			b.ContainerID, b.StartedAt = s.ContainerID, s.State.Running.StartedAt
			switch fault {
			case "previous container":
				b.ContainerID = "old"
			case "other live start":
				b.StartedAt = b.StartedAt.Add(time.Second)
			}
			src := ShadowSources{Live: func(_ context.Context, got pod) (cj.OwnerBoot, error) {
				require.Equal(t, p, got)
				if fault == "gone" {
					return b, errReview
				}
				return b, nil
			}}
			if fault == "missing source" {
				src.Live = nil
			}
			r := ownerReviewer{namespace: "ns"}
			out, err := r.publisherState(t.Context(), l, []pod{p}, src)
			if fault != "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "RESTARTED", out.PodState)
			require.Equal(t, b.KeyID, out.LiveKeyID)
			require.True(t, r.confirmPublisher(t.Context(), out, []pod{p}))
			require.False(t, r.confirmPublisher(t.Context(), out, nil))
			for _, change := range []string{"namespace", "deleting", "container", "not running", "start", "terminated", "waiting"} {
				next, status := p, *s
				switch change {
				case "namespace":
					next.Metadata.Namespace = "peer"
				case "deleting":
					next.Metadata.DeletionTimestamp = new(string)
				case "container":
					status.ContainerID = "other"
				case "not running":
					status.State.Running = nil
				case "start":
					status.State.Running = &runningState{StartedAt: b.StartedAt.Add(time.Second)}
				case "terminated":
					status.State.Terminated = &terminatedState{}
				case "waiting":
					status.State.Waiting = &struct{}{}
				}
				next.Status.ContainerStatuses = []containerState{status}
				require.False(t, r.confirmPublisher(t.Context(), out, []pod{next}), change)
			}
		})
	}
}

func TestPublisherBrokerBinding(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	b := cj.OwnerBoot{Namespace: "ns", PodName: "cd", PodUID: "cd-uid", KeyID: cj.ActivationKeyID(pub), ContainerID: "cd"}
	h := cj.PublisherHello{OwnerHello: cj.OwnerHello{Area: cj.CommandDelivery, PublicKey: pub, PodName: b.PodName, PodUID: b.PodUID}, ProcessStartedAt: time.Now().UTC()}
	for _, fault := range []string{"legacy", "stable", "restart during scan", "changed before bind", "missing observer", "blind pod first", "replayed bind reply"} {
		t.Run(fault, func(t *testing.T) {
			e := newEnrolment(untouchedIssuer{t}, anyOwner, nil)
			e.publisher = func(context.Context, string, cj.OwnerHello) (cj.PublisherChallenge, time.Time, error) {
				return cj.PublisherChallenge{Boot: b}, time.Now().Add(time.Minute), nil
			}
			var scans atomic.Int32
			catalogue := testCatalogue("v2.0.0")
			dm := releasePod(catalogue, "dm", cj.DeviceManagement)
			dm.Metadata.Namespace, dm.Spec.ServiceAccountName = "ns", "dm-sa"
			status := &dm.Status.ContainerStatuses[0]
			status.ContainerID, status.State.Running.StartedAt = "dm-container", time.Now().UTC()
			blind := releasePod(catalogue, "blind", cj.DeviceManagement)
			blind.Metadata.Namespace, blind.Spec, blind.Status = "ns", dm.Spec, dm.Status
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				set, broker := stableBrokers()
				switch r.URL.Path {
				case "/apis/apps/v1/namespaces/ns/statefulsets/dc-nats":
					_ = json.NewEncoder(w).Encode(set)
				case "/api/v1/namespaces/ns/pods/dm":
					_ = json.NewEncoder(w).Encode(dm)
				case "/api/v1/namespaces/ns/pods/blind":
					_ = json.NewEncoder(w).Encode(blind)
				case "/api/v1/namespaces/ns/serviceaccounts/dm-sa":
					_, _ = w.Write([]byte(`{"metadata":{"namespace":"ns","name":"dm-sa","uid":"account-uid"}}`))
				default:
					if fault == "restart during scan" && scans.Load() > 0 {
						broker.Status.ContainerStatuses[1].ContainerID = "replacement"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []pod{broker}})
				}
			}))
			defer api.Close()
			r := ownerReviewer{client: api.Client(), base: api.URL, namespace: "ns", instance: "acme",
				catalogue: catalogue, accounts: map[string]string{cj.DeviceManagement: "dm-sa"}}
			dmPub, dmKey, err := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, err)
			issuer := testOwnerIssuer{key: key}
			var replay []byte
			var blindCalls atomic.Int32
			owners := &OwnerClient{open: func() (ownerReviewer, error) { return r, nil }, sign: issuer.Sign,
				keys: func(context.Context) cj.CollectorKeys {
					return cj.CollectorKeys{Live: func(string) (ed25519.PublicKey, error) { return pub, nil }}
				},
				call: func(ctx context.Context, _ string, boot cj.OwnerBoot, keys cj.CollectorKeys, _ string, raw []byte) ([]byte, cj.OwnerBoot, error) {
					if boot.PodName == blind.Metadata.Name {
						if blindCalls.Add(1)%2 == 0 {
							return nil, boot, fmt.Errorf("post: %w", context.DeadlineExceeded) // stalled
						}
						return nil, boot, cj.ErrStoreUnavailable
					}
					n := scans.Add(1)
					if fault == "missing observer" {
						return nil, boot, cj.ErrStoreUnavailable
					}
					boot.KeyID = cj.ActivationKeyID(dmPub)
					if n == 3 && fault == "replayed bind reply" {
						return replay, boot, nil
					}
					payload, err := cj.VerifyActivationEvidence(cj.PurposeIdentify, raw, keys.Live)
					var q cj.OwnerChallengeRequest
					if err != nil || json.Unmarshal(payload, &q) != nil || q.BrokerLook == nil ||
						q.BrokerLook.Look.ShadowBoot != (cj.ShadowBoot{BootID: b.KeyID, PodName: b.PodName, PodUID: b.PodUID}) ||
						q.BrokerLook.Pods["dc-nats-0"] != "broker" {
						return nil, boot, cj.ErrOwnerProof
					}
					now := time.Now()
					claim, err := cj.EndorseOwner(boot, dmPub, now, now.Add(time.Minute))
					if err != nil {
						return nil, boot, err
					}
					endorsement, err := issuer.Sign(ctx, cj.PurposeKeyEndorsement, claim)
					if err != nil {
						return nil, boot, err
					}
					l := q.BrokerLook.Look
					id := "nats"
					if n == 2 && fault == "changed before bind" {
						id = "replacement"
					}
					data, err := json.Marshal(struct {
						Request     [32]byte
						Endorsement []byte
						Protocol    int32
						Brokers     cj.ShadowBrokerObservation
					}{sha256.Sum256(raw), endorsement, cj.WriterProtocol,
						cj.ShadowBrokerObservation{Direct: true, BootID: l.BootID, LookID: l.LookID,
							Servers: map[string]cj.ShadowServerObservation{"dc-nats-0": {PodUID: "broker", ID: id}}}})
					if err != nil {
						return nil, boot, err
					}
					answer, err := cj.SignActivationEvidence(cj.PurposeIdentified, dmKey, data)
					if n == 2 && fault == "replayed bind reply" && err == nil {
						replay = answer
						return nil, boot, cj.ErrStoreUnavailable
					}
					return answer, boot, err
				}}
			if fault != "legacy" {
				inventory := func(context.Context) (map[string][]Writer, error) {
					w := Writer{Name: dm.Metadata.Name, UID: dm.Metadata.UID,
						IP: dm.Status.PodIP, ContainerID: status.ContainerID, ExpectedArea: true, Trusted: true}
					if fault != "blind pod first" {
						return map[string][]Writer{cj.DeviceManagement: {w}}, nil
					}
					// Two blind pods: a single retry would not reach the one that can see.
					first := w
					first.Name, first.UID = blind.Metadata.Name, blind.Metadata.UID
					untrusted := w
					untrusted.Trusted = false
					return map[string][]Writer{cj.DeviceManagement: {untrusted, first, first, w}}, nil
				}
				e.brokers = func(ctx context.Context, boot cj.OwnerBoot) (cj.BrokerPin, error) {
					return owners.publisherBrokers(ctx, inventory, boot)
				}
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			dir := t.TempDir()
			roots := x509.NewCertPool()
			require.True(t, roots.AppendCertsFromPEM(writePair(t, dir)))
			server := serveOwners(t.Context(), listener, dir, e)
			defer func() { require.NoError(t, server.Shutdown(context.Background())) }()
			client := &http.Client{Timeout: ownerRequestTimeout, Transport: &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "user-management"}}}
			defer client.CloseIdleConnections()
			post := func(path string, v any, want int) cj.PublisherChallenge {
				t.Helper()
				data, err := json.Marshal(v)
				require.NoError(t, err)
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+listener.Addr().String()+path, bytes.NewReader(data))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer token")
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				require.Equal(t, want, resp.StatusCode)
				var result cj.PublisherChallenge
				if want == http.StatusOK {
					require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
				}
				return result
			}
			// A build that enforces never binds a publisher without brokers.
			if fault == "restart during scan" || fault == "missing observer" || fault == "legacy" && control.Enforced {
				post("/publisher/challenge", h, http.StatusForbidden)
				return
			}
			c := post("/publisher/challenge", h, http.StatusOK)
			data, err := json.Marshal(c)
			require.NoError(t, err)
			if fault == "legacy" {
				require.NotContains(t, string(data), "Brokers")
			} else {
				require.True(t, c.Brokers.Valid())
				require.Contains(t, string(c.Brokers), `"ContainerID":"server","ServerID":"nats"`)
			}
			proof, err := cj.SignActivationEvidence(cj.PurposePublisherStart, key, data)
			require.NoError(t, err)
			answer := cj.OwnerAnswer{Nonce: c.Nonce, Proof: proof}
			if fault == "changed before bind" || fault == "replayed bind reply" {
				post("/publisher/bind", answer, http.StatusForbidden)
				return
			}
			require.Equal(t, c, post("/publisher/bind", answer, http.StatusOK))
			if fault == "legacy" {
				require.Zero(t, scans.Load())
			} else {
				require.Equal(t, int32(2), scans.Load())
			}
			if fault == "blind pod first" {
				require.Equal(t, int32(4), blindCalls.Load(), "challenge and bind each pass both blind pods")
			}
		})
	}
}
