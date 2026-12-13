// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/connectorwire"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-outbound-connectors/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublishVersionAndCredentialShareResolveBudget(t *testing.T) {
	e, api, sent := newPublishTestExecutor(t)
	ctx := core.WithTenant(t.Context(), "acme")
	seedMQTT(t, api, ctx, "pager", "password")
	var version, credential time.Time
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:resolve_deadlines", func(tx *gorm.DB) {
		switch tx.Statement.Dest.(type) {
		case *model.ConnectorVersion:
			version, _ = tx.Statement.Context.Deadline()
		case *secrets.Secret:
			credential, _ = tx.Statement.Context.Deadline()
		}
	}))

	start := time.Now()
	require.NoError(t, e.Execute(ctx, publishReq("pager")).err)
	require.True(t, sent.called)
	require.False(t, version.Before(start.Add(secretResolveTimeout)), "version lookup must get the resolve budget")
	require.False(t, version.After(time.Now().Add(secretResolveTimeout)), "version lookup exceeded the resolve budget")
	require.Equal(t, version, credential)
}

func TestBlockedVersionLookupCannotOutliveDispatchAckDeadline(t *testing.T) {
	for _, attempt := range []int{1, messaging.MaxDeliver} {
		t.Run(fmt.Sprintf("delivery-%d", attempt), func(t *testing.T) {
			e, api, sent := newPublishTestExecutor(t)
			seedMQTT(t, api, core.WithTenant(context.Background(), "acme"), "pager", "password")
			dead, index := &fakeWriter{}, &fakeWriter{}
			c := newIndexingConsumer(dead, index)
			c.executor = e

			// Take the only connection after the parent lookup. The real version
			// query must leave database/sql's wait queue while we still hold it.
			pool, err := api.RDB.Database.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = pool.Close() })
			var query *gorm.DB
			require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:block_version", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*model.ConnectorVersion); ok {
					query = tx
					conn, err := pool.Conn(t.Context())
					require.NoError(t, err)
					t.Cleanup(func() { _ = conn.Close() })
				}
			}))

			body, err := connectorwire.MarshalConnectorDispatchRequest(publishReq("pager"))
			require.NoError(t, err)
			msg, broker := capacityMessageOn(t, sendMargin+500*time.Millisecond, body)
			msg.NumDelivered = attempt
			// A watchdog beyond AckWait keeps a missing query deadline from hanging the test.
			ctx, cancel := context.WithDeadline(t.Context(), msg.AckDeadline().Add(time.Second))
			defer cancel()
			c.handle(ctx, msg)

			require.NotNil(t, query)
			require.Positive(t, pool.Stats().WaitCount)
			require.ErrorIs(t, query.Error, context.DeadlineExceeded)
			require.True(t, time.Now().Before(msg.AckDeadline()), "version lookup outlived AckWait")
			deadline, ok := query.Statement.Context.Deadline()
			require.True(t, ok)
			require.Equal(t, msg.AckDeadline().Add(-sendMargin), deadline)
			require.False(t, sent.called)
			if attempt < messaging.MaxDeliver {
				require.Equal(t, 1, unackedOn(t, broker))
				require.Empty(t, dead.written())
				require.Empty(t, index.written())
				return
			}
			letters := dead.written()
			require.Len(t, letters, 1)
			require.Equal(t, body, letters[0].Value)
			require.Equal(t, outcomeDead, letters[0].Headers[deadletter.HeaderDeadReason])
			require.Equal(t, deadletter.ReasonExhausted, indexEnvelope(t, index).Reason)
			require.Eventually(t, func() bool { return unackedOn(t, broker) == 0 }, 5*time.Second, 20*time.Millisecond)
		})
	}
}
