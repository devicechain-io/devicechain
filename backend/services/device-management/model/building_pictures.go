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

func (d *PictureTarget) locked(ctx context.Context, fn func(*gorm.DB) error) error {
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

// Save stores checked PNG bytes. Never hold a database connection over Put.
func (d *PictureTarget) Save(p BuildingPicture, data []byte) (*BuildingPicture, error) {
	ctx := d.db.Statement.Context
	p.Token, p.BuildingId, p.SizeBytes = rand.Text(), d.building.ID, int32(len(data))
	name := d.ref(p).String()
	var expired *BuildingPicture
	var stop time.Time
	err := d.locked(ctx, func(tx *gorm.DB) error {
		var old BuildingPicture
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("building_id = ? AND sha256 = ?", p.BuildingId, p.SHA256).Take(&old).Error
		if err == nil && old.Status == "READY" {
			p = old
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
			if old.Status != "PENDING" || old.LeaseUntil == nil || old.LeaseUntil.After(now) {
				return ErrPictureBusy
			}
			if err := tx.Delete(&old).Error; err != nil {
				return err
			}
			expired = &old
		}
		until := now.Add(pictureLease)
		p.Status, p.LeaseUntil, p.ObjectRef = "PENDING", &until, &name
		return tx.Create(&p).Error
	})
	if err != nil {
		return nil, err
	}
	if p.Status == "READY" {
		return &p, nil
	}
	// Counted from before the lease was read, so Put never outlives it.
	putCtx, cancel := context.WithDeadline(ctx, stop)
	defer cancel()
	if expired != nil {
		d.discard(*expired)
	}
	ref, err := d.Put(putCtx, pictureKey(d.building.TenantId, p), bytes.NewReader(data), blob.PutOptions{ContentType: "image/png", MaxSize: int64(len(data))})
	if err == nil && ref.String() != name {
		err = errors.New("unexpected picture storage namespace")
	}
	if err == nil {
		err = d.locked(ctx, func(tx *gorm.DB) error {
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

// discard reconciles under the same parent lock. Only a committed release
// permits deletion, and only of the exact key minted for this attempt.
func (d *PictureTarget) discard(p BuildingPicture) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.db.Statement.Context), 15*time.Second)
	defer cancel()
	ref := d.ref(p)
	if p.ObjectRef == nil || *p.ObjectRef != ref.String() {
		return false
	}
	var ready, unused bool
	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Cleanup must still work if tenant deletion overtook Put. The
		// conditional delete waits for any in-flight READY update.
		b, err := rdb.LockPinned[Building](tx, p.BuildingId, "UPDATE")
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			var history int64
			q := tx.Model(&BuildingVersion{}).Where("building_id = ?", p.BuildingId)
			if tx.Dialector.Name() == "postgres" {
				q = q.Where("document @> ?::jsonb", fmt.Sprintf(`{"floors":[{"backdrop":{"pictureToken":%q}}]}`, p.Token))
			} else {
				q = q.Where(`EXISTS (SELECT 1 FROM json_each(document, '$.floors') AS floor
					WHERE json_extract(floor.value, '$.backdrop.pictureToken') = ?)`, p.Token)
			}
			if err := q.Count(&history).Error; err != nil {
				return err
			}
			plan, _, err := readBuildingDocument(b.Draft, false)
			if err != nil || history > 0 {
				return nil
			}
			for _, floor := range plan.Floors {
				if floor.Backdrop.PictureToken == p.Token {
					return nil
				}
			}
		}
		if err := tx.Where("token = ? AND status = 'PENDING' AND object_ref = ?", p.Token, ref.String()).Delete(&p).Error; err != nil {
			return err
		}
		var rows []BuildingPicture
		if err := tx.Where("object_ref = ?", ref.String()).Find(&rows).Error; err != nil {
			return err
		}
		unused = len(rows) == 0
		for _, row := range rows {
			if row.ID == p.ID && row.Token == p.Token && row.Status == "READY" {
				ready = true
			}
		}
		return nil
	}, readCommittedTx(d.db)...)
	if err == nil && unused {
		err = d.Delete(ctx, ref)
	}
	if err != nil {
		log.Error().Err(err).Str("attempt", p.Token).Msg("picture cleanup needs reconciliation")
	}
	return err == nil && ready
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
