// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"

	h "github.com/devicechain-io/dc-microservice/handoff"
)

// PublisherScope counts the unresolved sends one kind of holder of a boot has in
// one tenant incarnation. A SHADOW holder's incarnation is a local number.
type PublisherScope struct {
	Tenant      string
	Incarnation uint
	Workload    string
	Sends       int64
}

// MaxPublisherScopes bounds the scopes an answer lists. ScopeHash and Sends
// always cover every one.
const MaxPublisherScopes = 200

// BlockedPublisher is CD's own record of a registered boot. It says nothing
// about whether the process stopped.
type BlockedPublisher struct {
	ShadowBoot
	NodeName       string
	Registered     PublisherIdentity
	BrokersChanged bool
	Scopes         []PublisherScope
	Sends          int64
	ScopeHash      h.Digest
	DecisionID     string // a decision already recorded, still being applied
}

// HashPublisherScope names the instance, the boot and every tenant incarnation
// it holds sends for. A reused tenant or another send changes it. Scopes must
// be in CD's order.
func HashPublisherScope(instance string, boot ShadowBoot, scopes []PublisherScope) (h.Digest, error) {
	raw, err := json.Marshal(struct { // may be larger than one owner message
		Instance string
		Boot     ShadowBoot
		Scopes   []PublisherScope
	}{instance, boot, scopes})
	if err != nil {
		return h.Digest{}, err
	}
	return sha256.Sum256(append([]byte("devicechain/publisher-scope/v1\x00"), raw...)), nil
}

// PublisherDecision is a platform operator's instruction to treat every send a
// boot left open as possibly delivered. It proves neither delivery nor failure,
// and never permits another send. StoppedOrIsolated is the operator's own
// statement about the pod or node: a pod that Kubernetes no longer lists can
// still run on a node that lost its network.
type PublisherDecision struct {
	DecisionID        string
	Instance          string
	Boot              ShadowBoot
	ScopeHash         h.Digest
	StoppedOrIsolated bool
	Actor             string
	Reason            string
	Incident          string
	EvidenceChecked   string
	Cause             string // what UM found, not the operator's words
	DecidedAt         time.Time
}

func (d PublisherDecision) Valid() bool {
	for _, s := range []string{d.DecisionID, d.Instance, d.Boot.BootID, d.Boot.PodUID, d.Actor, d.Reason, d.Incident, d.EvidenceChecked, d.Cause} {
		if strings.TrimSpace(s) == "" || len(s) > 1024 {
			return false
		}
	}
	return d.StoppedOrIsolated && d.ScopeHash != (h.Digest{}) && !d.DecidedAt.IsZero() && d.DecidedAt.Location() == time.UTC
}

// Repeats reports whether two decisions differ only in what a retry can change:
// the time, and what UM reads about a boot that may be cleared by then.
func (d PublisherDecision) Repeats(first PublisherDecision) bool {
	d.DecidedAt, d.Cause, d.Boot.PodName = first.DecidedAt, first.Cause, first.Boot.PodName
	return d == first
}

// DecidedPublisher answers a decision. Tenant names the one that Refusal is about, if any.
type DecidedPublisher struct {
	State   PublisherDecisionState
	Tenant  string
	Refusal string
}

type PublisherDecisionState string

const (
	DecisionRefused PublisherDecisionState = "REFUSED" // nothing was recorded or ended
	DecisionPending PublisherDecisionState = "PENDING" // recorded, some sends remain
	DecisionApplied PublisherDecisionState = "OPERATOR_ASSUMED"
)

func EncodePublisherDecision(d PublisherDecision) ([]byte, error) {
	if !d.Valid() {
		return nil, ErrOwnerProof
	}
	return ownerBytes(d)
}

// openPublisherDecision verifies UM's signature. The age limits first
// acceptance only, so CD checks it where it knows whether one is stored.
func openPublisherDecision(raw []byte, boot OwnerBoot, live KeyLookup) (*PublisherDecision, error) {
	data, err := VerifyActivationEvidence(PurposePublisherDecision, raw, live)
	var d PublisherDecision
	if err != nil || decodeOwner(data, &d) != nil || !d.Valid() || d.Instance != boot.Instance {
		return nil, ErrOwnerProof
	}
	return &d, nil
}
