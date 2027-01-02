// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/sbom"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrPartsConflict = errors.New("artifact has no verified upload or current revision changed")
	ErrInvalidParts  = errors.New("invalid parts list")
)

func storedArtifact(a *Artifact) bool {
	return (a.State == StateAvailable || a.State == StateRetired) && a.BlobRef.Valid && a.BlobRef.String != ""
}

func (api *Api) BeginParts(ctx context.Context, token string) (*FeedLease, error) {
	return api.beginImport(ctx, rand.Text(), SBOMAttach, "parts", sbom.MaxPartsBytes, token)
}

// AttachParts stores one immutable object per attempt. Only releasing the same
// lease under its row lock proves a failed transaction cannot still commit.
func (l *FeedLease) AttachParts(ctx context.Context, expected string, body []byte) (string, error) {
	a, api := l.attempt, l.api
	if l.pinned == nil || api.Blobs == nil || l.op != SBOMAttach {
		return "", ErrImportLost
	}
	if err := l.Renew(ctx); err != nil {
		return "", err
	}
	parts, err := sbom.ParseParts(bytes.NewReader(body))
	if err != nil {
		return "", ErrInvalidParts
	}
	// A retired declaration can outlive an interrupted upload.
	firmware, err := blob.ParseRef(l.pinned.BlobRef.String)
	if err != nil {
		return "", ErrPartsConflict
	}
	if _, err := api.Blobs.Stat(ctx, firmware); err != nil {
		if errors.Is(err, blob.ErrNotFound) {
			return "", ErrPartsConflict
		}
		return "", err
	}
	ref, err := api.Blobs.Put(ctx, blob.Key{Tenant: a.TenantId, Purpose: "sbom", ID: rand.Text()},
		bytes.NewReader(body), blob.PutOptions{MaxSize: sbom.MaxPartsBytes, ContentType: "application/json"})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	rev := SBOMRevision{
		Revision: a.RequestID, ArtifactID: l.pinned.ID, ArtifactDigest: l.pinned.Digest,
		BlobRef: ref.String(), Digest: DigestPrefix + hex.EncodeToString(sum[:]), SizeBytes: int64(len(body)),
		Format: parts.Format, ParserVersion: "parts-v1", UploadedBy: a.Actor, UploadedAt: api.now(),
		ComponentCount: len(parts.Entries), IdentifiedCount: parts.Identified,
	}
	err = l.update(ctx, rev.Digest, func(tx *gorm.DB, _ time.Time) (map[string]any, error) {
		return finished("validated", rev.Digest, ""), l.publishParts(tx, expected, &rev, parts)
	})
	if err != nil {
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, releaseErr := l.Finish(check, "", "publication failed", nil); releaseErr == nil {
			_ = api.Blobs.Delete(check, ref)
			return "", err
		}
		// A newer head may already exist. Reconcile against this exact revision.
		saved, readErr := api.sbomByRevision(check, rev.Revision)
		if readErr != nil || saved.BlobRef != rev.BlobRef {
			return "", err
		}
	}
	return rev.Revision, nil
}

func (l *FeedLease) publishParts(tx *gorm.DB, expected string, rev *SBOMRevision, parts *sbom.Parts) error {
	artifact, err := rdb.LockPinned[Artifact](tx, rev.ArtifactID, clause.LockingStrengthUpdate)
	if err != nil {
		return err
	}
	if artifact.Token != l.pinned.Token || artifact.Digest != rev.ArtifactDigest ||
		artifact.BlobRef != l.pinned.BlobRef || !storedArtifact(artifact) {
		return ErrPartsConflict
	}
	var head SBOMHead
	if err := tx.Where("artifact_id = ?", artifact.ID).Limit(1).Find(&head).Error; err != nil {
		return err
	}
	if head.Revision != expected {
		return ErrPartsConflict
	}
	if err := tx.Create(rev).Error; err != nil {
		return err
	}
	rows := make([]SBOMComponent, len(parts.Entries))
	for i, e := range parts.Entries {
		rows[i] = SBOMComponent{Revision: rev.Revision, Ordinal: e.Ordinal, Name: e.Name,
			Version: e.Version, UnmatchedReason: e.UnmatchedReason}
		if e.PackageURL != "" {
			rows[i].PackageURL = &e.PackageURL
		}
	}
	if len(rows) > 0 {
		if err := rdb.CreateChunked(tx, &rows).Error; err != nil {
			return err
		}
	}
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).
		Create(&SBOMHead{ArtifactID: artifact.ID, Revision: rev.Revision}).Error
}

func (api *Api) sbomByRevision(ctx context.Context, id string) (*SBOMRevision, error) {
	if err := api.AuthorizeSBOM(ctx, SBOMRead); err != nil {
		return nil, err
	}
	if err := api.RefuseDeletedTenant(ctx); err != nil {
		return nil, err
	}
	if core.ValidateToken(id) != nil {
		return nil, gorm.ErrRecordNotFound
	}
	var rev SBOMRevision
	err := api.RDB.DB(ctx).Where("revision = ?", id).First(&rev).Error
	return &rev, err
}

func (api *Api) PartsContent(ctx context.Context, id string) ([]byte, error) {
	rev, err := api.sbomByRevision(ctx, id)
	if err != nil {
		return nil, err
	}
	if api.Blobs == nil {
		return nil, ErrImportLost
	}
	ref, err := blob.ParseRef(rev.BlobRef)
	if err != nil {
		return nil, err
	}
	src, _, err := api.Blobs.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, sbom.MaxPartsBytes+1))
	sum := sha256.Sum256(data)
	if err != nil || len(data) > sbom.MaxPartsBytes || int64(len(data)) != rev.SizeBytes || DigestPrefix+hex.EncodeToString(sum[:]) != rev.Digest {
		return nil, errors.New("stored parts list failed verification")
	}
	return data, nil
}
