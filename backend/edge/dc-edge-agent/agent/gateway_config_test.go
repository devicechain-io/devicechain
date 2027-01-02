// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"devicechain.io/examples/ota-device/slotupdate"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-edge-agent/industrial"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	dctest "github.com/devicechain-io/dc-microservice/test"
)

func testSite(dir string) industrial.Site {
	var c config.IndustrialReadsConfiguration
	_ = json.Unmarshal([]byte(`{"endpoints":[{"name":"press7","driver":"modbus-tcp","address":"127.0.0.1:1","children":["press7-motor"],
		"registers":[{"unit":1,"table":"input","first":0,"last":9}]}]}`), &c)
	return industrial.Site{StopFile: filepath.Join(dir, industrialStopFile), Endpoints: c.Endpoints}
}

func newGateway(dir, owner string, drivers map[string]industrial.Driver) *gatewayConfig {
	return &gatewayConfig{dir: dir, owner: owner, log: testLogger(), send: func([]byte) error { return nil }, write: writeTokenAtomic,
		reads: industrial.New("gw", testSite(dir), drivers, func(context.Context, []industrial.Reading) (int, error) { return 0, nil }, func() bool { return false }, testLogger())}
}

// openGateway is what a start of the agent does with its store.
func openGateway(t *testing.T, dir, owner string, drivers map[string]industrial.Driver) *gatewayConfig {
	t.Helper()
	c := newGateway(dir, owner, drivers)
	require.NoError(t, c.load())
	c.resume()
	t.Cleanup(func() { c.reads.Set(nil, 0) })
	return c
}

func gatewayRevision(t *testing.T, n int64, doc string) []byte {
	t.Helper()
	wire, err := ota.EncodeConfigRevision(n, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(doc))), doc)
	require.NoError(t, err)
	return wire
}

func TestGatewayReconnect(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("upgrade=%t", upgrade), func(t *testing.T) {
			addr := fmt.Sprintf("127.0.0.1:%d", startCloudBroker(t))
			r := &configRig{T: t, cloud: mqttConnect(t, addr, "platform"), reports: make(chan mqtt.Message, 32)}
			cfg := cmdConfigNoListener(addr, dctest.JetStreamStoreDir(t))
			cfg.Commands.Enabled, cfg.Status.Disabled = false, true
			require.NoError(t, json.Unmarshal([]byte(`{"industrialReads":{"enabled":true}}`), &cfg))
			if upgrade {
				pub, _, err := ed25519.GenerateKey(nil)
				require.NoError(t, err)
				der, err := x509.MarshalPKIXPublicKey(pub)
				require.NoError(t, err)
				keys := filepath.Join(t.TempDir(), "keys")
				require.NoError(t, os.WriteFile(keys, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))
				cfg.Update.Enabled, cfg.Update.TrustedKeysFile, cfg.Update.DownloadOrigin = true, keys, "https://updates.example.org"
				t.Setenv(slotupdate.RootEnv, t.TempDir())
				t.Setenv(slotupdate.SlotEnv, "")
			}
			a := newAgent(t, cfg, nil)
			a.Version = "2.1.1"
			up := a.uplink
			require.NoError(t, messaging.SubscribeMqttConfirmed(r.cloud, up.reportsTopic(), 1,
				func(_ mqtt.Client, m mqtt.Message) { r.reports <- m }, testMQTTConnect))
			defer runReady(t, a)()
			next := func() ota.DeviceReport {
				for {
					report, err := ota.DecodeDeviceReport(r.next(r.reports).Payload())
					require.NoError(t, err)
					if report.Kind != ota.KindInventory {
						return report
					}
				}
			}
			require.NotNil(t, next().Sync)
			r.send(r.cloud, up.desiredTopic(), gatewayRevision(t, 3, "{}"))
			received := next()
			require.NotNil(t, received.ConfigStatus, "unexpected %s", received.Kind)
			require.Equal(t, ota.ConfigReceived, received.ConfigStatus.Status)
			require.Equal(t, ota.ConfigApplied, next().ConfigStatus.Status)
			up.disconnect()
			// The durable outcome is replayed on the next connection even if the
			// first status was lost. Only the first delivery earns a receipt.
			for sync, replay := false, false; !sync || !replay; {
				report := next()
				if report.Sync != nil {
					require.False(t, sync)
					require.Equal(t, int64(3), report.Sync.Config.HaveRevision)
					sync = true
				} else {
					require.Equal(t, ota.ConfigApplied, report.ConfigStatus.Status)
					replay = true
				}
			}
			r.send(r.cloud, up.desiredTopic(), gatewayRevision(t, 3, "{}"))
			require.Equal(t, ota.ConfigApplied, next().ConfigStatus.Status)
			select {
			case m := <-r.reports:
				t.Fatalf("extra report %s", m.Payload())
			case <-time.After(250 * time.Millisecond):
			}
		})
	}
}

// Re-open the file at the first publication, before any PUBACK could arrive.
func TestGatewayCommitBeforeReport(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "test/tenant/gw", nil)
	called := false
	c.send = func(body []byte) error {
		called = true
		recovered := openGateway(t, dir, c.owner, nil)
		require.Equal(t, int64(3), recovered.state.Last.Revision)
		require.Equal(t, "{}", recovered.state.Accepted.Document)
		require.Equal(t, ota.ConfigApplied, recovered.state.Last.Status)
		return os.ErrClosed
	}
	c.receive(gatewayRevision(t, 3, "{}"))
	require.True(t, called)
	restart := openGateway(t, dir, c.owner, nil)
	var reports [][]byte
	restart.send = func(body []byte) error {
		reports = append(reports, body)
		return nil
	}
	restart.replay()
	require.Len(t, reports, 1)
	r, err := ota.DecodeDeviceReport(reports[0])
	require.NoError(t, err)
	require.Equal(t, restart.state.Last, *r.ConfigStatus)
}

func TestGatewayHighWater(t *testing.T) {
	dir := t.TempDir()
	var reports []ota.ConfigStatusReport
	open := func(owner string) *gatewayConfig {
		c := openGateway(t, dir, owner, nil)
		c.send = func(body []byte) error {
			r, err := ota.DecodeDeviceReport(body)
			require.NoError(t, err)
			reports = append(reports, *r.ConfigStatus)
			return nil
		}
		return c
	}
	c := open("gw")
	check := func(wire []byte, want string) {
		reports = nil
		c.receive(wire)
		require.NotEmpty(t, reports)
		require.Equal(t, want, reports[len(reports)-1].Status)
	}
	empty := gatewayRevision(t, 3, "{}")
	check(empty, ota.ConfigApplied)
	c = open("gw")
	check(gatewayRevision(t, 2, "{}"), ota.ConfigRejected)
	check(gatewayRevision(t, 3, `{"other":1}`), ota.ConfigRejected)
	check(empty, ota.ConfigApplied)
	require.Len(t, reports, 1)
	plan := gatewayRevision(t, 4, `{"industrialReadsV1":{"secret":"private"}}`)
	check(plan, ota.ConfigRejected)
	require.Equal(t, []string{"this agent cannot run industrial reads"}, reports[0].Errors)
	c = open("gw")
	require.Equal(t, "{}", c.state.Accepted.Document)
	check(plan, ota.ConfigRejected)
	require.Equal(t, c.state.Last, reports[0])
	check(empty, ota.ConfigRejected)
	check(gatewayRevision(t, 5, `{"industrialReadsV1":{"x":1},"industrialReadsV1":{}}`), ota.ConfigRejected)
	check(gatewayRevision(t, 6, `{"industrialReadsV1":{}}`), ota.ConfigApplied)
	for i, value := range []string{"null", "[]", "1", `{"x":"` + strings.Repeat("x", industrial.MaxPlanBytes) + `"}`} {
		check(gatewayRevision(t, int64(7+i), `{"industrialReadsV1":`+value+`}`), ota.ConfigRejected)
	}
}

func TestGatewayDigest(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "gw", nil)
	called := false
	c.send = func(body []byte) error {
		called = true
		r, err := ota.DecodeDeviceReport(body)
		require.NoError(t, err)
		require.Equal(t, ota.ConfigRejected, r.ConfigStatus.Status)
		return nil
	}
	c.receive(bytes.ReplaceAll(gatewayRevision(t, 1, "{}"), []byte("{}"), []byte("{ }")))
	require.True(t, called)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestGatewayForeignOrDamaged(t *testing.T) {
	dir := t.TempDir()
	c := openGateway(t, dir, "gw", nil)
	c.receive(gatewayRevision(t, 1, "{}"))
	path := filepath.Join(dir, gatewayFile)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, owner := range []string{"other", "gw"} {
		if owner == "gw" {
			before = bytes.ReplaceAll(before, []byte("APPLIED"), []byte("RECEIVED"))
			require.NoError(t, os.WriteFile(path, before, 0o600))
		}
		restart := newGateway(dir, owner, nil)
		require.Error(t, restart.load())
		restart.receive(gatewayRevision(t, 2, "{}"))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, before, got)
	}
}

const readingPlan = `{"industrialReadsV1":{"enabled":true,"sources":[{"endpoint":"press7","driver":"modbus-tcp","intervalSeconds":1,"points":[
	{"child":"press7-motor","metric":"t","unit":1,"table":"input","address":0,"type":"int16"}]}]}}`

// fieldRig follows a gateway configuration through restarts, with a driver that says when it runs.
type fieldRig struct {
	*testing.T
	dir     string
	running atomic.Int32
	reports []string
	known   map[string]industrial.Driver
	c       *gatewayConfig
}

func (r *fieldRig) start(drivers bool) {
	r.Helper()
	if r.c != nil {
		r.c.reads.Set(nil, 0)
	}
	r.known = nil
	if drivers {
		r.known = map[string]industrial.Driver{industrial.ModbusTCP: func(ctx context.Context, _ industrial.Source, _ industrial.Dial, _ industrial.Emit) error {
			r.running.Add(1)
			defer r.running.Add(-1)
			<-ctx.Done()
			return nil
		}}
	}
	r.c = openGateway(r.T, r.dir, "gw", r.known)
	r.c.send = func(body []byte) error {
		report, err := ota.DecodeDeviceReport(body)
		require.NoError(r, err)
		status := report.ConfigStatus.Status
		if status == ota.ConfigApplied {
			synctest.Wait()
			require.Equal(r, int32(1), r.running.Load(), "APPLIED while nothing runs")
		}
		r.reports = append(r.reports, status)
		return nil
	}
}

func (r *fieldRig) expect(running int32, reports ...string) {
	r.Helper()
	synctest.Wait()
	require.Equal(r, running, r.running.Load())
	require.Equal(r, reports, r.reports)
	r.reports = nil
}

// A plan the installed agent refused runs after an upgrade, from the same revision. After a
// return to the older agent it is no longer said to be applied, and it runs again after the next.
func TestGatewayPlanAcrossUpgrades(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &fieldRig{T: t, dir: t.TempDir()}
		plan := gatewayRevision(t, 4, readingPlan)
		r.start(false)
		r.c.receive(plan)
		r.c.receive(plan)
		r.expect(0, ota.ConfigRejected, ota.ConfigRejected)
		r.start(true)
		r.c.receive(plan)
		r.expect(1, ota.ConfigApplied)
		r.start(true)
		r.c.replay()
		r.expect(1, ota.ConfigApplied)
		r.start(false)
		r.c.replay()
		r.c.receive(plan)
		r.expect(0, ota.ConfigRejected, ota.ConfigRejected)
		r.start(true)
		r.c.replay()
		r.expect(1, ota.ConfigApplied)

		// The site's own stop is not reported as applied, and is not undone by the platform.
		stop := filepath.Join(r.dir, industrialStopFile)
		require.NoError(t, os.WriteFile(stop, nil, 0o600))
		r.c.receive(plan)
		r.expect(0, ota.ConfigRejected)
		require.NoError(t, os.Remove(stop))
		r.c.receive(plan)
		r.expect(1, ota.ConfigApplied)

		// A bad revision leaves the accepted plan running and is reported as what it is.
		r.c.receive(gatewayRevision(t, 5, `{"industrialReadsV1":{"enabled":1}}`))
		r.expect(1, ota.ConfigRejected)
		r.c.receive(gatewayRevision(t, 6, readingPlan+" "))
		r.expect(1, ota.ConfigReceived, ota.ConfigApplied)
		r.c.send = func([]byte) error { return nil }
		r.c.receive(gatewayRevision(t, 7, `{}`))
		r.expect(0, []string(nil)...)
	})
}

// Offline, a plan has 24 hours in all, however often the box restarts and whatever its clock says.
func TestGatewayPlanOfflineLease(t *testing.T) {
	for _, clock := range []string{"right", "behind"} {
		t.Run(clock, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &fieldRig{T: t, dir: t.TempDir()}
				r.start(true)
				plan := gatewayRevision(t, 4, readingPlan)
				r.c.receive(plan)
				r.expect(1, ota.ConfigReceived, ota.ConfigApplied)
				for hour := range 24 {
					if clock == "behind" {
						r.c.state.Renewed = time.Now().Add(1000 * time.Hour)
						require.True(t, r.c.save(r.c.state))
					}
					r.start(true)
					if hour < 20 {
						require.Empty(t, r.c.reads.Halted(), "hour %d", hour)
					}
					for range 6 {
						time.Sleep(leaseCharge)
						r.c.charge()
					}
				}
				r.start(true)
				r.c.replay()
				r.expect(0, ota.ConfigRejected)
				// The platform sends the same revision again: the site reads for another day.
				r.c.receive(plan)
				r.expect(1, ota.ConfigApplied)
				r.start(true)
				r.expect(1, []string(nil)...)
			})
		})
	}
}

type desiredMessage struct {
	fakeMessage
	body []byte
}

func (m desiredMessage) Payload() []byte { return m.body }

func TestDesiredIsolation(t *testing.T) {
	up := testUplink(t)
	up.desired = make(chan []byte, 1)
	up.config = &gatewayConfig{inbox: make(chan []byte, 1)}
	config := gatewayRevision(t, 1, "{}")
	update := []byte(`{"v":1,"kind":"update.cancel","attemptId":"a","assignmentId":"b"}`)
	for _, body := range [][]byte{config, config, update} {
		up.handleDesired(nil, desiredMessage{body: body})
	}
	require.Len(t, up.desired, 1)
	require.Len(t, up.config.inbox, 1)
	require.Equal(t, update, <-up.desired)
	require.Equal(t, config, <-up.config.inbox)
	for _, body := range [][]byte{update, update, config} {
		up.handleDesired(nil, desiredMessage{body: body})
	}
	require.Len(t, up.config.inbox, 1)
	require.Equal(t, config, <-up.config.inbox)
}

// Everything the updater acts on still reaches it now that kinds are listed.
func TestDesiredKindsOfTheUpdater(t *testing.T) {
	up := testUplink(t)
	up.desired = make(chan []byte, 3)
	for _, kind := range []string{ota.KindUpdateAssignment, ota.KindDownloadGrant, ota.KindUpdateCancel} {
		body := []byte(`{"v":1,"kind":"` + kind + `"}`)
		up.handleDesired(nil, desiredMessage{body: body})
		require.Len(t, up.desired, 1, kind)
		require.Equal(t, body, <-up.desired)
	}
}

// A sync without its config part does not decode, so it is passed on as it is.
func TestSyncWithoutConfigDoesNotPanic(t *testing.T) {
	up := testUplink(t)
	up.config = &gatewayConfig{}
	require.ErrorContains(t, reportSender{up}.Send([]byte(`{"v":1,"kind":"sync"}`)), "not connected")
}

// A plan that ends has ended before anything is written, and stays ended through a restart when
// nothing can be written. The old revision still fences what is older.
func TestGatewayPlanEndsBeforeTheWrite(t *testing.T) {
	for name, document := range map[string]string{"removed": "{}", "replaced": readingPlan + " "} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &fieldRig{T: t, dir: t.TempDir()}
				r.start(true)
				r.c.receive(gatewayRevision(t, 4, readingPlan))
				r.expect(1, ota.ConfigReceived, ota.ConfigApplied)
				full := func(string, string, string) error {
					synctest.Wait()
					require.Zero(t, r.running.Load(), "still reading at the write")
					_, err := os.Stat(filepath.Join(r.dir, gatewayFile))
					require.ErrorIs(t, err, os.ErrNotExist, "a crash here would start the old plan")
					return errors.New("no space left on device")
				}
				r.c.write = full
				r.c.receive(gatewayRevision(t, 5, document))
				r.c.charge()
				r.c.replay()
				r.expect(0, ota.ConfigRejected, ota.ConfigRejected)
				r.start(true)
				r.c.replay()
				r.c.receive(gatewayRevision(t, 3, readingPlan))
				r.expect(0, ota.ConfigRejected, ota.ConfigRejected)
				require.Zero(t, r.c.have.Load())
				r.c.receive(gatewayRevision(t, 6, readingPlan))
				r.expect(1, ota.ConfigReceived, ota.ConfigApplied)
				_, err := os.Stat(filepath.Join(r.dir, gatewayEndedFile))
				require.ErrorIs(t, err, os.ErrNotExist)
			})
		})
	}
}

// The spool closes after a write error and opens again in the same process. A plan goes on then, but
// not one that ended while the store could not be changed at all and still holds it.
func TestGatewayPlanWhenTheSpoolReopens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &fieldRig{T: t, dir: t.TempDir()}
		r.start(true)
		r.c.receive(gatewayRevision(t, 4, readingPlan))
		r.expect(1, ota.ConfigReceived, ota.ConfigApplied)
		a := &Agent{uplink: &Uplink{config: r.c}}
		reopen := func(running int32) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			join := a.startGatewayConfig(ctx)
			r.expect(running, []string(nil)...)
			cancel()
			join()
			r.expect(0, []string(nil)...)
		}
		reopen(1)
		end := r.c.leaseEnd
		reopen(1)
		require.Equal(t, end, r.c.leaseEnd, "opening the spool again costs no lease")

		require.NoError(t, os.MkdirAll(filepath.Join(r.dir, gatewayEndedFile, "x"), 0o700)) // the rename fails
		r.c.write = func(string, string, string) error { return errors.New("read-only file system") }
		r.c.receive(gatewayRevision(t, 5, "{}"))
		r.expect(0, ota.ConfigRejected)
		r.c.write = writeTokenAtomic
		require.FileExists(t, filepath.Join(r.dir, gatewayFile))
		reopen(0)
	})
}

// Time that is not written down as used is not used.
func TestGatewayLeaseIsPaidFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		full := func(string, string, string) error { return errors.New("no space left on device") }
		r := &fieldRig{T: t, dir: t.TempDir()}
		r.start(true)
		plan := gatewayRevision(t, 4, readingPlan)
		r.c.receive(plan)
		r.expect(1, ota.ConfigReceived, ota.ConfigApplied)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go r.c.reads.Watch(ctx)
		time.Sleep(leaseCharge / 2)
		r.c.charge()
		time.Sleep(leaseCharge / 2) // the first payment ends here, the second does not
		r.c.write = full
		r.c.charge()
		r.c.receive(plan) // nor can the platform's word be written down
		r.expect(1, ota.ConfigApplied)
		time.Sleep(leaseCharge/2 + 2*time.Second)
		r.c.replay()
		r.expect(0, ota.ConfigRejected)
		require.Equal(t, []string{writeFailed}, r.c.outcome().Errors)
		r.c.write = writeTokenAtomic
		r.c.charge()
		r.expect(1, []string(nil)...)

		// At a start the write comes before the workers.
		cancel()
		r.c.reads.Set(nil, 0)
		r.expect(0, []string(nil)...)
		for _, fails := range []bool{true, false} {
			c := newGateway(r.dir, "gw", r.known)
			require.NoError(t, c.load())
			c.write = func(dir, name, value string) error {
				synctest.Wait()
				require.Zero(t, r.running.Load(), "reading before it is paid for")
				if fails {
					return full(dir, name, value)
				}
				return writeTokenAtomic(dir, name, value)
			}
			c.resume()
			synctest.Wait()
			require.Equal(t, !fails, r.running.Load() == 1)
			if fails {
				c.write = writeTokenAtomic
				c.receive(plan)
				synctest.Wait()
				require.Equal(t, int32(1), r.running.Load())
			}
			c.reads.Set(nil, 0)
		}
	})
}

// A refused subscription is asked for again on the connection that is up, and those who wait for it
// hear of it then.
func TestGatewayDesiredRetriesOnSameConnection(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, ln.SetDeadline(time.Now().Add(5*time.Second)))
	up := testUplink(t)
	up.broker = "tcp://" + ln.Addr().String()
	up.desired, up.listening = make(chan []byte, 1), make(chan struct{}, 1)
	up.config = &gatewayConfig{connected: make(chan struct{}, 1)}
	go up.Run(t.Context())
	conn, err := ln.Accept()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(8*time.Second)))
	_, err = packets.ReadPacket(conn)
	require.NoError(t, err)
	require.NoError(t, packets.NewControlPacket(packets.Connack).Write(conn))
	for i, code := range []byte{0, 0x80, 1} {
		p, err := packets.ReadPacket(conn)
		require.NoError(t, err, "expected subscription %d on the original connection", i)
		sub := p.(*packets.SubscribePacket)
		if i > 0 {
			require.Equal(t, []string{up.desiredTopic()}, sub.Topics)
			require.Empty(t, up.listening)
			require.Empty(t, up.config.connected)
		}
		ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
		ack.MessageID, ack.ReturnCodes = sub.MessageID, []byte{code}
		require.NoError(t, ack.Write(conn))
	}
	waitUntil(t, 5*time.Second, func() bool {
		up.mu.RLock()
		defer up.mu.RUnlock()
		return up.subscribed && len(up.listening) == 1 && len(up.config.connected) == 1
	})
}
