// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff/identity"
	"github.com/devicechain-io/dc-microservice/messaging"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The instance registry lives in the primary database even for a routed
// tenant. A crash leaves a row blocking every tenant. There is no expiry.
type shadowBoot struct {
	controljournal.ShadowBoot
	Registered                      controljournal.PublisherIdentity `gorm:"-"`
	NodeName, Release, ProcessKeyID string
	StartedAt                       time.Time
}

func (shadowBoot) TableName() string { return "command_shadow_boots" }
func (shadowBoot) AuditExempt() bool { return true }

type shadowPublisher struct {
	BootID string `gorm:"primaryKey"`
	PodUID string `gorm:"column:pod_uid"`
	controljournal.PublisherIdentity
}

func (shadowPublisher) TableName() string { return "command_shadow_publishers" }
func (shadowPublisher) AuditExempt() bool { return true }

type shadowBrokers struct {
	BootID     string `gorm:"primaryKey"`
	Generation controljournal.BrokerPin
}

func (shadowBrokers) TableName() string { return "command_shadow_brokers" }
func (shadowBrokers) AuditExempt() bool { return true }

type shadowSender struct {
	mu       sync.RWMutex
	boot     controljournal.ShadowBoot
	keyID    string
	stopping bool
	tenants  sync.Map // tenant token -> *shadowCount, retained across purge
}

// RegisterShadowBoot runs once, at the beginning of start and before anything can claim. It
// needs the process key, not its endorsement (which can only be issued to a ready pod).
//
// 🔴 THE INVARIANT: while any claimer of this process can run, its row is in the registry. It
// is inserted before the first claimer starts and removed only after the last one has been
// joined, the GraphQL server's requests included.
func (api *Api) RegisterShadowBoot(ctx context.Context, ms *core.Microservice, process *controljournal.OwnerProcess) error {
	id := process.KeyID()
	row := shadowBoot{
		ShadowBoot: controljournal.ShadowBoot{BootID: id, PodName: os.Getenv("DC_POD_NAME"), PodUID: os.Getenv("DC_POD_UID")},
		NodeName:   os.Getenv("DC_NODE_NAME"), Release: os.Getenv("DC_COMMAND_RELEASE"),
		ProcessKeyID: id, StartedAt: ms.StartTime.UTC(),
	}
	db := api.RDB.Database.WithContext(ctx)
	// A second registration would collide with the live row and then undo it.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested || id == "" || api.shadow.boot.BootID != "" {
		return errControlDeferred
	}
	pin, err := process.PinPublisher(ctx, ms, row.PodName, row.PodUID, row.NodeName)
	if err != nil {
		return fmt.Errorf("bind command publisher: %w", err)
	}
	if err = insertShadowBoot(db, row, pin); err != nil {
		// The insert can commit even though its answer was lost, and may still be about to.
		// This process never opens admission now, so the row would only stand for sends that
		// cannot have happened.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if undoErr := undoShadowBoot(api.RDB.Database.WithContext(undo), row); undoErr != nil {
			err = errors.Join(err, undoErr)
		}
		return fmt.Errorf("register command boot %s: %w", id, errors.Join(errControlDeferred, err))
	}
	// Only a committed insert can open admission.
	api.shadow.mu.Lock()
	defer api.shadow.mu.Unlock()
	if control.Enforced {
		api.shadow.keyID = identity.BootKeyID(controljournal.DispatchSigner{Owner: process}.Public().(ed25519.PublicKey))
	}
	api.shadow.boot = row.ShadowBoot
	return nil
}

// The parent and its pin become visible in the same commit. An unprojected
// SHADOW process still registers, but cannot enter observed clearance.
func insertShadowBoot(db *gorm.DB, row shadowBoot, pin controljournal.PublisherIdentity) error {
	insert := func(tx *gorm.DB, v any) error {
		result := tx.Create(v)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errControlDeferred
		}
		return nil
	}
	if pin == (controljournal.PublisherIdentity{}) {
		return insert(db, &row)
	}
	if pin.Brokers != "" && !pin.Brokers.Valid() {
		return errControlDeferred
	}
	if !pin.Complete() || row.PodUID == "" || row.NodeName == "" || row.ProcessKeyID != row.BootID {
		return errControlDeferred
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := insert(tx, &row); err != nil {
			return err
		}
		if err := insert(tx, &shadowPublisher{row.BootID, row.PodUID, pin}); err != nil || pin.Brokers == "" {
			return err
		}
		return insert(tx, &shadowBrokers{row.BootID, pin.Brokers})
	})
}

type shadowCount struct {
	mu      sync.Mutex
	open    int
	pending map[messaging.PublishBarrier]struct{}
}

func (s *shadowSender) count(tenant string) *shadowCount {
	if c, ok := s.tenants.Load(tenant); ok {
		return c.(*shadowCount)
	}
	c, _ := s.tenants.LoadOrStore(tenant, &shadowCount{})
	return c.(*shadowCount)
}

type shadowClaimKey struct{}

// EnterShadowSend covers the claim through wire exit. The existing UPDATE
// trigger alone fences a committed stage, including for legacy claimers.
//
// It is for handoffs to the BROKER only. MarkSentByToken, ConfirmDispatch and PullCommands do
// not enter it: they publish nothing from here, and the command leaves in a response to another
// process, which hands it to the device later. No count here could show that this has happened,
// and an answer given as if it did would be wrong. Their SENT rows hold GRANTS_CLEAR, the stage
// refuses new ones, and excluding those routes is a condition for switching enforcement on
// (ACTIVATION_CONTRACT.md).
func (api *Api) EnterShadowSend(ctx context.Context) (context.Context, func(), error) {
	return api.enterShadowSend(ctx, control.Enforced)
}

func (api *Api) enterShadowSend(ctx context.Context, track bool) (context.Context, func(), error) {
	tenant, ok := core.TenantFromContext(ctx)
	s := api.shadow
	if !ok || tenant == "" || core.IsSystemContext(ctx) || s == nil {
		return ctx, nil, errControlDeferred
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.boot.BootID == "" || s.stopping {
		return ctx, nil, errControlDeferred
	}
	c := s.count(tenant)
	c.mu.Lock()
	c.open++
	c.mu.Unlock()
	if track {
		ctx = context.WithValue(ctx, shadowDispatchKey{}, shadowDispatch{api, s.boot})
	}
	return context.WithValue(ctx, shadowClaimKey{}, c), c.leave, nil
}

func (c *shadowCount) leave() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open--
}

func unresolvedBoot(boot string) error {
	return fmt.Errorf("%w: unresolved SHADOW handoffs for boot %s", errControlDeferred, boot)
}

// ShadowPublishFailed coalesces failures on the same socket. No flush
// runs on the dispatch path. Even an unknown writer leaves an obligation.
func ShadowPublishFailed(ctx context.Context, barrier messaging.PublishBarrier) {
	c, ok := ctx.Value(shadowClaimKey{}).(*shadowCount)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending = make(map[messaging.PublishBarrier]struct{})
	}
	c.pending[barrier] = struct{}{}
}

// No transaction spans a broker round trip. Only the probe may outlive
// the budget if NATS blocks on its connection mutex.
func (s *shadowSender) drained(ctx context.Context, c *shadowCount) error {
	blocked := unresolvedBoot(s.boot.BootID)
	if !c.mu.TryLock() {
		return blocked
	}
	defer c.mu.Unlock()
	if len(c.pending) > 0 {
		// Look for permanent failures first, even when another socket
		// is still reconnecting. An abandoned probe owns only its copy.
		pending := maps.Clone(c.pending)
		probe, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			restart := fmt.Errorf("%w: its broker connection was replaced around a failed publish, so it cannot confirm that publish. "+
				"Restarting pod %s stops the sender but keeps this record, which then needs a check at the broker that the old connection is gone", blocked, s.boot.PodName)
			for barrier := range pending {
				if barrier.Unprovable() {
					done <- restart
					return
				}
			}
			for barrier := range pending {
				if barrier.Clear(probe) {
					delete(pending, barrier)
				} else if barrier.Unprovable() {
					done <- restart
					return
				}
			}
			done <- nil
		}()
		select {
		case err := <-done:
			c.pending = pending
			if err != nil {
				return err
			}
		case <-probe.Done():
			return blocked
		}
	}
	if c.open != 0 || len(c.pending) != 0 {
		return blocked
	}
	return nil
}

// ErrShadowBootRemains means that every send is accounted for, but the row could not be removed.
var ErrShadowBootRemains = errors.New("the command boot could not be removed")

const shadowRemovalAttempt = time.Second

// StopShadowSends runs after every claimer has been joined, or when startup failed.
// Close entry before inspecting any count. A send that stays unproven after a second leaves
// the whole row, which is right. Otherwise the row must go, and that is tried until ctx ends.
func (api *Api) StopShadowSends(ctx context.Context) error {
	return api.stopShadowSends(ctx, control.Enforced)
}

func (api *Api) stopShadowSends(ctx context.Context, track bool) error {
	s := api.shadow
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	if s.boot.BootID == "" {
		return nil
	}
	drain, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// One tenant's unproven send keeps the row, but must not leave another
	// tenant's attempts unended: each is drained again before it is ended.
	var undrained error
	s.tenants.Range(func(_, value any) bool {
		if err := s.drained(drain, value.(*shadowCount)); err != nil && undrained == nil {
			undrained = err
		}
		return drain.Err() == nil
	})
	if drain.Err() != nil {
		return cmp.Or(undrained, drain.Err())
	}
	if track {
		for group, db := range api.RDB.EvidenceStores() {
			if err := api.finishShard(ctx, group, db, nil); err != nil {
				return errors.Join(undrained, err)
			}
		}
	}
	if undrained != nil {
		return undrained
	}
	var err error
	for {
		attempt, cancel := context.WithTimeout(ctx, shadowRemovalAttempt)
		db := api.RDB.Database.WithContext(attempt)
		if track {
			if blocked := checkShadowDispatches(db, s.boot.BootID); blocked != nil {
				cancel()
				return blocked
			}
		}
		err = deleteShadowBoot(db, s.boot.BootID)
		cancel()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %s: %w", ErrShadowBootRemains, s.boot.BootID, err)
		case <-time.After(shadowRemovalAttempt / 10):
		}
	}
}

func deleteShadowBoot(db *gorm.DB, id string) error {
	return db.Where("boot_id = ?", id).Delete(&shadowBoot{}).Error
}

// undoShadowBoot removes a row whose insert may not have committed yet. A plain delete would
// miss it. Inserting the same key first waits for that transaction to end, either way.
func undoShadowBoot(db *gorm.DB, row shadowBoot) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		return deleteShadowBoot(tx, row.BootID)
	})
}

// Read the registry after the tenant's stage is visible. A later boot must
// commit its insert before it can claim, so its UPDATE will see that stage.
func (api *Api) shadowBoots(ctx context.Context) ([]controljournal.ShadowBoot, error) {
	var boots []controljournal.ShadowBoot
	err := api.RDB.Database.WithContext(ctx).Model(&shadowBoot{}).Order("boot_id").Find(&boots).Error
	return boots, err
}

func (api *Api) shadowClear(ctx context.Context, cleared []string) error {
	boots, err := api.shadowBoots(ctx)
	if err != nil {
		return errors.Join(errControlDeferred, err)
	}
	answers := make(map[string]bool, len(cleared))
	for _, id := range cleared {
		answers[id] = true
	}
	for _, boot := range boots {
		if !answers[boot.BootID] {
			return unresolvedBoot(boot.BootID)
		}
	}
	return nil
}
