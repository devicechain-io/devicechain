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
	ID        string     `json:"id"`
	Token     string     `json:"token"`
	Binding   Binding    `gorm:"embedded" json:"binding"`
	HTTPS     string     `gorm:"column:https" json:"https"`
	MQTT      string     `json:"mqtt"`
	RetiredAt *time.Time `json:"retiredAt,omitempty"`
}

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
	return d.tx.Table("provider_placements").Where("project_id = ?", d.project)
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

func (d placements) insert(p Placement) error {
	b := p.Binding
	q := d.tx.Table("provider_placements").Clauses(clause.OnConflict{DoNothing: true}).Create(map[string]any{
		"project_id": d.project, "id": p.ID, "token": p.Token,
		"cluster_id": b.ClusterID, "enrollment_uid": b.EnrollmentUID, "instance_name": b.InstanceName, "instance_uid": b.InstanceUID,
		"https": p.HTTPS, "mqtt": p.MQTT, "registered_at": rdb.WallNowExpr(d.tx, time.Now), "registered_by": datatypes.NewJSONType(d.actor.session()),
	})
	if q.Error == nil && q.RowsAffected != 1 {
		return ErrPlacementConflict
	}
	return q.Error
}

func (d placements) retire(id string) error {
	q := d.rows().Where("id = ? AND retired_at IS NULL", id).Updates(map[string]any{
		"retired_at": rdb.WallNowExpr(d.tx, time.Now), "retired_by": datatypes.NewJSONType(d.actor.session()),
	})
	if q.Error == nil && q.RowsAffected != 1 {
		return ErrNotFound
	}
	return q.Error
}

// Read callers check inventory:read at admission, as for the inventory itself.
func (s *PostgresStore) placement(ctx context.Context, project, id string) (p Placement, err error) {
	err = s.inProject(ctx, project, func(tx *gorm.DB) error {
		p, err = (placements{tx: tx, project: project}).get(id)
		return err
	})
	return p, err
}

func (s *PostgresStore) listPlacements(ctx context.Context, project, after string, limit int) (page []Placement, err error) {
	err = s.inProject(ctx, project, func(tx *gorm.DB) error {
		page, err = (placements{tx: tx, project: project}).list(after, limit)
		return err
	})
	return page, err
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
		now, err := rdb.WallNow(d.tx, time.Now)
		if err != nil {
			return err
		}
		if err := p.check(project, r, now, maxAge); err != nil {
			return err
		}
		return d.insert(p)
	})
}

func (s *PostgresStore) retirePlacement(ctx context.Context, project string, actor Actor, id string) error {
	return s.changePlacement(ctx, project, actor, func(d placements) error { return d.retire(id) })
}
