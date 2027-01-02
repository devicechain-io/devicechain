// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Worker runs one instance delivery per pass. Supply the stable instance
// incarnation and a bounded instance pool when registering the periodic task.
type Worker struct {
	Manager
	Incarnation string
	clock       func() time.Time
	send        func(context.Context, Destination, []string, string, []byte) error
}

func (w Worker) now() time.Time {
	if w.clock != nil {
		return w.clock()
	}
	return time.Now()
}

func (w Worker) Pass(ctx context.Context) error {
	if _, tenant := core.TenantFromContext(ctx); tenant || !core.IsSystemContext(ctx) || w.Incarnation == "" {
		return ErrBatch
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	db := &rdb.RdbManager{Database: w.DB}
	var a *attempt
	err := db.SingletonPassSession(ctx, "user-management.audit-stream.delivery", func(pinned *gorm.DB) error {
		var err error
		a, err = w.claim(pinned)
		return err
	})
	if err != nil || a == nil {
		return err
	}
	return w.deliver(ctx, a)
}

func (w Worker) deliver(ctx context.Context, a *attempt) error {
	err := w.transmit(ctx, a)
	// Even shutdown or a timed-out attempt should record its retry. A crash
	// or unavailable database leaves the original lease as the recovery timer.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), attemptTimeout)
	defer cancel()
	if e := w.finish(w.DB.WithContext(save), a, err); e != nil {
		return e
	}
	return err
}

func (w Worker) transmit(ctx context.Context, a *attempt) error {
	body, err := a.Encode(ctx, &rdb.RdbManager{Database: w.DB})
	if err != nil || len(body) > maxBytes {
		return ErrBatch
	}
	guard, err := a.receiver.guard()
	if err != nil {
		return err
	}
	keys, err := signingSlots(ctx, w.Store)
	if err != nil {
		return err
	}
	// A rotation during either slot read invalidates the entire attempt.
	// Release the last connection before calling the receiver.
	db := w.DB.WithContext(ctx)
	var current bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM audit_stream_state WHERE "+authority+")",
		a.args(db, w.now)...).Row().Scan(&current); err != nil {
		return err
	}
	if !current {
		return ErrStale
	}
	id := fmt.Sprintf("%s-%d", a.Incarnation, a.sequence)
	if w.send != nil {
		return w.send(ctx, a.receiver, keys, id, body)
	}
	return NewSender(guard).SendAttempt(ctx, a.receiver.URL, keys, id, body)
}
