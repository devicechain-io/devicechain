// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

func publisherLook() cj.ShadowLook {
	return cj.ShadowLook{ShadowBoot: cj.ShadowBoot{BootID: "old", PodName: "cd", PodUID: "cd-uid"}, LookID: "look", NodeName: "node",
		Registered: cj.PublisherIdentity{NodeUID: "node-uid", ContainerID: "old", ContainerStartedAt: time.Now().UTC().Truncate(time.Second).Add(-time.Hour)}}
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
	return set, p
}

func TestBrokerMembership(t *testing.T) {
	for _, fault := range []string{"", "name", "ns", "uid", "deleting", "observed", "generation", "revision", "rolling", "zero", "start", "replicas", "current", "updated", "ready", "available", "pod namespace", "ordinal", "missing", "box", "extra foreign ordinal", "extra", "duplicate", "foreign", "owner name", "two owners", "uncontrolled", "kind", "old revision", "leaving", "phase", "unready", "empty uid"} {
		t.Run(fault, func(t *testing.T) {
			set, p := stableBrokers()
			s := &set.Status
			owner := &p.Metadata.OwnerReferences[0]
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
	for _, fault := range []string{"", "deleting", "force deleted", "replacement", "duplicate pod", "node lost", "pod gc", "wrong node", "other name", "namespace", "running", "waiting", "container", "terminated id", "start", "finish", "missing status", "other status", "node denied", "set denied", "page denied", "missing page", "node changed", "node deleted", "stale", "future", "unreachable", "not ready", "missing ready", "ambiguous ready", "broker error", "unmarked", "set replaced", "set changed", "revision changed", "broker replaced", "lost termination during scan", "restarted during scan", "gone during scan", "node replaced during scan", "missing pin", "no observer"} {
		t.Run(fault, func(t *testing.T) {
			l := publisherLook()
			set, broker := stableBrokers()
			p := releasePod(testCatalogue("v2.0.0"), "cd", cj.CommandDelivery)
			p.Metadata.Namespace, p.Spec.NodeName, p.Status.Phase = "ns", "node", "Failed"
			s := &p.Status.ContainerStatuses[0]
			s.ContainerID = "old"
			s.State.Running = nil
			s.State.Terminated = &terminatedState{ContainerID: "old", StartedAt: l.Registered.ContainerStartedAt, FinishedAt: time.Now()}
			now := time.Now()
			heartbeat, status, uid := now, "True", "node-uid"
			switch fault {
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
						if scanned.Load() && fault == "broker replaced" {
							broker.Metadata.UID = "new"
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
			if fault != "" && fault != "deleting" {
				require.Error(t, err)
				require.Empty(t, out)
				return
			}
			require.NoError(t, err)
			require.True(t, terminalPod(p))
			require.Equal(t, "POD_TERMINATED", out.PodState)
			require.True(t, out.NodeReady)
		})
	}
}

func TestPublisherRestart(t *testing.T) {
	issuer, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	for _, fault := range []string{"", "same container", "old start", "no restart", "waiting", "not ready", "sidecar", "account", "image", "old key", "no endorsement", "wrong issuer", "previous container", "replayed", "missing challenge", "wrong purpose", "gone", "missing source"} {
		t.Run(fault, func(t *testing.T) {
			l := publisherLook()
			c := testCatalogue("v2.0.0")
			p := releasePod(c, "cd", cj.CommandDelivery)
			p.Metadata.Namespace, p.Spec.NodeName, p.Spec.ServiceAccountName = "ns", "node", "cd"
			s := &p.Status.ContainerStatuses[0]
			now := time.Now().UTC()
			s.ContainerID, s.RestartCount, s.State.Running.StartedAt = "new", 1, now.Add(-time.Minute)
			switch fault {
			case "same container":
				s.ContainerID = "old"
			case "old start":
				s.State.Running.StartedAt = l.Registered.ContainerStartedAt
			case "no restart":
				s.RestartCount = 0
			case "waiting":
				s.State.Waiting = &struct{}{}
			case "not ready":
				p.Status.Conditions = nil
			case "sidecar":
				p.Spec.Containers = append(p.Spec.Containers, container{Name: "extra"})
			case "account":
				p.Spec.ServiceAccountName = "other"
			case "image":
				s.ImageID = "unknown"
			case "old key":
				l.BootID = cj.ActivationKeyID(pub)
			}
			_, digest := splitRef(s.ImageID)
			b := cj.OwnerBoot{Instance: "acme", Namespace: "ns", ServiceAccount: p.Spec.ServiceAccountName, AccountUID: "sa", PodName: "cd", PodUID: l.PodUID, Area: cj.CommandDelivery, Release: c.Release, ImageDigest: digest, ContainerID: s.ContainerID, StartedAt: s.State.Running.StartedAt, KeyID: cj.ActivationKeyID(pub)}
			if fault == "previous container" {
				b.ContainerID = "old"
			}
			if fault == "image" {
				b.ImageDigest = "other"
			}
			raw, err := cj.EndorseOwner(b, pub, now, now.Add(time.Minute))
			require.NoError(t, err)
			endorsement, err := cj.SignActivationEvidence(cj.PurposeKeyEndorsement, key, raw)
			require.NoError(t, err)
			if fault == "no endorsement" {
				endorsement = nil
			}
			src := ShadowSources{
				Keys: func(string) (ed25519.PublicKey, error) {
					if fault == "wrong issuer" {
						return pub, nil
					}
					return issuer, nil
				},
				Successor: func(context.Context, string) (string, string, []byte, error) { return b.KeyID, "sa", endorsement, nil },
				Challenge: func(_ context.Context, _ string, q cj.PublisherRestart) ([]byte, error) {
					if fault == "gone" {
						return nil, errReview
					}
					if fault == "replayed" {
						q.Nonce = "old"
					}
					purpose := cj.PurposePublisherRestart
					if fault == "wrong purpose" {
						purpose = cj.PurposePublisherStart
					}
					payload, err := json.Marshal(q)
					require.NoError(t, err)
					return cj.SignActivationEvidence(purpose, priv, payload)
				}}
			if fault == "missing challenge" {
				src.Challenge = nil
			}
			if fault == "missing source" {
				src.Successor = nil
			}
			r := ownerReviewer{namespace: "ns", instance: "acme", catalogue: c, accounts: map[string]string{cj.CommandDelivery: "cd"}}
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
