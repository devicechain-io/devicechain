// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// ErrNoPending is a definite absence: no downlink awaiting an acknowledgement matches. Any other
// error from a PendingStore is a transient fault.
var ErrNoPending = errors.New("lpwan: no pending downlink matches")

// Pending is a CONFIRMED downlink the network server accepted and the device has not yet
// acknowledged. It is the only memory of the downlink: the command itself is SENT in
// command-delivery, and settles when this record's report (or deadline) answers it.
type Pending struct {
	ID     uint
	Tenant string
	// Integration is the inbound integration the downlink was sent through. A report only matches
	// a downlink from the integration its token proved.
	Integration string
	// DeviceToken is the command's device (the command-responses subject names it).
	DeviceToken string
	// DevEUI is the device the downlink was queued for, canonical upper-case hex (ChirpStack). Empty
	// for a downlink whose device is named by DeviceRef.
	DevEUI string
	// DeviceRef is the device as the network server names it when a DevEUI does not (The Things Stack:
	// "<application id>/<device id>"). Empty for ChirpStack. When set, a report must name it.
	DeviceRef string
	// CommandToken and DispatchNonce are the command and the CLAIM's nonce: command-delivery
	// refuses an answer that does not quote it.
	CommandToken  string
	DispatchNonce string
	// QueueItemID is the network server's id for the queued downlink.
	QueueItemID string
	// DeadlineAt bounds the wait for an acknowledgement. Once confirmed, the
	// downlink no longer expires and is retried until its answer is published.
	DeadlineAt time.Time
	// TransmittedAt is when a gateway accepted the frame for transmission (a txack), if one was
	// reported.
	TransmittedAt *time.Time
	// AckFrameCounter is set only by a verified positive device acknowledgement.
	// It survives lease expiry so another replica can repeat the same answer.
	AckFrameCounter *int64
	// Unsent records a proven pre-transmission drop awaiting publication.
	Unsent bool
}

// SettleLease is how long a settler (a report or the deadline sweep) holds a record while it
// answers the command. It is shorter than the report stream's redelivery wait (60 s), so a report
// whose answer failed can claim the record again when it redelivers, and it bounds how long a
// settler that died mid-answer blocks the record.
const SettleLease = 45 * time.Second

// PendingStore holds the downlinks awaiting an acknowledgement.
type PendingStore interface {
	// Add records a pending downlink. The (tenant, queue item id) pair is unique.
	Add(ctx context.Context, p Pending) error
	// Lookup returns the pending downlink with the queue item id, or ErrNoPending.
	Lookup(ctx context.Context, tenant, queueItemID string) (*Pending, error)
	// MarkTransmitted records the gateway's acceptance of the frame, keeping the first.
	MarkTransmitted(ctx context.Context, tenant string, id uint, at time.Time) error
	// Claim takes the record's settle lease for lease from now, reporting whether this caller got it.
	// Exactly one of a report and the deadline sweep settles a record, so the command is never
	// answered both SUCCESSFUL and TIMEOUT: whoever claims first publishes its outcome, and the
	// other leaves the record alone.
	// On success, atomically record the first positive ack (if supplied) and
	// refresh p.AckFrameCounter. Delete must present the returned lease token.
	Claim(ctx context.Context, p *Pending, now time.Time, lease time.Duration, ack *int64) (token time.Time, won bool, err error)
	// RecordUnsent persists a proven drop before publication, only while the
	// lease still matches and no transmission or acknowledgement intervened.
	RecordUnsent(ctx context.Context, p *Pending, token time.Time) (bool, error)
	// Delete removes a settled record, but only while the caller still holds the lease it took
	// (token): a settler overtaken after its lease expired deletes nothing. Deleting one already gone
	// is not an error.
	Delete(ctx context.Context, tenant string, id uint, token time.Time) error
	// DeleteGone removes a record of a tenant that has been deleted, with no lease: nobody is left
	// to answer, so there is nothing for a lease to protect, and taking one first only fails while
	// the tenant's purge is fencing its writes. Deleting one already gone is not an error.
	DeleteGone(ctx context.Context, tenant string, id uint) error
	// Expired returns up to limit unleased records across tenants, either
	// overdue or carrying an acknowledgement that still needs publishing.
	Expired(ctx context.Context, now time.Time, limit int) ([]Pending, error)
}

// LpwanPendingAck is the table row behind Pending (lpwan_pending_acks). The migration that creates
// it declares its own snapshot (schema.lpwanPendingAck); this is the live shape. It has no
// TableName: gorm derives the name, and only a derived name takes the area's table prefix.
type LpwanPendingAck struct {
	ID        uint `gorm:"primaryKey"`
	CreatedAt time.Time
	// (tenant_id, queue_item_id) is unique: the network server's id names one downlink, and a
	// report is only ever looked up inside its own tenant.
	TenantId      string    `gorm:"not null;size:128;uniqueIndex:uix_lpwan_pending_acks_item,priority:1"`
	Integration   string    `gorm:"not null;size:128"`
	DeviceToken   string    `gorm:"not null;size:128"`
	DevEUI        string    `gorm:"column:dev_eui;not null;size:16"`
	CommandToken  string    `gorm:"not null;size:128"`
	DispatchNonce string    `gorm:"not null;size:128"`
	QueueItemID   string    `gorm:"not null;size:64;uniqueIndex:uix_lpwan_pending_acks_item,priority:2"`
	DeadlineAt    time.Time `gorm:"not null;index"`
	TransmittedAt *time.Time
	SettlingUntil *time.Time
	DeviceRef     *string `gorm:"size:256"`

	AckFrameCounter *int64
	UnsentUntil     *time.Time
}

// DBPending is the relational PendingStore.
type DBPending struct{ rdb *rdb.RdbManager }

// NewDBPending builds the store over the service database.
func NewDBPending(m *rdb.RdbManager) *DBPending { return &DBPending{rdb: m} }

func (s *DBPending) db(ctx context.Context, tenant string) *gorm.DB {
	return s.rdb.DB(core.WithTenant(ctx, tenant))
}

func fromRow(r LpwanPendingAck) Pending {
	return Pending{ID: r.ID, Tenant: r.TenantId, Integration: r.Integration, DeviceToken: r.DeviceToken,
		DevEUI: r.DevEUI, DeviceRef: deref(r.DeviceRef), CommandToken: r.CommandToken, DispatchNonce: r.DispatchNonce,
		QueueItemID: r.QueueItemID, DeadlineAt: r.DeadlineAt, TransmittedAt: r.TransmittedAt,
		AckFrameCounter: r.AckFrameCounter, Unsent: r.UnsentUntil != nil && r.AckFrameCounter == nil}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Add implements PendingStore.
func (s *DBPending) Add(ctx context.Context, p Pending) error {
	var ref *string
	if p.DeviceRef != "" {
		ref = &p.DeviceRef
	}
	row := LpwanPendingAck{TenantId: p.Tenant, Integration: p.Integration, DeviceToken: p.DeviceToken, DevEUI: p.DevEUI, DeviceRef: ref,
		CommandToken: p.CommandToken, DispatchNonce: p.DispatchNonce, QueueItemID: p.QueueItemID,
		DeadlineAt: p.DeadlineAt.UTC()}
	return s.db(ctx, p.Tenant).Create(&row).Error
}

// Lookup implements PendingStore.
func (s *DBPending) Lookup(ctx context.Context, tenant, queueItemID string) (*Pending, error) {
	var row LpwanPendingAck
	err := s.db(ctx, tenant).Where("queue_item_id = ?", queueItemID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNoPending
	}
	if err != nil {
		return nil, err
	}
	p := fromRow(row)
	return &p, nil
}

// MarkTransmitted implements PendingStore. The first report wins.
func (s *DBPending) MarkTransmitted(ctx context.Context, tenant string, id uint, at time.Time) error {
	return s.db(ctx, tenant).Model(&LpwanPendingAck{ID: id}).
		Where("id = ? AND transmitted_at IS NULL", id).
		Update("transmitted_at", at.UTC()).Error
}

// RecordUnsent moves the lease out of reach of old pods, even one that
// already listed this row for timeout. New pods use unsent_until as the
// lease and find the retry through the existing deadline index.
func (s *DBPending) RecordUnsent(ctx context.Context, p *Pending, token time.Time) (bool, error) {
	res := s.db(ctx, p.Tenant).Model(&LpwanPendingAck{ID: p.ID}).
		Where("id = ? AND settling_until = ? AND transmitted_at IS NULL AND ack_frame_counter IS NULL", p.ID, token).
		Updates(map[string]any{
			"settling_until": time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC),
			"unsent_until":   token,
			"deadline_at":    token,
		})
	return res.RowsAffected == 1, res.Error
}

// Claim implements PendingStore. The conditional update is the atomic step.
func (s *DBPending) Claim(ctx context.Context, p *Pending, now time.Time, lease time.Duration, ack *int64) (time.Time, bool, error) {
	// Microsecond precision, the database's own, so the token compares equal when it is read back.
	token := now.Add(lease).UTC().Truncate(time.Microsecond)
	row := LpwanPendingAck{ID: p.ID}
	q := s.db(ctx, p.Tenant).Model(&row).Where("id = ?", p.ID)
	updates := map[string]any{}
	if p.Unsent {
		q = q.Where("unsent_until <= ? AND ack_frame_counter IS NULL", now.UTC())
		updates["unsent_until"] = token
		updates["deadline_at"] = token
	} else {
		// Even a stale snapshot can reclaim an acknowledgement, but never
		// turn a proven drop into a timeout.
		q = q.Where("settling_until IS NULL OR settling_until <= ? OR (ack_frame_counter IS NOT NULL AND unsent_until <= ?)", now.UTC(), now.UTC())
		updates["settling_until"] = gorm.Expr("CASE WHEN ack_frame_counter IS NULL THEN ? ELSE settling_until END", token)
		updates["unsent_until"] = gorm.Expr("CASE WHEN ack_frame_counter IS NOT NULL THEN ? ELSE unsent_until END", token)
	}
	if ack != nil {
		updates["ack_frame_counter"] = gorm.Expr("COALESCE(ack_frame_counter, ?)", *ack)
		// v1.16 may have listed the row before the ack. Fence its claim
		// as well as its deadline scan. Like a proven drop, a recorded
		// ack uses the separate retry lease until publication succeeds.
		fence := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
		updates["deadline_at"] = fence
		updates["settling_until"] = fence
		updates["unsent_until"] = token
	}
	// An Expired snapshot can predate a different settler's entire lease.
	// Read back the evidence in the same statement that wins the next one.
	res := q.Clauses(clause.Returning{Columns: []clause.Column{
		{Name: "ack_frame_counter"}, {Name: "transmitted_at"},
	}}).Updates(updates)
	if res.Error == nil && res.RowsAffected == 1 {
		p.AckFrameCounter = row.AckFrameCounter
		p.TransmittedAt = row.TransmittedAt
	}
	return token, res.RowsAffected == 1, res.Error
}

// Delete implements PendingStore.
func (s *DBPending) Delete(ctx context.Context, tenant string, id uint, token time.Time) error {
	return s.db(ctx, tenant).Where("id = ? AND COALESCE(unsent_until, settling_until) = ?", id, token.UTC().Truncate(time.Microsecond)).
		Delete(&LpwanPendingAck{}).Error
}

// DeleteGone implements PendingStore.
func (s *DBPending) DeleteGone(ctx context.Context, tenant string, id uint) error {
	return s.db(ctx, tenant).Where("id = ?", id).Delete(&LpwanPendingAck{}).Error
}

// Expired implements PendingStore. It is the one cross-tenant operation: the sweep answers every
// tenant's overdue downlinks, so it runs under the system context and answers each in its own.
//
// 🔴 THE SYSTEM CONTEXT IS THE ONE BYPASS OF TENANT ISOLATION IN THIS STORE, and it covers exactly this
// read. The sweep has to find overdue rows of every tenant, and there is no per-tenant list to walk
// first. Nothing else runs under it: every row it returns is claimed, answered and deleted afterwards
// through a context built with core.WithTenant from that row's own tenant, so the predicate and the
// fail-closed check apply to each of those statements. It is declared in the isolation guard.
func (s *DBPending) Expired(ctx context.Context, now time.Time, limit int) ([]Pending, error) {
	// Keep the two index ranges separate. Acknowledgements have a far-future
	// deadline for old pods, but must not queue behind overdue timeouts.
	available := s.rdb.DB(core.WithSystemContext(ctx)).
		Where("settling_until IS NULL OR settling_until <= ? OR unsent_until <= ?", now.UTC(), now.UTC()).Session(&gorm.Session{})
	var rows []LpwanPendingAck
	if err := available.Where("ack_frame_counter IS NOT NULL").
		Order("settling_until ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	if remaining := limit - len(rows); remaining > 0 {
		var overdue []LpwanPendingAck
		if err := available.Where("deadline_at <= ? AND ack_frame_counter IS NULL", now.UTC()).
			Order("deadline_at ASC").Limit(remaining).Find(&overdue).Error; err != nil {
			return nil, err
		}
		rows = append(rows, overdue...)
	}
	out := make([]Pending, len(rows))
	for i, r := range rows {
		out[i] = fromRow(r)
	}
	return out, nil
}
