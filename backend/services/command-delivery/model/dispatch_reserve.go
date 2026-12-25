// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DispatchPrimary reads DM's primary in one snapshot, including pending
// intents. There is deliberately no adapter from cached ControlEvidence.
// Clear is affirmative evidence that there is no pending prohibition.
type DispatchPrimary interface {
	ReadDispatch(context.Context, h.ReserveRequest, Command) (DispatchObservation, error)
}
type DispatchObservation struct {
	Binding  h.Binding
	Clear    bool
	Floor    control.ClaimFloor
	Decision control.Decision
}

type reservationClaim struct {
	store       *DispatchStore
	in          h.Envelope[h.ReserveRequest]
	hash        h.Digest
	before      Command
	observation DispatchObservation
	start       time.Time
	out         h.Envelope[h.Reservation]
}

func (api *Api) validSite(r h.ReserveRequest) bool {
	if !api.qualifyAdapterSites {
		return r.Site == h.SiteMQTT && r.Transport == h.MQTT
	}
	switch r.Site {
	case h.SiteMQTT:
		return r.Transport == h.MQTT
	case h.SiteLwM2MLive, h.SiteLwM2MWake:
		return r.Transport == h.LwM2M
	case h.SiteSparkplugLive, h.SiteSparkplugWake:
		return r.Transport == h.Sparkplug
	case h.SiteLPWAN:
		return r.Transport == h.LPWAN
	case h.SiteHTTPPull:
		return r.Transport == h.HTTPPull
	}
	return false
}

func payloadHash(c Command) h.Digest {
	if c.Payload == nil {
		return sha256.Sum256(nil)
	}
	return sha256.Sum256(*c.Payload)
}

func commandEffect(c Command) control.Effect {
	e := dispatchControlEffect(c)
	return control.Effect{Stamp: control.Stamp{Class: e.Class, Writer: e.Writer}, Kind: e.Kind}
}

func sameCommand(a, b Command) bool {
	return a.ID == b.ID && a.Token == b.Token && a.CreatedAt.Equal(b.CreatedAt) && a.DeviceToken == b.DeviceToken &&
		a.DeviceIncarnation == b.DeviceIncarnation && a.Name == b.Name && commandEffect(a) == commandEffect(b) &&
		a.BatchId == b.BatchId && a.BatchToken == b.BatchToken
}

// errEvidenceOvertaken: a later look at the same floor version, or at this command, was stored first.
var errEvidenceOvertaken = fmt.Errorf("%w: later claim evidence was stored first", errControlDeferred)

// ReserveDispatch repeats a request once if its evidence was only overtaken. That refusal rolled
// everything back, and the repeat reads and checks all of it again.
func (s *DispatchStore) ReserveDispatch(ctx context.Context, in h.Envelope[h.ReserveRequest]) (h.Envelope[h.Reservation], error) {
	out, err := s.reserveDispatch(ctx, in)
	if errors.Is(err, errEvidenceOvertaken) {
		return s.reserveDispatch(ctx, in)
	}
	return out, err
}

func (s *DispatchStore) reserveDispatch(ctx context.Context, in h.Envelope[h.ReserveRequest]) (h.Envelope[h.Reservation], error) {
	var empty h.Envelope[h.Reservation]
	req := in.Body
	b := req.Binding
	if s == nil || s.API == nil || s.Primary == nil || !s.API.validSite(req) || req.CommandToken == "" {
		return empty, errControlDeferred
	}
	var hash h.Digest
	var prior h.Envelope[h.Reservation]
	replay := false
	// Authenticate before any remote read. The reservation locks the gate
	// again, and its deadline never passes the window verified here.
	err := s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if err := s.deliveryOpen(tx, g); err != nil {
			return errors.Join(errControlDeferred, err)
		}
		if g.State != h.ReserveRequires || g.Sequence != b.GateSequence {
			return errControlDeferred
		}
		var err error
		if hash, err = s.verify(tx, h.OpReserve, string(h.OpReserve), in,
			DispatchExpected{Workload: siteWorkload(req.Site), Binding: g.binding(b.RequestID)}); err != nil {
			return err
		}
		// A lost reply must not rotate the nonce or renew a start budget.
		old, err := storedAttempt(tx, b)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil || old.State != h.Reserved {
			return errors.Join(errControlDeferred, err)
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil || !old.StartBefore.After(now) {
			return errors.Join(errControlDeferred, err)
		}
		// The same attempt with what is left of its budget. The stored
		// reply still states the budget at reservation.
		prior.Body = h.Reservation{Attempt: old.Attempt, Remaining: old.StartBefore.Sub(now)}
		replay = true
		_, err = s.Authority.Sign(ctx, b, h.OpReserved, old.Attempt.Holder, &prior)
		return err
	})
	if err != nil {
		return empty, err
	}
	if replay {
		return prior, nil
	}
	db := s.API.RDB.DB(ctx)
	p := &reservationClaim{store: s, in: in, hash: hash}
	if err := db.Where("token = ?", req.CommandToken).Take(&p.before).Error; err != nil {
		return empty, err
	}
	c := p.before
	if c.DispatchNonce.String != req.PreviousNonce || c.DispatchNonce.Valid != (req.PreviousNonce != "") {
		return empty, errControlDeferred
	}
	p.start = time.Now()
	read, cancel := context.WithTimeout(ctx, s.API.evidenceCallTimeout())
	defer cancel()
	p.observation, err = s.Primary.ReadDispatch(read, req, c)
	if err != nil || !p.observation.Clear || p.observation.Binding != b {
		return empty, errors.Join(errControlDeferred, err)
	}
	ctx = context.WithValue(ctx, dispatchClaimKey{}, p)
	now := time.Now()
	ctx, capture := s.API.beginDispatchCapture(ctx, now)
	capture.row = []any{"id = ?", c.ID}
	q := s.API.dispatchCandidate(s.API.RDB.DB(ctx), c, now)
	nonce := newDispatchNonce()
	updates := map[string]any{"status": CommandSent.String(), "dispatch_nonce": sql.NullString{String: nonce, Valid: true}}
	switch req.Site {
	case h.SiteHTTPPull:
		capture.reservedPull = true
		filter, args := pullableWhere(now)
		q = q.Where(filter, args...).Where("COALESCE(delivery_attempts, 0) < COALESCE(max_attempts, ?)", DefaultPullMaxAttempts)
		updates["delivery_attempts"] = gorm.Expr("COALESCE(delivery_attempts, 0) + 1")
	case h.SiteMQTT, h.SiteSparkplugWake, h.SiteLwM2MWake:
		q = q.Where("status IN ?", claimableStatusStrings())
	default:
		q = q.Where("status = ?", CommandSent.String())
	}
	won, err := s.API.applyDispatch(q, updates, &capture)
	if err != nil || !won {
		return empty, errors.Join(errControlDeferred, err)
	}
	s.API.journalDispatch(ctx, &c, c.Status, c.DispatchNonce, nonce, string(req.Site), capture)
	return p.out, nil
}

func (api *Api) dispatchCandidate(tx *gorm.DB, c Command, now time.Time) *gorm.DB {
	ctx := tx.Statement.Context
	live, args := liveWhere(now)
	window, params := dispatchableNowWhere(now)
	q := tx.Model(&c).Where("id = ? AND token = ? AND status = ? AND dispatch_nonce IS NOT DISTINCT FROM ?", c.ID, c.Token, c.Status, c.DispatchNonce).
		Where(live, args...).Where(window, params...).Where("(tenant_id, device_token) NOT IN (?)", api.disabledDevices(ctx)).
		Where("NOT EXISTS (?)", api.deletedCovers(ctx))
	return api.withAgentDispatchFence(ctx, q)
}

func (p *reservationClaim) lock(tx *gorm.DB) error {
	req := p.in.Body
	b := req.Binding
	g, err := p.store.lockGate(tx, b)
	if err != nil || g.Sequence != b.GateSequence || g.State != h.ReserveRequires {
		return errors.Join(errControlDeferred, err)
	}
	if req.Site == h.SiteMQTT {
		if err := checkUndecided(tx, p.in.Certificate.Producer.BootID); err != nil {
			return err
		}
	}
	if control.Enforced {
		if err := p.store.deliveryOpen(tx, g); err != nil {
			return err
		}
	}
	f := p.observation.Floor
	key := dispatchTenantEpoch{tenant: g.TenantId, epoch: g.CDErasureEpoch, placement: p.store.API.RDB.EvidencePlacementOf(tx.Statement.Context)}
	route, err := p.store.API.floorRoute(tx.Statement.Context, tx, key)
	if err != nil || !acceptsFloor(route, f) || route.Pin != uint64(g.PlacementEpoch) ||
		!f.Valid() || f.Tenant != g.TenantId || f.Group != int(g.PlacementGroup) ||
		f.Incarnation != g.DMErasureEpoch || f.Generation < g.Generation || f.CoverageEpoch < g.CoverageEpoch {
		return errControlDeferred
	}
	var rows []dispatchReservation
	if err := unresolved(tx, g.TenantId).Select("command_id", "device").Limit(h.MaxPerTenant).Find(&rows).Error; err != nil {
		return err
	}
	device := 0
	for _, row := range rows {
		if row.CommandID == p.before.ID {
			return errControlDeferred
		}
		if row.Device == p.before.DeviceToken {
			device++
		}
	}
	if len(rows) >= h.MaxPerTenant || device >= h.MaxPerDevice {
		return errControlDeferred
	}
	if p.before.Status == CommandSent.String() && req.Site != h.SiteHTTPPull {
		var broker dispatchReservation
		err := tx.Where("tenant_id = ? AND incarnation = ? AND command_id = ? AND winning_nonce = ? AND state = ?", g.TenantId, g.Incarnation, p.before.ID, req.PreviousNonce, h.HandedOff).Take(&broker).Error
		if err != nil {
			return errors.Join(errControlDeferred, err)
		}
		status, err := attemptStatus(tx, broker)
		if err != nil || broker.Attempt.Request.Site != h.SiteMQTT || !status.MayFollow() {
			return errors.Join(errControlDeferred, err)
		}
	}
	return nil
}

// Install the exact primary snapshot before reusing the 2C durable admission
// checks. A worker racing a newer observation wins and this claim defers.
func (p *reservationClaim) observe(tx *gorm.DB, c Command) error {
	b := p.in.Body.Binding
	if !sameCommand(p.before, c) || payloadHash(p.before) != payloadHash(c) || p.before.Status != c.Status || p.before.DispatchNonce != c.DispatchNonce {
		return errControlDeferred
	}
	if err := lockDispatchCoverage(tx, b.Activation.Tenant, c.DeviceToken); err != nil {
		return err
	}
	floor := observedFloor(p.observation.Floor, b.CDErasureEpoch, true)
	floor.PlacementEpoch = uint64(b.PlacementEpoch)
	d := p.observation.Decision
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil || !readinessFloorCurrent(floor, now) || d.ObservedAt == nil || !currentControlDecision(d, *d.ObservedAt, floor, now) ||
		c.DeviceIncarnation.Valid && uint64(c.DeviceIncarnation.Int64) != d.DeviceCoverage.Device {
		return errors.Join(errControlDeferred, err)
	}
	stored, err := persistControlFloor(tx, floor, true)
	if err == nil && stored.sameVersion(floor) && stored.ObservedAt.UnixMicro() > floor.ObservedAt.UnixMicro() {
		return errEvidenceOvertaken
	}
	if err != nil || !stored.sameVersion(floor) || stored.ObservedAt.UnixMicro() != floor.ObservedAt.UnixMicro() {
		return errors.Join(errControlDeferred, err)
	}
	e := dispatchControlEffect(c)
	v := commandControlVerdict{TenantId: floor.TenantId, PlacementEpoch: floor.PlacementEpoch, Incarnation: floor.Incarnation,
		CommandId: c.ID, Token: c.Token, CreatedAt: c.CreatedAt, Status: c.Status, DispatchNonce: c.DispatchNonce, Device: c.DeviceToken,
		Point: c.Name, Class: e.Class, Kind: e.Kind, Writer: e.Writer, Generation: floor.Generation, CoverageEpoch: floor.CoverageEpoch, SourceEpoch: floor.SourceEpoch,
		ReadAt: *d.ObservedAt, RefreshAfter: d.ObservedAt.Add(dispatchVerdictFreshness), Decision: d, ActivationEpoch: &b.Activation.Epoch, PolicyRevision: &b.Activation.Revision}
	if d.ValidUntil.Before(v.RefreshAfter) {
		v.RefreshAfter = *d.ValidUntil
	}
	res := tx.Clauses(clause.OnConflict{UpdateAll: true, Where: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "command_control_verdicts.read_at <= excluded.read_at"}}}}).Create(&v)
	if res.Error == nil && res.RowsAffected == 0 {
		return errEvidenceOvertaken
	}
	if res.Error != nil || res.RowsAffected != 1 {
		return errors.Join(errControlDeferred, res.Error)
	}
	return nil
}

func (p *reservationClaim) persist(tx *gorm.DB, c Command, nonce string, row *controljournal.Row) error {
	b := p.in.Body.Binding
	d := row.Decision
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	deadline := now.Add(dispatchVerdictFreshness)
	for _, t := range []time.Time{*d.ValidUntil, d.ObservedAt.Add(dispatchVerdictFreshness), row.FloorObservedAt.Add(dispatchFloorFreshness), row.FloorSyncedAt.Add(dispatchFloorFreshness), p.in.ValidUntil} {
		if t.Before(deadline) {
			deadline = t
		}
	}
	for _, t := range []sql.NullTime{c.ExpiresAt, c.DispatchUntil} {
		if t.Valid && t.Time.Before(deadline) {
			deadline = t.Time
		}
	}
	deadline = deadline.Add(-controljournal.ReadinessClockSkew - time.Since(p.start)).UTC().Truncate(time.Microsecond)
	if !deadline.After(now) {
		return errControlDeferred
	}
	var n int64
	if err := tx.Model(&dispatchReservation{}).Where("tenant_id = ? AND incarnation = ? AND command_id = ?", b.Activation.Tenant, b.Incarnation, c.ID).Count(&n).Error; err != nil {
		return err
	}
	a := h.Attempt{Request: p.in.Body, ReservationID: uuid.NewString(), Number: n + 1, Holder: p.in.Certificate.Producer, CommandID: c.ID,
		CreatedAt: c.CreatedAt.UTC().Truncate(time.Microsecond), DeviceID: d.DeviceCoverage.Device, DeviceToken: c.DeviceToken, Point: c.Name,
		Effect: commandEffect(c), PayloadHash: payloadHash(c), PreviousStatus: c.Status, WinningNonce: nonce, StartBefore: deadline,
		Admission: h.Admission{Generation: *d.Generation, FloorCoverageEpoch: *d.FloorCoverageEpoch, DeviceCoverage: *d.DeviceCoverage,
			CoverageEpoch: d.CoverageEpoch, Result: d.Result, ClaimToken: d.ClaimToken, ObservedAt: d.ObservedAt.UTC().Truncate(time.Microsecond), ValidUntil: d.ValidUntil.UTC().Truncate(time.Microsecond)}}
	if err := saveReceipt(tx, b, string(h.OpReserve), a.Holder, p.in, p.hash); err != nil {
		return err
	}
	r := dispatchReservation{TenantId: b.Activation.Tenant, Incarnation: b.Incarnation, RequestID: b.RequestID, ReservationID: a.ReservationID, WinningNonce: nonce,
		Sequence: b.GateSequence, CommandID: c.ID, Device: c.DeviceToken, Attempt: a, Original: c, State: h.Reserved, StartBefore: a.StartBefore}
	// JSON encoding may reformat a jsonb payload. The immutable digest
	// binds the actual PostgreSQL representation, not a JSON round trip.
	r.Original.Payload = nil
	r.Original.Metadata = nil
	if err := tx.Create(&r).Error; err != nil {
		return err
	}
	p.out.Body = h.Reservation{Attempt: a, Remaining: deadline.Sub(now)}
	digest, err := p.store.Authority.Sign(tx.Statement.Context, b, h.OpReserved, a.Holder, &p.out)
	if err != nil {
		return err
	}
	return saveReceipt(tx, b, string(h.OpReserved), p.out.Certificate.Producer, p.out, digest)
}
