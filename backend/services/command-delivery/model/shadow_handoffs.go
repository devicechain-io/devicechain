// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// One durable obligation covers every send by this process for a tenant.
// Only this boot can attest to its local zero. A crash, even between sends,
// leaves the obligation for independent fencing. So does a live boot whose broker
// connection was replaced around a failed publish: it can never prove that publish
// left the old socket (see messaging.PublishBarrier). There is no expiry.
type shadowBoot struct {
	TenantId  string    `gorm:"primaryKey"`
	BootID    string    `gorm:"primaryKey"`
	CreatedAt time.Time // Diagnostic only. Age is never evidence of wire exit.
}

func (shadowBoot) TableName() string { return "command_shadow_boots" }
func (shadowBoot) AuditExempt() bool { return true }

type shadowSender struct {
	boot    string
	tenants sync.Map // tenant -> *shadowCount
}

func newShadowSender() *shadowSender {
	id := uuid.NewString()
	if pod := os.Getenv("DC_POD_UID"); pod != "" {
		id = pod + "/" + id
	}
	return &shadowSender{boot: id}
}

type shadowCount struct {
	mu         sync.Mutex
	registered bool
	open       int
	pending    map[messaging.PublishBarrier]struct{}
}

func (s *shadowSender) count(tenant string) *shadowCount {
	if c, ok := s.tenants.Load(tenant); ok {
		return c.(*shadowCount)
	}
	c, _ := s.tenants.LoadOrStore(tenant, &shadowCount{})
	return c.(*shadowCount)
}

type shadowClaimKey struct{}

// EnterShadowSend runs before MarkSent. Registration and local closure take
// the tenant mutex before any SQL locks. Neither spans a claim or a wire call.
func (api *Api) EnterShadowSend(ctx context.Context) (context.Context, func(), error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || api.shadow == nil {
		return ctx, nil, errControlDeferred
	}
	c := api.shadow.count(tenant)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.registered {
		if err := api.registerShadow(ctx, tenant); err != nil {
			return ctx, nil, err
		}
		c.registered = true
	}
	c.open++
	return context.WithValue(ctx, shadowClaimKey{}, c), c.leave, nil
}

// Called under the tenant mutex, including when repairing a purged row.
func (api *Api) registerShadow(ctx context.Context, tenant string) error {
	db := api.RDB.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return errControlDeferred
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec(sharedOwnerFence, tenant).Error; err != nil {
				return err
			}
		}
		var staged int64
		if err := tx.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant).Count(&staged).Error; err != nil || staged != 0 {
			return errors.Join(errControlDeferred, err)
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&shadowBoot{TenantId: tenant, BootID: api.shadow.boot}).Error
	}, opts)
}

// Ordinary contention leaves the cache alone. Only a missing registration
// permits a retry, and registration checks the stage under the owner fence.
func (api *Api) repairShadowRegistration(ctx context.Context, c *shadowCount) (bool, error) {
	tenant, _ := core.TenantFromContext(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	var rows int64
	err := api.RDB.DB(ctx).Model(&shadowBoot{}).Where("tenant_id = ? AND boot_id = ?", tenant, api.shadow.boot).Count(&rows).Error
	if err != nil || rows != 0 {
		return false, err
	}
	err = api.registerShadow(ctx, tenant)
	c.registered = err == nil
	return c.registered, err
}

func (c *shadowCount) leave() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open--
}

// An old registration cannot authorize a claim after purge and recreation.
// The owner guard fences a stage on another replica in this same UPDATE.
func (api *Api) shadowClaim(ctx context.Context, claim *gorm.DB) *gorm.DB {
	if _, ok := ctx.Value(shadowClaimKey{}).(*shadowCount); !ok {
		return claim
	}
	tenant, _ := core.TenantFromContext(ctx)
	return claim.Where("EXISTS (SELECT 1 FROM command_shadow_boots WHERE tenant_id = ? AND boot_id = ?)", tenant, api.shadow.boot)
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

// The tenant mutex excludes new entries through withdrawal. No SQL lock
// is held during a round trip. A failed proof leaves the boot unresolved, and
// a barrier whose socket is gone fails every time, for the life of this boot.
func (c *shadowCount) drained(ctx context.Context) bool {
	if c.open != 0 {
		return false
	}
	for barrier := range c.pending {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		// NATS can block on its connection mutex before checking the
		// context. Only the probe may outlive the cleanup budget.
		done := make(chan bool, 1)
		go func() { done <- barrier.Clear(probe) }()
		select {
		case clear := <-done:
			cancel()
			if !clear {
				return false
			}
		case <-probe.Done():
			cancel()
			return false
		}
		delete(c.pending, barrier)
	}
	return true
}

func (s *shadowSender) withdraw(db *gorm.DB, tenant string) error {
	return db.Where("tenant_id = ? AND boot_id = ?", tenant, s.boot).Delete(&shadowBoot{}).Error
}

func shadowClear(tx *gorm.DB, tenant string) error {
	var pending shadowBoot
	result := tx.Select("boot_id").Where("tenant_id = ?", tenant).Order("boot_id").Limit(1).Find(&pending)
	if result.Error != nil {
		return errors.Join(errControlDeferred, result.Error)
	}
	if result.RowsAffected != 0 {
		return unresolvedBoot(pending.BootID)
	}
	return nil
}

// StopShadowSends runs after the processor has joined its publishers.
func (api *Api) StopShadowSends(ctx context.Context) error {
	if api.shadow == nil {
		return nil
	}
	// Reserve the rest of teardown for GraphQL, NATS and the database.
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var tenants []string
	api.shadow.tenants.Range(func(key, _ any) bool {
		tenants = append(tenants, key.(string))
		return ctx.Err() == nil
	})
	_, err := core.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
		c := api.shadow.count(tenant)
		if !c.mu.TryLock() {
			return unresolvedBoot(api.shadow.boot)
		}
		defer c.mu.Unlock()
		c.registered = false
		if !c.drained(ctx) {
			return unresolvedBoot(api.shadow.boot)
		}
		return api.shadow.withdraw(api.RDB.DB(ctx), tenant)
	})
	return err
}
