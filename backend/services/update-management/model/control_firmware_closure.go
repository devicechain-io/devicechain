// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

// A tenant that enforces claims has no firmware route through the claim checks, so
// firmware updates are closed for it instead. While a record is CLOSED the shared
// issuer check (admitLocked) refuses every new assignment, rollout step, publication
// and download with UPDATE_CONTROL_DEFERRED, which callers retry: a running rollout or
// bulk line keeps its pending devices and fails none of them.
//
// Close and every admission take the same per-tenant advisory lock, Close exclusively,
// so no update or ticket can appear between its count and its commit.
const (
	FirmwareOpen   = "OPEN"
	FirmwareClosed = "CLOSED"
)

// FirmwareClosure is one tenant's record. It is evidence only while CLOSED, not
// Withdrawn and bound to the tenant's current placement and incarnation.
type FirmwareClosure struct {
	TenantId                                     string `gorm:"primaryKey"`
	State                                        string
	Withdrawn                                    bool
	Generation                                   int64
	PlacementGroup, PlacementEpoch, ErasureEpoch int64
	ClosedAt                                     time.Time
	ReopenedAt                                   *time.Time
	Actor, Reason                                string
}

func (FirmwareClosure) TableName() string { return "control_firmware_closures" }
func (FirmwareClosure) AuditExempt() bool { return true }

func (r FirmwareClosure) boundTo(k issuerScope) bool {
	return r.PlacementGroup == int64(k.PlacementGroup) && r.PlacementEpoch == k.PlacementEpoch && r.ErasureEpoch == k.ErasureEpoch
}

// ErrFirmwareClosureUnavailable is a build or installation that does not check the
// record, where closing would refuse nothing.
var ErrFirmwareClosureUnavailable = errors.New("closing firmware updates is not available in this build")

// ErrFirmwareReopenFenced is a reopen while the tenant's policy is not SHADOW. The
// record still refuses and is no longer evidence; closing again restores it.
var ErrFirmwareReopenFenced = errors.New("firmware updates stay closed until both the requested and the effective control policy are SHADOW")

// FirmwareDrainingError is a close refused because firmware work is still under way.
type FirmwareDrainingError struct{ Updates, Downloads int64 }

func (e *FirmwareDrainingError) Error() string {
	return fmt.Sprintf("firmware updates cannot be closed: %d unfinished updates and %d open downloads "+
		"(a download left by a stopped process is cleared when close is retried %s after first seeing it)",
		e.Updates, e.Downloads, cj.IssuerDownloadDrainWindow)
}

// CloseFirmware starts refusing firmware work for the context's tenant. It succeeds
// only with no unfinished update and no open download; there is no closing state.
func (api *Api) CloseFirmware(ctx context.Context, actor, reason string) (FirmwareClosure, error) {
	var refused *FirmwareDrainingError
	row, err := api.changeFirmware(ctx, actor, reason, func(tx *gorm.DB, row *FirmwareClosure, now time.Time, k issuerScope) error {
		if row.State == FirmwareClosed && !row.Withdrawn && row.boundTo(k) {
			return nil
		}
		var n FirmwareDrainingError
		// An UNKNOWN attempt is unfinished until abandoned. A replaced unit's attempt is over.
		if err := tx.Model(&UpdateAttempt{}).Where("tenant_id = ? AND state NOT IN ? AND NOT (failure_platform AND failure_code = ?)",
			k.TenantId, terminalAttemptStates(), CodeDeviceReplaced).Count(&n.Updates).Error; err != nil {
			return err
		}
		var err error
		if n.Downloads, err = api.reapClosureDownloads(tx, k.TenantId); err != nil {
			return err
		}
		if n.Updates != 0 || n.Downloads != 0 {
			refused = &n // Return nil so that the removal of expired tickets commits.
			return nil
		}
		*row = FirmwareClosure{TenantId: k.TenantId, State: FirmwareClosed, Generation: row.Generation + 1,
			PlacementGroup: int64(k.PlacementGroup), PlacementEpoch: k.PlacementEpoch, ErasureEpoch: k.ErasureEpoch,
			ClosedAt: now, Actor: actor, Reason: reason}
		return tx.Save(row).Error
	})
	if err == nil && refused != nil {
		return row, refused
	}
	return row, err
}

type closureTickets struct {
	db     any
	tenant string
}

// closureDownloadSeen is when this process first saw each download ticket that blocked
// a close. A ticket has no creation time, and a process that stopped mid-download
// never removes it.
var closureDownloadSeen sync.Map

// reapClosureDownloads removes tickets this process has watched for longer than any
// download may run, and counts the rest. The caller holds the exclusive tenant lock.
func (api *Api) reapClosureDownloads(tx *gorm.DB, tenant string) (int64, error) {
	var ids []string
	if err := issuerDownloads(tx, tenant).Pluck("work_id", &ids).Error; err != nil {
		return 0, err
	}
	key := closureTickets{api.RDB, tenant}
	prior, _ := closureDownloadSeen.Load(key)
	seen, _ := prior.(map[string]time.Time)
	next := make(map[string]time.Time, len(ids))
	for _, id := range ids {
		first, ok := seen[id]
		if !ok {
			first = time.Now()
		}
		if time.Since(first) < cj.IssuerDownloadDrainWindow {
			next[id] = first
			continue
		}
		if err := issuerDownloads(tx, tenant).Where("work_id = ?", id).Delete(&issuerWork{}).Error; err != nil {
			return 0, err
		}
	}
	closureDownloadSeen.Store(key, next)
	return int64(len(next)), nil
}

// ReopenFirmware lifts the refusal. It first commits that the record is no longer
// evidence while it still refuses, so no activation can rest on it, then reads the
// policy again and opens only if the tenant is wholly in SHADOW.
func (api *Api) ReopenFirmware(ctx context.Context, actor, reason string) (FirmwareClosure, error) {
	row, err := api.changeFirmware(ctx, actor, reason, func(tx *gorm.DB, row *FirmwareClosure, _ time.Time, _ issuerScope) error {
		if row.State != FirmwareClosed || row.Withdrawn {
			return nil
		}
		row.Withdrawn = true
		return tx.Save(row).Error
	})
	if err != nil || row.State != FirmwareClosed {
		return row, err
	}
	if api.controlPolicy == nil {
		return row, errUpdateDeferred
	}
	read, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	p, err := api.controlPolicy(read, row.TenantId)
	if err != nil || p.TenantId != row.TenantId {
		return row, errors.Join(errUpdateDeferred, err)
	}
	if p.Requested != control.ModeShadow || p.Effective != control.ModeShadow {
		return row, ErrFirmwareReopenFenced
	}
	generation := row.Generation
	return api.changeFirmware(ctx, actor, reason, func(tx *gorm.DB, row *FirmwareClosure, now time.Time, _ issuerScope) error {
		// A close since the withdrawal started a new generation, which stands.
		if row.State != FirmwareClosed || !row.Withdrawn || row.Generation != generation {
			return errUpdateDeferred
		}
		row.State, row.ReopenedAt, row.Actor, row.Reason = FirmwareOpen, &now, actor, reason
		return tx.Save(row).Error
	})
}

// changeFirmware runs fn on the tenant's record (zero if none) under the exclusive
// tenant lock and returns the record once the transaction has committed.
func (api *Api) changeFirmware(ctx context.Context, actor, reason string,
	fn func(*gorm.DB, *FirmwareClosure, time.Time, issuerScope) error) (FirmwareClosure, error) {
	s := api.issuers()
	if !s.enabled {
		return FirmwareClosure{}, ErrFirmwareClosureUnavailable
	}
	if strings.TrimSpace(actor) == "" || len(actor) > 256 || strings.TrimSpace(reason) == "" || len(reason) > 1024 {
		return FirmwareClosure{}, errUpdateDeferred
	}
	k, err := s.capture(ctx)
	if err != nil {
		return FirmwareClosure{}, err
	}
	var row FirmwareClosure
	err = s.transaction(ctx, func(tx *gorm.DB) error {
		now, err := s.locked(tx, k, true)
		if err != nil {
			return err
		}
		if err := tx.Where("tenant_id = ?", k.TenantId).Limit(1).Find(&row).Error; err != nil {
			return err
		}
		return fn(tx, &row, now, k)
	})
	if err != nil {
		return FirmwareClosure{}, err
	}
	return row, nil
}
