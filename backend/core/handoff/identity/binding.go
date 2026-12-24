// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"slices"
	"strings"

	"github.com/google/uuid"

	h "github.com/devicechain-io/dc-microservice/handoff"
)

const (
	dm    = "device-management"
	cd    = "command-delivery"
	lwm   = "lwm2m-ingest"
	spark = "sparkplug-ingest"
	lpwan = "outbound-connectors"
	pull  = "event-sources"
)

func holderRequest(op h.Operation) bool {
	switch op {
	case h.OpReserve, h.OpBegin, h.OpSettle, h.OpGetAttempt:
		return true
	}
	return false
}

func transportWorkload(name string) bool {
	switch name {
	case cd, lwm, spark, lpwan, pull:
		return true
	}
	return false
}

func validProducer(p h.Producer) bool {
	return strings.TrimSpace(p.Release) != "" && strings.TrimSpace(p.PodUID) != "" &&
		strings.TrimSpace(p.BootID) != "" && decode(p.KeyID, 32) != nil
}

// OwnerScope restricts the protocol table to the two v2.0 owners. Only CD holds MQTT.
func OwnerScope(c h.Certification) bool {
	return (c.Producer.Workload == cd || c.Producer.Workload == dm) && (c.Audience == cd || c.Audience == dm) && validScope(c)
}

func validScope(c h.Certification) bool {
	if strings.TrimSpace(c.Tenant) == "" || c.Incarnation == 0 || !validProducer(c.Producer) {
		return false
	}
	from, to := c.Producer.Workload, c.Audience
	switch c.Operation {
	case h.OpSeal, h.OpDecision:
		return from == dm && to == cd
	case h.OpDrained:
		return from == cd && to == dm
	case h.OpReserved, h.OpAuthorize:
		return from == cd && transportWorkload(to)
	case h.OpStatus:
		return from == cd && (transportWorkload(to) || to == h.WorkloadReconciler)
	case h.OpInspect, h.OpReconcile:
		return from == h.WorkloadReconciler && to == cd
	default:
		return holderRequest(c.Operation) && transportWorkload(from) && to == cd
	}
}

func validID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

func validBinding(b h.Binding) bool {
	return b.Activation.Epoch > 0 && b.Activation.Revision > 0 &&
		b.PlacementGroup >= 0 && b.PlacementEpoch >= 0 && b.DMErasureEpoch >= 0 &&
		b.CDErasureEpoch >= 0 && b.GateSequence > 0 && validID(b.RequestID)
}

func siteMatches(workload string, r h.ReserveRequest) bool {
	switch workload {
	case cd:
		return r.Transport == h.MQTT && r.Site == h.SiteMQTT
	case lwm:
		return r.Transport == h.LwM2M && (r.Site == h.SiteLwM2MLive || r.Site == h.SiteLwM2MWake)
	case spark:
		return r.Transport == h.Sparkplug && (r.Site == h.SiteSparkplugLive || r.Site == h.SiteSparkplugWake)
	case lpwan:
		return r.Transport == h.LPWAN && r.Site == h.SiteLPWAN
	case pull:
		return r.Transport == h.HTTPPull && r.Site == h.SiteHTTPPull
	}
	return false
}

func validAttempt(a h.Attempt, holder h.Producer) bool {
	return validBinding(a.Request.Binding) && a.Holder == holder && validProducer(holder) && siteMatches(holder.Workload, a.Request) &&
		validID(a.ReservationID) && a.ReservationID != a.Request.Binding.RequestID && a.Number > 0 &&
		a.Request.CommandToken != "" && a.WinningNonce != "" && a.CommandID > 0 && a.DeviceID > 0 &&
		a.DeviceToken != "" && a.Point != "" && a.PayloadHash != (h.Digest{}) &&
		!a.CreatedAt.IsZero() && !a.StartBefore.IsZero()
}

// Bind the operation to the concrete body even when the same issuer,
// producer, key and audience participate in several different operations.
func matchesOperation(c h.Certification, body any) bool {
	bound := func(b h.Binding) bool {
		return b.Activation.Tenant == c.Tenant && b.Incarnation == c.Incarnation && validBinding(b)
	}
	attempt := func(a h.Attempt, holder h.Producer) bool {
		return bound(a.Request.Binding) && validAttempt(a, holder)
	}
	intent := func(i h.Intent) bool {
		return bound(i.Binding) && i.OperationSequence > 0 &&
			i.RequestHash != (h.Digest{}) && i.ActorHash != (h.Digest{}) && i.ScopeHash != (h.Digest{})
	}
	// One begin covers one attempt or one ordered HTTP response: a single
	// holder, gate and device, with no member twice.
	members := func(list []h.Attempt, holder h.Producer) bool {
		first := list[0]
		if len(list) > 1 && holder.Workload != pull {
			return false
		}
		for n, a := range list {
			gate := a.Request.Binding
			gate.RequestID = first.Request.Binding.RequestID
			if !attempt(a, holder) || gate != first.Request.Binding ||
				a.DeviceID != first.DeviceID || a.DeviceToken != first.DeviceToken {
				return false
			}
			for _, prev := range list[:n] {
				if a.ReservationID == prev.ReservationID || a.Request.Binding.RequestID == prev.Request.Binding.RequestID ||
					a.CommandID == prev.CommandID || a.WinningNonce == prev.WinningNonce {
					return false
				}
			}
		}
		return true
	}
	op := c.Operation
	switch b := body.(type) {
	case h.Intent:
		return op == h.OpSeal && intent(b)
	case h.Drained:
		return op == h.OpDrained && intent(b.Intent) && b.SealHash != (h.Digest{}) &&
			b.State == h.GateDrained && b.Outstanding == h.DrainOutstanding
	case h.Decision:
		// COMMITTED names its drain and the new coordinates. Only a placement
		// has a claim token, which DM enforces. CANCELLED installs nothing.
		return op == h.OpDecision && intent(b.Intent) && b.SealHash != (h.Digest{}) &&
			((b.Kind == h.Cancelled && b.ClaimToken == "" && b.Generation == 0 && b.CoverageEpoch == 0) ||
				(b.DrainedHash != (h.Digest{}) && b.Advances(0, 0)))
	case h.ReserveRequest:
		return op == h.OpReserve && bound(b.Binding) && b.CommandToken != "" && siteMatches(c.Producer.Workload, b)
	case h.Reservation:
		return op == h.OpReserved && b.Remaining > 0 && b.Attempt.Holder.Workload == c.Audience &&
			attempt(b.Attempt, b.Attempt.Holder)
	case h.Send:
		if op != h.OpBegin || b.WireHash == (h.Digest{}) || len(b.Attempts) == 0 ||
			len(b.Attempts) > h.MaxPullBatch {
			return false
		}
		return members(b.Attempts, c.Producer)
	case h.BeginReview:
		return op == h.OpStatus && c.Audience == h.WorkloadReconciler && validID(b.Query.Nonce) &&
			b.Answers(b.Query) && members(b.Attempts, b.Attempts[0].Holder)
	case h.Authorization:
		return op == h.OpAuthorize && validProducer(b.Holder) && b.Holder.Workload == c.Audience &&
			b.Remaining > 0 && b.SendHash != (h.Digest{})
	case h.Settlement:
		return op == h.OpSettle && attempt(b.Attempt, c.Producer) && b.Valid()
	case h.ListUnresolvedRequest:
		return op == h.OpInspect && bound(b.Binding) && b.Valid()
	case h.ListUnresolvedReply:
		if op != h.OpStatus || c.Audience != h.WorkloadReconciler || !bound(b.Request.Binding) || !b.Answers(b.Request) {
			return false
		}
		for _, ref := range b.References {
			if !bound(ref) {
				return false
			}
		}
		return true
	case h.AttemptQuery:
		return op == h.OpInspect && bound(b.Binding) && b.Valid() && validID(b.Nonce)
	case h.Reconciliation:
		return op == h.OpReconcile && attempt(b.Attempt, b.Attempt.Holder) && b.Valid(c.Producer)
	case h.Binding:
		return op == h.OpGetAttempt && bound(b)
	case h.Status:
		// A holder reads only its own attempt, and no nonce. The reconciler
		// reads another's, with the nonce of its query if it made one.
		addressed := b.Attempt.Holder.Workload == c.Audience && b.Nonce == ""
		if c.Audience == h.WorkloadReconciler {
			addressed = b.Nonce == "" || validID(b.Nonce) && b.Nonce != b.Attempt.Request.Binding.RequestID
		}
		return op == h.OpStatus && addressed && attempt(b.Attempt, b.Attempt.Holder) &&
			b.Valid()
	}
	return false
}

func (w Expected) matches(body any) bool {
	switch b := body.(type) {
	case h.Intent:
		return b.Binding == w.Binding
	case h.Drained:
		return b.Intent.Binding == w.Binding && b.Intent == w.Intent && b.SealHash == w.SealHash
	case h.Decision:
		return b.Intent.Binding == w.Binding && b.Intent == w.Intent && b.SealHash == w.SealHash &&
			(b.DrainedHash == w.DrainedHash || (b.Kind == h.Cancelled && b.DrainedHash == (h.Digest{})))
	case h.ReserveRequest:
		return b.Binding == w.Binding
	case h.Reservation:
		return b.Attempt.Request.Binding == w.Binding && validProducer(w.Holder) && b.Attempt.Holder == w.Holder
	case h.Send:
		return b.Attempts[0].Request.Binding == w.Binding && slices.Equal(b.Attempts, w.Attempts)
	case h.Authorization:
		// The signed Send digest commits to every binding and the wire bytes.
		if w.Send == nil || !validProducer(w.Holder) || b.Holder != w.Holder ||
			w.Send.Certificate.Producer != w.Holder || w.Send.Signature == "" ||
			!matchesOperation(w.Send.Certificate, w.Send.Body) || w.Send.Body.Attempts[0].Request.Binding != w.Binding {
			return false
		}
		hash, err := Digest(*w.Send)
		return err == nil && b.SendHash == hash
	case h.Settlement:
		return b.Attempt.Request.Binding == w.Binding && len(w.Attempts) == 1 &&
			b.Attempt == w.Attempts[0] && b.SendHash == w.SendHash
	case h.Binding:
		return b == w.Binding
	case h.ListUnresolvedRequest:
		return b.Binding == w.Binding
	case h.ListUnresolvedReply:
		return w.List != nil && w.List.Binding == w.Binding && b.Answers(*w.List)
	case h.AttemptQuery:
		return b.Binding == w.Binding
	case h.BeginReview:
		return w.Query != nil && w.Query.Binding == w.Binding && b.Answers(*w.Query)
	case h.Reconciliation:
		return b.Attempt.Request.Binding == w.Binding && len(w.Attempts) == 1 && b.Attempt == w.Attempts[0]
	case h.Status:
		if w.Query != nil {
			// The holder is what this read is for, so nothing local names it.
			return w.Query.Binding == w.Binding && b.Answers(*w.Query)
		}
		return b.Nonce == "" && b.Attempt.Request.Binding == w.Binding && validProducer(w.Holder) && b.Attempt.Holder == w.Holder
	}
	return false
}
