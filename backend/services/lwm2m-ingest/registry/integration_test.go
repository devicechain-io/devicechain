// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	piondtls "github.com/pion/dtls/v3"
	coapdtls "github.com/plgd-dev/go-coap/v3/dtls"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/options"
	"github.com/plgd-dev/go-coap/v3/udp"
	udpclient "github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-sources/adapter"
	"github.com/devicechain-io/dc-lwm2m-ingest/config"
	"github.com/devicechain-io/dc-lwm2m-ingest/decode"
	"github.com/devicechain-io/dc-lwm2m-ingest/downlink"
	"github.com/devicechain-io/dc-lwm2m-ingest/observe"
	"github.com/devicechain-io/dc-lwm2m-ingest/server"
	"github.com/devicechain-io/dc-lwm2m-ingest/session"
)

// A 16-byte PSK (>= the cipher-suite minimum) shared by the integration clients.
var itPSK = []byte("0123456789abcdef")

// itBindings maps the two integration identities to distinct tenancy bindings. The
// tenants/externalIds are deliberately UNRELATED to any `ep` a client asserts, so a test
// that sends a hostile `ep` and then reads what was resolved proves tenancy came from the
// credential, not the payload (D1).
var itBindings = map[string]config.PskBinding{
	"dev-1": {Tenant: "acme", ExternalId: "plant-a/sensor-1", DeviceTypeToken: "sensor", AutoRegister: true},
	"dev-2": {Tenant: "beta", ExternalId: "plant-b/sensor-9", DeviceTypeToken: "sensor", AutoRegister: true},
}

// startIntegration stands up a real DTLS-PSK CoAP server with the /rd handlers mounted
// over a real Registry (fake resolver + emitter so the test can read what was resolved and
// emitted). It returns the address plus the fakes.
func startIntegration(t *testing.T) (string, *fakeResolver, *fakeEmitter) {
	return startIntegrationWith(t, nil)
}

// startIntegrationWith is startIntegration with a caller-supplied ingest limiter (nil ⇒
// ungated) so the L2c /rd gating test can drive a shedding limiter over the real wire.
func startIntegrationWith(t *testing.T, limit messageLimiter) (string, *fakeResolver, *fakeEmitter) {
	return startIntegrationOpts(t, limit, nil, nil)
}

// startIntegrationOpts is the base harness: a caller-supplied ingest limiter (nil ⇒ ungated),
// leadership-term context (nil ⇒ always-serving), and downlink conn binder (nil ⇒ no command
// tracking) so the L2c gating, L3a self-eviction, and L4a downlink-seam tests can each drive the
// real /rd path over a real DTLS handshake.
func startIntegrationOpts(t *testing.T, limit messageLimiter, leaderCtx context.Context, conns connBinder) (string, *fakeResolver, *fakeEmitter) {
	t.Helper()
	res := &fakeResolver{token: "tok-1", outcome: adapter.ResolveCreated}
	em := &fakeEmitter{}
	reg := New(res, em, adapter.NewEpochSource(nil), Metrics{}, Options{})
	// Presence-only over the wire. TestPreviewObserveAfterUpdate mounts a real observer.
	handlers := NewHandlers(reg, itBindings, Metrics{}, nil, conns, decode.DefaultObjectAllowlist, limit, leaderCtx)
	return serveIntegration(t, handlers), res, em
}

func serveIntegration(t *testing.T, handlers *Handlers) string {
	t.Helper()
	srv, err := server.New(server.Config{
		Addr:        "127.0.0.1:0",
		Credentials: map[string][]byte{"dev-1": itPSK, "dev-2": itPSK},
		CIDLength:   8,
		MaxSessions: 1000,
		BodyLimit:   handlers.TransportLimit(),
	}, server.Metrics{}, handlers.Mount)
	require.NoError(t, err)
	go func() { _ = srv.Serve() }()
	t.Cleanup(srv.Stop)
	return srv.Addr().String()
}

// dial opens a DTLS-PSK CoAP client presenting the given identity.
func dial(t *testing.T, addr, identity string, opts ...udp.Option) *udpclient.Conn {
	t.Helper()
	ccfg := &piondtls.Config{
		PSK:             func([]byte) ([]byte, error) { return itPSK, nil },
		PSKIdentityHint: []byte(identity),
		CipherSuites:    []piondtls.CipherSuiteID{piondtls.TLS_PSK_WITH_AES_128_CCM_8},
	}
	conn, err := coapdtls.Dial(addr, ccfg, opts...)
	require.NoError(t, err, "DTLS-PSK dial for %q", identity)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func query(kvs ...string) []message.Option {
	opts := make([]message.Option, len(kvs))
	for i, kv := range kvs {
		opts[i] = message.Option{ID: message.URIQuery, Value: []byte(kv)}
	}
	return opts
}

// locationRegID extracts the regId from a 2.01 Created response's Location-Path (/rd/{id}).
func locationRegID(t *testing.T, resp interface{ Options() message.Options }) string {
	t.Helper()
	loc, err := resp.Options().LocationPath()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(loc, "/rd/"), "location %q must be under /rd/", loc)
	return strings.TrimPrefix(loc, "/rd/")
}

// TestRegisterRecoversIdentityAndBindsTenancyFromCredential is the load-bearing pin for
// D1 over a REAL DTLS-PSK handshake: the handler recovers the authenticated PSK identity
// from the connection (the fragile concrete-type chain), resolves it to ITS binding, and
// emits presence under that tenant — while a hostile `ep` in the request payload is
// ignored. If go-coap ever changes how it wraps the pion conn, identity recovery breaks
// and this reddens rather than tenancy silently misattributing.
func TestRegisterRecoversIdentityAndBindsTenancyFromCredential(t *testing.T) {
	addr, res, em := startIntegration(t)
	conn := dial(t, addr, "dev-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A deliberately hostile ep: a different tenant's device id. It must be ignored.
	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("ep=beta/plant-b/sensor-9", "lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code(), "a valid Register must be 2.01 Created")
	regId := locationRegID(t, resp)
	require.NotEmpty(t, regId)

	// Tenancy came from the credential (dev-1 -> acme / plant-a/sensor-1), NOT the ep.
	call := res.lastCall()
	assert.Equal(t, "acme", call.tenant, "tenant must be the credential's, not the ep's")
	assert.Equal(t, "plant-a/sensor-1", call.externalId, "external id must be the credential's, not the ep's")

	conns := em.connects()
	require.Len(t, conns, 1)
	assert.Equal(t, "acme", conns[0].tenant)
	assert.Equal(t, "plant-a/sensor-1", conns[0].ev.ExternalId)
	assert.True(t, conns[0].ev.Connected)
}

func TestPreviewSessionBodyLimit(t *testing.T) {
	for _, format := range []string{"tlv", "senml-cbor", "senml-json"} {
		t.Run(format, func(t *testing.T) { checkSessionBodyLimit(t, format) })
	}
}

func checkSessionBodyLimit(t *testing.T, format string) {
	cfg := config.NewLwm2mConfiguration()
	require.NoError(t, json.Unmarshal([]byte(`[
		{"identity":"dev-1","previewTelemetryFormat":"`+format+`"},
		{"identity":"dev-2"}
	]`), &cfg.Security.Identities))
	h := NewHandlers(nil, cfg.Bindings(), Metrics{}, nil, nil, decode.DefaultObjectAllowlist, nil, nil)
	srv, err := server.New(server.Config{
		BodyLimit:   h.TransportLimit(),
		Addr:        "127.0.0.1:0",
		Credentials: map[string][]byte{"dev-1": itPSK, "dev-2": itPSK},
		MaxSessions: 2,
	}, server.Metrics{}, func(r *mux.Router) error {
		return r.Handle("/body", mux.HandlerFunc(func(w mux.ResponseWriter, _ *mux.Message) {
			_ = w.SetResponse(codes.Created, message.TextPlain, nil)
		}))
	})
	require.NoError(t, err)
	go func() { _ = srv.Serve() }()
	t.Cleanup(srv.Stop)
	for _, id := range []string{"dev-1", "dev-2"} {
		conn := dial(t, srv.Addr().String(), id)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		resp, err := conn.Post(ctx, "/body", message.TextPlain, strings.NewReader(strings.Repeat("x", int(session.MaxBodyBytes)+1)))
		cancel()
		if id == "dev-1" {
			require.ErrorIs(t, err, context.DeadlineExceeded)
		} else {
			require.NoError(t, err)
			require.Equal(t, codes.Created, resp.Code())
			conn.ReleaseMessage(resp)
		}
	}
}

func TestPreviewObserveAfterUpdate(t *testing.T) {
	cfg := config.NewLwm2mConfiguration()
	require.NoError(t, json.Unmarshal([]byte(`[
		{"identity":"dev-1","pskEnv":"SENSOR","tenant":"acme","externalId":"a","previewTelemetryFormat":"tlv"},
		{"identity":"dev-2","pskEnv":"PEER","tenant":"beta","externalId":"b"}
	]`), &cfg.Security.Identities))
	require.NoError(t, cfg.Validate())
	reg := New(okResolver(), &fakeEmitter{}, adapter.NewEpochSource(nil), Metrics{}, Options{})
	t.Cleanup(reg.Stop)
	active := prometheus.NewGauge(prometheus.GaugeOpts{Name: "active"})
	obs := observe.NewManager(nil, nil, observe.Metrics{ActiveObservations: active}, observe.Options{})
	h := NewHandlers(reg, cfg.Bindings(), Metrics{}, obs, nil, decode.DefaultObjectAllowlist, nil, nil)
	addr := serveIntegration(t, h)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	connect := func(id, path string, want message.MediaType) string {
		device := mux.NewRouter()
		accepts := make(chan uint32, 2)
		require.NoError(t, device.Handle("/3303/7", mux.HandlerFunc(func(w mux.ResponseWriter, r *mux.Message) {
			if seq, err := r.Observe(); err == nil && seq == 0 {
				accept, _ := r.GetOptionUint32(message.Accept)
				accepts <- accept
			}
			_ = w.SetResponse(codes.Content, message.AppSenmlJSON, strings.NewReader("[]"), message.Option{ID: message.Observe})
		})))
		conn := dial(t, addr, id, options.WithMux(device))
		resp, err := conn.Post(ctx, path, message.AppLinkFormat, strings.NewReader("</3303/7>"))
		require.NoError(t, err)
		defer conn.ReleaseMessage(resp)
		select {
		case got := <-accepts:
			assert.Equal(t, uint32(want), got, "%s on %s", id, path)
		case <-ctx.Done():
			t.Fatal("missing Observe on " + path)
		}
		if path == "/rd" {
			require.Equal(t, codes.Created, resp.Code())
			return "/rd/" + locationRegID(t, resp)
		}
		require.Equal(t, codes.Changed, resp.Code())
		return path
	}
	update := connect("dev-1", "/rd", message.AppLwm2mTLV)
	require.Eventually(t, func() bool { return testutil.ToFloat64(active) == 1 }, time.Second, time.Millisecond)
	connect("dev-2", "/rd", message.AppSenmlJSON)
	connect("dev-1", update, message.AppLwm2mTLV)
}

type wireReading struct {
	tenant, externalID string
	samples            []adapter.Sample
}

type wireSink chan wireReading

func (sink wireSink) Ingest(ctx context.Context, tenant string, _ adapter.IngestPolicy, externalID string, samples []adapter.Sample) error {
	select {
	case sink <- wireReading{tenant, externalID, samples}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type wireQuota struct {
	fakeMessageLimiter
	shed   atomic.Bool
	denied prometheus.Counter
}

func (q *wireQuota) AdmitSamples(tenant string, n int) int {
	if tenant == "acme" && q.shed.Load() {
		q.denied.Add(float64(n))
		return 0
	}
	return n
}

func TestSenMLPreviewWire(t *testing.T) {
	const resource = "/3303/7/5700"
	jsonPack := func(v int) string {
		return fmt.Sprintf(`[{"n":"/3303/7/5700","v":%d}]`, v)
	}
	cborPack := func(v int) string {
		// [{0: "/3303/7/5700", 2: v}], with v < 24.
		return "\x81\xa2\x00\x6c" + resource + "\x02" + string(rune(v))
	}
	for _, tc := range []struct {
		format string
		accept message.MediaType
		pack   func(int) string
		wrong  message.MediaType
		other  func(int) string
	}{
		{"senml-cbor", 112, cborPack, message.AppSenmlJSON, jsonPack},
		{"senml-json", message.AppSenmlJSON, jsonPack, 112, cborPack},
	} {
		t.Run(tc.format, func(t *testing.T) {
			cfg := config.NewLwm2mConfiguration()
			require.NoError(t, json.Unmarshal([]byte(`[
				{"identity":"dev-1","pskEnv":"SENSOR","tenant":"acme","externalId":"a","previewTelemetryFormat":"`+tc.format+`"},
				{"identity":"dev-2","pskEnv":"PEER","tenant":"beta","externalId":"b"}
			]`), &cfg.Security.Identities))
			require.NoError(t, cfg.Validate())
			reg := New(okResolver(), &fakeEmitter{}, adapter.NewEpochSource(nil), Metrics{}, Options{})
			t.Cleanup(reg.Stop)
			sink := make(wireSink, 10)
			metrics := observe.Metrics{
				ActiveObservations:   prometheus.NewGauge(prometheus.GaugeOpts{Name: "active"}),
				UnknownContentFormat: prometheus.NewCounter(prometheus.CounterOpts{Name: "unknown"}),
				DecodeFailures:       prometheus.NewCounter(prometheus.CounterOpts{Name: "malformed"}),
			}
			quota := &wireQuota{denied: prometheus.NewCounter(prometheus.CounterOpts{Name: "denied"})}
			quota.setAllow(true)
			obs := observe.NewManager(sink, quota, metrics, observe.Options{})
			addr := serveIntegration(t, NewHandlers(reg, cfg.Bindings(), Metrics{}, obs, nil, decode.DefaultObjectAllowlist, nil, nil))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			reading := func(tenant, id string, value float64) {
				t.Helper()
				select {
				case got := <-sink:
					require.Equal(t, tenant, got.tenant)
					require.Equal(t, id, got.externalID)
					require.Len(t, got.samples, 1)
					require.Equal(t, resource, got.samples[0].Name)
					require.Equal(t, value, got.samples[0].Value)
				case <-ctx.Done():
					t.Fatalf("missing %s reading %v", tenant, value)
				}
			}
			connect := func(id, path string, want message.MediaType, body string) (string, func(message.MediaType, string)) {
				t.Helper()
				router := mux.NewRouter()
				tokens := make(chan message.Token, 2)
				require.NoError(t, router.Handle("/3303/7", mux.HandlerFunc(func(w mux.ResponseWriter, r *mux.Message) {
					if seq, err := r.Observe(); err == nil && seq == 0 {
						accept, err := r.GetOptionUint32(message.Accept)
						assert.NoError(t, err)
						assert.Equal(t, uint32(want), accept, "%s Observe", id)
						tokens <- append(message.Token(nil), r.Token()...)
					}
					_ = w.SetResponse(codes.Content, want, strings.NewReader(body))
					w.Message().SetObserve(1)
				})))
				conn := dial(t, addr, id, options.WithMux(router))
				resp, err := conn.Post(ctx, path, message.AppLinkFormat, strings.NewReader("</3303/7>"))
				require.NoError(t, err)
				defer conn.ReleaseMessage(resp)
				if path == "/rd" {
					require.Equal(t, codes.Created, resp.Code())
					path += "/" + locationRegID(t, resp)
				} else {
					require.Equal(t, codes.Changed, resp.Code())
				}
				var token message.Token
				select {
				case token = <-tokens:
				case <-ctx.Done():
					t.Fatal("missing Observe on " + path)
				}
				seq := uint32(1)
				return path, func(cf message.MediaType, pack string) {
					t.Helper()
					seq++
					m := conn.AcquireMessage(ctx)
					defer conn.ReleaseMessage(m)
					m.SetCode(codes.Content)
					m.SetToken(token)
					m.SetType(message.Confirmable)
					m.SetObserve(seq)
					m.SetContentFormat(cf)
					m.SetBody(strings.NewReader(pack))
					require.NoError(t, conn.WriteMessage(m))
				}
			}

			update, notify := connect("dev-1", "/rd", tc.accept, tc.pack(20))
			reading("acme", "a", 20)
			// Duplicate keys are accepted by the legacy JSON decoder only.
			_, peer := connect("dev-2", "/rd", message.AppSenmlJSON, `[{"n":"/3303/7/5700","v":1,"v":9}]`)
			reading("beta", "b", 9)
			require.Eventually(t, func() bool { return testutil.ToFloat64(metrics.ActiveObservations) == 2 }, time.Second, time.Millisecond)

			notify(tc.wrong, tc.other(12))
			require.Eventually(t, func() bool { return testutil.ToFloat64(metrics.UnknownContentFormat) == 1 }, time.Second, time.Millisecond)
			bad := tc.pack(13) + "\xff"
			if tc.format == "senml-json" {
				bad = `[{"n":"/3303/7/5700","v":13},{"v":1,"v":2}]`
			}
			notify(tc.accept, bad)
			require.Eventually(t, func() bool { return testutil.ToFloat64(metrics.DecodeFailures) == 1 }, time.Second, time.Millisecond)
			notify(tc.accept, tc.pack(21))
			reading("acme", "a", 21) // no leaked prefix, same observation still live
			_, resumed := connect("dev-1", update, tc.accept, tc.pack(22))
			reading("acme", "a", 22)
			resumed(tc.accept, tc.pack(23))
			reading("acme", "a", 23)
			quota.shed.Store(true)
			resumed(tc.accept, tc.pack(15))
			require.Eventually(t, func() bool { return testutil.ToFloat64(quota.denied) == 1 }, time.Second, time.Millisecond)
			peer(message.AppSenmlJSON, jsonPack(10))
			reading("beta", "b", 10)
			require.Empty(t, sink)
			assert.Equal(t, 1.0, testutil.ToFloat64(metrics.DecodeFailures))
			assert.Equal(t, 1.0, testutil.ToFloat64(metrics.UnknownContentFormat))
		})
	}
}

// TestRegisterUpdateDeregisterRoundTrip exercises the full CoAP code mapping over a real
// handshake: 2.01 Created (+ Location-Path), 2.04 Changed on Update, 2.02 Deleted on
// Deregister, and a DISCONNECTED emitted on deregister.
func TestRegisterUpdateDeregisterRoundTrip(t *testing.T) {
	addr, _, em := startIntegration(t)
	conn := dial(t, addr, "dev-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code())
	regId := locationRegID(t, resp)

	upd, err := conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.Changed, upd.Code(), "Update must be 2.04 Changed")
	assert.Empty(t, em.disconnects(), "an Update emits no presence")

	del, err := conn.Delete(ctx, "/rd/"+regId)
	require.NoError(t, err)
	assert.Equal(t, codes.Deleted, del.Code(), "Deregister must be 2.02 Deleted")
	require.Len(t, em.disconnects(), 1, "Deregister emits a DISCONNECTED")

	// The location is gone: a second Update is 4.04 (the device would re-Register).
	again, err := conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.NotFound, again.Code())
}

func TestRegistrationRoutesDuringTenantPurge(t *testing.T) {
	for _, tc := range []struct {
		name       string
		registered bool
		update     bool
		sweep      bool
		want       codes.Code
	}{
		{name: "fresh", want: codes.Forbidden},
		{name: "rapid", registered: true, want: codes.Forbidden},
		{name: "update", registered: true, update: true, want: codes.NotFound},
		{name: "sweep", registered: true, update: true, sweep: true, want: codes.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted atomic.Bool
			res, em := okResolver(), &fakeEmitter{}
			clk := &testClock{t: time.Unix(1_700_000_000, 0)}
			conns := downlink.NewConnTable()
			active := prometheus.NewGauge(prometheus.GaugeOpts{Name: "active_observations"})
			obs := observe.NewManager(nil, nil, observe.Metrics{ActiveObservations: active}, observe.Options{})
			reg := newTestRegistry(res, em, clk, func(o *Options) {
				o.TenantDeleted = func(tenant string) bool { return tenant == "acme" && deleted.Load() }
				o.OnSessionEnd = func(identity string, epoch uint64) {
					obs.Cancel(identity, epoch)
					conns.End(identity, epoch)
				}
			})
			t.Cleanup(reg.Stop)
			handlers := NewHandlers(reg, itBindings, Metrics{}, obs, conns, decode.DefaultObjectAllowlist, nil, nil)
			device := mux.NewRouter()
			require.NoError(t, device.Handle("/3303/0", mux.HandlerFunc(func(w mux.ResponseWriter, r *mux.Message) {
				reply, err := r.Observe()
				var opts []message.Option
				if err == nil && reply == 0 {
					opts = append(opts, message.Option{ID: message.Observe})
				}
				_ = w.SetResponse(codes.Content, message.AppSenmlJSON, strings.NewReader("[]"), opts...)
			})))
			conn := dial(t, serveIntegration(t, handlers), "dev-1", options.WithMux(device))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			var regId string
			if tc.registered {
				resp, err := conn.Post(ctx, "/rd", message.AppLinkFormat, strings.NewReader("</3303/0>"))
				require.NoError(t, err)
				defer conn.ReleaseMessage(resp)
				require.Equal(t, codes.Created, resp.Code())
				regId = locationRegID(t, resp)
				require.Eventually(t, func() bool { return testutil.ToFloat64(active) == 1 }, 2*time.Second, 5*time.Millisecond)
				_, reach := conns.Lookup("acme", "tok-1")
				require.Equal(t, downlink.ReachLive, reach)
			}

			// The clock stays inside the rapid window and device-management still reports enabled.
			deleted.Store(true)
			if tc.sweep {
				reg.SweepDeletedTenants()
				require.Zero(t, testutil.ToFloat64(active), "the sweep must cancel observations before any Update")
			}
			path := "/rd"
			if tc.update {
				path += "/" + regId
			}
			resp, err := conn.Post(ctx, path, message.AppLinkFormat, strings.NewReader("</3303/0>"))
			require.NoError(t, err)
			defer conn.ReleaseMessage(resp)
			assert.Equal(t, tc.want, resp.Code())
			assert.Zero(t, testutil.ToFloat64(active), "the registry must cancel observations")
			_, reach := conns.Lookup("acme", "tok-1")
			assert.Equal(t, downlink.ReachNotServed, reach)
			_, found := reg.DeviceToken("dev-1")
			assert.False(t, found, "the registry must remove the session")
			assert.Empty(t, em.disconnects(), "purge cleanup must not write presence")
			if tc.registered {
				assert.Len(t, em.connects(), 1, "only the pre-purge CONNECTED may be written")
			} else {
				assert.Empty(t, em.connects(), "no CONNECTED may be written during purge")
			}
		})
	}
}

// TestForeignIdentityCannotDeregisterOverTheWire pins per-op authz end to end: a second
// authenticated device (dev-2) cannot deregister dev-1's registration — it gets a uniform
// 4.04 and dev-1's registration is untouched.
func TestForeignIdentityCannotDeregisterOverTheWire(t *testing.T) {
	addr, _, em := startIntegration(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	victim := dial(t, addr, "dev-1")
	resp, err := victim.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code())
	regId := locationRegID(t, resp)

	// dev-2 tries to deregister dev-1's registration.
	attacker := dial(t, addr, "dev-2")
	del, err := attacker.Delete(ctx, "/rd/"+regId)
	require.NoError(t, err)
	assert.Equal(t, codes.NotFound, del.Code(), "a foreign identity must get a uniform 4.04")
	assert.Empty(t, em.disconnects(), "a rejected foreign deregister must emit no presence")

	// dev-1's registration is intact: its owner can still update it.
	upd, err := victim.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.Changed, upd.Code(), "the victim's own registration must still be live")
}

// TestEvictedLeaderRefusesRegistration pins the L3a self-eviction gate over the real wire
// (ADR-075 L3a / ADR-070, MUST-FIX #7): once this replica's leadership-term context is cancelled
// — as on a lost lease, before the transport socket is torn down — the /rd handlers refuse both
// Register and Update with 5.03 and mint NO further presence, so a non-leader cannot write
// presence in the eviction window. While the term is live the same requests succeed.
func TestEvictedLeaderRefusesRegistration(t *testing.T) {
	leaderCtx, evict := context.WithCancel(context.Background())
	addr, _, em := startIntegrationOpts(t, nil, leaderCtx, nil)
	conn := dial(t, addr, "dev-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// While leading, a Register is accepted and emits one CONNECTED.
	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code(), "while leading, Register is 2.01 Created")
	regId := locationRegID(t, resp)
	require.Len(t, em.connects(), 1)

	// Evict: cancel the term context (the lost-lease signal), before the socket is closed.
	evict()

	// A Register is now refused 5.03 and emits nothing.
	r2, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.ServiceUnavailable, r2.Code(), "an evicted leader refuses Register with 5.03")

	// An Update to the live regId is likewise refused 5.03.
	upd, err := conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.ServiceUnavailable, upd.Code(), "an evicted leader refuses Update with 5.03")

	assert.Len(t, em.connects(), 1, "no presence emitted after eviction")
	assert.Empty(t, em.disconnects(), "the gate emits nothing, it only refuses")
}

// fakeConnBinder records the downlink conn-table calls the /rd handler makes (ADR-075 L4a), so a
// test can prove THIS handler binds the resolved (tenant, deviceToken) on Register and heals the
// conn on Update over the real wire — the host-wiring guard: the ConnTable is unit-tested
// separately, but only an end-to-end test proves the handler passes it the right identity+token.
type fakeConnBinder struct {
	mu        sync.Mutex
	binds     []bindCall
	refreshes int
}

type bindCall struct {
	tenant, deviceToken, identity string
	epoch                         uint64
}

func (f *fakeConnBinder) Bind(tenant, deviceToken, identity string, epoch uint64, _ mux.Conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.binds = append(f.binds, bindCall{tenant, deviceToken, identity, epoch})
}

func (f *fakeConnBinder) Refresh(_ string, _ mux.Conn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshes++
}

func (f *fakeConnBinder) bindCalls() []bindCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bindCall(nil), f.binds...)
}

func (f *fakeConnBinder) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

// TestRegisterBindsDownlinkConnUpdateRefreshes pins the L4a handler seam over the real wire: a
// Register binds the device's live conn under its authenticated tenant and the token Register
// resolved (acme / tok-1 for dev-1 — NOT the hostile ep), at a non-zero session epoch; an Update
// heals (Refreshes) the conn. If the handler ever stopped feeding the conn table, a provisioned
// device would silently become command-unreachable — this reddens instead.
func TestRegisterBindsDownlinkConnUpdateRefreshes(t *testing.T) {
	binder := &fakeConnBinder{}
	addr, _, _ := startIntegrationOpts(t, nil, nil, binder)
	conn := dial(t, addr, "dev-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("ep=beta/plant-b/sensor-9", "lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code())
	regId := locationRegID(t, resp)

	binds := binder.bindCalls()
	require.Len(t, binds, 1, "Register must bind the downlink conn exactly once")
	assert.Equal(t, "acme", binds[0].tenant, "the bind tenant is the credential's, not the ep's")
	assert.Equal(t, "tok-1", binds[0].deviceToken, "the bind token is the one Register resolved")
	assert.Equal(t, "dev-1", binds[0].identity)
	assert.NotZero(t, binds[0].epoch, "the bind carries the session epoch")

	upd, err := conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Changed, upd.Code())
	assert.GreaterOrEqual(t, binder.refreshCount(), 1, "an Update heals (Refreshes) the downlink conn")
}

// fakeMessageLimiter is a scriptable ADR-023 message gate for the /rd tests: allow controls
// admission and calls records how many times the gate was consulted (a Deregister must NOT
// consult it). It is mutex-guarded because AllowMessage runs on the server's handler
// goroutine while the test flips allow and reads calls from its own.
type fakeMessageLimiter struct {
	mu    sync.Mutex
	allow bool
	calls int
}

func (f *fakeMessageLimiter) AllowMessage(string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.allow
}

func (f *fakeMessageLimiter) setAllow(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allow = v
}

func (f *fakeMessageLimiter) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// L2c Guard: Register and Update are charged against the per-tenant ingest gate (a shed one is
// 4.29 Too Many Requests over the wire), while Deregister is NOT — it frees a session, so
// shedding it would keep the session alive against the device's intent.
func TestRegisterAndUpdateGatedDeregisterNot(t *testing.T) {
	lim := &fakeMessageLimiter{allow: true}
	addr, _, em := startIntegrationWith(t, lim)
	conn := dial(t, addr, "dev-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Register is admitted and charged once.
	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code())
	regId := locationRegID(t, resp)
	require.Len(t, em.connects(), 1)
	assert.Equal(t, 1, lim.callCount(), "Register consults the gate once")

	// Now shed: an Update is refused 4.29 and does no work.
	lim.setAllow(false)
	upd, err := conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.TooManyRequests, upd.Code(), "a shed Update is 4.29 Too Many Requests")
	assert.Equal(t, 2, lim.callCount(), "Update consults the gate")

	// Deregister is NOT gated: 2.02 even while shedding, and the gate is never consulted for it.
	del, err := conn.Delete(ctx, "/rd/"+regId)
	require.NoError(t, err)
	assert.Equal(t, codes.Deleted, del.Code(), "Deregister is ungated (frees resources)")
	assert.Equal(t, 2, lim.callCount(), "Deregister must NOT consult the ingest gate")
	require.Len(t, em.disconnects(), 1, "Deregister still emits DISCONNECTED")
}

// L2c Guard: a shed Register mints no presence — the amplifying work (epoch + durable emit +
// Observe) is gated BEFORE it runs, so a flood is paced, not silently written.
func TestShedRegisterEmitsNoPresence(t *testing.T) {
	lim := &fakeMessageLimiter{allow: false}
	addr, _, em := startIntegrationWith(t, lim)
	conn := dial(t, addr, "dev-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.TooManyRequests, resp.Code(), "a shed Register is 4.29")
	assert.Empty(t, em.connects(), "a shed Register must not durably emit presence")
	assert.Equal(t, 1, lim.callCount())
}

// 🔴 OVER A REAL DTLS HANDSHAKE, a disabled device's registration is answered 4.03 Forbidden, with
// no Location and no CONNECTED emitted; once the device is enabled the same credential registers
// (2.01) with nothing left over.
func TestDisabledDeviceRegistrationIsForbiddenOverTheWire(t *testing.T) {
	addr, res, em := startIntegration(t)
	res.mu.Lock()
	res.disabled = true
	res.mu.Unlock()
	conn := dial(t, addr, "dev-1")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("ep=x", "lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Forbidden, resp.Code(), "a disabled device's registration must be 4.03")
	assert.Empty(t, em.connects(), "a refused registration emitted a CONNECTED")

	res.mu.Lock()
	res.disabled = false
	res.mu.Unlock()
	resp, err = conn.Post(ctx, "/rd", message.TextPlain, nil, query("ep=x", "lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code())
	assert.Len(t, em.connects(), 1)
}

// 🔴 A DEVICE DISABLED WHILE REGISTERED IS PUSHED OUT AT ITS NEXT UPDATE. The registration it holds
// is removed (and its session ended, so storm control cannot hand the old location back), the Update
// is answered 4.04, the device re-registers and meets 4.03; once enabled it registers (2.01) with
// nothing left over.
func TestDisabledWhileRegisteredIsEndedAtItsNextUpdate(t *testing.T) {
	addr, res, em := startIntegration(t)
	conn := dial(t, addr, "dev-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	setDisabled := func(v bool) {
		res.mu.Lock()
		res.disabled = v
		res.mu.Unlock()
	}

	resp, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, resp.Code())
	regId := locationRegID(t, resp)

	// A lookup that FAILS must not push a healthy fleet out: the Update is still 2.04.
	res.mu.Lock()
	res.disabledErr = errors.New("device-management unreachable")
	res.mu.Unlock()
	upd, err := conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.Changed, upd.Code(), "an unanswerable disabled check must not end a registration")
	res.mu.Lock()
	res.disabledErr = nil
	res.mu.Unlock()

	setDisabled(true)
	upd, err = conn.Post(ctx, "/rd/"+regId, message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.NotFound, upd.Code(), "a disabled device's Update must be 4.04")

	// Re-registering straight away (inside the storm-control backoff) is 4.03, not the old location.
	again, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	assert.Equal(t, codes.Forbidden, again.Code())

	setDisabled(false)
	back, err := conn.Post(ctx, "/rd", message.TextPlain, nil, query("lt=300")...)
	require.NoError(t, err)
	require.Equal(t, codes.Created, back.Code())
	assert.NotEqual(t, regId, locationRegID(t, back), "the old location was handed back")
	assert.Len(t, em.connects(), 2)
}
