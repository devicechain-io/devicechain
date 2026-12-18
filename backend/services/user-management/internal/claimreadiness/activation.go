// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net"
	"slices"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
)

type Keys interface {
	SignActivation([]byte) ([]byte, error)
	VerifyActivation([]byte, []byte) bool
}

type Requirement struct {
	Owner   string
	Kind    cj.ReceiptKind
	Subject string
}

// Collect asks one owner for one receipt. No implementation ships yet: the owner documents
// arrive with the endpoints that serve them.
type Collect func(context.Context, Census, cj.ActivationProof, Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error)

// A clean advisory result alone is insufficient. The activation path also
// needs the armed successor guards and a nonempty, unambiguous pod census.
func (c Census) ActivationBlockers() []cj.ReadinessBlocker {
	if len(c.Blockers) > 0 {
		return c.Blockers
	}
	if c.Blockers == nil || c.Hash() == nil {
		return []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "READINESS_EVIDENCE_UNAVAILABLE"}}
	}
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		e := c.Evidence[area]
		if e.Guard != cj.GuardArmed || e.WriterBlocker(area) != "" {
			return []cj.ReadinessBlocker{{Area: area, Code: "WRITER_UNVERIFIED"}}
		}
	}
	return nil
}

// Include every replica, even when only one returned full store evidence.
// Order changes in a Kubernetes list do not constitute a new round.
func (c Census) Hash() []byte {
	var members [][3]string
	seen := map[string]bool{}
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		if len(c.Writers[area]) == 0 {
			return nil
		}
		for _, w := range c.Writers[area] {
			if w.UID == "" || w.UID == cj.StoreSubject || seen[w.UID] || net.ParseIP(w.IP) == nil || !w.ExpectedArea {
				return nil
			}
			seen[w.UID] = true
			members = append(members, [3]string{area, w.UID, w.IP})
		}
	}
	slices.SortFunc(members, func(a, b [3]string) int { return slices.Compare(a[:], b[:]) })
	data, _ := json.Marshal(members)
	digest := sha256.Sum256(data)
	return digest[:]
}

// Marshal the immutable receipt columns, never the signature itself or a
// bearer token. PostgreSQL timestamp round trips can change the location.
func Statement(r cj.ActivationReceipt) []byte {
	r.Evidence = nil
	r.ObservedAt = r.ObservedAt.UTC()
	if r.ValidUntil != nil {
		at := r.ValidUntil.UTC()
		r.ValidUntil = &at
	}
	data, err := json.Marshal(r)
	if err != nil {
		return nil
	}
	return data
}
