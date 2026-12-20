// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/google/uuid"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

var (
	identityBrokerOnce sync.Once
	identityBroker     *natsserver.Server
	identityBrokerDir  string
	identityBrokerErr  error
)

// jetStream gives each fixture a fresh connection to the shared broker.
func jetStream(t *testing.T) nats.JetStreamContext {
	t.Helper()
	identityBrokerOnce.Do(func() {
		identityBrokerDir, identityBrokerErr = os.MkdirTemp("", "identity-test-js-")
		if identityBrokerErr != nil {
			return
		}
		identityBroker, identityBrokerErr = natsserver.NewServer(&natsserver.Options{
			Host: "127.0.0.1", Port: -1, ServerName: "identity-test",
			JetStream: true, StoreDir: identityBrokerDir, NoSigs: true,
		})
		if identityBrokerErr != nil {
			return
		}
		go identityBroker.Start()
		if !identityBroker.ReadyForConnections(10 * time.Second) {
			identityBrokerErr = errors.New("the test broker never became ready")
		}
	})
	require.NoError(t, identityBrokerErr, "start shared JetStream broker")
	nc, err := nats.Connect(identityBroker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	return js
}

func stopIdentityBroker() error {
	if identityBroker != nil {
		identityBroker.Shutdown()
	}
	if identityBrokerDir == "" {
		return nil
	}
	return dctest.RemoveJetStreamStoreDir(identityBrokerDir)
}

func identityTestBucket(t *testing.T, js nats.JetStreamContext, cfg nats.KeyValueConfig) nats.KeyValue {
	t.Helper()
	cfg.Bucket += "-" + uuid.NewString()
	bucket, err := js.CreateKeyValue(&cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := js.DeleteKeyValue(cfg.Bucket); err != nil {
			t.Errorf("delete test bucket %s: %v", cfg.Bucket, err)
		}
	})
	return bucket
}

func TestIdentityFixturesShareJetStreamWithIsolatedBuckets(t *testing.T) {
	firstJS := jetStream(t)
	cfg := nats.KeyValueConfig{Bucket: "fixture-isolation"}
	first := identityTestBucket(t, firstJS, cfg)
	_, err := first.Put("key", []byte("first"))
	require.NoError(t, err)

	var secondName string
	ok := t.Run("second fixture", func(t *testing.T) {
		secondJS := jetStream(t)
		_, err := secondJS.KeyValue(first.Bucket())
		require.NoError(t, err, "both connections must reach the same broker")
		second := identityTestBucket(t, secondJS, cfg)
		secondName = second.Bucket()
		_, err = second.Get("key")
		require.ErrorIs(t, err, nats.ErrKeyNotFound, "a new bucket must start empty")
		_, err = second.Put("key", []byte("second"))
		require.NoError(t, err)
	})
	if !ok {
		return
	}
	_, err = firstJS.KeyValue(secondName)
	require.ErrorIs(t, err, nats.ErrBucketNotFound, "the second fixture's bucket must be deleted")
	entry, err := first.Get("key")
	require.NoError(t, err)
	require.Equal(t, []byte("first"), entry.Value())
}
