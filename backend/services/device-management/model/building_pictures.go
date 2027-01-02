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
const (
	pictureLease   = 2 * time.Minute
	pictureCleanup = 15 * time.Second
)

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
	return api.pictureTarget(ctx, token, s, false)
}

// PictureUploadTarget is PictureTarget for a write. Like every other write to a
// building, it refuses a caller who may not see the places its draft holds.
func (api *Api) PictureUploadTarget(ctx context.Context, token string, s PictureStorage) (*PictureTarget, error) {
	return api.pictureTarget(ctx, token, s, true)
}

func (api *Api) pictureTarget(ctx context.Context, token string, s PictureStorage, upload bool) (*PictureTarget, error) {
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
	// buildingByToken refuses scoped writes before querying, and checks a draft it loads.
	b, err := api.buildingByToken(ctx, token, upload)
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
		// The body takes minutes to arrive: the draft may have gained places since the first check.
		if err := checkStoredPlanAccess(ctx, b.Draft); err != nil {
			return err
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
	return d.ObjectRef(pictureKey(tenant, p))
}

// ObjectRef pins the configured namespace before an upload can start.
func (d PictureStorage) ObjectRef(k blob.Key) blob.Ref {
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
	ref, err := d.readyRef(p)
	if err != nil {
		return nil, blob.Ref{}, err
	}
	return &p, ref, nil
}

func (d *PictureTarget) readyRef(p BuildingPicture) (blob.Ref, error) {
	ref := d.ref(p)
	if p.ObjectRef == nil || *p.ObjectRef != ref.String() {
		return blob.Ref{}, ErrBuildingPictureUnavailable
	}
	return ref, nil
}

// Reservations, ready pictures and unconfirmed deletions share one tenant limit.
const tenantPictureBytes = 256 << 20

var ErrPictureQuota = fmt.Errorf("tenant building picture limit of %d MiB exceeded", tenantPictureBytes>>20)

func pictureUsage(tx *gorm.DB, held *int64) error {
	// One snapshot even if another building moves its pictures mid-reservation.
	const sum = "COALESCE(SUM(size_bytes), 0)"
	jobs := tx.Model(&buildingPictureDeletion{}).Select(sum)
	return tx.Model(&BuildingPicture{}).Select(sum+" + (?)", jobs).Find(held).Error
}

// unnamedPictures keeps the pictures that no draft and no kept version names. It
// reads every plan of the tenant once: a test per picture parses all of them again
// for each one, which took 12 s at the tenant's limit.
func unnamedPictures(tx *gorm.DB, tenant string) clause.Expr {
	draft := tx.Model(&Building{}).Where("buildings.tenant_id = ?", tenant)
	history := tx.Model(&BuildingVersion{}).Where("building_versions.tenant_id = ?", tenant)
	if tx.Dialector.Name() == "postgres" {
		draft = draft.Select("id AS building_id, jsonb_path_query(draft, '$.floors[*].backdrop.pictureToken') #>> '{}' AS token")
		history = history.Select("building_id, jsonb_path_query(document, '$.floors[*].backdrop.pictureToken') #>> '{}' AS token")
	} else {
		draft = draft.Joins("CROSS JOIN json_each(buildings.draft, '$.floors') AS floor").
			Select("buildings.id AS building_id, json_extract(floor.value, '$.backdrop.pictureToken') AS token")
		history = history.Joins("CROSS JOIN json_each(building_versions.document, '$.floors') AS floor").
			Select("building_versions.building_id, json_extract(floor.value, '$.backdrop.pictureToken') AS token")
	}
	return gorm.Expr("NOT EXISTS (SELECT 1 FROM (? UNION ALL ?) AS named"+
		" WHERE named.building_id = building_pictures.building_id AND named.token = building_pictures.token)", draft, history)
}

// pictureReferences repeats the test for one picture after locking its building,
// because a save or publication can win between the two reads.
func pictureReferences(tx *gorm.DB, building, token any) clause.Expr {
	uses := func(column string) string {
		if tx.Dialector.Name() == "postgres" {
			return column + " @> jsonb_build_object('floors', jsonb_build_array(jsonb_build_object(" +
				"'backdrop', jsonb_build_object('pictureToken', ?::text))))"
		}
		return "EXISTS (SELECT 1 FROM json_each(" + column + ", '$.floors') AS floor " +
			"WHERE json_extract(floor.value, '$.backdrop.pictureToken') = ?)"
	}
	draft := tx.Model(&Building{}).Select("1").Where("id = ?", building).Where(uses("draft"), token)
	history := tx.Model(&BuildingVersion{}).Select("1").Where("building_id = ?", building).Where(uses("document"), token)
	return gorm.Expr("EXISTS (?) OR EXISTS (?)", draft, history)
}

// reserve serializes only the sum and insert across buildings. Return a
// cleanup candidate instead of releasing its bytes before storage confirms.
func (d *PictureTarget) reserve(p *BuildingPicture) (BuildingPicture, time.Time, error) {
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
			if old.Status != "PENDING" || old.LeaseUntil == nil || old.LeaseUntil.After(now) {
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
			return ErrPictureQuota
		}
		until := now.Add(pictureLease)
		name := d.ref(*p).String()
		p.Status, p.LeaseUntil, p.ObjectRef = "PENDING", &until, &name
		return tx.Create(p).Error
	})
	return victim, stop, err
}

// Check storage outside the reservation. READY cannot carry a lease, and
// switching to PENDING would strand published references after a crash.
// Pin just this picture through the bounded repair, so cleanup cannot commit
// its deletion receipt during Put. If it won during Stat, never recreate its key.
func (d *PictureTarget) repair(p BuildingPicture, data []byte) error {
	ref, err := d.readyRef(p)
	if err != nil || int64(p.SizeBytes) != int64(len(data)) {
		return ErrBuildingPictureUnavailable
	}
	// A client that leaves must not release the lock while Put still runs. Only the time
	// limit can: a store that finishes a write after it may leave an object that a cleanup
	// in between already took for deleted.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.db.Statement.Context), pictureCleanup)
	defer cancel()
	info, err := d.Stat(ctx, ref)
	if err == nil {
		if info.Key != ref.Key {
			return ErrBuildingPictureUnavailable
		}
		if info.Size == int64(p.SizeBytes) {
			return nil
		}
	} else if !errors.Is(err, blob.ErrNotFound) {
		return err
	}
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := rdb.LockPinned[BuildingPicture](tx, p.ID, "UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrPictureBusy
		}
		if err != nil {
			return err
		}
		lockedRef, err := d.readyRef(*row)
		if err != nil || lockedRef != ref || row.Status != "READY" || row.BuildingId != p.BuildingId ||
			row.Token != p.Token || row.SHA256 != p.SHA256 || row.SizeBytes != p.SizeBytes {
			return ErrPictureBusy
		}
		return d.putPicture(ctx, p, data)
	}, readCommittedTx(d.db)...)
}

func (d *PictureTarget) putPicture(ctx context.Context, p BuildingPicture, data []byte) error {
	ref, err := d.Put(ctx, pictureKey(d.building.TenantId, p), bytes.NewReader(data), blob.PutOptions{ContentType: "image/png", MaxSize: int64(len(data))})
	if err == nil && ref.String() != *p.ObjectRef {
		return errors.New("unexpected picture storage namespace")
	}
	return err
}

// Save stores checked PNG bytes. New uploads release their connection before Put.
func (d *PictureTarget) Save(p BuildingPicture, data []byte) (*BuildingPicture, error) {
	ctx := d.db.Statement.Context
	p.Token, p.BuildingId, p.SizeBytes = rand.Text(), d.building.ID, int32(len(data))
	var stop time.Time
	var after, digest uint
	drained := false
	cleanup, cancel := context.WithTimeout(ctx, pictureCleanup)
	defer cancel()
	for attempts := 0; ; attempts++ {
		victim, deadline, err := d.reserve(&p)
		if errors.Is(err, ErrPictureQuota) && !drained {
			d.drainPictures(d.db.WithContext(cleanup))
			drained = true
			continue
		}
		if err == nil && victim.ID == 0 {
			if p.Status == "READY" {
				if err := d.repair(p, data); err != nil {
					return nil, err
				}
				return &p, nil
			}
			stop = deadline
			break
		}
		if err != nil && !errors.Is(err, ErrPictureQuota) {
			return nil, err
		}
		if attempts >= 32 || cleanup.Err() != nil {
			return nil, ErrPictureQuota
		}
		if errors.Is(err, ErrPictureQuota) {
			now, clockErr := rdb.WallNow(d.db, time.Now)
			if clockErr != nil {
				return nil, clockErr
			}
			err = d.db.Where("id > ?", after).
				Where("(status = 'READY' AND created_at < ?) OR (status = 'PENDING' AND lease_until <= ?)", now.Add(-24*time.Hour), now).
				Where(unnamedPictures(d.db, d.building.TenantId)).
				Order("id").Take(&victim).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrPictureQuota
			}
			if err != nil {
				return nil, err
			}
			after = victim.ID
		} else {
			if victim.ID == digest {
				return nil, ErrPictureBusy
			}
			digest = victim.ID
		}
		if _, err = d.forgetPicture(cleanup, victim); err != nil && victim.ID == digest {
			return nil, err
		}
	}
	// Counted from before the lease was read, so Put never outlives it.
	putCtx, cancel := context.WithDeadline(ctx, stop)
	defer cancel()
	err := d.putPicture(putCtx, p, data)
	if err == nil {
		err = d.locked(ctx, false, func(tx *gorm.DB) error {
			if _, err := rdb.LockPinned[BuildingPicture](tx, p.ID, "UPDATE"); err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrPictureBusy
				}
				return err
			}
			row := tx.Model(&p).Where("token = ? AND status = 'PENDING' AND lease_until > ?", p.Token, rdb.WallNowExpr(tx, time.Now))
			result := row.Updates(map[string]any{"status": "READY", "object_ref": *p.ObjectRef, "lease_until": nil})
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(d.db.Statement.Context), pictureCleanup)
	defer cancel()
	p.Status = "" // an ambiguous commit never authorizes reclaiming READY
	ready, err := d.forgetPicture(ctx, p)
	if err != nil {
		log.Error().Err(err).Str("attempt", p.Token).Msg("picture cleanup needs reconciliation")
	}
	return err == nil && ready
}

// Move only this attempt to the deletion ledger. A stale observer owns
// neither the row nor an existing receipt. Only discard knows Put returned.
func (d *PictureTarget) forgetPicture(ctx context.Context, p BuildingPicture) (bool, error) {
	ref := d.ref(p)
	if p.ObjectRef == nil || *p.ObjectRef != ref.String() {
		return false, ErrBuildingPictureUnavailable
	}
	db := d.db.WithContext(ctx)
	var ready, released bool
	err := db.Transaction(func(tx *gorm.DB) error {
		b, err := rdb.LockPinned[Building](tx, p.BuildingId, "UPDATE")
		if errors.Is(err, gorm.ErrRecordNotFound) {
			released = p.Status == ""
			return nil
		}
		if err != nil {
			return err
		}
		var used int64
		if err := tx.Model(b).Where(pictureReferences(tx, b.ID, p.Token)).Count(&used).Error; err != nil || used != 0 {
			return err
		}
		var row BuildingPicture
		err = tx.Where("id = ? AND token = ? AND object_ref = ?", p.ID, p.Token, ref.String()).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// A late Put can land after a takeover already cleared its job.
			released = p.Status == ""
			return nil
		}
		if err != nil {
			return err
		}
		if row.Status == "READY" && p.Status != "READY" {
			ready = true
			return nil
		}
		released = true
		return releaseBuildingPictures(tx, b, p.ID)
	}, readCommittedTx(db)...)
	if err != nil || !released {
		return ready, err
	}
	job := buildingPictureDeletion{PictureId: p.ID, Token: p.Token, SHA256: p.SHA256, ObjectRef: *p.ObjectRef}
	job.TenantId = d.building.TenantId
	return false, d.deletePicture(db, job)
}

// The caller holds the building lock. Move the charge atomically with
// the key. Building deletion preserves leases of possibly running Puts.
func releaseBuildingPictures(tx *gorm.DB, b *Building, id uint) error {
	pictures := tx.Model(&BuildingPicture{ID: id}).Where("building_id = ?", b.ID)
	if id != 0 {
		pictures = pictures.Where("id = ?", id)
	}
	rows := pictures.Session(&gorm.Session{}).Where("object_ref IS NOT NULL").
		Select("tenant_id, id, token, sha256, object_ref, size_bytes, lease_until")
	if err := tx.Exec(`INSERT INTO building_picture_deletions
		(tenant_id, picture_id, token, sha256, object_ref, size_bytes, lease_until) ?`, rows).Error; err != nil {
		return err
	}
	return pictures.Delete(&BuildingPicture{}).Error
}

// Failed attempts go behind untouched and earlier-due jobs, including on
// the next request. Never keep a database connection over storage I/O.
func (s PictureStorage) drainPictures(db *gorm.DB) {
	var pending []buildingPictureDeletion
	if err := db.Where("lease_until IS NULL OR lease_until <= ?", rdb.WallNowExpr(db, time.Now)).
		Order("lease_until NULLS FIRST, picture_id").Limit(64).Find(&pending).Error; err != nil {
		log.Error().Err(err).Msg("listing released building pictures")
		return
	}
	for _, job := range pending {
		if db.Statement.Context.Err() != nil {
			return
		}
		if err := s.deletePicture(db, job); err != nil {
			log.Error().Err(err).Str("attempt", job.Token).Msg("building picture deletion pending")
		}
	}
}

func (s PictureStorage) deletePicture(db *gorm.DB, job buildingPictureDeletion) error {
	ctx := db.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || job.TenantId != tenant || s.Deleted == nil || s.Deleted(tenant) {
		return rdb.ErrTenantPurged
	}
	row := db.Where("picture_id = ? AND object_ref = ?", job.PictureId, job.ObjectRef)
	ref := s.pictureRef(job.TenantId, BuildingPicture{Token: job.Token, SHA256: job.SHA256})
	var used int64
	err := db.Model(&BuildingPicture{}).Where("object_ref = ?", job.ObjectRef).Count(&used).Error
	if err == nil && used == 0 && ref.String() == job.ObjectRef {
		err = s.Delete(ctx, ref)
		if err == nil || errors.Is(err, blob.ErrNotFound) {
			return row.Delete(&buildingPictureDeletion{}).Error
		}
	}
	if retry := row.Model(&buildingPictureDeletion{}).Update("lease_until", rdb.WallNowExpr(db, time.Now)); retry.Error != nil {
		return retry.Error
	}
	return err
}
