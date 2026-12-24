// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/partition"
)

// command-delivery's claim-owner transport watches the placement mirror, so its login holds the
// read grant for that one bucket. The broker is the judge: the watch is served, and every other
// consumer, bucket, key write and stream change is refused (a refused request is only a timeout
// to the client, so the server's violation log is what is read).
func TestCommandDeliveryReadsPlacementAndNothingElse(t *testing.T) {
	const instance = "plc"
	b := permtest.Start(t, instance, permtest.WithOpenUser())
	placement := messaging.PartitionPlacementBucketName(instance)
	other := messaging.KvStreamName(messaging.LockBucketName(instance))

	seed, err := b.ConnectOpen(t).JetStream()
	require.NoError(t, err)
	store, err := seed.KeyValue(placement)
	require.NoError(t, err)
	_, err = store.Put(partition.TableKey, []byte("table"))
	require.NoError(t, err)

	js, err := b.Connect(t, "command-delivery").JetStream()
	require.NoError(t, err)
	kv, err := js.KeyValue(placement)
	require.NoError(t, err)
	w, err := kv.Watch(partition.TableKey)
	require.NoError(t, err)
	entry := <-w.Updates()
	require.Equal(t, "table", string(entry.Value()))
	require.NoError(t, w.Stop())
	b.RequireNoViolations(t)

	nc := b.Connect(t, "command-delivery")
	for _, subject := range []string{
		"$JS.API.CONSUMER.CREATE." + other + ".x",
		"$JS.API.CONSUMER.INFO." + other + ".x",
		"$JS.API.CONSUMER.DELETE." + other + ".x",
		"$JS.API.DIRECT.GET." + other,
		"$JS.API.STREAM.MSG.GET." + other,
		"$JS.API.STREAM.DELETE." + messaging.KvStreamName(placement),
		"$JS.API.STREAM.PURGE." + messaging.KvStreamName(placement),
		"$KV." + placement + "." + partition.TableKey,
	} {
		_, err := nc.Request(subject, nil, 300*time.Millisecond)
		require.ErrorIs(t, err, nats.ErrTimeout, subject)
		refused := false
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && !refused; time.Sleep(20 * time.Millisecond) {
			for _, v := range b.Violations() {
				refused = refused || strings.Contains(v, subject)
			}
		}
		require.True(t, refused, "the broker did not refuse "+subject)
	}
}
