// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"

	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/devicechain-io/dc-outbound-connectors/model"
)

type connRow struct {
	token     string
	id        uint
	typ       string // the PUBLISHED type
	draftTyp  string // the mutable draft's type, when it has been edited away from the published one
	cfg       string
	draftCfg  string // the draft's config when it differs from the published one
	published bool
	listErr   error
	readErr   error
}

type fakeStore struct {
	rows       []connRow
	listCalls  int
	tenantSeen string
	listErr    error
}

func (s *fakeStore) ConnectorIDsAfter(ctx context.Context, after uint) ([]uint, error) {
	s.listCalls++
	s.tenantSeen, _ = core.TenantFromContext(ctx)
	if s.listErr != nil {
		return nil, s.listErr
	}
	var ids []uint
	for _, r := range s.rows {
		if r.id > after {
			ids = append(ids, r.id)
		}
		if len(ids) == rdb.MaxPageSize {
			break
		}
	}
	return ids, nil
}

func (s *fakeStore) LatestPublishedConnectorByID(_ context.Context, id uint) (*model.ConnectorVersion, error) {
	for i := range s.rows {
		r := &s.rows[i]
		if r.id != id {
			continue
		}
		if r.readErr != nil {
			return nil, r.readErr
		}
		if !r.published {
			return nil, model.ErrNotPublished
		}
		return &model.ConnectorVersion{ConnectorID: r.id, Type: r.typ, Config: datatypes.JSON(r.cfg)}, nil
	}
	return nil, gorm.ErrRecordNotFound
}

type fakeSecrets struct {
	byHandle map[string]string
	// store, when set, makes the fake behave like the real resolver: a credential is only
	// handed out while the draft's credential destination still matches the published version.
	store *fakeStore
	err   error
	calls int
}

func (f *fakeSecrets) ResolveConnectorSecret(_ context.Context, version *model.ConnectorVersion) (string, error) {
	handle := model.ConnectorSecretName(version.ConnectorID)
	f.calls++
	if f.store != nil {
		for _, r := range f.store.rows {
			if r.id != version.ConnectorID {
				continue
			}
			draftTyp, draftCfg := r.typ, r.cfg
			if r.draftTyp != "" {
				draftTyp = r.draftTyp
			}
			if r.draftCfg != "" {
				draftCfg = r.draftCfg
			}
			published := connectorspec.Binding(version.Type, version.Config)
			if len(published.Diff(connectorspec.Binding(draftTyp, datatypes.JSON(draftCfg)))) != 0 {
				return "", errors.New("published connector and draft have different credential destinations")
			}
		}
	}
	if f.err != nil {
		return "", f.err
	}
	if v, ok := f.byHandle[handle]; ok {
		return v, nil
	}
	return "", secrets.ErrSecretNotFound
}

func cfg(integration string) string {
	return fmt.Sprintf(`{"networkServer":"chirpstack_v4","baseUrl":"https://cs.example.com/","integration":%q}`, integration)
}

const lw = "lorawan_downlink"

// Exercise the real ID scan and both published versions without making a
// database round trip for every unpublished draft in the middle.
type pagedLinks struct {
	*model.Api
	first, last uint
}

func (s pagedLinks) LatestPublishedConnectorByID(ctx context.Context, id uint) (*model.ConnectorVersion, error) {
	if id != s.first && id != s.last {
		return nil, model.ErrNotPublished
	}
	return s.Api.LatestPublishedConnectorByID(ctx, id)
}

func TestStoreLinksResolvesSameIntegrationInTwoTenants(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.Connector{}, &model.ConnectorVersion{}))
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kek, err := secrets.NewInstanceKeyProvider([]byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	api := model.NewApi(&rdb.RdbManager{Database: db}, secrets.NewStore(db, kek))
	tenants := []string{"acme", "other"}
	for _, tenant := range tenants {
		ctx := core.WithTenant(context.Background(), tenant)
		key := tenant + "-key"
		config := fmt.Sprintf(`{"networkServer":"chirpstack_v4","baseUrl":"https://%s.example.com","integration":"cs1"}`, tenant)
		_, err := api.CreateConnector(ctx, &model.ConnectorCreateRequest{Token: "link", Type: lw, Config: config, Secret: &key})
		require.NoError(t, err)
		_, err = api.PublishConnector(ctx, "link", nil, nil, "author", nil)
		require.NoError(t, err)
	}
	for _, conflictingParent := range []bool{false, true} {
		links := NewStoreLinks(api, api)
		for range 2 { // cold, then warm, alternating tenants on the same cache
			for i, tenant := range tenants {
				parent := context.Background()
				if conflictingParent {
					parent = core.WithTenant(parent, tenants[1-i])
				}
				target, err := links.Resolve(parent, tenant, "cs1")
				require.NoError(t, err)
				require.Equal(t, "https://"+tenant+".example.com", target.BaseURL.String())
				require.Equal(t, tenant+"-key", target.APIKey)
			}
		}
	}
}

func TestStoreLinksRefusesAmbiguityAcrossChangingPages(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.Connector{}, &model.ConnectorVersion{}))
	api := model.NewApi(&rdb.RdbManager{Database: db}, nil)
	ctx := core.WithTenant(context.Background(), "acme")
	rows := make([]model.Connector, rdb.MaxPageSize+1)
	now := time.Now()
	for i := range rows {
		rows[i].CreatedAt = now
		rows[i].Token = fmt.Sprintf("link-%05d", i)
		rows[i].Type = lw
		rows[i].Config = datatypes.JSON(cfg("cs1"))
	}
	require.NoError(t, api.RDB.DB(ctx).CreateInBatches(&rows, 50).Error)
	for _, c := range []model.Connector{rows[0], rows[rdb.MaxPageSize]} {
		_, err := api.PublishConnector(ctx, c.Token, nil, nil, "author", nil)
		require.NoError(t, err)
	}
	check := func() {
		t.Helper()
		sec := &fakeSecrets{byHandle: map[string]string{model.ConnectorSecretName(rows[0].ID): "key"}}
		links := NewStoreLinks(pagedLinks{api, rows[0].ID, rows[rdb.MaxPageSize].ID}, sec)
		for range 2 {
			target, err := links.Resolve(ctx, "acme", "cs1")
			require.ErrorIs(t, err, ErrAmbiguous)
			require.Empty(t, target)
		}
		require.Zero(t, sec.calls)
	}
	check() // Stable two-page control.
	removed := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:shrink", func(tx *gorm.DB) {
		if !removed && tx.Statement.Table == "connector_versions" {
			// Page one is loaded. Removing an unrelated draft moves the
			// second match behind the old offset for page two.
			removed = true
			res := api.RDB.DB(ctx).Unscoped().Delete(&rows[1])
			require.NoError(t, res.Error)
			require.EqualValues(t, 1, res.RowsAffected)
		}
	}))
	check()
	require.True(t, removed)
}

func TestStoreLinksRefusesTenFullPages(t *testing.T) {
	st := &fakeStore{rows: make([]connRow, maxLinkPages*rdb.MaxPageSize)}
	for i := range st.rows {
		st.rows[i].id = uint(i + 1)
	}
	st.rows[0] = connRow{id: 1, typ: lw, cfg: cfg("cs1"), published: true}
	sec := &fakeSecrets{byHandle: map[string]string{model.ConnectorSecretName(1): "key"}}
	target, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
	require.ErrorIs(t, err, ErrBadLink)
	require.Empty(t, target)
	require.Equal(t, maxLinkPages, st.listCalls)
	require.Zero(t, sec.calls)
}

func TestStoreLinksResolvesThePublishedLinkForTheIntegration(t *testing.T) {
	st := &fakeStore{rows: []connRow{
		{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true},
		{token: "b", id: 2, typ: lw, cfg: cfg("other"), published: true},
		{token: "mqtt", id: 3, typ: "mqtt", cfg: `{}`, published: true},
	}}
	sec := &fakeSecrets{byHandle: map[string]string{model.ConnectorSecretName(1): "KEY-1", model.ConnectorSecretName(2): "KEY-2"}}
	l := NewStoreLinks(st, sec)

	tg, err := l.Resolve(context.Background(), "acme", "cs1")
	require.NoError(t, err)
	require.Equal(t, "KEY-1", tg.APIKey, "the secret is the matched connector's, keyed by its immutable id")
	require.Equal(t, "https://cs.example.com", tg.BaseURL.String(), "trailing slash trimmed")
	require.Equal(t, "cs1", tg.Integration)
	require.Equal(t, "acme", st.tenantSeen, "the lookup runs in the command's tenant")
}

func TestStoreLinksDefiniteAbsences(t *testing.T) {
	sec := &fakeSecrets{byHandle: map[string]string{model.ConnectorSecretName(1): "K", model.ConnectorSecretName(2): "K"}}
	t.Run("none", func(t *testing.T) {
		_, err := NewStoreLinks(&fakeStore{}, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrNoLink)
	})
	t.Run("a draft is not a link", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: false}}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrNoLink)
	})
	t.Run("deleted between list and read", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true, readErr: gorm.ErrRecordNotFound}}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrNoLink)
	})
	t.Run("two links name the integration: fail closed, never pick one", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{
			{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true},
			{token: "b", id: 2, typ: lw, cfg: cfg("cs1"), published: true},
		}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrAmbiguous)
	})
	t.Run("a draft duplicate does not make it ambiguous", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{
			{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true},
			{token: "b", id: 2, typ: lw, cfg: cfg("cs1"), published: false},
		}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.NoError(t, err)
	})
	t.Run("a draft retyped away from the link does not hide the published link", func(t *testing.T) {
		// Editing the draft of a published downlink connector to another type changes nothing live
		// until it is published, so the live link must still resolve.
		st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, draftTyp: "mqtt", cfg: cfg("cs1"), published: true}}}
		tg, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.NoError(t, err)
		require.Equal(t, "cs1", tg.Integration)
	})
	t.Run("hiding one of two published links by retyping its draft does not bypass the ambiguity refusal", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{
			{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true},
			{token: "b", id: 2, typ: lw, draftTyp: "mqtt", cfg: cfg("cs1"), published: true},
		}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrAmbiguous)
	})
	t.Run("a draft retyped TO the link type is not a link until published as one", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: "mqtt", draftTyp: lw, cfg: cfg("cs1"), published: true}}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrNoLink)
	})
	t.Run("no credential: unusable", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{{token: "a", id: 9, typ: lw, cfg: cfg("cs1"), published: true}}}
		_, err := NewStoreLinks(st, &fakeSecrets{}).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrBadLink)
	})
	t.Run("a stored config that fails the parser: unusable", func(t *testing.T) {
		st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, published: true,
			cfg: `{"networkServer":"chirpstack_v4","baseUrl":"ftp://x","integration":"cs1"}`}}}
		_, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
		require.ErrorIs(t, err, ErrBadLink)
	})
}

func TestStoreLinksTransientFailuresAreNotCachedAndAreNotAbsences(t *testing.T) {
	st := &fakeStore{listErr: errors.New("db down")}
	l := NewStoreLinks(st, &fakeSecrets{})
	_, err := l.Resolve(context.Background(), "acme", "cs1")
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrNoLink), "an unreadable store is not 'no link'")
	_, _ = l.Resolve(context.Background(), "acme", "cs1")
	require.Equal(t, 2, st.listCalls, "a failure is asked again")

	sec := &fakeSecrets{err: errors.New("secret store down")}
	st2 := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true}}}
	_, err = NewStoreLinks(st2, sec).Resolve(context.Background(), "acme", "cs1")
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrBadLink), "a secret-store outage is not an unusable link")
}

func TestStoreLinksCachesDefiniteAnswersBrieflyPerTenantAndIntegration(t *testing.T) {
	st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), published: true}}}
	sec := &fakeSecrets{byHandle: map[string]string{model.ConnectorSecretName(1): "K"}}
	l := NewStoreLinks(st, sec)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	_, err := l.Resolve(context.Background(), "acme", "cs1")
	require.NoError(t, err)
	_, err = l.Resolve(context.Background(), "acme", "cs1")
	require.NoError(t, err)
	require.Equal(t, 1, st.listCalls, "served from the cache")

	// Another tenant never reads acme's entry.
	_, err = l.Resolve(context.Background(), "globex", "cs1")
	require.NoError(t, err)
	require.Equal(t, 2, st.listCalls)

	now = now.Add(linkCacheTTL + time.Second)
	_, err = l.Resolve(context.Background(), "acme", "cs1")
	require.NoError(t, err)
	require.Equal(t, 3, st.listCalls, "expired")
}

func TestStoreLinksNeverUsesACredentialForAMovedDestination(t *testing.T) {
	moved := `{"networkServer":"chirpstack_v4","baseUrl":"https://elsewhere.example.com/","integration":"cs1"}`
	st := &fakeStore{rows: []connRow{{token: "a", id: 1, typ: lw, cfg: cfg("cs1"), draftCfg: moved, published: true}}}
	sec := &fakeSecrets{store: st, byHandle: map[string]string{model.ConnectorSecretName(1): "KEY-1"}}
	tg, err := NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
	require.Error(t, err)
	require.Empty(t, tg.APIKey, "the credential sealed for the old destination must not travel to the new one")

	st.rows[0].draftCfg = ""
	tg, err = NewStoreLinks(st, sec).Resolve(context.Background(), "acme", "cs1")
	require.NoError(t, err)
	require.Equal(t, "KEY-1", tg.APIKey)
}
