// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"gorm.io/gorm"
)

// The instance registry lives in the primary database even for a routed
// tenant. A crash leaves a row blocking every tenant. There is no expiry.
type shadowBoot struct {
	controljournal.ShadowBoot
	NodeName, Release, ProcessKeyID string
	StartedAt                       time.Time
}

func (shadowBoot) TableName() string { return "command_shadow_boots" }
func (shadowBoot) AuditExempt() bool { return true }

type shadowSender struct {
	mu       sync.RWMutex
	boot     controljournal.ShadowBoot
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
	result := db.Create(&row)
	if result.Error != nil || result.RowsAffected != 1 {
		// The insert can commit even though its answer was lost. This process never opens
		// admission now, so the row would only stand for sends that cannot have happened.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if err := deleteShadowBoot(api.RDB.Database.WithContext(undo), id); err != nil {
			result.Error = errors.Join(result.Error, err)
		}
		return fmt.Errorf("register command boot %s: %w", id, errors.Join(errControlDeferred, result.Error))
	}
	// Only a committed insert can open admission.
	api.shadow.mu.Lock()
	defer api.shadow.mu.Unlock()
	api.shadow.boot = row.ShadowBoot
	return nil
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

// StopShadowSends runs after every claimer has been joined, or when startup failed.
// Close entry before inspecting any count. A timeout leaves the whole row.
func (api *Api) StopShadowSends(ctx context.Context) error {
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
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var err error
	s.tenants.Range(func(_, value any) bool {
		err = s.drained(ctx, value.(*shadowCount))
		return err == nil && ctx.Err() == nil
	})
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return deleteShadowBoot(api.RDB.Database.WithContext(ctx), s.boot.BootID)
}

func deleteShadowBoot(db *gorm.DB, id string) error {
	return db.Where("boot_id = ?", id).Delete(&shadowBoot{}).Error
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
