// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"maps"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

type drainRig struct {
	closure  cj.MQTT5Closure
	served   *cj.MQTT5Closure // what the inventory reports, when it differs
	issuer   ed25519.PrivateKey
	keys     map[string]ed25519.PrivateKey // by listener name
	roster   map[string]MQTT5Listener
	valid    time.Time
	answer   func(name string, raw []byte, key ed25519.PrivateKey) ([]byte, error)
	resolved int
	none     func(read int) bool                                            // the inventory's no-listener proof on each read
	after    func(roster map[string]MQTT5Listener) map[string]MQTT5Listener // the second read
}

func newDrainRig(t *testing.T, names ...string) *drainRig {
	t.Helper()
	_, issuer, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	r := &drainRig{
		closure: cj.MQTT5Closure{Instance: "i", Tenant: "acme", Incarnation: 4, Generation: 2, Digest: sha256.Sum256([]byte("closed"))},
		issuer:  issuer, keys: map[string]ed25519.PrivateKey{}, roster: map[string]MQTT5Listener{}, valid: time.Now().Add(time.Minute),
	}
	for _, name := range names {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		r.keys[name] = key
		r.roster[name] = MQTT5Listener{PodUID: "uid-" + name, ContainerID: "c-" + name, Boot: cj.MQTT5Boot{Member: "m-" + name, PublicKey: [32]byte(pub)}}
	}
	r.answer = func(_ string, raw []byte, key ed25519.PrivateKey) ([]byte, error) {
		return cj.SignMQTT5Report(raw, key, cj.MQTT5Report{ObservedAt: time.Now(), Drained: true, PolicyAnswered: true})
	}
	return r
}

func (r *drainRig) collector() MQTT5Collector {
	pub := r.issuer.Public().(ed25519.PublicKey)
	return MQTT5Collector{
		Resolve: func(context.Context, string) (MQTT5Inventory, error) {
			r.resolved++
			l := maps.Clone(r.roster)
			if r.resolved > 1 && r.after != nil {
				l = r.after(l)
			}
			closure := r.closure
			if r.served != nil {
				closure = *r.served
			}
			return MQTT5Inventory{Closure: closure, Listeners: l, NoListener: r.none != nil && r.none(r.resolved),
				ValidUntil: r.valid, AdmissionGeneration: 3}, nil
		},
		Sign: func(_ context.Context, p cj.ActivationPurpose, payload []byte) ([]byte, error) {
			return cj.SignActivationEvidence(p, r.issuer, payload)
		},
		Live: func(string) (ed25519.PublicKey, error) { return pub, nil },
		Probe: func(_ context.Context, boot cj.MQTT5Boot, raw []byte) ([]byte, error) {
			for name, l := range r.roster {
				if l.Boot == boot {
					return r.answer(name, raw, r.keys[name])
				}
			}
			return nil, errors.New("no such listener")
		},
	}
}

func (r *drainRig) collect(t *testing.T, edit func(*drainRig)) (Census, bool) {
	t.Helper()
	if edit != nil {
		edit(r)
	}
	c := dmExcludesMQTT5()
	c.Evidence[cj.DeviceManagement].RouteComponents[0].Digest = r.closure.Digest[:]
	ok := c.CollectMQTT5Drain(t.Context(), r.closure, r.collector())
	return c, ok
}

// dmExcludesMQTT5 is a census where the route owner has already proved the exclusion.
func dmExcludesMQTT5() Census {
	return Census{Evidence: map[string]cj.ReadinessEvidence{
		cj.DeviceManagement: {Tenant: "acme", Routes: []cj.RouteEvidence{{Route: "MQTT5", Excluded: true}},
			RouteComponents: []cj.RouteComponentEvidence{{Route: "MQTT5", Part: "LEASE_CLOSED", Generation: 2, Digest: bytes.Repeat([]byte{1}, 32), AdmissionGeneration: 1}}},
	}, Writers: map[string][]Writer{cj.DeviceManagement: {{Name: "dm", UID: "dm", IP: "10.0.0.1", ContainerID: "c", ExpectedArea: true, Trusted: true}}}}
}

func mqtt5Blocked(c Census, tenant string) bool {
	for _, b := range c.ReadinessBlockers(tenant) {
		if b.Code == "MQTT5_EXCLUSION_UNPROVEN" {
			return true
		}
	}
	return false
}

func TestMQTT5DrainClearsOnlyOnACompleteDrainedRoster(t *testing.T) {
	c, ok := newDrainRig(t, "a", "b").collect(t, nil)
	require.True(t, ok)
	require.False(t, mqtt5Blocked(c, "acme"), "every listener drained and its policy door answered")
	require.True(t, mqtt5Blocked(c, "peer"), "another tenant is not covered")
	require.True(t, mqtt5Blocked(c.ForIncarnation(5), "acme"), "a recreated tenant on the same token is not covered")
	require.True(t, mqtt5Blocked(c, "peer"), "another tenant is not covered")
	require.False(t, mqtt5Blocked(c.ForIncarnation(4), "acme"))
	lease := &c.Evidence[cj.DeviceManagement].RouteComponents[0]
	lease.Digest = bytes.Repeat([]byte{9}, 32)
	require.True(t, mqtt5Blocked(c, "acme"), "the listeners answered for another closure than the one standing")
	lease.Digest = c.mqtt5.closure.Digest[:]
	c.mqtt5.admission = 0
	require.True(t, mqtt5Blocked(c, "acme"), "nothing kept other listeners out")
	require.True(t, mqtt5Blocked(dmExcludesMQTT5(), "acme"), "no collection leaves the blocker, as does an older release")

	for name, edit := range map[string]func(*drainRig){
		"silent listener (an older release)": func(r *drainRig) {
			r.answer = func(n string, raw []byte, k ed25519.PrivateKey) ([]byte, error) {
				if n == "b" {
					return nil, errors.New("no answer")
				}
				return cj.SignMQTT5Report(raw, k, cj.MQTT5Report{ObservedAt: time.Now(), Drained: true, PolicyAnswered: true})
			}
		},
		"no listeners": func(r *drainRig) { r.roster = nil },
		"stale lease, not drained": func(r *drainRig) {
			r.answer = func(_ string, raw []byte, k ed25519.PrivateKey) ([]byte, error) {
				return cj.SignMQTT5Report(raw, k, cj.MQTT5Report{ObservedAt: time.Now(), PolicyAnswered: true})
			}
		},
		"failed policy probe": func(r *drainRig) {
			r.answer = func(_ string, raw []byte, k ed25519.PrivateKey) ([]byte, error) {
				return cj.SignMQTT5Report(raw, k, cj.MQTT5Report{ObservedAt: time.Now(), Drained: true})
			}
		},
		"a listener starts between the reads": func(r *drainRig) {
			r.after = func(l map[string]MQTT5Listener) map[string]MQTT5Listener {
				l["late"] = MQTT5Listener{PodUID: "u", ContainerID: "c", Boot: cj.MQTT5Boot{Member: "late", PublicKey: [32]byte{1}}}
				return l
			}
		},
		"a listener restarts between the reads": func(r *drainRig) {
			r.after = func(l map[string]MQTT5Listener) map[string]MQTT5Listener {
				x := l["a"]
				x.Boot.Member = "m-a-restarted"
				l["a"] = x
				return l
			}
		},
		"another listener's key answers": func(r *drainRig) {
			r.answer = func(_ string, raw []byte, _ ed25519.PrivateKey) ([]byte, error) {
				return cj.SignMQTT5Report(raw, r.keys["a"], cj.MQTT5Report{ObservedAt: time.Now(), Drained: true, PolicyAnswered: true})
			}
		},
		"two names for one boot": func(r *drainRig) { r.roster["c"] = r.roster["a"] },
		"one member on two containers": func(r *drainRig) {
			x := r.roster["b"]
			x.Boot.Member = r.roster["a"].Boot.Member
			r.roster["b"] = x
		},
		"inventory already expired": func(r *drainRig) { r.valid = time.Now().Add(-time.Second) },
		"another closure": func(r *drainRig) {
			other := r.closure
			other.Generation++
			r.served = &other
		},
	} {
		c, ok := newDrainRig(t, "a", "b").collect(t, edit)
		require.False(t, ok, name)
		require.True(t, mqtt5Blocked(c, "acme"), name)
	}
}

// A result that was good once does not survive a later failed attempt on the same census.
func TestMQTT5DrainFailureClearsAnEarlierResult(t *testing.T) {
	r := newDrainRig(t, "a")
	c, ok := r.collect(t, nil)
	require.True(t, ok)
	require.False(t, mqtt5Blocked(c, "acme"))
	r.answer = func(string, []byte, ed25519.PrivateKey) ([]byte, error) { return nil, errors.New("gone") }
	require.False(t, c.CollectMQTT5Drain(t.Context(), r.closure, r.collector()))
	require.True(t, mqtt5Blocked(c, "acme"))
}

func TestMQTT5DrainEvidenceExpires(t *testing.T) {
	r := newDrainRig(t, "a")
	c, ok := r.collect(t, nil)
	require.True(t, ok)
	require.False(t, mqtt5Blocked(c, "acme"))
	require.WithinDuration(t, r.valid, c.mqtt5.until, time.Minute, "premise: the observation is bounded by the inventory")
	c.mqtt5.until = time.Now().Add(-time.Millisecond)
	require.True(t, mqtt5Blocked(c, "acme"), "expired evidence is a stale lease")
}

// The post-decision loss check reads the route blockers alone, and a drained tenant that was never
// observed again must not turn into a lost exclusion.
func TestMQTT5DrainIsNotARouteLoss(t *testing.T) {
	c := dmExcludesMQTT5()
	for _, b := range c.RouteBlockers("acme") {
		require.NotEqual(t, "MQTT5_EXCLUSION_UNPROVEN", b.Code)
	}
	require.True(t, mqtt5Blocked(c, "acme"))
}
