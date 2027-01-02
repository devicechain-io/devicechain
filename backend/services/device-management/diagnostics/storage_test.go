// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package diagnostics

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const sample = "synthetic diagnostic payload"

type probe struct {
	blob.Store
	t     *testing.T
	db    *gorm.DB
	fault string
	ref   blob.Ref
}

func (p *probe) Put(ctx context.Context, k blob.Key, r io.Reader, opts blob.PutOptions) (blob.Ref, error) {
	data, err := io.ReadAll(r)
	require.NoError(p.t, err)
	require.False(p.t, bytes.Contains(data, []byte(sample)))
	require.EqualValues(p.t, len(sample)+28, opts.MaxSize)
	require.EqualValues(p.t, len(data), opts.MaxSize)
	if p.fault == "before write" {
		return blob.Ref{}, io.ErrUnexpectedEOF
	}
	if p.fault == "changed byte" {
		data[0] ^= 1
	}
	p.ref, err = p.Store.Put(ctx, k, bytes.NewReader(data), opts)
	require.NoError(p.t, err)
	switch p.fault {
	case "after write":
		return blob.Ref{}, io.ErrUnexpectedEOF
	case "foreign":
		return blob.Ref{Backend: p.ref.Backend, Key: "instance/other/diagnostics/foreign"}, nil
	}
	return p.ref, nil
}

func (p *probe) Open(ctx context.Context, ref blob.Ref) (io.ReadCloser, blob.Info, error) {
	var req model.DiagnosticRequest
	require.NoError(p.t, p.db.Take(&req).Error)
	require.Equal(p.t, "uploading", req.Status, "published before read-back")
	rc, info, err := p.Store.Open(ctx, ref)
	if p.fault == "after read-back" && err == nil {
		rc = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(rc, iotest.ErrReader(io.ErrUnexpectedEOF)), rc}
	}
	return rc, info, err
}

func (p *probe) Delete(ctx context.Context, ref blob.Ref) error {
	if p.fault == "still present" {
		return nil
	}
	err := p.Store.Delete(ctx, ref)
	if p.fault == "lost delete" {
		return io.ErrUnexpectedEOF
	}
	return err
}

func fixture(t *testing.T) (Storage, *probe, model.DiagnosticRequest) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.AutoMigrate(&model.DeviceType{}, &model.DeviceCredential{}, &model.DeviceReplacement{},
		&model.UnitReplacement{}, &model.DeviceESIM{}, &model.DiagnosticConsent{},
		&model.Device{}, &rdb.PurgedTenant{}, &secrets.Secret{},
		&model.DiagnosticQuota{}, &model.DiagnosticAttempt{}, &model.DiagnosticRequest{}, &model.DiagnosticDeletion{}))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	api.DiagnosticsPreview.CrashFiles = true
	fs, err := blob.NewFilesystemStore(blob.Config{Directory: t.TempDir()}, "instance")
	require.NoError(t, err)
	p := &probe{Store: fs, t: t, db: api.RDB.DB(core.WithTenant(t.Context(), "sample"))}
	api.BuildingPictureStorage = model.PictureStorage{Store: p, Backend: blob.BackendFilesystem, Instance: "instance"}
	kp, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	device := &model.Device{}
	device.Token = "sender"
	require.NoError(t, p.db.Create(device).Error)
	size, digest := int64(len(sample)), fmt.Sprintf("%x", sha256.Sum256([]byte(sample)))
	r := model.DiagnosticRequest{DeviceID: device.ID, UnitGeneration: 2, Kind: "crash", RequestID: "offer", RetryID: "retry",
		SizeBytes: &size, SHA256: &digest, ExpiresAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}
	return Storage{API: api, Keys: secrets.NewStore(db, kp)}, p, r
}

func TestVerifyBeforeConfirm(t *testing.T) {
	for _, fault := range []string{"before write", "after write", "foreign", "changed byte", "after read-back",
		"before commit", "lost commit", "short", "extra", "digest", "disconnected"} {
		t.Run(fault, func(t *testing.T) {
			s, p, r := fixture(t)
			p.fault = fault
			ctx := p.db.Statement.Context
			var body io.Reader = strings.NewReader(sample)
			switch fault {
			case "short":
				body = strings.NewReader(sample[1:])
			case "extra":
				body = strings.NewReader(sample + "extra")
			case "digest":
				*r.SHA256 = strings.Repeat("a", 64)
			case "disconnected":
				body = iotest.ErrReader(io.ErrUnexpectedEOF)
			case "before commit", "lost commit":
				require.NoError(t, p.db.Callback().Update().After("gorm:update").Register("interrupt", func(tx *gorm.DB) {
					if req, ok := tx.Statement.Dest.(*model.DiagnosticRequest); ok && req.Status == "ready" {
						if fault == "lost commit" {
							require.NoError(t, tx.Statement.ConnPool.(gorm.TxCommitter).Commit())
						}
						tx.AddError(io.ErrUnexpectedEOF)
					}
				}))
			}
			require.Error(t, s.Save(ctx, r, 1, body))
			var req model.DiagnosticRequest
			require.NoError(t, p.db.Take(&req).Error)
			if fault == "lost commit" {
				require.Equal(t, "ready", req.Status)
				require.Error(t, s.DeleteOne(ctx, *req.CurrentAttemptID))
				_, err := p.Stat(ctx, p.ref)
				require.NoError(t, err)
				return
			}
			require.Equal(t, "released", req.Status)
			var job model.DiagnosticDeletion
			require.NoError(t, p.db.Take(&job).Error)
			var n int64
			require.NoError(t, p.db.Unscoped().Model(&secrets.Secret{}).Count(&n).Error)
			require.Zero(t, n)
			if fault == "short" || fault == "extra" || fault == "digest" || fault == "disconnected" || fault == "before write" {
				require.Empty(t, p.ref)
			} else {
				require.Equal(t, p.ref.String(), job.ObjectRef)
			}
		})
	}
}

func TestReservationRollsBackKey(t *testing.T) {
	s, p, r := fixture(t)
	require.NoError(t, p.db.Callback().Update().After("gorm:update").Register("interrupt", func(tx *gorm.DB) {
		tx.AddError(io.ErrUnexpectedEOF)
	}))
	require.ErrorIs(t, s.Save(p.db.Statement.Context, r, 1, nil), io.ErrUnexpectedEOF)
	for _, row := range []any{&model.DiagnosticAttempt{}, &secrets.Secret{}, &model.DiagnosticQuota{}} {
		var n int64
		require.NoError(t, p.db.Unscoped().Model(row).Count(&n).Error)
		require.Zero(t, n)
	}
}

func TestDeleteBeforeRefund(t *testing.T) {
	s, p, r := fixture(t)
	ctx := p.db.Statement.Context
	p.fault = "after write"
	require.Error(t, s.Save(ctx, r, 1, strings.NewReader(sample)))
	var job model.DiagnosticDeletion
	require.NoError(t, p.db.Take(&job).Error)
	s.Keys, s.API.DiagnosticsPreview.CrashFiles = nil, false
	for _, p.fault = range []string{"still present", "lost delete"} {
		require.Error(t, s.DeleteOne(ctx, job.AttemptID))
		var q model.DiagnosticQuota
		require.NoError(t, p.db.Take(&q).Error)
		require.EqualValues(t, 1, q.ChargedFiles)
		require.Equal(t, job.ChargedBytes, q.ChargedBytes)
	}
	p.fault = ""
	require.NoError(t, s.DeleteOne(ctx, job.AttemptID))
	require.Error(t, s.DeleteOne(ctx, job.AttemptID))
	var q model.DiagnosticQuota
	require.NoError(t, p.db.Take(&q).Error)
	require.Zero(t, q.ChargedFiles)
	require.Zero(t, q.ChargedBytes)
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestLateAttemptAndFreshKey(t *testing.T) {
	s, p, r := fixture(t)
	ctx := p.db.Statement.Context
	s.API.DiagnosticsPreview.CrashFiles = false
	require.Error(t, s.Save(ctx, r, 1, nil))
	s.API.DiagnosticsPreview.CrashFiles = true
	first := readFunc(func(b []byte) (int, error) {
		var a model.DiagnosticAttempt
		require.NoError(t, p.db.Take(&a).Error)
		key, err := s.Keys.Resolve(ctx, a.SecretRef())
		require.NoError(t, err)
		require.NoError(t, a.Release(p.db))
		require.NoError(t, s.Save(ctx, r, 1, strings.NewReader(sample)))
		var winner model.DiagnosticAttempt
		require.NoError(t, p.db.Take(&winner).Error)
		other, err := s.Keys.Resolve(ctx, winner.SecretRef())
		require.NoError(t, err)
		require.False(t, bytes.Equal(key, other))
		require.NotEqual(t, a.ObjectRef, winner.ObjectRef)
		block, err := aes.NewCipher(other)
		require.NoError(t, err)
		gcm, err := cipher.NewGCMWithRandomNonce(block)
		require.NoError(t, err)
		aad := fmt.Sprintf("diagnostics/v1 %q 0001-01-01T00:00:00Z %d 2 %q %q %q", "sample", r.DeviceID, r.RequestID, r.Kind, winner.AttemptID)
		require.NoError(t, verify(ctx, p.Store, p.ref, winner.ChargedBytes, gcm, []byte(aad), func(b []byte) bool { return string(b) == sample }))
		require.NoError(t, s.DeleteOne(ctx, a.AttemptID))
		return copy(b, sample), io.EOF
	})
	require.Error(t, s.Save(ctx, r, 1, first))
	count, err := p.DeleteTenant(ctx, "sample")
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func TestDiagnosticS3(t *testing.T) {
	s, p, r := fixture(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture")
	var data atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPut {
			b, _ := io.ReadAll(req.Body)
			data.Store(b)
		} else {
			_, _ = w.Write(data.Load().([]byte))
		}
	}))
	defer server.Close()
	store, err := blob.NewS3Store(t.Context(), blob.Config{Bucket: "fixture", Endpoint: server.URL, UsePathStyle: true}, "instance")
	require.NoError(t, err)
	p.Store, s.API.BuildingPictureStorage.Backend = store, blob.BackendS3
	require.NoError(t, s.Save(p.db.Statement.Context, r, 1, strings.NewReader(sample)))
}
