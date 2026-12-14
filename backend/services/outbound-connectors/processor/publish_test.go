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
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/devicechain-io/dc-outbound-connectors/model"
	"github.com/devicechain-io/dc-outbound-connectors/publish"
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
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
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

func TestPublishNeverMixesCredentialsAcrossDestinationChanges(t *testing.T) {
	warm, api, sent := newPublishTestExecutor(t)
	ctx := core.WithTenant(context.Background(), "acme")
	seedMQTT(t, api, ctx, "pager", "original")
	checkSend := func(host, password string) {
		t.Helper()
		sent.called = false
		require.NoError(t, warm.Execute(ctx, publishReq("pager")).err)
		require.True(t, sent.called)
		target := sent.target.(connectorspec.MQTTTarget)
		require.Len(t, target.Brokers, 1)
		assert.Equal(t, host, target.Brokers[0].Host)
		assert.Equal(t, password, target.Password)
	}
	checkSend("b:1883", "original")

	_, err := api.UpdateConnector(ctx, "pager", &model.ConnectorUpdateRequest{
		Config: dcgraphql.OptionalStringOf(`{"urls":["tcp://other:1883"],"topic":"alerts","username":"u"}`),
		Secret: dcgraphql.OptionalStringOf("replacement"),
	}, nil)
	require.NoError(t, err)

	// A fresh worker sees the new credential while the old broker is still published.
	fresh := NewExecutor(NewSecretResolver(api.Secrets), api, loopbackGuard(), time.Second)
	fresh.send = sent.fn
	sent.called = false
	res := fresh.Execute(ctx, publishReq("pager"))
	assert.False(t, sent.called, "must not send the replacement to the old broker")
	assert.True(t, res.retryable, "publishing the draft can resolve the mismatch")

	// The first worker must not reuse its cached credential at the new broker.
	_, err = api.PublishConnector(ctx, "pager", nil, nil, "alice", nil)
	require.NoError(t, err)
	checkSend("other:1883", "replacement")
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

func TestHandlePublishRetriesAfterVersionQueryFailure(t *testing.T) {
	e, api, sent := newPublishTestExecutor(t)
	seedMQTT(t, api, core.WithTenant(context.Background(), "acme"), "pager", "")
	queries := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:version_query_failure", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.ConnectorVersion); ok {
			queries++
			if queries == 1 {
				_ = tx.AddError(errors.New("connector versions temporarily unavailable"))
			}
		}
	}))
	dead, index := &fakeWriter{}, &fakeWriter{}
	c := NewDispatchConsumer(&fakeReader{}, dead, index, testProducer(), e, nil, 5*time.Second, nil, 1,
		nil, core.NewReadPacer(nil, "test"))
	req := publishReq("pager")
	firstAck, retryAck := &countingAcker{}, &countingAcker{}
	first := withDispatchOrigin(wireMsg(t, dispatchSubject, 1, req, firstAck), 5)

	c.handle(context.Background(), first)
	require.Equal(t, 1, queries)
	require.False(t, sent.called)
	require.Zero(t, firstAck.n, "a failed version query must leave the dispatch for redelivery")
	require.Empty(t, dead.written())
	require.Empty(t, index.written())

	retry := withDispatchOrigin(messaging.NewConsumedMessage(first.Subject, first.Value, 2, nil, retryAck), 5)
	c.handle(context.Background(), retry)
	require.Equal(t, 2, queries)
	require.True(t, sent.called)
	require.Equal(t, req.Payload, sent.payload)
	require.Equal(t, 1, retryAck.n)
	require.Empty(t, dead.written())
	require.Empty(t, index.written())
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
