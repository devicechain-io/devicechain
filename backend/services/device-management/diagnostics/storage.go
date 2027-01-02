// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package diagnostics

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"gorm.io/gorm"
)

var errStorage = errors.New("diagnostic storage verification failed")

type Storage struct {
	API  *model.Api
	Keys secrets.SecretStore
}

func object(tenant, id string) blob.Key {
	return blob.Key{Tenant: tenant, Purpose: "diagnostics", ID: id}
}

func (s Storage) canReserve() bool {
	objects := s.API.BuildingPictureStorage
	return objects.Store != nil && objects.Instance != "" && objects.Backend != "" && s.Keys != nil
}

func (s Storage) newAttempt(tenant string, credential uint) model.DiagnosticAttempt {
	k := object(tenant, rand.Text())
	ref := s.API.BuildingPictureStorage.ObjectRef(k)
	return model.DiagnosticAttempt{AttemptID: k.ID, CredentialID: credential, SecretName: "diagnostics/" + k.ID, ObjectRef: ref.String()}
}

// Save takes an admitted offer. The random attempt ID is also the opaque
// object name. Neither a device nor a retry can choose an existing target.
func (s Storage) Save(ctx context.Context, r model.DiagnosticRequest, credential uint, body io.Reader) (err error) {
	tenant, ok := core.TenantFromContext(ctx)
	cfg, objects := s.API.DiagnosticsPreview, s.API.BuildingPictureStorage
	enabled := r.Kind == "crash" && cfg.CrashFiles || r.Kind == "log" && cfg.RequestedLogs
	if !ok || core.IsSystemContext(ctx) || !enabled || !s.canReserve() {
		return errStorage
	}
	a := s.newAttempt(tenant, credential)
	k := object(tenant, a.AttemptID)
	ref := objects.ObjectRef(k)
	db := s.API.RDB.DB(ctx)
	if err := model.ReserveDiagnostic(db, r, &a, s.Keys); err != nil {
		return err
	}
	// Even a lost commit reply cannot retire a published attempt. If release
	// itself fails, the expiring lease still records the object and charge.
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			_ = a.Release(db.WithContext(cleanup))
		}
	}()

	size, digest := *r.SizeBytes, *r.SHA256
	valid := func(p []byte) bool {
		return int64(len(p)) == size && fmt.Sprintf("%x", sha256.Sum256(p)) == digest
	}
	plain, err := io.ReadAll(io.LimitReader(body, size+1))
	if err != nil || !valid(plain) {
		return errStorage
	}
	key, err := s.Keys.Resolve(ctx, a.SecretRef())
	if err != nil || len(key) != 32 {
		return errStorage
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return errStorage
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	aad := []byte(fmt.Sprintf("diagnostics/v1 %q %s %d %d %q %q %q", tenant, a.TenantEpoch.UTC().Format(time.RFC3339Nano),
		a.DeviceID, a.UnitGeneration, a.RequestID, r.Kind, a.AttemptID))
	sealed := gcm.Seal(nil, nil, plain, aad)
	if int64(len(sealed)) != a.ChargedBytes {
		return errStorage
	}
	err = s.API.WithDiagnosticObject(ctx, k.ID, func(session *gorm.DB) error {
		var held model.DiagnosticAttempt
		if err := session.Where("attempt_id = ? AND object_ref = ? AND tenant_epoch = ? AND lease_until > ?", k.ID, a.ObjectRef, a.TenantEpoch,
			rdb.WallNowExpr(session, session.NowFunc)).Take(&held).Error; err != nil {
			return err
		}
		got, err := objects.Put(ctx, k, bytes.NewReader(sealed), blob.PutOptions{MaxSize: a.ChargedBytes})
		if err != nil || got != ref {
			return errStorage
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := verify(ctx, objects, ref, a.ChargedBytes, gcm, aad, valid); err != nil {
		return err
	}
	return a.Confirm(db)
}

func verify(ctx context.Context, objects blob.Store, ref blob.Ref, charge int64, gcm cipher.AEAD, aad []byte, valid func([]byte) bool) error {
	rc, info, err := objects.Open(ctx, ref)
	if err != nil {
		return errStorage
	}
	data, err := io.ReadAll(io.LimitReader(rc, charge+1))
	if rc.Close() != nil || err != nil || info.Key != ref.Key || info.Size != charge || int64(len(data)) != charge {
		return errStorage
	}
	plain, err := gcm.Open(nil, nil, data, aad)
	if err != nil || !valid(plain) {
		return errStorage
	}
	return nil
}

// DeleteOne needs neither Preview nor a key provider. Resolve the target
// only from a tenant's durable job, never from a failed Put's response.
func (s Storage) DeleteOne(ctx context.Context, id string) error {
	tenant, ok := core.TenantFromContext(ctx)
	objects := s.API.BuildingPictureStorage
	if !ok || core.IsSystemContext(ctx) || objects.Store == nil || strings.ContainsAny(id, "/\\") {
		return errStorage
	}
	ref := objects.ObjectRef(object(tenant, id))
	var job model.DiagnosticDeletion
	err := s.API.WithDiagnosticObject(ctx, id, func(session *gorm.DB) error {
		// Once listed, a later writer cannot find a live attempt. The lock
		// rules out a prior writer, so release the session before deletion.
		return session.Where("attempt_id = ? AND object_ref = ?", id, ref.String()).Take(&job).Error
	})
	if err != nil {
		return err
	}
	if err := objects.Delete(ctx, ref); err != nil && !errors.Is(err, blob.ErrNotFound) {
		return err
	}
	if _, err := objects.Stat(ctx, ref); !errors.Is(err, blob.ErrNotFound) {
		return errStorage
	}
	return model.ConfirmDiagnosticDeletion(s.API.RDB.DB(ctx), job)
}
