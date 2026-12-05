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

// VerifyIdentity authenticates a credential and resolves the authenticated
// Pod's current application container through trusted inventory. The digest
// and incarnation come from the running image and runtime container ID.
type VerifyIdentity func(context.Context, string) (Identity, error)

// Manifest maps a functional area and a running image digest to the level
// compiled into that release image.
type Manifest map[string]map[string]int64

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type Registrar struct {
	ledger        *Ledger
	verifyPod     VerifyIdentity
	verifyStartup VerifyIdentity
	manifest      Manifest
}

// NewRegistrar takes separate verifiers for projected Pod tokens and startup
// evidence. verifyPod validates the token's audience and Pod UID binding.
// verifyStartup authenticates the application container's startup for the
// current incarnation. The Pod token's binding survives container restarts.
func NewRegistrar(ledger *Ledger, verifyPod, verifyStartup VerifyIdentity, manifest Manifest) (*Registrar, error) {
	if ledger == nil || verifyPod == nil || verifyStartup == nil || len(manifest) == 0 {
		return nil, errors.New("rollout fence: ledger, Pod and startup verifiers, and release manifest required")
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
	return &Registrar{ledger: ledger, verifyPod: verifyPod, verifyStartup: verifyStartup, manifest: release}, nil
}

// Register advertises the verified application after authenticating its startup.
func (r *Registrar) Register(ctx context.Context, proof string) error {
	return r.advertise(ctx, proof, r.verifyStartup, true)
}

// Heartbeat renews the existing registration for the verified Pod's current
// application incarnation. The registrar derives the level from the manifest.
func (r *Registrar) Heartbeat(ctx context.Context, token string) error {
	return r.advertise(ctx, token, r.verifyPod, false)
}

func (r *Registrar) advertise(ctx context.Context, credential string, verify VerifyIdentity, register bool) error {
	if credential == "" {
		return errors.New("rollout fence: credential required")
	}
	id, err := verify(ctx, credential)
	if err != nil {
		return fmt.Errorf("rollout fence: verify application identity: %w", err)
	}
	p := id.Process
	if id.Instance != r.ledger.instance || p.State != Running || p.PodUID == "" || p.PodName == "" || p.Incarnation == "" {
		return errors.New("rollout fence: identity does not match a running application in this instance")
	}
	level := r.manifest[p.Area][p.ImageDigest]
	if level == 0 {
		return errors.New("rollout fence: running image is absent from the release manifest")
	}
	if r.ledger.db.Dialector.Name() == "postgres" {
		if err := r.ledger.db.WithContext(ctx).Exec(
			"SELECT dc_rollout_fence.advertise(?, ?, ?, ?, ?, ?, ?, ?)",
			id.Instance, p.Area, p.PodUID, p.PodName, p.Incarnation, p.ImageDigest, level, register,
		).Error; err != nil {
			return fmt.Errorf("rollout fence: write advertisement: %w", err)
		}
		return nil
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
			Instance: id.Instance, Area: p.Area, PodUID: p.PodUID, PodName: p.PodName, Incarnation: p.Incarnation,
			ImageDigest: p.ImageDigest, Level: level, LastSeen: now,
		}
		var result *gorm.DB
		if register {
			result = tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "instance"}, {Name: "area"}, {Name: "pod_uid"}, {Name: "incarnation"}},
				DoUpdates: clause.AssignmentColumns([]string{"pod_name", "image_digest", "level", "last_seen"}),
				Where: clause.Where{Exprs: []clause.Expression{gorm.Expr(
					"rollout_protocol_advertisements.image_digest = ? OR (rollout_protocol_advertisements.image_digest = excluded.image_digest AND rollout_protocol_advertisements.level = excluded.level)",
					inventoryOnlyDigest,
				)}},
			}).Create(&row)
		} else {
			result = row.query(tx).Where("image_digest = ? AND level = ?", row.ImageDigest, row.Level).
				Update("last_seen", row.LastSeen)
		}
		if result.Error != nil {
			return fmt.Errorf("rollout fence: write advertisement: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return errors.New("rollout fence: incarnation has no matching registration")
		}
		return nil
	})
}
