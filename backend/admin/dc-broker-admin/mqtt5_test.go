// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
)

const hookInstance = "tinst"

// startAccountBroker is the broker with the three accounts the nats module renders when the
// Preview is on: the platform's APP (the administrator's platform reconcile, here as the no-auth
// user), MQTT5_PREVIEW with the generated listener and worker grants and the exports, and MQTT5_OPS
// with the hook's generated grant and the imports. A grant-free "inspector" in MQTT5_PREVIEW stands
// in for an operator, to look and to break things.
func startAccountBroker(t *testing.T, generation string) *natsserver.Server {
	t.Helper()
	users := map[string]map[string]natsauth.Permissions{}
	exports, err := natsauth.AddMQTT5PreviewPermissions(hookInstance, generation, users)
	require.NoError(t, err)
	login := func(user string, p natsauth.Permissions) map[string]any {
		return map[string]any{"user": user, "password": user, "permissions": p}
	}
	var exp, imp []map[string]any
	for _, subject := range exports {
		exp = append(exp, map[string]any{"service": subject, "accounts": []string{natsauth.MQTT5OpsAccount}})
		imp = append(imp, map[string]any{
			"service": map[string]string{"account": natsauth.MQTT5PreviewAccount, "subject": subject},
			"to":      natsauth.MQTT5OpsAPIPrefix + "." + strings.TrimPrefix(subject, "$JS.API."),
		})
	}
	preview := users[natsauth.MQTT5PreviewAccount]
	ops := users[natsauth.MQTT5OpsAccount]
	dir := t.TempDir()
	conf := map[string]any{
		"host": "127.0.0.1", "port": -1,
		"jetstream": map[string]string{"store_dir": dir},
		"accounts": map[string]any{
			"APP": map[string]any{"jetstream": "enabled", "users": []map[string]any{{"user": "app", "password": "app"}}},
			natsauth.MQTT5PreviewAccount: map[string]any{"jetstream": "enabled", "exports": exp, "users": []map[string]any{
				login(natsauth.MQTT5PreviewListenerUser, preview[natsauth.MQTT5PreviewListenerUser]),
				login(natsauth.MQTT5PreviewWorkerUser, preview[natsauth.MQTT5PreviewWorkerUser]),
				{"user": "inspector", "password": "inspector"},
			}},
			natsauth.MQTT5OpsAccount: map[string]any{"imports": imp, "users": []map[string]any{
				login(natsauth.MQTT5OpsUser, ops[natsauth.MQTT5OpsUser]),
			}},
		},
		"no_auth_user": "app",
	}
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false) // the broker's config parser reads ">" but not ">"
	require.NoError(t, enc.Encode(conf))
	path := filepath.Join(dir, "nats.conf")
	require.NoError(t, os.WriteFile(path, raw.Bytes(), 0o600))
	opts, err := natsserver.ProcessConfigFile(path)
	require.NoError(t, err)
	opts.NoLog, opts.NoSigs = true, true
	srv, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(15*time.Second))
	t.Cleanup(srv.Shutdown)
	return srv
}

func inspector(t *testing.T, srv *natsserver.Server) nats.JetStreamContext {
	t.Helper()
	nc, err := nats.Connect(srv.ClientURL(), nats.UserInfo("inspector", "inspector"))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	return js
}

// The hook binary end to end, as the chart runs it with the Preview on: it creates the generation
// over its MQTT5_OPS login, a re-run changes nothing, and once a queue is gone the run reports the
// incident, fails, and does not recreate it.
func TestTheHookCreatesThePreviewTopologyAndNeverRecreatesALostQueue(t *testing.T) {
	const gen = "3"
	srv := startAccountBroker(t, gen)
	path := instanceDocument(t, srv, false)
	args := []string{"reconcile", "--config", path, "--areas", "device-state"}
	e := env(map[string]string{
		"DC_INSTANCE_ID":    hookInstance,
		envMQTT5Preview:     mqtt5PreviewEnabled,
		envMQTT5Generation:  gen,
		envMQTT5OpsUser:     natsauth.MQTT5OpsUser,
		envMQTT5OpsPassword: natsauth.MQTT5OpsUser,
	})

	var first bytes.Buffer
	require.NoError(t, run(context.Background(), args, e, &first), first.String())
	js := inspector(t, srv)
	for _, lane := range messaging.MQTT5Lanes() {
		stream := messaging.MQTT5QueueStream(hookInstance, gen, lane)
		require.Contains(t, first.String(), "created   stream   "+stream)
		require.Contains(t, first.String(), "sealed    stream   "+stream)
		_, err := js.ConsumerInfo(stream, messaging.MQTT5QueueDurable(hookInstance, gen, lane))
		require.NoError(t, err)
	}
	require.Contains(t, first.String(), "created   bucket   "+messaging.MQTT5WorkerBucket(hookInstance, gen))
	require.Contains(t, first.String(), "reconciled MQTT 5 Preview generation 3 (10 created, 0 updated, 4 sealed)")

	var second bytes.Buffer
	require.NoError(t, run(context.Background(), args, e, &second), second.String())
	require.Contains(t, second.String(), "reconciled MQTT 5 Preview generation 3 (0 created, 0 updated, 0 sealed)")

	// The seal (the heartbeat bucket) lost on its own is an incident too: the queues record that the
	// generation completed, so the hook does not put the bucket back.
	bucket := messaging.MQTT5WorkerBucket(hookInstance, gen)
	require.NoError(t, js.DeleteStream(messaging.KvStreamName(bucket)))
	var sealLost bytes.Buffer
	require.ErrorIs(t, run(context.Background(), args, e, &sealLost), messaging.ErrMQTT5TopologyIncident)
	require.Contains(t, sealLost.String(), "incident  bucket   "+bucket)
	_, err := js.StreamInfo(messaging.KvStreamName(bucket))
	require.ErrorIs(t, err, nats.ErrStreamNotFound, "the hook re-created a completed generation's lost seal")

	lost := messaging.MQTT5QueueStream(hookInstance, gen, messaging.MQTT5LaneReports)
	require.NoError(t, js.DeleteStream(lost))
	var third bytes.Buffer
	err = run(context.Background(), args, e, &third)
	require.ErrorIs(t, err, messaging.ErrMQTT5TopologyIncident)
	require.Contains(t, third.String(), "incident  queue    "+lost)
	_, err = js.StreamInfo(lost)
	require.ErrorIs(t, err, nats.ErrStreamNotFound, "the hook recreated a lost queue")
}

// Off is the old run: no Preview variable, no second connection, nothing printed about it. A
// partial activation is a broken render, refused before anything connects.
func TestThePreviewNeedsItsGenerationAndLoginTogether(t *testing.T) {
	srv := startBroker(t)
	path := instanceDocument(t, srv, false)
	args := []string{"reconcile", "--config", path, "--areas", "device-state"}
	var out bytes.Buffer
	require.NoError(t, run(context.Background(), args, env(map[string]string{"DC_INSTANCE_ID": hookInstance}), &out))
	require.NotContains(t, out.String(), "MQTT 5")

	for name, c := range map[string]struct {
		extra map[string]string
		want  string
	}{
		"login without generation": {map[string]string{envMQTT5Preview: mqtt5PreviewEnabled, envMQTT5OpsUser: natsauth.MQTT5OpsUser, envMQTT5OpsPassword: "x"}, envMQTT5Generation},
		"generation without login": {map[string]string{envMQTT5Preview: mqtt5PreviewEnabled, envMQTT5Generation: "1"}, envMQTT5OpsUser},
		"no password":              {map[string]string{envMQTT5Preview: mqtt5PreviewEnabled, envMQTT5Generation: "1", envMQTT5OpsUser: natsauth.MQTT5OpsUser}, envMQTT5OpsPassword},
		"non-canonical generation": {map[string]string{envMQTT5Preview: mqtt5PreviewEnabled, envMQTT5Generation: "01", envMQTT5OpsUser: natsauth.MQTT5OpsUser, envMQTT5OpsPassword: "x"}, "canonical"},
		// The Secret's three keys present but empty: getenv reads them as unset, and only the
		// chart's literal switch says the Preview is on. Read as off, the hook would succeed having
		// reconciled nothing of it.
		"enabled with an empty Secret": {map[string]string{envMQTT5Preview: mqtt5PreviewEnabled, envMQTT5Generation: "", envMQTT5OpsUser: "", envMQTT5OpsPassword: ""}, "left these empty"},
		"values without the switch":    {map[string]string{envMQTT5Generation: "1", envMQTT5OpsUser: natsauth.MQTT5OpsUser, envMQTT5OpsPassword: "x"}, "all or nothing"},
		// The switch present but empty, as a malformed Job would carry it: present is not off.
		"an empty switch over an empty Secret": {map[string]string{envMQTT5Preview: "", envMQTT5Generation: "", envMQTT5OpsUser: "", envMQTT5OpsPassword: ""}, "the only value"},
		"an unknown switch value":              {map[string]string{envMQTT5Preview: "true", envMQTT5Generation: "1", envMQTT5OpsUser: natsauth.MQTT5OpsUser, envMQTT5OpsPassword: "x"}, "the only value"},
	} {
		t.Run(name, func(t *testing.T) {
			m := map[string]string{"DC_INSTANCE_ID": hookInstance}
			for k, v := range c.extra {
				m[k] = v
			}
			var out bytes.Buffer
			err := run(context.Background(), args, env(m), &out)
			require.ErrorContains(t, err, c.want)
			require.Empty(t, out.String(), "a broken activation is refused before anything is reconciled")
		})
	}
}
