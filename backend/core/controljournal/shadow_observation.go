// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

type PublisherIdentity struct {
	NodeUID            string `gorm:"column:node_uid"`
	ContainerID        string
	ContainerStartedAt time.Time
	ProcessStartedAt   time.Time
	Brokers            BrokerPin `gorm:"-" json:",omitempty"`
}

func (p PublisherIdentity) Complete() bool {
	return p.NodeUID != "" && p.ContainerID != "" && !p.ContainerStartedAt.IsZero() && !p.ProcessStartedAt.IsZero()
}

// Ended reports whether a container that finished at this time can have been
// this process's own. Keep the independent time check even for an older pin.
// Kubernetes drops fractional seconds, so an equal time is inconclusive.
func (p PublisherIdentity) Ended(finished time.Time) bool {
	return p.Complete() && finished.After(p.ProcessStartedAt)
}

// BrokerPin is the canonical generation as signed and stored. Keep it
// comparable so both the second review and the publisher compare every byte.
// Empty means legacy. No later census can fill it in.
type BrokerPin string

type BrokerGeneration struct {
	StatefulSetUID string
	Generation     int64
	Revision       string
	Ordinals       []BrokerOrdinal // index i is dc-nats-i
}

type BrokerOrdinal struct {
	PodUID, ContainerID, ServerID string
	ContainerStartedAt            time.Time
}

func (g BrokerGeneration) valid() bool {
	if g.StatefulSetUID == "" || g.Generation < 1 || g.Revision == "" || len(g.Ordinals) == 0 {
		return false
	}
	pods, containers, servers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, o := range g.Ordinals {
		if o.PodUID == "" || pods[o.PodUID] || o.ContainerID == "" || containers[o.ContainerID] ||
			o.ServerID == "" || servers[o.ServerID] || o.ContainerStartedAt.IsZero() || o.ContainerStartedAt.Location() != time.UTC {
			return false
		}
		pods[o.PodUID], containers[o.ContainerID], servers[o.ServerID] = true, true, true
	}
	return true
}

// Pin joins the independently observed Kubernetes and NATS identities.
// A starting publisher can already be connected to the broker.
func (o ShadowBrokerObservation) Pin(l ShadowLook, g BrokerGeneration) (BrokerPin, error) {
	if !o.directFor(l, len(g.Ordinals)) {
		return "", ErrOwnerProof
	}
	g.Ordinals = slices.Clone(g.Ordinals)
	for i, member := range g.Ordinals {
		s := o.Servers[fmt.Sprintf("dc-nats-%d", i)]
		if s.PodUID != member.PodUID || s.Connections < 0 {
			return "", ErrOwnerProof
		}
		g.Ordinals[i].ServerID = s.ID
	}
	if !g.valid() {
		return "", ErrOwnerProof
	}
	raw, err := ownerBytes(g)
	return BrokerPin(raw), err
}

func (p BrokerPin) Valid() bool {
	_, err := p.Generation()
	return err == nil
}

// Generation decodes a pin from a trusted source. The caller still needs a
// fresh signed look for each census.
func (p BrokerPin) Generation() (BrokerGeneration, error) {
	var g BrokerGeneration
	if decodeOwner([]byte(p), &g) != nil || !g.valid() {
		return BrokerGeneration{}, ErrOwnerProof
	}
	return g, nil
}

// ShadowLook is issued by the command owner before each fresh census.
// The ID binds both observations to this attempt, even across retries.
type ShadowLook struct {
	ShadowBoot
	NodeName   string
	Registered PublisherIdentity
	LookID     string
}

// ShadowBrokerObservation carries only the result for this process.
// No other connections' names or credentials leave device-management.
type ShadowBrokerObservation struct {
	BootID, LookID string
	Direct         bool                               // all three topology reports qualified before and after CONNZ
	Servers        map[string]ShadowServerObservation // NATS server name -> complete CONNZ
}

type ShadowServerObservation struct {
	ID, PodUID  string
	Connections int
	Absent      bool
}

// ShadowCensusObservation must come from the trusted census. NodeReady
// includes reachability. A live successor key must be verified against the
// running container, never inferred from registration order.
type ShadowCensusObservation struct {
	ShadowLook
	NodeUID                string
	NodeReady              bool
	NodeRenewedAt          time.Time // kubelet's Lease for this node, and it must advance between looks
	PodState               string    // POD_TERMINATED or RESTARTED. UID_ABSENT is reserved: nothing sends it and it is refused.
	ContainerID, LiveKeyID string
	ContainerStartedAt     time.Time
	ContainerFinishedAt    time.Time // POD_TERMINATED only
	EndedKeyID             string    // POD_TERMINATED only: the process key that container left in its termination message

	StatefulSetUID string
	Restarts       int
	Replicas       int
	BrokerPods     map[string]string // expected StatefulSet ordinal name -> pod UID
	Broker         ShadowBrokerObservation
}

func (o ShadowBrokerObservation) directFor(l ShadowLook, replicas int) bool {
	return o.Direct && o.BootID == l.BootID && o.LookID == l.LookID && l.BootID != "" && l.LookID != "" && replicas > 0 && len(o.Servers) == replicas
}

// Check compares the independently observed Kubernetes ordinals with DM's complete
// direct-server scan. Zero values from older observers cannot assert absence.
func (o ShadowBrokerObservation) Check(l ShadowLook, pods map[string]string) error {
	if !o.directFor(l, len(pods)) {
		return errors.New("restore replies from every expected direct broker and repeat the census")
	}
	seen, ids := map[string]bool{}, map[string]bool{}
	for i := range len(pods) {
		name := fmt.Sprintf("dc-nats-%d", i)
		uid, s := pods[name], o.Servers[name]
		if uid == "" || seen[uid] || s.PodUID != uid || s.ID == "" || ids[s.ID] || s.Connections < 0 {
			return fmt.Errorf("verify the pod and server identity for %s and retry after the rollout", name)
		}
		seen[uid], ids[s.ID] = true, true
		if !s.Absent {
			return fmt.Errorf("wait for command-delivery/%s to disconnect from %s and repeat both looks", l.BootID, name)
		}
	}
	return nil
}
