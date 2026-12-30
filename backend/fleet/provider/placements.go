// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const PermissionPlace = "placements:write"

var ErrPlacementConflict = errors.New("placement identity already used")

// Placement is a pinned directory entry. Reads include tombstones for reconciliation.
type Placement struct {
	ID          string     `json:"id"`
	Token       string     `json:"token"`
	Binding     Binding    `gorm:"embedded" json:"binding"`
	HTTPS       string     `gorm:"column:https" json:"https"`
	MQTT        string     `json:"mqtt"`
	InstanceID  string     `json:"instanceId,omitempty"`
	RequestID   string     `json:"requestId,omitempty"`
	Name        string     `json:"name,omitempty"`
	Tier        string     `json:"tier,omitempty"`
	Pending     bool       `json:"pending"`
	PinnedHTTPS string     `gorm:"column:pinned_https" json:"-"`
	PinnedMQTT  string     `json:"-"`
	RetiredAt   *time.Time `json:"retiredAt,omitempty"`
}

func (Placement) TableName() string { return "provider_placements" }

// The operator confirms the existing local tenant and both public origins.
// Even an adopted Instance may publish only its observed TLS endpoints.
func (p Placement) check(project string, r InventoryRecord, now time.Time, maxAge time.Duration) error {
	if err := checkAdoption(project, p.Binding, r, now, maxAge); err != nil {
		return err
	}
	spec := r.Spec
	if !r.Adopted || currentReady(r.Status, r.Generation) != metav1.ConditionTrue ||
		p.RetiredAt != nil || core.ValidateToken(p.ID) != nil || core.ValidateToken(p.Token) != nil ||
		!spec.TLS || len(validation.IsDNS1123Subdomain(spec.Host)) != 0 || p.HTTPS != "https://"+spec.Host ||
		(spec.MQTTExposure != "gateway" && spec.MQTTExposure != "loadbalancer") ||
		len(validation.IsDNS1123Subdomain(spec.MQTTHost)) != 0 || p.MQTT != "mqtts://"+spec.MQTTHost+":8883" {
		return ErrStaleBinding
	}
	return nil
}

// placements is scoped to one authorized project inside its key-bound transaction.
type placements struct {
	tx      *gorm.DB
	project string
	actor   Actor
}

func (d placements) rows() *gorm.DB {
	return d.tx.Model(&Placement{}).Where("project_id = ?", d.project)
}

func (d placements) get(id string) (Placement, error) {
	var p Placement
	q := d.rows().Where("id = ?", id).Limit(1).Find(&p)
	if q.Error == nil && q.RowsAffected == 0 {
		return Placement{}, ErrNotFound
	}
	return p, q.Error
}

func (d placements) list(after string, limit int) ([]Placement, error) {
	var page []Placement
	if limit < 1 || limit > maxPage+1 {
		return nil, ErrNotFound
	}
	err := d.rows().Where("id > ?", after).Order("id").Limit(limit).Find(&page).Error
	return page, err
}

// Keep the approved origins out of even legacy reads until confirmation.
func (p Placement) held() Placement {
	p.Pending = true
	p.PinnedHTTPS, p.PinnedMQTT = p.HTTPS, p.MQTT
	p.HTTPS, p.MQTT = "", ""
	return p
}

func (d placements) insert(p Placement) error {
	if p.Pending {
		p = p.held()
	}
	b := p.Binding
	q := d.tx.Model(&Placement{}).Clauses(clause.OnConflict{DoNothing: true}).Create(map[string]any{
		"project_id": d.project, "id": p.ID, "token": p.Token, "pending": p.Pending,
		"request_id": p.RequestID, "instance_id": p.InstanceID, "name": p.Name, "tier": p.Tier,
		"pinned_https": p.PinnedHTTPS, "pinned_mqtt": p.PinnedMQTT,
		"cluster_id": b.ClusterID, "enrollment_uid": b.EnrollmentUID, "instance_name": b.InstanceName, "instance_uid": b.InstanceUID,
		"https": p.HTTPS, "mqtt": p.MQTT, "registered_at": rdb.WallNowExpr(d.tx, time.Now), "registered_by": datatypes.NewJSONType(d.actor.session()),
	})
	if q.Error == nil && q.RowsAffected != 1 {
		return ErrPlacementConflict
	}
	if q.Error != nil {
		return q.Error
	}
	if p.Pending {
		return d.audit(p.ID, "placement.reserved")
	}
	return d.audit(p.ID, "placement.registered")
}

// audit journals one transition in its own transaction. A replay changes no row and records nothing.
func (d placements) audit(id, action string) error {
	return d.tx.Create(&rdb.AuditEvent{
		OccurredTime: time.Now().UTC(), Category: rdb.AuditCategoryMutation, Operation: action,
		TableName: Placement{}.TableName(), EntityPK: id, EntityLabel: d.project, RowsAffected: 1,
		Actor: d.actor.Subject, SessionId: &d.actor.Sid,
	}).Error
}

// Only the winning insert owns these immutable inputs. Confirmation and
// abandonment compete for the same unretired pending row.
func (d placements) save(p Placement) error {
	if p.Pending || p.RequestID == "" {
		return d.insert(p)
	}
	q := d.rows().Where("id = ? AND request_id = ? AND pending AND retired_at IS NULL", p.ID, p.RequestID).
		Updates(map[string]any{
			"pending": false, "https": gorm.Expr("pinned_https"), "mqtt": gorm.Expr("pinned_mqtt"),
			"confirmed_at": rdb.WallNowExpr(d.tx, time.Now), "confirmed_by": datatypes.NewJSONType(d.actor.session()),
		})
	if q.Error == nil && q.RowsAffected != 1 {
		return ErrPlacementConflict
	}
	if q.Error != nil {
		return q.Error
	}
	return d.audit(p.ID, "placement.confirmed")
}

func (d placements) retire(id string, pending bool) (Placement, error) {
	q := d.rows().Where("id = ? AND pending = ? AND retired_at IS NULL", id, pending).Updates(map[string]any{
		"retired_at": rdb.WallNowExpr(d.tx, time.Now), "retired_by": datatypes.NewJSONType(d.actor.session()),
	})
	if q.Error != nil {
		return Placement{}, q.Error
	}
	if q.RowsAffected == 1 {
		action := "placement.retired"
		if pending {
			action = "placement.abandoned"
		}
		if err := d.audit(id, action); err != nil {
			return Placement{}, err
		}
	}
	// A concurrent retirement may have won. Read its immutable result under
	// the same project key and grant lock, without replacing the first actor.
	p, err := d.get(id)
	if err != nil {
		return Placement{}, err
	}
	if p.Pending != pending || p.RetiredAt == nil {
		return Placement{}, ErrNotFound
	}
	return p, nil
}

// Read callers check inventory:read at admission, as for the inventory itself.
func (s *PostgresStore) placement(ctx context.Context, project, id string) (p Placement, err error) {
	err = s.inProject(ctx, project, func(tx *gorm.DB) error {
		p, err = (placements{tx: tx, project: project}).get(id)
		return err
	})
	return p, err
}

// readPlacements finds placements and the observations their homes need in one snapshot, so that an
// ended entry is never judged by what its instance reported afterwards.
func (s *PostgresStore) readPlacements(ctx context.Context, project string, find func(placements) ([]Placement, error)) (page []Placement, seen []InventoryRecord, err error) {
	err = rdb.ReadSnapshotDB(ctx, s.db, rdb.SnapshotOptions{}, func(tx *gorm.DB) error {
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
		if page, err = find(placements{tx: tx, project: project}); err != nil {
			return err
		}
		seen, err = NewPostgresStore(tx).placementRecords(tx.Statement.Context, project, page)
		return err
	})
	return page, seen, err
}

func (s *PostgresStore) changePlacement(ctx context.Context, project string, actor Actor, change func(placements) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireGrant(tx, project, actor, PermissionPlace); err != nil {
			return err
		}
		if err := s.bindAdoptionProject(tx, project); err != nil {
			return err
		}
		return change(placements{tx, project, actor})
	})
}

func (s *PostgresStore) registerPlacement(ctx context.Context, project string, actor Actor, instance string, p Placement, maxAge time.Duration) error {
	return s.changePlacement(ctx, project, actor, func(d placements) error {
		if err := lockCluster(d.tx, project, p.Binding.ClusterID); err != nil {
			return err
		}
		r, err := oneRecord(NewPostgresStore(d.tx).adoptionQuery(ctx, project, instance).
			Joins(adoptionJoin).Where("provider_instances.cluster_id = ?", p.Binding.ClusterID))
		if err != nil {
			return err
		}
		check := func() error {
			now, err := rdb.WallNow(d.tx, time.Now)
			if err != nil {
				return err
			}
			return p.check(project, r, now, maxAge)
		}
		if err := check(); err != nil {
			return err
		}
		if err := d.save(p); err != nil {
			return err
		}
		return check() // Saving may have waited for another entry with this token to end.
	})
}

func (s *PostgresStore) retirePlacement(ctx context.Context, project string, actor Actor, id string, pending bool) (p Placement, err error) {
	err = s.changePlacement(ctx, project, actor, func(d placements) error {
		p, err = d.retire(id, pending)
		return err
	})
	return p, err
}
