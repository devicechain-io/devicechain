// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Identity is established by the registrar's trusted verifier, independent
// of the application's protocol claim.
type Identity struct {
	Instance string
	Process  Process
}

// VerifyIdentity validates the audience and Pod binding of the projected
// credential and resolves the bound Pod's current application container
// through the trusted inventory. The returned digest is the running image's
// digest, and the incarnation is the runtime container ID.
type VerifyIdentity func(context.Context, string) (Identity, error)

// Manifest maps a functional area and a running image digest to the level
// compiled into that release image.
type Manifest map[string]map[string]int64

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type Registrar struct {
	ledger   *Ledger
	verify   VerifyIdentity
	manifest Manifest
}

func NewRegistrar(ledger *Ledger, verify VerifyIdentity, manifest Manifest) (*Registrar, error) {
	if ledger == nil || verify == nil || len(manifest) == 0 {
		return nil, errors.New("rollout fence: ledger, identity verifier and release manifest required")
	}
	release := make(Manifest, len(manifest))
	for area, images := range manifest {
		for digest, level := range images {
			if area == "" || !digestPattern.MatchString(digest) || level <= 0 {
				return nil, fmt.Errorf("rollout fence: invalid protocol manifest entry for %q", area)
			}
		}
		release[area] = maps.Clone(images)
	}
	return &Registrar{ledger: ledger, verify: verify, manifest: release}, nil
}

// Heartbeat authenticates every renewal, including the first registration.
// Only the verified application incarnation can renew its own advertisement.
func (r *Registrar) Heartbeat(ctx context.Context, token, incarnation string, level int64) error {
	if token == "" || incarnation == "" || level <= 0 {
		return errors.New("rollout fence: credential, incarnation and positive protocol required")
	}
	id, err := r.verify(ctx, token)
	if err != nil {
		return fmt.Errorf("rollout fence: verify Pod identity: %w", err)
	}
	p := id.Process
	if id.Instance != r.ledger.instance || p.State != Running || p.PodUID == "" || p.Incarnation != incarnation {
		return errors.New("rollout fence: heartbeat does not match the running application")
	}
	if r.manifest[p.Area][p.ImageDigest] != level {
		return errors.New("rollout fence: image and protocol do not match the release manifest")
	}
	return r.ledger.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := r.ledger.lock(tx); err != nil {
			return fmt.Errorf("rollout fence: lock instance: %w", err)
		}
		now, err := databaseMillis(tx)
		if err != nil {
			return fmt.Errorf("rollout fence: read database clock: %w", err)
		}
		row := advertisementRow{
			Instance: id.Instance, Area: p.Area, PodUID: p.PodUID, Incarnation: p.Incarnation,
			ImageDigest: p.ImageDigest, Level: level, LastSeen: now,
		}
		result := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "instance"}, {Name: "area"}, {Name: "pod_uid"}, {Name: "incarnation"}},
			DoUpdates: clause.AssignmentColumns([]string{"last_seen"}),
			Where:     clause.Where{Exprs: []clause.Expression{gorm.Expr("rollout_protocol_advertisements.image_digest = excluded.image_digest AND rollout_protocol_advertisements.level = excluded.level")}},
		}).Create(&row)
		if result.Error != nil {
			return fmt.Errorf("rollout fence: write heartbeat: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return errors.New("rollout fence: an incarnation cannot change its image or protocol")
		}
		return nil
	})
}
