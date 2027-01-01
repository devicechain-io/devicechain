// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// In a subprocess only. Fail even a one-byte append to an already open block.
func failWrites(t *testing.T) func() {
	signal.Ignore(syscall.SIGXFSZ)
	var old syscall.Rlimit
	require.NoError(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old))
	require.NoError(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Max: old.Max}))
	return func() { require.NoError(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old)) }
}

func TestCaptureWriteErrorSticks(t *testing.T) {
	if dctest.RunInSubprocess(t) {
		return
	}
	a := brokerStartAgent(t, t.TempDir(), -1, &syncBuffer{})
	_, err := a.bootstrapStream(t.Context())
	require.NoError(t, err)
	a.srv, err = a.newServer(t.Context(), false)
	require.NoError(t, err)
	defer a.srv.Shutdown()
	require.NoError(t, a.connect())
	defer a.nc.Close()
	const subject = "test.tenant1.devices.dev1.events"
	_, err = a.js.Publish(subject, nil)
	require.NoError(t, err)
	restore := failWrites(t)
	_, err = a.js.Publish(subject, nil, nats.AckWait(time.Second))
	require.Error(t, err)
	restore()
	require.NoError(t, persistAckedCount(a.cfg.Local.StoreDir, 0))
	_, err = a.js.Publish(subject, nil, nats.AckWait(time.Second))
	require.Error(t, err)
	require.ErrorContains(t, a.js.DeleteMsg(captureStream, 1), "file too large")
	require.EqualValues(t, 1, a.spoolDepth())
}

// Queue two more real publishes between the MQTT write failure and
// notification. One critical log line must account for the entire burst.
type burstLog struct {
	natsserver.Logger
	nc   *nats.Conn
	once sync.Once
}

func (l *burstLog) Errorf(format string, v ...any) {
	if strings.Contains(format, "] Critical write error") {
		l.once.Do(func() {
			for range 2 {
				_ = l.nc.Publish("test.tenant1.devices.dev2.events", nil)
			}
			_ = l.nc.FlushTimeout(time.Second)
		})
	}
	l.Logger.Errorf(format, v...)
}

// Each store latches its own first write error. One that is not the capture
// stream would otherwise stay broken, unseen, until the process restarts.
func TestAnyStoreWriteErrorStopsTheBroker(t *testing.T) {
	for format, stops := range map[string]bool{
		"Filestore [" + captureStream + "] Critical write error: %v":      true,
		"Filestore [$MQTT_msgs] Critical write error: %v":                 true,
		"Filestore [KV_" + cmdLedgerBucket + "] Critical write error: %v": true,
		"Filestore [" + captureStream + "] Resource not found: %v":        false,
		"Critical write error: %v":                                        false,
	} {
		a := brokerStartAgent(t, t.TempDir(), -1, &syncBuffer{})
		ctx, stop := context.WithCancel(t.Context())
		l := &brokerLog{Logger: discardLog{}, agent: a, stop: stop}
		l.Errorf(format, syscall.ENOSPC)
		require.Equal(t, stops, ctx.Err() != nil, format)
		require.Equal(t, stops, a.writeFault.Load() != nil, format)
		stop()
	}
}

type discardLog struct{ natsserver.Logger }

func (discardLog) Errorf(string, ...any) {}

func TestCaptureWriteRecovery(t *testing.T) {
	if dctest.RunInSubprocess(t) {
		return
	}
	dir := t.TempDir()
	if fs := os.Getenv("DC_EDGE_SMALL_FS"); fs != "" {
		// Only use a dedicated small scratch filesystem.
		var st syscall.Statfs_t
		require.NoError(t, syscall.Statfs(fs, &st))
		require.LessOrEqual(t, st.Blocks*uint64(st.Bsize), uint64(64<<20))
		var err error
		dir, err = os.MkdirTemp(fs, "edge-")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, dctest.RemoveJetStreamStoreDir(dir)) })
	}
	cloudPort := freePort(t)
	addr := fmt.Sprintf("127.0.0.1:%d", cloudPort)
	cfg := cmdConfig(addr, dir)
	cfg.Local.ListenPort = freePort(t)
	cfg.ChildConfiguration = true
	var logs syncBuffer
	a := newAgentLog(t, cfg, &logs)
	stop := sync.OnceFunc(runReady(t, a))
	t.Cleanup(stop)
	local, base := a.mqttAddr(t), "http://"+a.metricsAddr()
	dev := mqtt.NewClient(testMQTTOptions(local, "sensor").SetAutoReconnect(false))
	defer dev.Disconnect(0)
	connect := dev.Connect()
	require.True(t, connect.WaitTimeout(5*time.Second))
	require.NoError(t, connect.Error())
	const topic = "test/tenant1/devices/dev1/events"
	for i := 1; i <= 2; i++ {
		tok := dev.Publish(topic, 1, false, fmt.Sprintf(`{"n":%d}`, i))
		require.True(t, tok.WaitTimeout(5*time.Second))
		require.NoError(t, tok.Error())
	}
	waitUntil(t, 5*time.Second, func() bool { return a.spoolDepth() == 2 })
	prefix := "edge:" + a.installId + ":" + a.streamEpoch + ":"
	a.srv.SetLoggerV2(&burstLog{Logger: a.srv.Logger(), nc: a.nc}, false, false, false)
	var restore func()
	if os.Getenv("DC_EDGE_SMALL_FS") == "" {
		restore = failWrites(t)
	} else {
		path := filepath.Join(dir, "fill")
		f, err := os.Create(path)
		require.NoError(t, err)
		for buf := make([]byte, 65536); err == nil; {
			_, err = f.Write(buf)
		}
		require.ErrorIs(t, err, syscall.ENOSPC)
		require.NoError(t, f.Close())
		restore = func() { require.NoError(t, os.Remove(path)) }
	}
	dev.Publish(topic, 1, false, make([]byte, 65536))
	metric := func(line string) bool {
		_, body := httpGet(t, base+"/metrics")
		return strings.Contains(body, "devicechain_edge_"+line+"\n")
	}
	waitUntil(t, 4*time.Second, func() bool { return metric("store_unwritable 1") })
	code, _ := httpGet(t, base+"/healthz")
	require.Equal(t, 503, code)
	waitUntil(t, 4*time.Second, func() bool { return !dev.IsConnectionOpen() })
	// Hold the fault through the first retry. Reading stream info or creating
	// an empty file is still possible with the limit in place.
	waitUntil(t, 6*time.Second, func() bool { return strings.Contains(logs.String(), "cannot reopen capture store") })
	if c, err := net.DialTimeout("tcp", local, time.Second); err == nil {
		c.Close()
		t.Fatal("local MQTT listener still open on a broken store")
	}
	require.True(t, metric("capture_failed_total 3"), logs.String())
	require.Equal(t, 1, strings.Count(logs.String(), "store write failed"))
	restore()
	waitUntil(t, 12*time.Second, func() bool {
		code, _ := httpGet(t, base+"/healthz")
		return code == 200 && metric("store_unwritable 0")
	})
	devicePublish(t, local, "reconnected", topic, []byte(`{"n":3}`))
	waitUntil(t, 5*time.Second, func() bool { return a.spoolDepth() == 3 })
	for i := 1; i <= 3; i++ {
		m, err := a.js.GetMsg(captureStream, uint64(i))
		require.NoError(t, err)
		require.JSONEq(t, fmt.Sprintf(`{"n":%d}`, i), string(m.Data))
	}
	cloud := newCloudBroker(t, cloudPort, dctest.JetStreamStoreDir(t))
	t.Cleanup(cloud.Shutdown)
	got := make(chan mqtt.Message, 8)
	cloudSubscribe(t, addr, "observer", got)
	for range 3 {
		select {
		case m := <-got:
			var event struct {
				N     int
				AltID string
			}
			require.NoError(t, json.Unmarshal(m.Payload(), &event))
			require.Equal(t, fmt.Sprint(prefix, event.N), event.AltID)
		case <-time.After(20 * time.Second):
			t.Fatal("backlog did not reach cloud")
		}
	}
	waitUntil(t, 5*time.Second, func() bool { return a.spoolDepth() == 0 })
	require.True(t, metric("capture_failed_total 3"))
	require.True(t, metric("dropped_total 0"))

	r := &cmdRig{t: t, a: a, agentAddr: local, cloud: mqttConnect(t, addr, "platform")}
	r.child("dev1")
	r.send("dev1", cmdEnvelope("after-reopen", "dev1", "nonce", ""))
	select {
	case <-r.childGot:
	case <-time.After(10 * time.Second):
		t.Fatal("command downlink did not rebind")
	}

	// An ordinary stop after a recovery leaves the store open until the drain
	// has settled the batch it holds.
	a.sent.mu.Lock()
	unlock := sync.OnceFunc(a.sent.mu.Unlock)
	defer unlock()
	received := a.received.Load()
	devicePublish(t, local, "before-stop", topic, []byte(`{"n":4}`))
	waitUntil(t, 5*time.Second, func() bool { return a.received.Load() > received })
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	select {
	case <-stopped:
		t.Fatal("stopped while the drain held a batch")
	case <-time.After(time.Second):
	}
	require.True(t, a.srv.Running(), "the store closed under the drain")
	unlock()
	<-stopped
}
