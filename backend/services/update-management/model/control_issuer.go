// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

type issuerStore struct {
	db      *rdb.RdbManager
	enabled bool

	// Nil uses the process witness. Tests can model a fresh process.
	downloadWaits *sync.Map
}

func (api *Api) issuers() issuerStore {
	return issuerStore{db: api.RDB, enabled: control.Enforced || api.issuerEnabledForTest}
}

// StartControlIssuer registers before this API is made available. A Kubernetes
// pod runs one update-management process at a time under the same pod UID.
// Registration names the exact live predecessor of a restarted container.
func (api *Api) StartControlIssuer(ctx context.Context, podUID string) error {
	s := api.issuers()
	if !s.enabled {
		return nil
	}
	if api.issuerBoot == (issuerBoot{}) {
		api.issuerBoot = issuerBoot{PodUID: podUID, BootID: rand.Text()}
	}
	var prior issuerRegistration
	err := s.db.DB(ctx).Where("pod_uid = ? AND NOT retired", podUID).Limit(1).Find(&prior).Error
	if err != nil {
		return err
	}
	if err := s.register(ctx, api.issuerBoot, prior.Issuer.BootID); err != nil {
		return err
	}
	api.unsettled.start(api.SettlePublications)
	return nil
}

// RetireControlIssuer closes this boot after request and worker shutdown.
// Keep both its membership history and any unsettled work across restart.
func (api *Api) RetireControlIssuer(ctx context.Context) error {
	s := api.issuers()
	if !s.enabled {
		return nil
	}
	// The last chance for this process to settle what it published: its connection ends with it.
	api.unsettled.stop()
	last, cancel := context.WithTimeout(ctx, lastSettle)
	api.SettlePublications(last)
	cancel()
	return s.registryTransaction(ctx, func(tx *gorm.DB) error {
		return retireIssuer(tx, api.issuerBoot)
	})
}

type issuerBoot struct {
	PodUID string `gorm:"column:pod_uid"`
	BootID string
}

type issuerRegistration struct {
	Issuer     issuerBoot `gorm:"embedded"`
	Generation int64
	Retired    bool
}

func (issuerRegistration) TableName() string { return "control_issuer_boots" }
func (issuerRegistration) AuditExempt() bool { return true }

// The registry is local to the primary. Until boot enrolment covers
// every shard, refuse a split deployment instead of fencing just one copy.
func (s issuerStore) transaction(ctx context.Context, fn func(*gorm.DB) error) error {
	if len(s.db.EvidenceStores()) != 1 {
		return errUpdateDeferred
	}
	db := s.db.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested || db.Dialector.Name() != "postgres" {
		return errUpdateDeferred
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
			return err
		}
		return fn(tx)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func (s issuerStore) registryTransaction(ctx context.Context, fn func(*gorm.DB) error) error {
	return s.transaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(20270415000001)").Error; err != nil {
			return err
		}
		return fn(tx)
	})
}

func retireIssuer(tx *gorm.DB, boot issuerBoot) error {
	res := tx.Model(&issuerRegistration{}).Where("pod_uid = ? AND boot_id = ?", boot.PodUID, boot.BootID).Update("retired", true)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errUpdateDeferred
	}
	return nil
}

// register serializes with every tenant's admission lock, including
// installation of a first fence. A replacement names its exact predecessor.
// Never delete a boot or reclaim its ID. Seeing a successor is not evidence
// that its predecessor has finished outstanding work.
func (s issuerStore) register(ctx context.Context, boot issuerBoot, previous string) error {
	if !s.enabled {
		return nil
	}
	if strings.TrimSpace(boot.PodUID) == "" || strings.TrimSpace(boot.BootID) == "" || boot.PodUID == cj.StoreSubject {
		return errUpdateDeferred
	}
	return s.registryTransaction(ctx, func(tx *gorm.DB) error {
		var latest issuerRegistration
		if err := tx.Order("generation DESC").Limit(1).Find(&latest).Error; err != nil {
			return err
		}
		var live []issuerRegistration
		if err := tx.Where("pod_uid = ? AND NOT retired", boot.PodUID).Find(&live).Error; err != nil {
			return err
		}
		if len(live) == 1 && live[0].Issuer == boot {
			return nil
		}
		if previous != "" {
			if len(live) != 1 || live[0].Issuer.BootID != previous {
				return errUpdateDeferred
			}
			if err := retireIssuer(tx, live[0].Issuer); err != nil {
				return err
			}
		} else if len(live) != 0 {
			return errUpdateDeferred
		}
		return tx.Create(&issuerRegistration{Issuer: boot, Generation: latest.Generation + 1}).Error
	})
}

// Capture this binding before queuing work. Never refresh the floor of a
// delayed operation from the token it wakes up with.
type issuerScope struct {
	TenantId       string
	ErasureEpoch   int64
	PlacementGroup int32
	PlacementEpoch int64
}

func (s issuerStore) capture(ctx context.Context) (issuerScope, error) {
	if !s.enabled {
		return issuerScope{}, nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return issuerScope{}, errUpdateDeferred
	}
	scope, _, err := s.readScope(s.db.DB(ctx), tenant)
	return scope, err
}

func (s issuerStore) locked(tx *gorm.DB, k issuerScope, exclusive bool) (time.Time, error) {
	ctx := tx.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	_, inTx := tx.Statement.ConnPool.(gorm.TxCommitter)
	if !inTx || len(s.db.EvidenceStores()) != 1 || tx.Dialector.Name() != "postgres" || !ok || core.IsSystemContext(ctx) || tenant == "" || tenant != k.TenantId || k.ErasureEpoch < 0 {
		return time.Time{}, errUpdateDeferred
	}
	// Registry, then token, then purge protection (including absence), then
	// reads in later statements. Never reuse a snapshot taken before waiting.
	var isolation string
	if err := tx.Raw("SELECT current_setting('transaction_isolation'), pg_advisory_xact_lock_shared(20270415000001)").Row().Scan(&isolation, new(any)); err != nil {
		return time.Time{}, err
	}
	if isolation != "read committed" {
		return time.Time{}, errUpdateDeferred
	}
	var err error
	if exclusive {
		err = tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270415000001))", tenant).Error
	} else {
		err = tx.Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended(?, 20270415000001))", tenant).Error
	}
	if err != nil {
		return time.Time{}, err
	}
	if err = cj.LockCaptureFence(tx); err != nil {
		return time.Time{}, err
	}
	current, now, err := s.readScope(tx, tenant)
	if err != nil {
		return time.Time{}, err
	}
	if current != k {
		return time.Time{}, errUpdateDeferred
	}
	return now, nil
}

// readScope pins preflight to the original tenant before any device lookup.
// Only locked can validate that binding for an effect.
func (s issuerStore) readScope(db *gorm.DB, tenant string) (issuerScope, time.Time, error) {
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return issuerScope{}, time.Time{}, err
	}
	inc, err := cj.EvidenceIncarnation(db, tenant, now)
	if err != nil {
		return issuerScope{}, time.Time{}, err
	}
	placement := s.db.EvidencePlacementOf(db.Statement.Context)
	if !inc.Known || !placement.Known || placement.Group != 0 || placement.Generation > math.MaxInt64 {
		return issuerScope{}, time.Time{}, errUpdateDeferred
	}
	k := issuerScope{TenantId: tenant, PlacementEpoch: int64(placement.Generation)}
	if !inc.Epoch.IsZero() {
		k.ErasureEpoch = inc.Epoch.UnixMicro()
	}
	return k, now.UTC(), nil
}

// admitInTx guards a transactional effect until the caller commits. It
// grants no permission to publish after commit. Even RELEASED denies OTA.
func (s issuerStore) admitInTx(tx *gorm.DB, boot issuerBoot, k issuerScope) error {
	if !s.enabled {
		return nil
	}
	var prior string
	if err := tx.Raw("SELECT current_setting('lock_timeout')").Row().Scan(&prior); err != nil {
		return err
	}
	if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
		return err
	}
	if _, err := s.locked(tx, k, false); err != nil {
		return err
	}
	if err := s.admitLocked(tx, boot, k.TenantId); err != nil {
		return err
	}
	return tx.Exec("SELECT set_config('lock_timeout', ?, true)", prior).Error
}

// admitLocked requires the registry, tenant and purge locks from locked.
func (s issuerStore) admitLocked(tx *gorm.DB, boot issuerBoot, tenant string) error {
	var n int64
	if err := tx.Model(&issuerRegistration{}).Where("pod_uid = ? AND boot_id = ? AND NOT retired", boot.PodUID, boot.BootID).Count(&n).Error; err != nil {
		return err
	}
	if n != 1 {
		return errUpdateDeferred
	}
	if err := tx.Model(&issuerFence{}).Where("tenant_id = ?", tenant).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return errUpdateDeferred
	}
	if err := tx.Model(&FirmwareClosure{}).Where("tenant_id = ? AND state = ?", tenant, FirmwareClosed).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return errUpdateDeferred
	}
	return nil
}

type issuerWork struct {
	TenantId, WorkID, BootID string
	ErasureEpoch             int64
	PlacementEpoch           int64 `gorm:"-"`
}

func (issuerWork) TableName() string { return "control_issuer_work" }
func (issuerWork) AuditExempt() bool { return true }

// begin commits the obligation before any external effect. Never hold a
// transaction across network I/O. Failure or an uncertain outcome leaves
// the obligation blocking idle, including after process replacement.
func (s issuerStore) begin(ctx context.Context, boot issuerBoot, k issuerScope) (issuerWork, error) {
	return s.beginWork(ctx, boot, k, "")
}

func (s issuerStore) beginWork(ctx context.Context, boot issuerBoot, k issuerScope, prefix string) (issuerWork, error) {
	if !s.enabled {
		return issuerWork{}, nil
	}
	w := issuerWork{k.TenantId, prefix + rand.Text(), boot.BootID, k.ErasureEpoch, k.PlacementEpoch}
	// A purge of any tenant refuses the NOWAIT fence lock for a few milliseconds. The refused
	// transaction rolled back and nothing was sent, so it is repeated, with the same work ID.
	for i := 0; ; i++ {
		err := s.transaction(ctx, func(tx *gorm.DB) error {
			if err := s.admitInTx(tx, boot, k); err != nil {
				return err
			}
			return tx.Create(&w).Error
		})
		if err == nil {
			return w, nil
		}
		if !rdb.IsLockNotAvailable(err) || i == settleAttempts-1 {
			return issuerWork{}, err
		}
		select {
		case <-ctx.Done():
			return issuerWork{}, err
		case <-time.After(settleBackoff << i):
		}
	}
}

// finish removes an exact ticket after definitive completion or proof the effect
// could never leave the issuer. The original issuer may settle even after retirement.
// A replacement needs independently verified evidence naming this exact work and
// scope. Retirement, timeout, and absence of an acknowledgement prove neither.
// Absence under the same scope also makes retry after a lost finish reply safe.
func (s issuerStore) finish(ctx context.Context, w issuerWork) error {
	if !s.enabled {
		return nil
	}
	err := s.transaction(ctx, func(tx *gorm.DB) error {
		if _, err := s.locked(tx, issuerScope{TenantId: w.TenantId, ErasureEpoch: w.ErasureEpoch, PlacementEpoch: w.PlacementEpoch}, false); err != nil {
			return err
		}
		res := tx.Where("tenant_id = ? AND work_id = ? AND boot_id = ? AND erasure_epoch = ?", w.TenantId, w.WorkID, w.BootID, w.ErasureEpoch).Delete(&issuerWork{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 0 {
			return nil
		}
		var pending int64
		if err := tx.Model(&issuerWork{}).Where("tenant_id = ? AND work_id = ?", w.TenantId, w.WorkID).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			return errUpdateDeferred
		}
		return nil
	})
	if errors.Is(err, rdb.ErrTenantPurged) && strings.HasPrefix(w.WorkID, cj.DownloadWorkPrefix) {
		// An admitted handler owns this exact non-reused ticket. Settlement
		// only removes evidence after its final write, including during erasure.
		return s.db.DB(ctx).Exec(`DELETE FROM "update-management".control_issuer_work
			WHERE tenant_id = ? AND work_id = ? AND boot_id = ? AND erasure_epoch = ?`,
			w.TenantId, w.WorkID, w.BootID, w.ErasureEpoch).Error
	}
	return err
}

// A failed effect leaves its ticket outstanding. Retry settlement with the
// same ticket if the first reply was lost, without repeating the effect.
func (api *Api) runIssuerWork(ctx context.Context, scope issuerScope, effect func() error) (started bool, err error) {
	return api.runTicketed(ctx, scope, "", effect)
}

// runPublication is runIssuerWork for a publication to a device, which the replacement close looks for.
func (api *Api) runPublication(ctx context.Context, scope issuerScope, asg UpdateAssignment, effect func() error) (bool, error) {
	return api.runTicketed(ctx, scope, unitWorkPrefix(uint(asg.DeviceIncarnation.Int64)), effect)
}

func (api *Api) runTicketed(ctx context.Context, scope issuerScope, prefix string, effect func() error) (started bool, err error) {
	s := api.issuers()
	work, err := s.beginWork(ctx, api.issuerBoot, scope, prefix)
	if err != nil {
		return false, err
	}
	if err := effect(); err != nil {
		var ni *notIssuedError
		if errors.As(err, &ni) {
			s.settle(ctx, work) // the effect refused before anything was sent
			return true, ni.error
		}
		var u *uncertainPublish
		if errors.As(err, &u) {
			if s.enabled {
				api.awaitBroker(ctx, work, u.barrier)
			}
			return true, u.error
		}
		return true, err
	}
	s.settle(ctx, work)
	return true, nil
}

// notIssuedError marks an effect that failed before it sent anything. Its ticket is settled, since
// no uncertain effect exists for it to guard; any other failure leaves the ticket outstanding.
type notIssuedError struct{ error }

func notIssued(err error) error { return &notIssuedError{err} }

func (e *notIssuedError) Unwrap() error { return e.error }

// settleAttempts and settleBackoff bound the retry of a ticket's creation, and of its removal after
// its effect has completed. A refused NOWAIT lock (a purge of any tenant is mid-flight) clears in
// milliseconds.
const settleAttempts = 4

var settleBackoff = 50 * time.Millisecond

// settle removes a ticket whose effect completed. It runs on a context detached from the caller's:
// a client that disconnected or timed out after the effect must not strand the ticket, which would
// keep the tenant from ever reporting idle.
func (s issuerStore) settle(ctx context.Context, work issuerWork) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var err error
	for i := 0; i < settleAttempts; i++ {
		if err = s.finish(ctx, work); err == nil {
			return
		}
		time.Sleep(settleBackoff << i)
	}
	log.Error().Err(err).Str("work", work.WorkID).Msg("Unable to settle completed OTA issuer work.")
}
