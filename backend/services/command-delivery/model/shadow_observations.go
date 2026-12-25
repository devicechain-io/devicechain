// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	shadowLookWait      = time.Minute
	shadowLookBudget    = 30 * time.Second
	shadowBrokerChanged = "BROKER_CHANGED"
)

// One row per boot. OBSERVED is the clearance audit, retained independently
// of registration. BROKER_CHANGED preserves an unresolved registration. A
// failed look consumes its ID.
type shadowObservation struct {
	BootID                      string `gorm:"primaryKey"`
	Registration, State, LookID string
	BeganAt                     time.Time
	FirstAt                     *time.Time
	FirstLook                   string
	ObservedAt                  *time.Time
	SecondLook                  string
}

func (shadowObservation) TableName() string { return "command_shadow_observations" }
func (shadowObservation) AuditExempt() bool { return true }

// The command owner exposes neither operation to a tenant. Only an
// authenticated operator census may drive these two short transactions.
// No transaction or lock spans a Kubernetes or broker call.
type shadowReview struct {
	db           *gorm.DB         // primary, never routed
	fixtureClock func() time.Time // SQLite only
}

var (
	errReviewChanged = errors.New("boot or observation changed, start a fresh census")
	errReviewGone    = errors.New("this boot is no longer registered, so there is nothing to clear")
	errReviewBrokers = errors.New("broker membership differs from the publisher's registration")
)

// Serialize replicas on the registration itself, including the first
// concurrent insert into the observation table. LockPinned takes uint IDs.
func (s shadowReview) locked(ctx context.Context, id string, apply func(*gorm.DB, shadowBoot, *shadowObservation, time.Time) error) error {
	if _, nested := s.db.Statement.ConnPool.(gorm.TxCommitter); nested || id == "" {
		return errReviewChanged
	}
	var opts []*sql.TxOptions
	if s.db.Dialector.Name() == "postgres" {
		// A publisher may commit an obligation while we wait for its registry
		// lock. The subsequent attempt read must see that commit.
		opts = append(opts, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var boot shadowBoot
		row := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("boot_id = ?", id).Limit(1).Find(&boot)
		if row.Error != nil {
			return row.Error
		}
		var record shadowObservation
		if err := tx.Where("boot_id = ?", id).Limit(1).Find(&record).Error; err != nil {
			return err
		}
		if row.RowsAffected == 0 {
			if record.State == "OBSERVED" {
				return nil // lost final answer
			}
			return errReviewGone
		}
		var pin shadowPublisher
		res := tx.Where("boot_id = ? AND pod_uid = ?", id, boot.PodUID).Limit(1).Find(&pin)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 || !pin.Complete() {
			return errors.New("publisher registration lacks a verified container binding")
		}
		var brokers shadowBrokers
		if err := tx.Where("boot_id = ?", id).Take(&brokers).Error; err != nil {
			return errors.Join(errors.New("publisher registration lacks a broker pin"), err)
		}
		if !brokers.Generation.Valid() {
			return errors.New("publisher registration has an invalid broker pin")
		}
		boot.Registered = pin.PublisherIdentity
		boot.Registered.Brokers = brokers.Generation
		boot.Registered.ContainerStartedAt = boot.Registered.ContainerStartedAt.UTC()
		boot.Registered.ProcessStartedAt = boot.Registered.ProcessStartedAt.UTC()
		boot.StartedAt = boot.StartedAt.UTC()
		raw, err := json.Marshal(boot)
		if err != nil {
			return err
		}
		fresh := record.BootID == ""
		switch {
		case fresh:
			record.BootID, record.Registration = id, string(raw)
		case record.State == shadowBrokerChanged:
			return errReviewBrokers
		case record.State == "OBSERVED":
			return errReviewChanged
		case record.decided():
			return errBootDecided
		case record.Registration != string(raw):
			// Another release can describe the same row differently, so this must
			// not be final. Start again: begin opens a new pair, finish refuses.
			record.Registration, record.State, record.LookID = string(raw), "RETRY", ""
			record.FirstAt, record.FirstLook = nil, ""
		}
		now, err := rdb.WallNow(tx, s.fixtureClock)
		if err != nil {
			return err
		}
		if err := apply(tx, boot, &record, now.UTC()); err != nil {
			return err
		}
		var write *gorm.DB
		if fresh {
			write = tx.Create(&record)
		} else {
			write = tx.Model(&record).Select("*").Updates(&record)
		}
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return errReviewChanged
		}
		return nil
	}, opts...)
}

func (s shadowReview) begin(ctx context.Context, id string) (cj.ShadowLook, error) {
	var look cj.ShadowLook
	err := s.locked(ctx, id, func(tx *gorm.DB, b shadowBoot, r *shadowObservation, now time.Time) error {
		if b.PodUID == "" || b.PodName == "" || b.NodeName == "" || b.ProcessKeyID != id || b.StartedAt.IsZero() {
			return errors.New("incomplete registration, check the command pod's identity and node settings")
		}
		if r.State == "CHECKING" {
			if now.Before(r.BeganAt.Add(shadowLookBudget)) {
				return errors.New("another census is in progress, retry after 30 seconds")
			}
			// Its answer was lost, possibly after a reconnect was seen.
			r.FirstAt, r.FirstLook = nil, ""
		}
		r.State, r.LookID, r.BeganAt = "CHECKING", uuid.NewString(), now
		// Only clearance and an operator's decision leave an audit. A reviewed
		// process that removed its own registration needs none, and nothing else
		// would drop its record.
		gone := tx.Where("state NOT IN ?", []string{"OBSERVED", shadowDecided, shadowAssumed}).
			Where("boot_id NOT IN (?)", tx.Model(&shadowBoot{}).Select("boot_id")).Delete(&shadowObservation{})
		if gone.Error != nil {
			return gone.Error
		}
		look = cj.ShadowLook{ShadowBoot: b.ShadowBoot, NodeName: b.NodeName, Registered: b.Registered, LookID: r.LookID}
		return nil
	})
	if err != nil {
		return cj.ShadowLook{}, err
	}
	return look, nil // empty after an already recorded clearance
}

func checkShadowLook(look cj.ShadowLook, e cj.ShadowCensusObservation) error {
	if e.ShadowLook != look {
		return errors.New("missing or stale pod inventory, check census permissions and repeat")
	}
	if !look.Registered.Complete() || !e.NodeReady || e.NodeRenewedAt.IsZero() || e.NodeUID != look.Registered.NodeUID {
		return fmt.Errorf("confirm node %s is reachable and Ready and the census can read it", look.NodeName)
	}
	switch e.PodState {
	case "UID_ABSENT":
		return errors.New("pod absence needs authenticated runtime confirmation from the original node")
	case "POD_TERMINATED":
		if e.ContainerID != look.Registered.ContainerID || !e.ContainerStartedAt.Equal(look.Registered.ContainerStartedAt) || e.LiveKeyID != "" {
			return errors.New("verify termination of the command container and repeat the pod census")
		}
		if e.EndedKeyID != look.BootID {
			return errors.New("the container that ended did not leave this publisher's process key, so its end cannot be attributed to it")
		}
		if !look.Registered.Ended(e.ContainerFinishedAt) {
			return errors.New("this termination is not later than the start of the registered process, so it can belong to the container before it: wait for a verified restart")
		}
	case "RESTARTED":
		if e.Restarts < 1 || e.ContainerID == look.Registered.ContainerID || !e.ContainerStartedAt.After(look.Registered.ContainerStartedAt) || !e.ContainerStartedAt.After(look.Registered.ProcessStartedAt) || e.ContainerID == "" || e.LiveKeyID == "" || e.LiveKeyID == look.BootID {
			return errors.New("verify a different process key in the restarted container or wait for pod termination")
		}
	default:
		return fmt.Errorf("pod %s may still be publishing, wait for termination or a verified restart", look.PodName)
	}
	if e.StatefulSetUID == "" || e.Replicas < 1 || len(e.BrokerPods) != e.Replicas {
		return errors.New("check access to the dc-nats StatefulSet and wait for all expected pods")
	}
	if err := e.Broker.Check(look, e.BrokerPods); err != nil {
		return err
	}
	// Two matching inventories can both be from a replacement roster. Each
	// look must name the StatefulSet and every ordinal from registration.
	var registered cj.BrokerGeneration
	if json.Unmarshal([]byte(look.Registered.Brokers), &registered) != nil ||
		registered.StatefulSetUID != e.StatefulSetUID || len(registered.Ordinals) != e.Replicas {
		return errReviewBrokers
	}
	for i, ordinal := range registered.Ordinals {
		server := e.Broker.Servers[fmt.Sprintf("dc-nats-%d", i)]
		if server.PodUID != ordinal.PodUID || server.ID != ordinal.ServerID {
			return errReviewBrokers
		}
	}
	return nil
}

// sendsRemain means that both looks are clean and that only the boot's own
// unresolved sends keep its registration. The digest covers both looks.
type sendsRemain struct {
	error
	looks h.Digest
}

func (e sendsRemain) Unwrap() error { return e.error }

// endStoppedSends ends every send this boot left open, batch by batch, in every
// tenant and incarnation. The caller holds evidence or a recorded decision that
// nothing more can leave the boot. The boot stays fenced and registered until
// all of them have ended, so after a crash or an error the same call continues.
// An error, errControlDeferred included, means try again, never done.
func (api *Api) endStoppedSends(ctx context.Context, boot cj.ShadowBoot, stopped stoppedBoot) error {
	store := api.Dispatch
	if store == nil {
		store = &DispatchStore{API: api}
	}
	var failed error
	last := ""
	for after := ""; ; {
		var r dispatchReservation
		found := unresolvedStates(api.RDB.Database.WithContext(core.WithSystemContext(ctx))).
			Where("tenant_id > ? AND attempt::jsonb #>> '{Holder,BootID}' = ?", after, boot.BootID).
			Order("tenant_id, incarnation, command_id").Limit(1).Find(&r)
		if found.Error != nil || found.RowsAffected == 0 {
			return errors.Join(failed, found.Error)
		}
		holder, b := r.Attempt.Holder, r.Attempt.Request.Binding
		b.Activation.Tenant, b.Incarnation = r.TenantId, r.Incarnation // a SHADOW send has no binding
		err := errReviewChanged
		// The first send of a batch comes back only if that batch did not end it.
		if holder.PodUID == boot.PodUID && r.ReservationID != last {
			stopped.holder = holder
			_, err = store.endDispatches(core.WithTenant(ctx, r.TenantId), b, stopped)
		}
		last = r.ReservationID
		if err != nil {
			// One tenant must not keep the others waiting.
			failed, after = errors.Join(failed, fmt.Errorf("tenant %s: %w", r.TenantId, err)), r.TenantId
		}
	}
}

const publisherReviewPage = 100

// ReviewPublisher runs one step for user-management, over the owner listener.
// Nothing here reads the cluster or the broker, and no step sends a command.
func (api *Api) ReviewPublisher(ctx context.Context, q cj.PublisherReview) (cj.PublisherReviewed, error) {
	var out cj.PublisherReviewed
	// Unresolved sends are read in the store that holds the registry. With a
	// second store some could be missed, so it is refused.
	if !api.checksControl() || api.RDB.ShardingEnabled() {
		return out, errControlDeferred
	}
	s := shadowReview{db: api.RDB.Database}
	var err error
	switch {
	case q.Inspect != "":
		out.Blocked, err = api.inspectPublisher(ctx, q.Instance, q.Inspect)
	case q.Decide != nil:
		out.Decided, err = api.decidePublisher(ctx, q.Decided, q.Decide)
	case q.Finish != nil:
		err = s.finish(ctx, q.Finish.ShadowLook, *q.Finish)
		if remain := (sendsRemain{}); errors.As(err, &remain) {
			if err = api.endStoppedSends(ctx, q.Finish.ShadowBoot, stoppedBoot{digest: remain.looks}); err == nil {
				err = s.finish(ctx, q.Finish.ShadowLook, *q.Finish)
			}
		}
	case q.Begin != "":
		var look cj.ShadowLook
		if look, err = s.begin(ctx, q.Begin); err == nil && look.LookID != "" {
			out.Look = &look
		}
	default:
		// A row without a pod can never be reviewed, and must not hide the rest.
		err = s.db.WithContext(ctx).Model(&shadowBoot{}).Where("boot_id > ? AND pod_name <> '' AND pod_uid <> ''", q.After).
			Order("boot_id").Limit(publisherReviewPage).Find(&out.Boots).Error
		if len(out.Boots) == 0 {
			out.Boots = nil // the signed form omits an empty list, and refuses one that is not nil
		}
	}
	if err != nil {
		log.Info().Err(err).Msg("Publisher review step refused")
	}
	return out, err
}

// Supply an empty observation on read failure. A timeout or crash before
// finish leaves CHECKING, which also invalidates the first look on retry.
func (s shadowReview) finish(ctx context.Context, look cj.ShadowLook, e cj.ShadowCensusObservation) error {
	var blocked error
	err := s.locked(ctx, look.BootID, func(tx *gorm.DB, b shadowBoot, r *shadowObservation, _ time.Time) error {
		if r.State != "CHECKING" || r.LookID != look.LookID || look.ShadowBoot != b.ShadowBoot || look.Registered != b.Registered || look.NodeName != b.NodeName {
			return errReviewChanged
		}
		blocked = checkShadowLook(look, e)
		if blocked == nil && e.PodState == "RESTARTED" {
			// A verified current process must itself have registered on
			// this pod. An old row from a different UID cannot stand in.
			var matches int64
			if err := tx.Model(&shadowBoot{}).
				Where("boot_id = ? AND process_key_id = ? AND pod_uid = ? AND pod_name = ? AND node_name = ?",
					e.LiveKeyID, e.LiveKeyID, b.PodUID, b.PodName, b.NodeName).
				Where("boot_id IN (?)", tx.Model(&shadowPublisher{}).Select("boot_id").
					Where("pod_uid = ? AND node_uid = ? AND container_id = ? AND container_started_at = ?", b.PodUID, e.NodeUID, e.ContainerID, e.ContainerStartedAt)).Count(&matches).Error; err != nil {
				return err
			}
			if matches != 1 {
				blocked = errors.New("live key has no matching registration, verify the restarted pod or wait for its termination")
			}
		}
		// The checks above can have taken a while, so read the clock again.
		now, err := rdb.WallNow(tx, s.fixtureClock)
		if err != nil {
			return err
		}
		now = now.UTC()
		if now.Before(r.BeganAt) || !now.Before(r.BeganAt.Add(shadowLookBudget)) {
			blocked = errors.New("observation expired, retry the census with healthy connections")
		}
		if blocked != nil {
			r.State, r.FirstAt, r.FirstLook = "RETRY", nil, ""
			if errors.Is(blocked, errReviewBrokers) {
				// Seeing the original roster again cannot establish its continuity.
				r.State = shadowBrokerChanged
			}
			return nil // commit the reset before reporting the blocker
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		r.State = "WAITING"
		if r.FirstAt == nil {
			r.FirstAt, r.FirstLook = &now, string(raw)
			blocked = errors.New("first observation recorded, repeat the census after one minute")
			return nil
		}
		var first cj.ShadowCensusObservation
		if json.Unmarshal([]byte(r.FirstLook), &first) != nil || first.LookID == "" || first.LookID == look.LookID ||
			first.ShadowBoot != b.ShadowBoot || first.Registered != b.Registered || first.NodeName != b.NodeName || checkShadowLook(first.ShadowLook, first) != nil {
			r.State, r.FirstAt, r.FirstLook = "RETRY", nil, ""
			blocked = errors.New("stored observation is incomplete or mismatched, repeat both looks")
			return nil
		}
		// Measure from completion of the first to START of the second.
		// A slow response or lock wait cannot satisfy the interval.
		if r.BeganAt.Before(r.FirstAt.Add(shadowLookWait)) {
			blocked = fmt.Errorf("repeat the census at or after %s", r.FirstAt.Add(shadowLookWait).Format(time.RFC3339Nano))
			return nil
		}
		// Readiness can be repeated from one old report. Only a renewal written
		// since the first look shows that the node was still connected.
		if !e.NodeRenewedAt.After(first.NodeRenewedAt) {
			r.State, r.FirstAt, r.FirstLook = "RETRY", nil, ""
			blocked = fmt.Errorf("node %s has not renewed its lease since the first look, repeat both looks when it is connected", look.NodeName)
			return nil
		}
		if tx.Dialector.Name() == "postgres" {
			if open := checkShadowDispatches(tx, b.BootID); open != nil {
				// Both looks stand. Keep this one open for its budget, so that
				// the same evidence can finish once those sends have ended.
				r.State, blocked = "CHECKING", sendsRemain{open, sha256.Sum256(append([]byte(r.FirstLook), raw...))}
				return nil
			}
		}
		r.State, r.ObservedAt, r.SecondLook = "OBSERVED", &now, string(raw)
		// Ask the clock again in the statement that matters. This worker may have
		// stalled since the check above.
		deleted := tx.Where("boot_id = ? AND process_key_id = ? AND pod_uid = ? AND started_at = ?", b.BootID, b.ProcessKeyID, b.PodUID, b.StartedAt).
			Where("? < ?", rdb.WallNowExpr(tx, s.fixtureClock), r.BeganAt.Add(shadowLookBudget)).Delete(&shadowBoot{})
		if deleted.Error != nil {
			return deleted.Error
		}
		if deleted.RowsAffected != 1 {
			return errReviewChanged
		}
		return nil
	})
	if err != nil {
		return err
	}
	return blocked
}
