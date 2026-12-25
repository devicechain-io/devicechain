// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// OwnerChallengeRequest is signed under PurposeIdentify (optionally with a
// publisher look) or PurposeRenew (the original ReleasedContinuity envelope).
type OwnerChallengeRequest struct {
	Boot       OwnerBoot
	Nonce      [32]byte
	Deadline   time.Time
	Continuity []byte
	BrokerLook *PublisherBrokerLook `json:",omitempty"`
	Review     *PublisherReview     `json:",omitempty"`
	Claims     *ClaimsLook          `json:",omitempty"`
}

// PublisherBrokerLook asks DM for topology only, even if the publisher is
// connected. With Absent, DM also refuses unless no server holds its connection.
type PublisherBrokerLook struct {
	Look   ShadowLook
	Pods   map[string]string
	Absent bool `json:",omitempty"`
}

// PublisherReview drives CD's review of one stopped publisher. Begin opens a
// look at a boot and Finish returns what the census saw. With neither, CD lists
// the registered boots that sort after After. Only CD judges the evidence.
// Inspect reads one boot and what it holds. Decide carries a signed
// PublisherDecision, which the transport opens into Decided.
type PublisherReview struct {
	After   string                   `json:",omitempty"`
	Begin   string                   `json:",omitempty"`
	Finish  *ShadowCensusObservation `json:",omitempty"`
	Inspect string                   `json:",omitempty"`
	Decide  []byte                   `json:",omitempty"`

	// Set by the transport, never read from a request.
	Decided  *PublisherDecision `json:"-"`
	Instance string             `json:"-"`
}

func (q PublisherReview) valid() bool {
	if q.Inspect != "" || q.Decide != nil {
		return q.After == "" && q.Begin == "" && q.Finish == nil && (q.Inspect == "") != (q.Decide == nil)
	}
	if q.Finish != nil {
		return q.After == "" && q.Begin == "" && q.Finish.BootID != "" && q.Finish.LookID != ""
	}
	return q.After == "" || q.Begin == ""
}

// PublisherReviewed answers a list with Boots and a begin with Look. A begin
// without a Look, and an answered finish, mean that CD cleared the boot.
// Blocked is empty for a boot that is no longer registered.
type PublisherReviewed struct {
	Boots   []ShadowBoot      `json:",omitempty"`
	Look    *ShadowLook       `json:",omitempty"`
	Blocked *BlockedPublisher `json:",omitempty"`
	Decided *DecidedPublisher `json:",omitempty"`
}

func (r PublisherReviewed) answers(q PublisherReview) bool {
	if (r.Decided != nil) != (q.Decide != nil) || r.Blocked != nil && r.Blocked.BootID != q.Inspect {
		return false
	}
	if q.Inspect != "" || q.Decide != nil {
		return len(r.Boots) == 0 && r.Look == nil && (r.Decided == nil || r.Decided.State != "")
	}
	if q.Begin != "" || q.Finish != nil {
		return len(r.Boots) == 0 && (r.Look == nil || q.Begin != "" && r.Look.BootID == q.Begin && r.Look.LookID != "")
	}
	return r.Look == nil && (len(r.Boots) == 0 || orderedBoots(r.Boots) && r.Boots[0].BootID > q.After)
}

type publisherReviewer interface {
	ReviewPublisher(context.Context, PublisherReview) (PublisherReviewed, error)
}

func NewOwnerChallenge(boot OwnerBoot, deadline time.Time, statement []byte) ([]byte, error) {
	return newOwnerChallenge(OwnerChallengeRequest{Boot: boot, Deadline: deadline, Continuity: statement})
}

func NewPublisherBrokerChallenge(boot OwnerBoot, deadline time.Time, look PublisherBrokerLook) ([]byte, error) {
	return newOwnerChallenge(OwnerChallengeRequest{Boot: boot, Deadline: deadline, BrokerLook: &look})
}

func NewPublisherReviewChallenge(boot OwnerBoot, deadline time.Time, review PublisherReview) ([]byte, error) {
	return newOwnerChallenge(OwnerChallengeRequest{Boot: boot, Deadline: deadline, Review: &review})
}

func newOwnerChallenge(q OwnerChallengeRequest) ([]byte, error) {
	rand.Read(q.Nonce[:])
	return ownerBytes(q)
}

type ownerAcknowledgement struct {
	Request     [32]byte
	Endorsement []byte
	Protocol    int32
	Brokers     *ShadowBrokerObservation `json:",omitempty"`
	Review      *PublisherReviewed       `json:",omitempty"`
	Claims      *ClaimsSeen              `json:",omitempty"`
}

func challengePurposes(renew bool) (ActivationPurpose, ActivationPurpose) {
	if renew {
		return PurposeRenew, PurposeRenewed
	}
	return PurposeIdentify, PurposeIdentified
}

func openOwnerChallenge(raw []byte, boot OwnerBoot, renew bool, live KeyLookup, now time.Time) (OwnerChallengeRequest, error) {
	purpose, _ := challengePurposes(renew)
	data, err := VerifyActivationEvidence(purpose, raw, live)
	var q OwnerChallengeRequest
	if err != nil || decodeOwner(data, &q) != nil || !boot.valid() || q.Nonce == [32]byte{} || q.Deadline.Location() != time.UTC ||
		!now.Before(q.Deadline) || q.Deadline.After(now.Add(ContinuityLifetime)) || (q.Continuity != nil) != renew {
		return q, ErrOwnerProof
	}
	// Only discovery can precede knowledge of the process key. Match
	// every independent workload coordinate even on that first call.
	expected := boot
	if !renew && q.Boot.KeyID == "" {
		expected.KeyID = ""
	}
	if q.Boot != expected {
		return q, ErrOwnerProof
	}
	if l := q.BrokerLook; l != nil && (renew || boot.Area != DeviceManagement || len(l.Pods) == 0 ||
		l.Look.BootID == "" || l.Look.PodName == "" || l.Look.PodUID == "" || l.Look.LookID == "") {
		return q, ErrOwnerProof
	}
	if q.Review != nil && (renew || boot.Area != CommandDelivery || q.BrokerLook != nil || !q.Review.valid()) {
		return q, ErrOwnerProof
	}
	if q.Claims != nil && (renew || boot.Area != DeviceManagement || q.BrokerLook != nil || q.Claims.Tenant == "") {
		return q, ErrOwnerProof
	}
	return q, nil
}

// VerifyOwnerChallenge requires the independent boot and the outstanding
// request. A protocol version alone never qualifies a writer.
func VerifyOwnerChallenge(boot OwnerBoot, renew bool, request, answer []byte, live KeyLookup, now time.Time) ([]byte, error) {
	a, err := verifyOwnerChallenge(boot, renew, request, answer, live, now)
	return a.Endorsement, err
}

func VerifyPublisherBrokerLook(boot OwnerBoot, request, answer []byte, live KeyLookup, now time.Time) (ShadowBrokerObservation, error) {
	a, err := verifyOwnerChallenge(boot, false, request, answer, live, now)
	if err != nil || a.Brokers == nil {
		return ShadowBrokerObservation{}, ErrOwnerProof
	}
	return *a.Brokers, nil
}

func VerifyPublisherReview(boot OwnerBoot, request, answer []byte, live KeyLookup, now time.Time) (PublisherReviewed, error) {
	a, err := verifyOwnerChallenge(boot, false, request, answer, live, now)
	if err != nil || a.Review == nil {
		return PublisherReviewed{}, ErrOwnerProof
	}
	return *a.Review, nil
}

func verifyOwnerChallenge(boot OwnerBoot, renew bool, request, answer []byte, live KeyLookup, now time.Time) (ownerAcknowledgement, error) {
	var none ownerAcknowledgement
	q, err := openOwnerChallenge(request, boot, renew, live, now)
	if err != nil {
		return none, err
	}
	if renew {
		s, err := verifyContinuity(PurposeReleasedContinuity, q.Continuity, live, now)
		if err != nil || s.Floors == nil || s.Target != control.ModeEnforce || s.Instance != boot.Instance || s.PlacementGroup != 0 {
			return none, ErrOwnerProof
		}
	}
	var a ownerAcknowledgement
	if len(answer) <= activationEvidenceHeader || decodeOwner(answer[activationEvidenceHeader:], &a) != nil ||
		a.Protocol != WriterProtocol || a.Request != sha256.Sum256(request) || (a.Brokers != nil) != (q.BrokerLook != nil) ||
		(a.Review != nil) != (q.Review != nil) || a.Review != nil && !a.Review.answers(*q.Review) ||
		(a.Claims != nil) != (q.Claims != nil) || a.Claims != nil && !a.Claims.answers(*q.Claims) {
		return none, ErrOwnerProof
	}
	c, err := VerifyOwnerEndorsement(boot, a.Endorsement, live, now)
	if err != nil {
		return none, err
	}
	_, purpose := challengePurposes(renew)
	if _, err := VerifyActivationEvidence(purpose, answer, func(string) (ed25519.PublicKey, error) { return c.PublicKey, nil }); err != nil {
		return none, err
	}
	return a, nil
}

func (t *OwnerTransport) challenge(ctx context.Context, raw []byte, renew bool) ([]byte, error) {
	now := time.Now()
	b, key, endorsement, err := t.process.endorsed(now)
	if err != nil {
		return nil, err
	}
	q, err := openOwnerChallenge(raw, b, renew, func(string) (ed25519.PublicKey, error) { return key, nil }, now)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	if renew {
		bound := t.process.WithPlacement(ctx, b, t.Mirror, q.Continuity)
		check := bound.Value(placementKey{}).(placementCheck)
		check.released = true
		s, err := check.resolve(rdb.EvidencePlacement{Known: true}, now)
		if err != nil || s.Target != control.ModeEnforce || s.Floors == nil {
			return nil, ErrOwnerProof
		}
		if bound, err = t.process.OwnerContext(ctx, b, t.Mirror, q.Continuity, s.TenantId); err != nil {
			return nil, err
		}
		if t.api == nil {
			return nil, ErrStoreUnavailable
		}
		if err = t.api.CheckRelease(context.WithValue(bound, placementKey{}, check)); err != nil {
			return nil, err
		}
		if err = t.install(ctx, check, q.Deadline); err != nil {
			return nil, err
		}
	}
	a := ownerAcknowledgement{Request: sha256.Sum256(raw), Endorsement: endorsement, Protocol: WriterProtocol}
	if q.BrokerLook != nil {
		if t.PublisherBrokers == nil {
			return nil, ErrStoreUnavailable
		}
		o, err := t.PublisherBrokers(ctx, *q.BrokerLook)
		if err != nil {
			return nil, err
		}
		a.Brokers = &o
	}
	if q.Review != nil {
		cd, ok := t.api.(publisherReviewer)
		if !ok {
			return nil, ErrStoreUnavailable
		}
		q.Review.Instance = b.Instance
		if q.Review.Decide != nil {
			if q.Review.Decided, err = openPublisherDecision(q.Review.Decide, b, func(string) (ed25519.PublicKey, error) { return key, nil }); err != nil {
				return nil, err
			}
		}
		r, err := cd.ReviewPublisher(ctx, *q.Review)
		if err != nil {
			return nil, err
		}
		a.Review = &r
	}
	if q.Claims != nil {
		dm, ok := t.api.(claimsReader)
		if !ok {
			return nil, ErrStoreUnavailable
		}
		seen, err := dm.LookAtClaims(ctx, *q.Claims)
		if err != nil {
			return nil, err
		}
		a.Claims = &seen
	}
	_, purpose := challengePurposes(renew)
	data, err := ownerBytes(a)
	if err != nil || ctx.Err() != nil || !time.Now().Before(q.Deadline) {
		return nil, ErrOwnerProof
	}
	return SignActivationEvidence(purpose, t.process.key, data)
}

type renewal struct {
	check     placementCheck
	statement Continuity
	expiry    *time.Timer
}

// Keep one current release per tenant on this boot. A newer generation
// cannot change the pin, interval, vpartition or floors of that release.
func (t *OwnerTransport) install(ctx context.Context, check placementCheck, deadline time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Waiting can outlive the challenge, placement or endorsement. Check
	// before accepting even an idempotent retry, not just before replying.
	s, err := check.resolve(rdb.EvidencePlacement{Known: true}, time.Now())
	now := time.Now()
	if err != nil || ctx.Err() != nil || !now.Before(deadline) || !now.Before(s.Deadline) {
		return ErrOwnerProof
	}
	old := t.releases[s.TenantId]
	prev := old.statement
	if prev.Incarnation > s.Incarnation || prev.Incarnation == s.Incarnation && prev.Epoch > s.Epoch {
		return ErrOwnerProof
	}
	if prev.Incarnation == s.Incarnation && prev.Epoch == s.Epoch {
		if bytes.Equal(check.evidence, old.check.evidence) && check.boot == old.check.boot {
			return nil
		}
		if !s.IssuedAt.After(prev.IssuedAt) || s.Generation < prev.Generation || s.VPartition != prev.VPartition ||
			s.FirstEpoch != prev.FirstEpoch || s.FromGeneration != prev.FromGeneration || *s.Floors != *prev.Floors || !reflect.DeepEqual(s.ActivationProof, prev.ActivationProof) {
			return ErrOwnerProof
		}
	}
	if old.expiry != nil {
		old.expiry.Stop()
	}
	// A callback already waiting on mu must not evict its replacement.
	tenant := s.TenantId
	var expiry *time.Timer
	expiry = time.AfterFunc(time.Until(s.Deadline), func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.releases[tenant].expiry == expiry {
			delete(t.releases, tenant)
		}
	})
	t.releases[tenant] = renewal{check, s, expiry}
	return nil
}

// Released returns a local snapshot. Its key, mirror, database clock and
// durable binding must still be checked at the use site, after waiting.
func (t *OwnerTransport) Released(ctx context.Context) (context.Context, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || t == nil {
		return nil, ErrOwnerProof
	}
	t.mu.RLock()
	r, ok := t.releases[tenant]
	t.mu.RUnlock()
	if !ok {
		return nil, ErrOwnerProof
	}
	if _, err := r.check.resolve(rdb.EvidencePlacement{Known: true}, time.Now()); err != nil {
		return nil, err
	}
	return context.WithValue(ctx, placementKey{}, r.check), nil
}

// CurrentRelease checks the latest local renewal after the dispatch
// transaction. Its deadline also bounds the start of a delayed wire call.
func (t *OwnerTransport) CurrentRelease(ctx context.Context, area string, physical rdb.EvidencePlacement, now time.Time) (Continuity, error) {
	bound, err := t.Released(ctx)
	if err != nil {
		return Continuity{}, err
	}
	check := bound.Value(placementKey{}).(placementCheck)
	s, err := check.resolve(physical, now)
	if err != nil || check.boot.Area != area || s.Floors == nil || s.Target != control.ModeEnforce {
		return Continuity{}, ErrOwnerProof
	}
	return s, nil
}

// RequirePlacement and RequireFloorRoute never substitute physical coordinates
// for missing evidence. Discovery and generic observations cannot authorize sends.
func RequirePlacement(ctx context.Context, area string, b ActivationBinding, physical rdb.EvidencePlacement, now time.Time) (uint64, error) {
	c, ok := ctx.Value(placementKey{}).(placementCheck)
	if !ok || c.discovery || c.boot.Area != area {
		return 0, ErrOwnerProof
	}
	return CheckPlacement(ctx, area, b, physical, now, false)
}
func RequireFloorRoute(ctx context.Context, area, tenant string, epoch int64, physical rdb.EvidencePlacement, now time.Time) (EvidenceRoute, error) {
	c, ok := ctx.Value(placementKey{}).(placementCheck)
	if !ok || c.discovery || c.boot.Area != area {
		return EvidenceRoute{}, ErrOwnerProof
	}
	return FloorRoute(ctx, area, tenant, epoch, physical, now)
}

// ObservationRoute preserves ordinary SHADOW observations. A policy read
// failure cannot silently downgrade an enforcing tenant to physical routing.
func (t *OwnerTransport) ObservationRoute(ctx context.Context, tx *gorm.DB, area, tenant string, epoch int64, physical rdb.EvidencePlacement, now time.Time) (EvidenceRoute, error) {
	if control.Enforced {
		var p Policy
		if err := tx.Session(&gorm.Session{NewDB: true}).Select("tenant_id", "effective").Where("tenant_id = ?", tenant).Limit(1).Find(&p).Error; err != nil {
			return EvidenceRoute{}, err
		}
		if p.TenantId != "" && p.Effective != control.ModeShadow {
			bound, err := t.Released(ctx)
			if err != nil || p.Effective != control.ModeEnforce {
				return EvidenceRoute{}, ErrOwnerProof
			}
			return RequireFloorRoute(bound, area, tenant, epoch, physical, now)
		}
	}
	return FloorRoute(ctx, area, tenant, epoch, physical, now)
}
