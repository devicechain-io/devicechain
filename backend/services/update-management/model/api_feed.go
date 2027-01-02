// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/sbom"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Bound transaction time and expanded alias storage as well as bind count.
const feedBatch = 1000

// The one live lease protects staging. Include abandoned generations when
// allocating so a takeover never appends to a predecessor's partial snapshot.
func (l *FeedLease) stage(ctx context.Context, digest string, feed *sbom.Feed) (*SBOMFeedGeneration, error) {
	g := &SBOMFeedGeneration{
		Source: feed.Source, Revision: strconv.FormatUint(feed.Revision, 10), Digest: digest,
		PairCount: len(feed.Pairs), ImportedBy: l.attempt.Actor,
	}
	for _, pair := range feed.Pairs {
		if stamp := pair.Advisory.Published; stamp.After(g.PublishedAt) {
			g.PublishedAt = stamp
		}
	}
	err := l.update(ctx, "", func(tx *gorm.DB, now time.Time) (map[string]any, error) {
		var last SBOMFeedGeneration
		if err := tx.Order("generation DESC").Limit(1).Find(&last).Error; err != nil {
			return nil, err
		}
		g.Generation = last.Generation + 1
		g.ImportedAt = now
		return nil, tx.Create(g).Error
	})
	if err != nil {
		return nil, err
	}
	for batch := range slices.Chunk(feed.Pairs, feedBatch) {
		rows := make([]SBOMAdvisoryPair, len(batch))
		for i, pair := range batch {
			a := pair.Advisory
			aliases, err := json.Marshal(append([]string{}, a.Aliases...))
			if err != nil {
				return nil, err
			}
			rows[i] = SBOMAdvisoryPair{
				Generation: g.Generation, PackageURL: pair.Package, AdvisoryID: a.ID,
				Aliases: string(aliases), Revision: a.Revision, PublishedAt: a.Published, Severity: a.Severity,
			}
			if a.Fix != "" {
				rows[i].Fix = &a.Fix
			}
		}
		err := l.update(ctx, "", func(tx *gorm.DB, _ time.Time) (map[string]any, error) {
			return nil, rdb.CreateChunked(tx, &rows).Error
		})
		if err != nil {
			return nil, err
		}
	}
	return g, nil
}

// The locked attempt serializes first activation too, when no head exists yet.
// Readers reach pairs only through the head. A refusal commits just the attempt.
func activateFeed(tx *gorm.DB, g *SBOMFeedGeneration, now time.Time) (string, error) {
	var head SBOMFeedHead
	found := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Limit(1).Find(&head)
	if found.Error != nil {
		return "", found.Error
	}
	if found.RowsAffected != 0 {
		var active SBOMFeedGeneration
		if err := tx.Where("generation = ?", head.Generation).First(&active).Error; err != nil {
			return "", err
		}
		if g.Digest == active.Digest {
			return "", nil
		}
		prior, err := strconv.ParseUint(active.Revision, 10, 64)
		if err != nil {
			return "", err
		}
		next, err := strconv.ParseUint(g.Revision, 10, 64)
		if err != nil {
			return "", err
		}
		if next <= prior {
			return "snapshot revision did not advance", nil
		}
	}
	var count int64
	if err := tx.Model(&SBOMAdvisoryPair{}).Where("generation = ?", g.Generation).Count(&count).Error; err != nil {
		return "", err
	}
	if count != int64(g.PairCount) {
		return "", errors.New("incomplete staged snapshot")
	}
	head.Generation = g.Generation
	head.ActivatedAt = now
	if found.RowsAffected == 0 {
		return "", tx.Create(&head).Error
	}
	return "", tx.Model(&head).Select("Generation", "ActivatedAt").Updates(&head).Error
}

// Recheck discovery under the admission lock. Expiry serializes with the
// attempt lock held by every chunk and promotion. A live lease may still
// need any unpublished generation, even when its reader has paused.
func unusedFeed(db *gorm.DB) *gorm.DB {
	fresh := db.Session(&gorm.Session{NewDB: true})
	heads := fresh.Model(&SBOMFeedHead{}).Select("tenant_id, generation")
	busy := fresh.Model(&SBOMImportAttempt{}).Select("tenant_id").Where("lease_until IS NOT NULL")
	return db.Where("(tenant_id, generation) NOT IN (?)", heads).Where("tenant_id NOT IN (?)", busy)
}

func sweepFeedBatch(tx *gorm.DB) error {
	var old SBOMFeedGeneration
	row := unusedFeed(tx.Model(&SBOMFeedGeneration{})).Order("generation").Limit(1).Find(&old)
	if row.Error != nil || row.RowsAffected == 0 {
		return row.Error
	}
	keys := tx.Model(&SBOMAdvisoryPair{}).Select("package_url, advisory_id").
		Where("generation = ?", old.Generation).Limit(feedBatch)
	deleted := tx.Where("generation = ? AND (package_url, advisory_id) IN (?)", old.Generation, keys).
		Delete(&SBOMAdvisoryPair{})
	if deleted.Error != nil || deleted.RowsAffected == feedBatch {
		return deleted.Error
	}
	return tx.Delete(&old).Error
}
