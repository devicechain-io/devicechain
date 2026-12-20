// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

// ShadowLook is issued by the command owner before each fresh census.
// The ID binds both observations to this attempt, even across retries.
type ShadowLook struct {
	ShadowBoot
	NodeName string
	LookID   string
}

// ShadowBrokerObservation carries only the result for this process.
// No other connections' names or credentials leave device-management.
type ShadowBrokerObservation struct {
	BootID, LookID string
	Servers        map[string]ShadowServerObservation // NATS server name -> complete CONNZ
}

type ShadowServerObservation struct {
	ID          string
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
	PodState               string // UID_ABSENT, POD_TERMINATED or RESTARTED
	ContainerID, LiveKeyID string
	Restarts               int
	Replicas               int
	BrokerPods             map[string]string // expected StatefulSet ordinal name -> pod UID
	Broker                 ShadowBrokerObservation
}
