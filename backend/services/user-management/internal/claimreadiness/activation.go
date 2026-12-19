// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

// Keys is the durable activation signer. Evidence carries its signed payload, the key ID
// and a purpose. Verify reads the key registry through the caller's own transaction.
type Keys interface {
	Sign(context.Context, cj.ActivationPurpose, []byte) ([]byte, error)
	Verify(*gorm.DB, cj.ActivationPurpose, []byte) ([]byte, error)
}

// Only user-management's release decision is an authorization. Every other stored
// receipt, its own census included, records what was observed.
func receiptPurpose(r cj.ActivationReceipt) cj.ActivationPurpose {
	if r.Owner == cj.UserManagement && r.Kind == cj.ReceiptRelease {
		return cj.PurposeReleaseAuthorization
	}
	return cj.PurposeStoredReceipt
}

// Attest signs the receipt's columns. The result is stored unchanged as its evidence.
func Attest(ctx context.Context, keys Keys, r cj.ActivationReceipt) ([]byte, error) {
	return keys.Sign(ctx, receiptPurpose(r), Statement(r))
}

// Authenticate verifies the stored evidence bytes and that they state exactly the stored
// columns. A signed field this build does not know is refused, not ignored.
func Authenticate(db *gorm.DB, keys Keys, r cj.ActivationReceipt) error {
	payload, err := keys.Verify(db, receiptPurpose(r), r.Evidence)
	if err != nil {
		return err
	}
	var signed cj.ActivationReceipt
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&signed); err != nil {
		return fmt.Errorf("decode signed activation receipt: %w", err)
	}
	if !bytes.Equal(Statement(signed), Statement(r)) {
		return errors.New("signed activation receipt differs from the stored columns")
	}
	return nil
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
