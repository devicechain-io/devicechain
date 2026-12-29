// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// pictureLease is how long one attempt owns its row, and the most its Put may take.
const pictureLease = 2 * time.Minute

var ErrPictureBusy = errors.New("picture upload in progress or lease lost")

// PictureStorage needs the store's namespace to record a recoverable ref
// before Put. A pod can die after the object lands but before Put returns.
type PictureStorage struct {
	blob.Store
	Backend, Instance string
	Deleted           func(string) bool
}

type PictureTarget struct {
	PictureStorage
	db       *gorm.DB
	building *Building
	epoch    time.Time
}

// PictureTarget pins the tenant and building before the first body read.
func (api *Api) PictureTarget(ctx context.Context, token string, s PictureStorage) (*PictureTarget, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	if s.Store == nil || s.Instance == "" || s.Backend == "" {
		return nil, errors.New("missing picture storage")
	}
	if s.Deleted == nil || s.Deleted(tenant) {
		return nil, rdb.ErrTenantPurged
	}
	observe, epoch := rdb.ObserveFreshTenantIncarnation(ctx)
	if err := rdb.CheckTenantFence(observe, api.RDB.DB(observe), tenant); err != nil {
		return nil, err
	}
	// BuildingByToken refuses scoped writes before querying.
	b, err := api.BuildingByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	return &PictureTarget{s, api.RDB.DB(ctx), b, epoch.Epoch}, nil
}

func (d *PictureTarget) locked(ctx context.Context, reserve bool, fn func(*gorm.DB) error) error {
	tenant := d.building.TenantId
	if d.Deleted(tenant) {
		return rdb.ErrTenantPurged
	}
	ctx, live := rdb.ObserveFreshTenantIncarnation(ctx)
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Wait for the building before taking the fence lock: held over that wait,
		// it would delay the purge of every other tenant.
		b, err := rdb.LockPinned[Building](tx, d.building.ID, "UPDATE")
		if err != nil {
			return err
		}
		// Serialize quota reservations across buildings before the purge
		// fence, so a tenant waiting for space cannot block other purges.
		if reserve {
			if err := lockTenantCreates(tx, tenant, "building-picture"); err != nil {
				return err
			}
		}
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
			return err
		}
		if !live.Known || !live.Epoch.Equal(d.epoch) {
			return rdb.ErrTenantPurged
		}
		if b.Token != d.building.Token {
			return ErrBuildingConflict
		}
		return fn(tx)
	}, readCommittedTx(d.db)...)
}

func pictureKey(tenant string, p BuildingPicture) blob.Key {
	return blob.Key{Tenant: tenant, Purpose: "building-plan", ID: p.SHA256 + "-" + p.Token + ".png"}
}

func (d *PictureTarget) ref(p BuildingPicture) blob.Ref {
	return d.PictureStorage.pictureRef(d.building.TenantId, p)
}

func (d PictureStorage) pictureRef(tenant string, p BuildingPicture) blob.Ref {
	k := pictureKey(tenant, p)
	return blob.Ref{Backend: d.Backend, Key: strings.Join([]string{d.Instance, k.Tenant, k.Purpose, k.ID}, "/")}
}

// ReadyPicture returns the metadata and only the exact reference minted for
// this upload attempt. The target already pins the tenant and building ID.
func (d *PictureTarget) ReadyPicture(token string) (*BuildingPicture, blob.Ref, error) {
	var p BuildingPicture
	err := d.db.Where("building_id = ?", d.building.ID).
		Where("token = ? AND status = 'READY'", token).Take(&p).Error
	if err != nil {
		return nil, blob.Ref{}, err
	}
	ref := d.ref(p)
	if p.ObjectRef == nil || *p.ObjectRef != ref.String() {
		return nil, blob.Ref{}, ErrBuildingPictureUnavailable
	}
	return &p, ref, nil
}

// PENDING attempts (including deletions awaiting confirmation) and READY
// plans share 256 MiB across all buildings of a tenant.
const tenantPictureBytes = 256 << 20

var ErrPictureQuota = fmt.Errorf("tenant building picture limit of %d MiB exceeded", tenantPictureBytes>>20)

func pictureUsage(tx *gorm.DB, held *int64) error {
	return tx.Model(&BuildingPicture{}).Select("COALESCE(SUM(size_bytes), 0)").Find(held).Error
}

// reserve serializes only the sum and insert across buildings. Return a
// cleanup candidate instead of releasing its bytes before storage confirms.
func (d *PictureTarget) reserve(p *BuildingPicture, after uint) (BuildingPicture, time.Time, error) {
	var victim BuildingPicture
	var stop time.Time
	err := d.locked(d.db.Statement.Context, true, func(tx *gorm.DB) error {
		var old BuildingPicture
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("building_id = ? AND sha256 = ?", p.BuildingId, p.SHA256).Take(&old).Error
		if err == nil && old.Status == "READY" {
			*p = old
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		stop = time.Now().Add(pictureLease)
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if old.ID != 0 {
			if old.ID == after || old.Status != "PENDING" || old.LeaseUntil == nil || old.LeaseUntil.After(now) {
				return ErrPictureBusy
			}
			victim = old
			return nil
		}
		var held int64
		if err := pictureUsage(tx, &held); err != nil {
			return err
		}
		if held+int64(p.SizeBytes) > tenantPictureBytes {
			err := tx.Where("building_id = ? AND id > ? AND created_at < ?", p.BuildingId, after, now.Add(-24*time.Hour)).
				Where("status = 'READY' OR (status = 'PENDING' AND lease_until <= ?)", now).
				Order("id").Take(&victim).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrPictureQuota
			}
			return err
		}
		until := now.Add(pictureLease)
		name := d.ref(*p).String()
		p.Status, p.LeaseUntil, p.ObjectRef = "PENDING", &until, &name
		return tx.Create(p).Error
	})
	return victim, stop, err
}

// Save stores checked PNG bytes. Never hold a database connection over Put.
func (d *PictureTarget) Save(p BuildingPicture, data []byte) (*BuildingPicture, error) {
	ctx := d.db.Statement.Context
	p.Token, p.BuildingId, p.SizeBytes = rand.Text(), d.building.ID, int32(len(data))
	name := d.ref(p).String()
	var stop time.Time
	var after uint
	// Bound the history probes and storage calls made by one request.
	for attempts := 0; ; attempts++ {
		victim, deadline, err := d.reserve(&p, after)
		if err != nil {
			return nil, err
		}
		if p.Status == "READY" {
			return &p, nil
		}
		if victim.ID == 0 {
			stop = deadline
			break
		}
		if attempts == 32 {
			return nil, ErrPictureQuota
		}
		// Retry the entire admission decision after I/O. A concurrent
		// upload may already have claimed these bytes or this digest.
		_, err = d.forgetPicture(ctx, victim)
		if err != nil {
			return nil, err
		}
		after = victim.ID
	}
	// Counted from before the lease was read, so Put never outlives it.
	putCtx, cancel := context.WithDeadline(ctx, stop)
	defer cancel()
	ref, err := d.Put(putCtx, pictureKey(d.building.TenantId, p), bytes.NewReader(data), blob.PutOptions{ContentType: "image/png", MaxSize: int64(len(data))})
	if err == nil && ref.String() != name {
		err = errors.New("unexpected picture storage namespace")
	}
	if err == nil {
		err = d.locked(ctx, false, func(tx *gorm.DB) error {
			if _, err := rdb.LockPinned[BuildingPicture](tx, p.ID, "UPDATE"); err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrPictureBusy
				}
				return err
			}
			row := tx.Model(&p).Where("token = ? AND status = 'PENDING' AND lease_until > ?", p.Token, rdb.WallNowExpr(tx, time.Now))
			result := row.Updates(map[string]any{"status": "READY", "object_ref": ref.String(), "lease_until": nil})
			if result.Error == nil && result.RowsAffected != 1 {
				return ErrPictureBusy
			}
			return result.Error
		})
	}
	// A commit error is ambiguous. Fence out any unfinished writer before
	// deciding whether our attempt can be removed.
	if err != nil && !d.discard(p) {
		return nil, err
	}
	p.Status, p.LeaseUntil = "READY", nil
	return &p, nil
}

// discard reconciles an ambiguous READY commit, even after tenant deletion.
func (d *PictureTarget) discard(p BuildingPicture) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.db.Statement.Context), 15*time.Second)
	defer cancel()
	p.Status = "PENDING" // an ambiguous commit never authorizes reclaiming READY
	ready, err := d.forgetPicture(ctx, p)
	if err != nil {
		log.Error().Err(err).Str("attempt", p.Token).Msg("picture cleanup needs reconciliation")
	}
	return err == nil && ready
}

// forgetPicture makes an unused object unreadable under the building lock.
// An expired PENDING row is also the durable deletion receipt. Keep charging
// it until Delete succeeds, even if the pod dies between the two commits.
func (d *PictureTarget) forgetPicture(ctx context.Context, p BuildingPicture) (bool, error) {
	ref := d.ref(p)
	if p.ObjectRef == nil || *p.ObjectRef != ref.String() {
		return false, ErrBuildingPictureUnavailable
	}
	var ready, unused bool
	db := d.db.WithContext(ctx)
	err := db.Transaction(func(tx *gorm.DB) error {
		b, err := rdb.LockPinned[Building](tx, p.BuildingId, "UPDATE")
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			used, err := pictureReferenced(tx, b, p.Token)
			if err != nil || used {
				return err
			}
		}
		var rows []BuildingPicture
		if err := tx.Where("object_ref = ?", ref.String()).Find(&rows).Error; err != nil {
			return err
		}
		unused = len(rows) <= 1
		for _, row := range rows {
			if row.ID != p.ID || row.Token != p.Token {
				unused = false
				continue
			}
			if row.Status == "READY" && p.Status != "READY" {
				ready = true
				return nil
			}
			return tx.Model(&row).Updates(map[string]any{"status": "PENDING", "lease_until": rdb.WallNowExpr(tx, time.Now)}).Error
		}
		return nil
	}, readCommittedTx(d.db)...)
	if err != nil || ready {
		return ready, err
	}
	if unused {
		if err := d.Delete(ctx, ref); err != nil && !errors.Is(err, blob.ErrNotFound) {
			return false, err
		}
	}
	return false, db.Where("token = ? AND status = 'PENDING' AND object_ref = ?", p.Token, ref.String()).Delete(&p).Error
}

func pictureReferenced(tx *gorm.DB, b *Building, token string) (bool, error) {
	var history int64
	q := tx.Model(&BuildingVersion{}).Where("building_id = ?", b.ID)
	if tx.Dialector.Name() == "postgres" {
		q = q.Where("document @> ?::jsonb", fmt.Sprintf(`{"floors":[{"backdrop":{"pictureToken":%q}}]}`, token))
	} else {
		q = q.Where(`EXISTS (SELECT 1 FROM json_each(document, '$.floors') AS floor
					WHERE json_extract(floor.value, '$.backdrop.pictureToken') = ?)`, token)
	}
	if err := q.Count(&history).Error; err != nil || history > 0 {
		return true, err
	}
	plan, _, err := readBuildingDocument(b.Draft, false)
	if err != nil {
		return true, err
	}
	for _, floor := range plan.Floors {
		if floor.Backdrop.PictureToken == token {
			return true, nil
		}
	}
	return false, nil
}

// releaseBuildingPictures runs under the parent lock shared with upload
// admission and finalization. Pending uploads retain their original lease.
func releaseBuildingPictures(tx *gorm.DB, b *Building) error {
	if err := tx.Exec(`INSERT INTO building_picture_deletions
		(tenant_id, picture_id, token, sha256, object_ref, lease_until)
		SELECT tenant_id, id, token, sha256, object_ref, lease_until FROM building_pictures
		WHERE tenant_id = ? AND building_id = ? AND object_ref IS NOT NULL`, b.TenantId, b.ID).Error; err != nil {
		return err
	}
	return tx.Where("building_id = ?", b.ID).Delete(&BuildingPicture{}).Error
}

// A repeated delete (even after a lost reply) retries a bounded batch.
// A pod without the shared mount leaves the keys for a pod with storage.
func (api *Api) retryBuildingPictures(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	db := api.RDB.DB(ctx)
	var pending []buildingPictureDeletion
	if err := db.Where("lease_until IS NULL OR lease_until <= ?", rdb.WallNowExpr(db, time.Now)).
		Order("picture_id").Limit(64).Find(&pending).Error; err != nil {
		log.Error().Err(err).Msg("listing released building pictures")
		return
	}
	storage := api.BuildingPictureStorage
	for _, job := range pending {
		if ctx.Err() != nil || storage.Deleted == nil || storage.Deleted(job.TenantId) {
			return
		}
		ref := storage.pictureRef(job.TenantId, BuildingPicture{Token: job.Token, SHA256: job.SHA256})
		if ref.String() != job.ObjectRef {
			continue
		}
		var used int64
		err := db.Model(&BuildingPicture{}).Where("object_ref = ?", job.ObjectRef).Count(&used).Error
		if err == nil && used == 0 {
			err = storage.Delete(ctx, ref)
			if err == nil {
				err = db.Where("picture_id = ? AND object_ref = ?", job.PictureId, job.ObjectRef).Delete(&buildingPictureDeletion{}).Error
			}
		}
		if err != nil {
			log.Error().Err(err).Str("attempt", job.Token).Msg("building picture deletion pending")
		}
	}
}
