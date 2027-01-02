// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const examplePartsJSON = `{"spdxVersion":"SPDX-2.3","packages":[]}`

func partsCaller(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant), &auth.Claims{
		Tenant: tenant, Username: "sample", TokenType: auth.TokenTypeAccess, Authorities: []string{"*"},
	})
}

func partsAPI(t *testing.T) *Api {
	e := newUpdateEnv(t)
	e.availableArtifact(t, "acme", "sample", "1", []byte("image"))
	e.api.SBOMPreview.Enabled = true
	e.api.SBOMPreview.Tenants = map[string]bool{"acme": true, "globex": true}
	return e.api
}

func TestPartsNoStoredFile(t *testing.T) {
	api, ctx := partsAPI(t), partsCaller("acme")
	req := validRequest("pending", []byte("incomplete"))
	req.Version = "2"
	_, err := api.CreateArtifact(ctx, req)
	require.NoError(t, err)
	_, err = api.RetireArtifact(ctx, "pending")
	require.NoError(t, err)
	_, err = api.BeginParts(ctx, "pending")
	require.ErrorIs(t, err, ErrPartsConflict)
}

func TestPartsSameExpectedRevision(t *testing.T) {
	api, ctx := partsAPI(t), partsCaller("acme")
	attach := func(expected string) (string, error) {
		l, err := api.BeginParts(ctx, "sample")
		require.NoError(t, err)
		return l.AttachParts(ctx, expected, []byte(examplePartsJSON))
	}
	first, err := attach("")
	require.NoError(t, err)
	second, err := attach(first)
	require.NoError(t, err)
	_, err = attach(first)
	require.ErrorIs(t, err, ErrPartsConflict)
	var head SBOMHead
	require.NoError(t, api.RDB.DB(ctx).First(&head).Error)
	require.Equal(t, second, head.Revision)
}

func TestPartsRevisionTenantScope(t *testing.T) {
	api, ctx := partsAPI(t), partsCaller("acme")
	l, err := api.BeginParts(ctx, "sample")
	require.NoError(t, err)
	id, err := l.AttachParts(ctx, "", []byte(examplePartsJSON))
	require.NoError(t, err)
	_, err = api.PartsContent(partsCaller("globex"), id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// The second transaction publishes the revision. Commit it for real before
// returning an error to the caller.
type lostPartsReply struct {
	gorm.ConnPool
	db    *sql.DB
	calls int
}

func (p *lostPartsReply) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.db.BeginTx(ctx, opts)
	p.calls++
	if err == nil && p.calls == 2 {
		return &lostPartsTx{tx}, nil
	}
	return tx, err
}

type lostPartsTx struct{ *sql.Tx }

func (tx lostPartsTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return errors.New("lost commit answer")
}

func TestPartsLostCommitAnswer(t *testing.T) {
	api, ctx := partsAPI(t), partsCaller("acme")
	lease, err := api.BeginParts(ctx, "sample")
	require.NoError(t, err)
	db := api.RDB.Database
	pool, err := db.DB()
	require.NoError(t, err)
	inject := &lostPartsReply{ConnPool: pool, db: pool}
	db.Statement.ConnPool = inject
	id, err := lease.AttachParts(ctx, "", []byte(examplePartsJSON))
	require.NoError(t, err)
	require.GreaterOrEqual(t, inject.calls, 3)
	got, err := api.PartsContent(ctx, id)
	require.NoError(t, err)
	require.Equal(t, []byte(examplePartsJSON), got)
}
