// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"errors"
	"fmt"
	"time"
)

type PublisherIdentity struct {
	NodeUID            string `gorm:"column:node_uid"`
	ContainerID        string
	ContainerStartedAt time.Time
	ProcessStartedAt   time.Time
}

func (p PublisherIdentity) Complete() bool {
	return p.NodeUID != "" && p.ContainerID != "" && !p.ContainerStartedAt.IsZero() && !p.ProcessStartedAt.IsZero()
}

// Ended reports whether a container that finished at this time can have been
// this process's own. Just after a restart the API can still describe the
// previous container, and the process then registers with that container's ID.
// The previous container ended before this process started, on the same node
// clock, so its end never counts here. Kubernetes drops the fraction of a
// second, so an equal time is refused too.
func (p PublisherIdentity) Ended(finished time.Time) bool {
	return p.Complete() && finished.After(p.ProcessStartedAt)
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

	StatefulSetUID string
	Restarts       int
	Replicas       int
	BrokerPods     map[string]string // expected StatefulSet ordinal name -> pod UID
	Broker         ShadowBrokerObservation
}

// Check compares the independently observed Kubernetes ordinals with DM's complete
// direct-server scan. Zero values from older observers cannot assert absence.
func (o ShadowBrokerObservation) Check(l ShadowLook, pods map[string]string) error {
	if !o.Direct || o.BootID != l.BootID || o.LookID != l.LookID || l.BootID == "" || l.LookID == "" || len(pods) == 0 || len(o.Servers) != len(pods) {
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
