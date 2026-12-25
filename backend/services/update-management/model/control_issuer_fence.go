// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/schema"
	"gorm.io/gorm"
)

type issuerFence struct {
	TenantId                            string `gorm:"primaryKey"`
	State                               cj.OwnerState
	Generation                          int64 `gorm:"primaryKey;autoIncrement:false"`
	Registry, ProofRound                int64
	BindingHash, CensusHash             []byte
	FencedAt                            time.Time
	QuiescedAt, CommittedAt, ReleasedAt *time.Time
}

func (issuerFence) TableName() string { return "control_issuer_fences" }
func (issuerFence) AuditExempt() bool { return true }

type issuerReceipt struct {
	TenantId                      string
	PodUID                        string `gorm:"column:pod_uid"`
	BootID                        string
	Incarnation                   uint
	Epoch, ProofRound, Generation int64
	CensusHash, Evidence          []byte
	ObservedAt, ValidUntil        time.Time
}

func (issuerReceipt) TableName() string { return "control_issuer_receipts" }
func (issuerReceipt) AuditExempt() bool { return true }

// Only the owner protocol can authenticate a census, idle reports and
// decisions. These private storage operations do not authorize a caller.
// The stable binding excludes the expiring round and census.
type issuerRound struct {
	f        issuerFence
	now      time.Time
	registry int64
	boots    map[string]string
}

func (s issuerStore) change(ctx context.Context, p cj.ActivationProof, closing bool, fn func(*gorm.DB, *issuerRound) error) error {
	if !s.enabled || p.Target != control.ModeEnforce || p.ErasureEpoch == nil || p.Incarnation == 0 || uint64(p.Incarnation) > math.MaxInt64 ||
		p.Epoch <= 0 || p.Revision <= 0 || strings.TrimSpace(p.RequestID) == "" || p.ProofRound <= 0 || len(p.CensusHash) != sha256.Size {
		return errUpdateDeferred
	}
	body, err := p.Canonical()
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	k := issuerScope{p.TenantId, *p.ErasureEpoch, p.PlacementGroup, p.PlacementEpoch}
	return s.transaction(ctx, func(tx *gorm.DB) error {
		now, err := s.locked(tx, k, true)
		if err != nil {
			return err
		}
		if err = schema.CheckIssuerCatalog(tx); err != nil {
			return err
		}
		r := issuerRound{now: now, boots: make(map[string]string)}
		var active []issuerRegistration
		if err = tx.Where("NOT retired").Find(&active).Error; err != nil {
			return err
		}
		for _, a := range active {
			if r.boots[a.Issuer.PodUID] != "" {
				return errUpdateDeferred
			}
			r.boots[a.Issuer.PodUID] = a.Issuer.BootID
			r.registry = max(r.registry, a.Generation)
		}
		if len(active) == 0 {
			return errUpdateDeferred
		}
		res := tx.Where("tenant_id = ?", p.TenantId).Order("generation DESC").Limit(1).Find(&r.f)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 0 {
			if !r.f.State.ValidFor(cj.UpdateManagement) || !bytes.Equal(r.f.BindingHash, digest[:]) ||
				p.ProofRound < r.f.ProofRound || (p.ProofRound == r.f.ProofRound && !bytes.Equal(p.CensusHash, r.f.CensusHash)) ||
				(!closing && (p.ProofRound != r.f.ProofRound || r.registry != r.f.Registry)) {
				return errUpdateDeferred
			}
		} else {
			if !closing {
				return errUpdateDeferred
			}
			r.f.TenantId = p.TenantId
			r.f.BindingHash = digest[:]
		}
		previous := r.f.Generation
		if err = fn(tx, &r); err != nil {
			return err
		}
		// A replacement creates a new generation. No prior row moves backwards.
		if previous != r.f.Generation {
			return tx.Create(&r.f).Error
		}
		updated := tx.Model(&r.f).Select("*").Updates(&r.f)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return errUpdateDeferred
		}
		return nil
	})
}

// close is the only operation that can pin a new round. A change of
// process (even under the same pod UID) invalidates the old generation
// immediately via the registry comparison. Never rewind a committed proof.
func (s issuerStore) close(ctx context.Context, p cj.ActivationProof, qualified []issuerBoot) (int64, error) {
	var generation int64
	err := s.change(ctx, p, true, func(tx *gorm.DB, r *issuerRound) error {
		if len(qualified) != len(r.boots) {
			return errUpdateDeferred
		}
		for _, b := range qualified {
			if b.BootID == "" || r.boots[b.PodUID] != b.BootID {
				return errUpdateDeferred
			}
			delete(r.boots, b.PodUID)
		}
		f := &r.f
		if f.State == cj.OwnerCommitted || f.State == cj.OwnerReleased {
			return errUpdateDeferred
		}
		if f.Registry != r.registry {
			if p.ProofRound <= f.ProofRound {
				return errUpdateDeferred
			}
			f.Generation++
			f.Registry = r.registry
			f.State = cj.OwnerFenced
			f.FencedAt = r.now
			f.QuiescedAt = nil
		}
		f.ProofRound = p.ProofRound
		f.CensusHash = p.CensusHash
		generation = f.Generation
		return nil
	})
	if err != nil {
		return 0, err
	}
	return generation, nil
}

// issuerIdle binds the signed receipt subject (pod UID) to its enrolled
// process and fence generation. The caller must verify all three together.
type issuerIdle struct {
	cj.ActivationReceipt
	BootID     string
	Generation int64
}

// Grant expiry is evaluated on the redeeming pod. Budget one skew
// allowance at each end. A forward DB step alone must never pay down
// this interval. Keep an opaque, process-local monotonic lower bound too.
// Retain the first witness across rounds. Losing it costs another wait.
const issuerDrain = MaxCapabilityTTL + 2*cj.OwnerClockSkew

type issuerWait struct {
	binding                    string
	generation                 int64
	quiesced, sampled, started time.Time
}

func (w issuerWait) elapsed(f issuerFence, dbNow, localNow time.Time) bool {
	return !w.started.IsZero() && f.QuiescedAt != nil && w.quiesced.Equal(*f.QuiescedAt) &&
		w.binding == string(f.BindingHash) && w.generation == f.Generation &&
		!w.sampled.Before(w.quiesced) && dbNow.Sub(w.sampled) >= issuerDrain && localNow.Sub(w.started) >= issuerDrain
}

var errIssuerDownloads = errors.New("OTA issuer downloads are still open")

type downloadWaitKey struct {
	db     *rdb.RdbManager
	tenant string
}

type downloadWait struct {
	binding           string
	generation        int64
	fencedAt, started time.Time
}

// Only the continuous process that observed this fence can attest elapsed
// monotonic time. The database still has to agree that the fence is old enough.
var issuerDownloadWaits sync.Map

func (s issuerStore) downloadWitnesses() *sync.Map {
	if s.downloadWaits != nil {
		return s.downloadWaits
	}
	return &issuerDownloadWaits
}

func issuerDownloads(tx *gorm.DB, tenant string) *gorm.DB {
	return tx.Model(&issuerWork{}).Where("tenant_id = ? AND work_id LIKE ?", tenant, cj.DownloadWorkPrefix+"%")
}

func (s issuerStore) reapDownloads(ctx context.Context, p cj.ActivationProof, g int64, window time.Duration) error {
	return s.change(ctx, p, false, func(tx *gorm.DB, r *issuerRound) error {
		f := r.f
		if f.Generation != g || f.State != cj.OwnerFenced {
			return errUpdateDeferred
		}
		key := downloadWaitKey{s.db, p.TenantId}
		waits := s.downloadWitnesses()
		current := downloadWait{string(f.BindingHash), g, f.FencedAt, time.Now()}
		v, _ := waits.LoadOrStore(key, current)
		w := v.(downloadWait)
		if w.binding != current.binding || w.generation != g || !w.fencedAt.Equal(f.FencedAt) {
			waits.Store(key, current)
			w = current
		}
		if r.now.Sub(f.FencedAt) < window || time.Since(w.started) < window {
			return errIssuerDownloads
		}
		// The closed fence and full window cover every download for this token,
		// including tickets restored from an earlier erasure epoch.
		return issuerDownloads(tx, p.TenantId).Delete(&issuerWork{}).Error
	})
}

func (s issuerStore) idle(ctx context.Context, p cj.ActivationProof, g int64, reports []issuerIdle) (issuerWait, error) {
	return s.joinAndRecordIdle(ctx, p, g, reports, cj.IssuerDownloadDrainWindow)
}

func (s issuerStore) joinAndRecordIdle(ctx context.Context, p cj.ActivationProof, g int64, reports []issuerIdle, window time.Duration) (issuerWait, error) {
	ctx, cancel := context.WithTimeout(ctx, window+2*time.Second)
	defer cancel()
	poll := time.NewTicker(min(time.Second, max(time.Millisecond, window/4)))
	defer poll.Stop()
	for {
		w, err := s.recordIdle(ctx, p, g, reports)
		if !errors.Is(err, errIssuerDownloads) {
			return w, err
		}
		// Commit cleanup independently of the receipts. A retry can supply
		// fresh reports after cleanup, even when the old reports expired.
		err = s.reapDownloads(ctx, p, g, window)
		if err == nil {
			return s.recordIdle(ctx, p, g, reports)
		}
		if !errors.Is(err, errIssuerDownloads) {
			return issuerWait{}, err
		}
		select {
		case <-ctx.Done():
			return issuerWait{}, errors.Join(errIssuerDownloads, ctx.Err())
		case <-poll.C:
		}
	}
}

// recordIdle records a complete verified batch atomically. A later proof needs
// fresh receipts, even if it can attest the same uninterrupted interval.
func (s issuerStore) recordIdle(ctx context.Context, p cj.ActivationProof, g int64, reports []issuerIdle) (issuerWait, error) {
	var wait issuerWait
	err := s.change(ctx, p, false, func(tx *gorm.DB, r *issuerRound) error {
		f := &r.f
		if f.Generation != g || (f.State != cj.OwnerFenced && f.State != cj.OwnerQuiesced) {
			return errUpdateDeferred
		}
		var pending int64
		if err := tx.Model(&issuerWork{}).Where("tenant_id = ?", p.TenantId).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			if err := issuerDownloads(tx, p.TenantId).Count(&pending).Error; err != nil {
				return err
			}
			if pending != 0 {
				return errIssuerDownloads
			}
			s.downloadWitnesses().Delete(downloadWaitKey{s.db, p.TenantId})
			return errUpdateDeferred
		}
		s.downloadWitnesses().Delete(downloadWaitKey{s.db, p.TenantId})
		if len(reports) != len(r.boots) || r.now.Before(f.FencedAt) {
			return errUpdateDeferred
		}
		for _, a := range reports {
			if a.Generation != g || a.BootID == "" || r.boots[a.Subject] != a.BootID ||
				a.Owner != cj.UpdateManagement || a.Kind != cj.ReceiptIssuerIdle || !a.ValidShape() ||
				!reflect.DeepEqual(p, a.ActivationProof) || a.ObservedAt.Before(f.FencedAt) || a.ObservedAt.After(r.now) ||
				a.ValidUntil == nil || !r.now.Before(*a.ValidUntil) || a.ValidUntil.Sub(a.ObservedAt) > cj.OperationLifetime {
				return errUpdateDeferred
			}
			delete(r.boots, a.Subject)
			row := issuerReceipt{p.TenantId, a.Subject, a.BootID, p.Incarnation, p.Epoch, p.ProofRound, g, p.CensusHash, a.Evidence, a.ObservedAt.UTC(), a.ValidUntil.UTC()}
			var prior issuerReceipt
			res := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND proof_round = ? AND pod_uid = ?", p.TenantId, p.Incarnation, p.Epoch, p.ProofRound, a.Subject).Limit(1).Find(&prior)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
			} else {
				prior.ObservedAt, prior.ValidUntil = prior.ObservedAt.UTC(), prior.ValidUntil.UTC()
				if !reflect.DeepEqual(prior, row) {
					return errUpdateDeferred
				}
			}
		}
		if f.State == cj.OwnerFenced {
			f.State = cj.OwnerQuiesced
			f.QuiescedAt = &r.now
		}
		if r.now.Before(*f.QuiescedAt) {
			return errUpdateDeferred
		}
		wait = issuerWait{binding: string(f.BindingHash), generation: g, quiesced: *f.QuiescedAt, sampled: r.now}
		return nil
	})
	if err != nil {
		return issuerWait{}, err
	}
	wait.started = time.Now()
	return wait, nil
}

// advance consumes a verified owner decision. RELEASED still excludes
// every effect. There is deliberately no reopen without authenticated
// SHADOW return and recovery (owner protocol, not implemented here).
func (s issuerStore) advance(ctx context.Context, p cj.ActivationProof, g int64, to cj.OwnerState, w issuerWait) error {
	return s.change(ctx, p, false, func(tx *gorm.DB, r *issuerRound) error {
		f := &r.f
		if f.Generation != g {
			return errUpdateDeferred
		}
		switch to {
		case cj.OwnerCommitted:
			if f.State == to {
				return nil
			}
			if f.State != cj.OwnerQuiesced || !w.elapsed(*f, r.now, time.Now()) {
				return errUpdateDeferred
			}
			var rows []issuerReceipt
			if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND proof_round = ? AND generation = ?", p.TenantId, p.Incarnation, p.Epoch, p.ProofRound, g).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) != len(r.boots) {
				return errUpdateDeferred
			}
			for _, a := range rows {
				if r.boots[a.PodUID] != a.BootID || !bytes.Equal(a.CensusHash, p.CensusHash) || a.ObservedAt.After(r.now) || !r.now.Before(a.ValidUntil) {
					return errUpdateDeferred
				}
			}
			f.CommittedAt = &r.now
		case cj.OwnerReleased:
			if f.State == to {
				return nil
			}
			if f.State != cj.OwnerCommitted || r.now.Before(*f.CommittedAt) {
				return errUpdateDeferred
			}
			f.ReleasedAt = &r.now
		default:
			return errUpdateDeferred
		}
		f.State = to
		return nil
	})
}
