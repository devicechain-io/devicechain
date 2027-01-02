// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ota

import (
	"fmt"
	"regexp"
	"time"
)

// KindEdgeStatus is an edge agent's report about itself, on its gateway device's own topic:
//
//	up  {"v":1,"kind":"edge.status","agent":{"version":"2.1.0","os":"linux","arch":"arm64",
//	     "startedAt":"…","everySeconds":60,"backlogEvents":12,"backlogBytes":4096,
//	     "droppedEvents":0,"commandsEnabled":true,"waitingCommands":0,"storeId":"…","connected":true}}
const KindEdgeStatus = "edge.status"

// The bounds of EverySeconds, how often an agent reports.
const (
	MinEdgeStatusSeconds = 10
	MaxEdgeStatusSeconds = 3600
)

// EdgeStatusReport is one edge.status message.
type EdgeStatusReport struct {
	V     int              `json:"v"`
	Kind  string           `json:"kind"`
	Agent *EdgeAgentStatus `json:"agent"`
}

// EdgeAgentStatus is what an agent says about itself. A gateway without the command downlink
// reports CommandsEnabled false.
type EdgeAgentStatus struct {
	Version   string    `json:"version"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
	StartedAt time.Time `json:"startedAt"`
	// EverySeconds is when to expect the next report.
	EverySeconds int `json:"everySeconds"`
	// The events stored on the box and not yet taken by the platform, and the ones lost because
	// the store was full.
	BacklogEvents int64 `json:"backlogEvents"`
	BacklogBytes  int64 `json:"backlogBytes"`
	DroppedEvents int64 `json:"droppedEvents"`
	// WaitingCommands are the commands the agent holds for devices that have not taken them.
	CommandsEnabled bool  `json:"commandsEnabled"`
	WaitingCommands int64 `json:"waitingCommands"`
	// StoreID names the store that remembers which commands this agent has had. A command belongs
	// to one store, so an agent must name its own to be sent any.
	StoreID string `json:"storeId,omitempty"`
	// Connected marks the first report after the agent connected.
	Connected bool             `json:"connected,omitempty"`
	EdgeRules *EdgeRulesStatus `json:"edgeRules,omitempty"`
}

var edgeStoreGrammar = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

var edgePlatformGrammar = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

// Validate checks every field against the wire grammar.
func (r EdgeStatusReport) Validate() error {
	a := r.Agent
	switch {
	case r.V != ReportVersion:
		return fmt.Errorf("ota: unsupported report version %d (want %d)", r.V, ReportVersion)
	case r.Kind != KindEdgeStatus:
		return fmt.Errorf("ota: unknown report kind %q", r.Kind)
	case a == nil:
		return fmt.Errorf("ota: edge.status requires agent")
	case !edgePlatformGrammar.MatchString(a.OS), !edgePlatformGrammar.MatchString(a.Arch):
		return fmt.Errorf("ota: agent os and arch must match %s", edgePlatformGrammar)
	case a.StartedAt.IsZero():
		return fmt.Errorf("ota: agent startedAt is required")
	case a.EverySeconds < MinEdgeStatusSeconds || a.EverySeconds > MaxEdgeStatusSeconds:
		return fmt.Errorf("ota: agent everySeconds must be from %d to %d", MinEdgeStatusSeconds, MaxEdgeStatusSeconds)
	case a.CommandsEnabled && !edgeStoreGrammar.MatchString(a.StoreID), !a.CommandsEnabled && a.StoreID != "":
		return fmt.Errorf("ota: an agent that takes commands, and no other, names its store by a UUID")
	case min(a.BacklogEvents, a.BacklogBytes, a.DroppedEvents, a.WaitingCommands) < 0:
		return fmt.Errorf("ota: agent counts must not be negative")
	}
	if a.EdgeRules != nil {
		if err := a.EdgeRules.Validate(); err != nil {
			return err
		}
	}
	return checkLen("agent version", a.Version, maxVersionLen)
}

// EdgePreview invites one status extension from this boot on the gateway's desired topic.
type EdgePreview struct {
	Kind      string    `json:"kind"`
	GatewayID uint      `json:"gatewayId"`
	StartedAt time.Time `json:"startedAt"`
	Until     time.Time `json:"until"`
}

const KindEdgePreview = "edge.preview"

// EdgeRulesStatus identifies the capture store even with commands disabled.
// A zero semantics version means unknown, regardless of any configuration result.
type EdgeRulesStatus struct {
	GatewayID    uint             `json:"gatewayId"`
	Installation string           `json:"installation"`
	Epoch        string           `json:"epoch"`
	Semantics    int              `json:"semantics,omitempty"`
	Outcome      *EdgeRuleOutcome `json:"outcome,omitempty"`
}

type EdgeRuleOutcome struct {
	Generation int64  `json:"generation"`
	Digest     string `json:"digest"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
}

func (s EdgeRulesStatus) Validate() error {
	if s.GatewayID == 0 || !edgeStoreGrammar.MatchString(s.Installation) || !edgeStoreGrammar.MatchString(s.Epoch) ||
		s.Semantics < 0 || s.Semantics > 65535 {
		return fmt.Errorf("ota: invalid edge rules capability")
	}
	if o := s.Outcome; o != nil {
		if o.Generation < 1 || o.Generation > maxHaveRevision || o.Status != ConfigApplied && o.Status != ConfigRejected ||
			(o.Status == ConfigRejected) != (o.Reason != "") || len(o.Reason) > maxConfigErrorLen {
			return fmt.Errorf("ota: invalid edge rules outcome")
		}
		if o.Reason != "" {
			if err := checkPrintable("reason", o.Reason); err != nil {
				return err
			}
		}
		return checkDigest("edge rules digest", o.Digest, true)
	}
	return nil
}
