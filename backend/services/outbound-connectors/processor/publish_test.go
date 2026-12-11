// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/devicechain-io/dc-outbound-connectors/model"
	"github.com/devicechain-io/dc-outbound-connectors/publish"
	"github.com/devicechain-io/dc-outbound-connectors/schema"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var publishTestRootKey = []byte("0123456789abcdef0123456789abcdef")

// newPublishTestExecutor builds an executor over a real connector store (sqlite) + secret
// store, with an injected fake sink that records what would be sent. Returns the executor,
// the api (to seed connectors), and a pointer to the last captured send.
func newPublishTestExecutor(t *testing.T) (*Executor, *model.Api, *capturedSend) {
	t.Helper()
	db := newReceiptTestDB(t)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, db.AutoMigrate(&model.Connector{}, &model.ConnectorVersion{}))
	require.NoError(t, rdb.CreateTenantTokenIndex(db, &model.Connector{}))
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kek, err := secrets.NewInstanceKeyProvider(publishTestRootKey)
	require.NoError(t, err)
	store := secrets.NewStore(db, kek)
	api := model.NewApi(&rdb.RdbManager{Database: db}, store)

	cap := &capturedSend{}
	e := NewExecutor(NewSecretResolver(store), api, loopbackGuard(), 10*time.Second)
	e.send = cap.fn
	return e, api, cap
}

func newReceiptTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		NowFunc: func() time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) },
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, schema.NewUsageConnectorReceiptsMigration().Migrate(db))
	return db
}

type capturedSend struct {
	called  bool
	target  connectorspec.Target
	payload string
	key     string
	err     error // when set, the fake send returns it (a transient sink failure)
}

func (c *capturedSend) fn(_ context.Context, t connectorspec.Target, payload []byte, key string) error {
	c.called = true
	c.target = t
	c.payload = string(payload)
	c.key = key
	return c.err
}

func publishReq(ref string) *connectorwire.ConnectorDispatchRequest {
	return &connectorwire.ConnectorDispatchRequest{
		Kind: connectorwire.ConnectorKindPublish, Tenant: "acme", IdempotencyKey: "idem-1",
		Payload: `{"temp":72}`, Publish: &connectorwire.PublishDispatch{ConnectorRef: ref},
	}
}

// seedMQTT creates + publishes an mqtt connector (optionally with a credential) and
// returns its token.
func seedMQTT(t *testing.T, api *model.Api, ctx context.Context, token, secret string) {
	t.Helper()
	var sec *string
	if secret != "" {
		sec = &secret
	}
	_, err := api.CreateConnector(ctx, &model.ConnectorCreateRequest{
		Token: token, Type: "mqtt", Config: `{"urls":["tcp://b:1883"],"topic":"alerts","username":"u"}`, Secret: sec,
	})
	require.NoError(t, err)
	_, err = api.PublishConnector(ctx, token, nil, nil, "alice", nil)
	require.NoError(t, err)
}

// TestExecutePublishSuccess resolves the published connector, injects the credential as
// the password, and sends the rendered payload.
func TestExecutePublishSuccess(t *testing.T) {
	e, api, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "pager", "p4ss")

	res := e.Execute(ctx, publishReq("pager"))
	require.NoError(t, res.err)
	assert.Equal(t, outcomeSent, res.outcome)
	require.True(t, cap.called)
	assert.Equal(t, `{"temp":72}`, cap.payload)
	assert.Equal(t, "idem-1", cap.key)

	// The built target carries the mqtt mapping + the resolved secret as the password.
	m, ok := cap.target.(connectorspec.MQTTTarget)
	require.True(t, ok, "an mqtt connector sends to an MQTTTarget, got %T", cap.target)
	assert.Equal(t, "alerts", m.Topic)
	assert.Equal(t, "u", m.Username)
	assert.Equal(t, "p4ss", m.Password)
}

// TestExecutePublishAnonymous sends with no password when the connector has no credential.
func TestExecutePublishAnonymous(t *testing.T) {
	e, api, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "anon", "")

	res := e.Execute(ctx, publishReq("anon"))
	require.NoError(t, res.err)
	assert.Equal(t, outcomeSent, res.outcome)
	m, ok := cap.target.(connectorspec.MQTTTarget)
	require.True(t, ok, "an mqtt connector sends to an MQTTTarget, got %T", cap.target)
	assert.Empty(t, m.Password, "an anonymous connector must send no password")
}

// TestExecutePublishConnectorNotFound is terminal (a dangling ConnectorRef).
func TestExecutePublishConnectorNotFound(t *testing.T) {
	e, _, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	res := e.Execute(ctx, publishReq("ghost"))
	assert.False(t, res.retryable)
	assert.Equal(t, outcomeInvalid, res.outcome)
	assert.False(t, cap.called)
}

// TestExecutePublishNotPublished is terminal (a draft-only connector).
func TestExecutePublishNotPublished(t *testing.T) {
	e, api, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &model.ConnectorCreateRequest{
		Token: "draft", Type: "mqtt", Config: `{"urls":["tcp://b:1883"],"topic":"t"}`,
	})
	require.NoError(t, err)
	res := e.Execute(ctx, publishReq("draft"))
	assert.False(t, res.retryable)
	assert.Equal(t, outcomeInvalid, res.outcome)
	assert.False(t, cap.called)
}

// TestExecutePublishUnsupportedType is terminal: a connector whose type is in the model
// vocabulary but has no generator shipped yet (gcp_pubsub, deferred) is recognized but
// dead-lettered as unsupported, never silently dropped. The write path now refuses
// gcp_pubsub, so the row is seeded as one stored before that refusal existed.
func TestExecutePublishUnsupportedType(t *testing.T) {
	e, api, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	_, err := api.CreateConnector(ctx, &model.ConnectorCreateRequest{
		Token: "g", Type: "gcp_pubsub", Config: `{"project":"p","topic":"t"}`,
	})
	require.Error(t, err, "the write path refuses an unsupported type")
	conn := &model.Connector{
		TokenReference: rdb.TokenReference{Token: "g"}, Type: "gcp_pubsub",
		Config: []byte(`{"project":"p","topic":"t"}`),
	}
	require.NoError(t, api.RDB.DB(ctx).Create(conn).Error)
	require.NoError(t, api.RDB.DB(ctx).Create(&model.ConnectorVersion{
		ConnectorID: conn.ID, Version: 1, Type: conn.Type, Config: conn.Config, PublishedBy: "alice",
	}).Error)

	res := e.Execute(ctx, publishReq("g"))
	assert.False(t, res.retryable)
	assert.Equal(t, outcomeUnsupported, res.outcome)
	assert.False(t, cap.called)
}

// TestExecutePublishSendFailureRetryable classifies a sink failure as transient.
func TestExecutePublishSendFailureRetryable(t *testing.T) {
	e, api, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "pager", "p4ss")
	cap.err = errors.New("broker unreachable")

	res := e.Execute(ctx, publishReq("pager"))
	assert.True(t, res.retryable)
	assert.Equal(t, outcomeRetry, res.outcome)
	assert.True(t, cap.called)
}

// TestExecutePublishNoStoreUnsupported: an executor with no connector store treats publish
// as terminal unsupported (httpCall-only deployment).
func TestExecutePublishNoStoreUnsupported(t *testing.T) {
	e := NewExecutor(NewSecretResolver(&fakeSecretStore{}), nil, loopbackGuard(), 10*time.Second)
	res := e.Execute(context.Background(), publishReq("x"))
	assert.False(t, res.retryable)
	assert.Equal(t, outcomeUnsupported, res.outcome)
}

// TestExecutePublishConfigErrorTerminal: a terminal target error from the sink
// (publish.ErrPublishConfig — a target no client can be built for) is dead-lettered as
// invalid, not retried.
func TestExecutePublishConfigErrorTerminal(t *testing.T) {
	e, api, cap := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "pager", "p4ss")
	cap.err = fmt.Errorf("wrapped: %w", publish.ErrPublishConfig)

	res := e.Execute(ctx, publishReq("pager"))
	assert.False(t, res.retryable)
	assert.Equal(t, outcomeInvalid, res.outcome)
	assert.True(t, cap.called)
}
