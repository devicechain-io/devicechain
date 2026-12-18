// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"

	"github.com/devicechain-io/dc-microservice/config"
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

var errOwner = errors.New("unverified control activation owner")

// The pod-specific readiness identity carries no write authority. Each
// operation additionally needs a UM signature over its exact purpose. The
// owner supplies its erasure floor and signing key on a separate pinned
// probe. A bridge pod lacking either operation cannot supply evidence.
const activationProbe = `query ControlActivationIdentity { controlActivationIdentity { tenant writerUID erasureEpoch publicKey endorsement } }`
const activationOperation = `mutation ControlActivationReceipt($operation:String!,$signature:String!) {
 controlActivationReceipt(operation:$operation,signature:$signature)
}`

// Only a key endorsed for this owner and immutable pod UID can attest a
// receipt. Never trust a self-declared public key returned over HTTP.
func writerKey(owner, uid string, public []byte) []byte {
	body, _ := json.Marshal(struct {
		Owner, WriterUID string
		ReceiptKey       []byte
	}{owner, uid, public})
	return body
}

func NewCollector(client querier, issue issueEvidenceToken, keys Keys, dm, cd config.ServiceEndpoint) Collect {
	return func(ctx context.Context, c Census, p cj.ActivationProof, want Requirement, release *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		var empty cj.ActivationReceipt
		port := dm.Port
		if want.Owner == cj.CommandDelivery {
			port = cd.Port
		} else if want.Owner != cj.DeviceManagement {
			return empty, errOwner
		}
		var pod Writer
		for _, w := range c.Writers[want.Owner] {
			if want.Subject == cj.StoreSubject || w.UID == want.Subject {
				pod = w
				break
			}
		}
		if pod.UID == "" || !pod.ExpectedArea || net.ParseIP(pod.IP) == nil || port == 0 || keys == nil || client == nil || issue == nil {
			return empty, errOwner
		}
		token, err := issue(p.TenantId, want.Owner, pod.UID)
		if err != nil || token.Token == "" {
			return empty, errOwner
		}
		url := "http://" + net.JoinHostPort(pod.IP, strconv.Itoa(int(port))) + "/graphql"
		var info struct {
			ControlActivationIdentity struct {
				Tenant, WriterUID, ErasureEpoch string
				PublicKey, Endorsement          []byte
			}
		}
		if err := client.QueryWithServiceToken(ctx, url, p.TenantId, activationProbe, nil, &info, token.Token); err != nil {
			return empty, err
		}
		id := info.ControlActivationIdentity
		erasure, err := strconv.ParseInt(id.ErasureEpoch, 10, 64)
		if err != nil || erasure < 0 || id.Tenant != p.TenantId || id.WriterUID != pod.UID || len(id.PublicKey) != ed25519.PublicKeySize ||
			!keys.VerifyActivation(writerKey(want.Owner, pod.UID, id.PublicKey), id.Endorsement) {
			return empty, errOwner
		}
		p.ErasureEpoch = &erasure
		// The stable owner binding excludes the phase and proof round.
		binding, err := json.Marshal(p.ActivationBinding)
		if err != nil {
			return empty, err
		}
		signedBinding, err := keys.SignActivation(binding)
		if err != nil {
			return empty, err
		}
		operation, err := json.Marshal(struct {
			cj.ActivationProof
			Requirement
			WriterUID     string
			SignedBinding []byte
			Release       *cj.ActivationReceipt
		}{p, want, pod.UID, signedBinding, release})
		if err != nil {
			return empty, err
		}
		sig, err := keys.SignActivation(operation)
		if err != nil {
			return empty, err
		}
		vars := map[string]any{"operation": base64.StdEncoding.EncodeToString(operation), "signature": base64.StdEncoding.EncodeToString(sig)}
		var reply struct{ ControlActivationReceipt []byte }
		if err := client.QueryWithServiceToken(ctx, url, p.TenantId, activationOperation, vars, &reply, token.Token); err != nil {
			return empty, err
		}
		var receipt cj.ActivationReceipt
		if json.Unmarshal(reply.ControlActivationReceipt, &receipt) != nil || !receipt.ValidShape() || receipt.ErasureEpoch == nil || *receipt.ErasureEpoch != erasure ||
			!ed25519.Verify(id.PublicKey, Statement(receipt), receipt.Evidence) {
			return empty, errOwner
		}
		return receipt, nil
	}
}
