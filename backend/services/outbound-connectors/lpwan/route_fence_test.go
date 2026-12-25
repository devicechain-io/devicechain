// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// The dispatch nonce belongs to CD, never to the HTTP payload. Model CD's
// compare-and-rotate and the network server's independent queue together so
// even a second replica sees the rotated nonce. Each POST consumes one grant.
type downlinkPeer struct {
	mu                sync.Mutex
	server            *httptest.Server
	pause             func()
	current           string
	closed, immediate bool
	loseReply, abort  bool
	status            int
	claims, grants    int
	wire              []wireDownlink
	queued, acted     int
}

type wireDownlink struct {
	nonce, method, path, body string
	protocol                  int
}

func newDownlinkPeer(t *testing.T) *downlinkPeer {
	t.Helper()
	p := &downlinkPeer{current: "env-nonce", status: http.StatusOK}
	p.server = httptest.NewUnstartedServer(p)
	p.server.EnableHTTP2 = true
	p.server.StartTLS()
	t.Cleanup(p.server.Close)
	return p
}

func (p *downlinkPeer) adapter(t *testing.T) *rig {
	t.Helper()
	r, _ := newConfirmedRig(t)
	r.a.claimer = p
	tr := p.server.Client().Transport
	r.a.sender = Router{ChirpStack: NewChirpStackWithTransport(tr), TTS: NewTTSWithTransport(tr), Webhook: NewWebhookWithTransport(tr)}
	r.links.target = target(t, p.server.URL)
	return r
}

func (p *downlinkPeer) ClaimDispatch(_ context.Context, tenant, token, nonce string) (string, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.claims++
	if p.closed || tenant != "acme" || token != "cmd-1" || nonce != p.current {
		return "", false, nil
	}
	p.grants++
	p.current = fmt.Sprintf("grant-%d", p.grants)
	if p.loseReply {
		return "", false, errors.New("confirmation committed, reply lost")
	}
	return p.current, true, nil
}

func (p *downlinkPeer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	p.mu.Lock()
	p.wire = append(p.wire, wireDownlink{p.current, req.Method, req.URL.RequestURI(), string(body), req.ProtoMajor})
	if p.immediate {
		p.acted++
	} else {
		p.queued++
	}
	id, status := len(p.wire), p.status
	p.mu.Unlock()
	if id == 1 && p.pause != nil {
		p.pause()
	}
	if p.abort {
		// The request was read and queued, then the connection is cut with
		// no HTTP status at all (not a 502 from a proxy).
		panic(http.ErrAbortHandler)
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "{\"id\":\"queue-%d\"}", id)
}

func (p *downlinkPeer) check(t *testing.T, claims, grants, requests int) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.Equal(t, claims, p.claims)
	require.Equal(t, grants, p.grants)
	require.Len(t, p.wire, requests)
	for i, req := range p.wire {
		require.Equal(t, fmt.Sprintf("grant-%d", i+1), req.nonce)
	}
}

type pendingSQL struct {
	logger.Interface
	queries []string
}

func (s *pendingSQL) Trace(_ context.Context, _ time.Time, query func() (string, int64), _ error) {
	sql, _ := query()
	s.queries = append(s.queries, sql)
}

// Pin the default adapter to main (3942a1076), including the failed pending insert.
func TestLoRaWANDormantCounts(t *testing.T) {
	logs := ackLogSink.Capture(t)
	p := newDownlinkPeer(t)
	r := p.adapter(t)
	require.False(t, r.a.fenceCommands)
	store := newDBPending(t)
	r.a.opts.Pending = store
	// Count the actual pending SQL, including attempts that fail.
	sql := &pendingSQL{Interface: logger.Discard}
	store.rdb.Database.Logger = sql
	// Three successive grants presented to the same adapter.
	deliver := func(payload string) {
		t.Helper()
		p.mu.Lock()
		nonce := p.current
		p.mu.Unlock()
		msg := strings.Replace(string(envelope(t, payload)), "env-nonce", nonce, 1)
		require.True(t, r.handle(t, subject, []byte(msg), routed()).acked)
	}
	deliver(goodParams)
	require.Empty(t, sql.queries)
	deliver(confirmedParams)
	require.Len(t, sql.queries, 1)
	require.Contains(t, sql.queries[0], "INSERT INTO")
	require.Empty(t, logs.String())
	require.NoError(t, store.rdb.Database.Migrator().DropTable(&LpwanPendingAck{}))
	sql.queries = nil
	deliver(confirmedParams)
	p.check(t, 3, 3, 3)
	require.Len(t, sql.queries, 1)
	require.Contains(t, sql.queries[0], "INSERT INTO")
	require.Len(t, r.links.asked, 3)
	require.Equal(t, []string{"encoder", "eui", "encoder", "eui", "encoder", "eui"}, r.devices.lookups)
	require.Equal(t, []string{"dev-1", "dev-1"}, r.resp.devices)
	require.Equal(t, []string{
		`{"commandToken":"cmd-1","success":true,"payload":"{\"queueItemId\":\"queue-1\",\"stage\":\"queued\"}","reach":"UNANSWERED","dispatchNonce":"grant-1"}`,
		`{"commandToken":"cmd-1","success":false,"payload":"{\"reason\":\"ACK_UNTRACKED\"}","error":"the network server queued the confirmed downlink but the platform could not track its acknowledgement","reach":"UNANSWERED","dispatchNonce":"grant-3"}`,
	}, r.resp.writes)
	require.Equal(t, map[string]int{ResultQueued: 1, ResultQueuedConfirmed: 1, ResultPendingFailed: 1}, r.m.m)
	require.Equal(t, []cmddownlink.ResponseEnvelope{
		{CommandToken: "cmd-1", Success: true, DispatchNonce: "grant-1", Reach: cmddownlink.ReachUnanswered,
			Payload: strPtr(`{"queueItemId":"queue-1","stage":"queued"}`)},
		{CommandToken: "cmd-1", DispatchNonce: "grant-3", Reach: cmddownlink.ReachUnanswered,
			Error:   strPtr("the network server queued the confirmed downlink but the platform could not track its acknowledgement"),
			Payload: strPtr(`{"reason":"ACK_UNTRACKED"}`)},
	}, r.resp.envs)
	require.Equal(t, 1, strings.Count(logs.String(), "\n"))
	require.Contains(t, logs.String(), "A confirmed LoRaWAN downlink was queued but its acknowledgement could not be tracked")
	for i, req := range p.wire {
		require.Equal(t, 2, req.protocol, "the shared transport still negotiates h2")
		require.Equal(t, "POST", req.method)
		require.Equal(t, "/api/devices/0102030405060708/queue", req.path)
		require.Equal(t, fmt.Sprintf(`{"queueItem":{"devEui":"0102030405060708","fPort":10,"confirmed":%t,"data":"Cgs="}}`, i != 0), req.body)
	}
}

// A and C are network-server schedules, not separate adapter APIs.
func TestLoRaWANOneConfirmationPerEnqueue(t *testing.T) {
	for _, tc := range []struct {
		name      string
		immediate bool
	}{
		{"class-A", false}, {"class-C", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDownlinkPeer(t)
			p.immediate = tc.immediate
			r := p.adapter(t)
			r.a.fenceCommands = true
			msg := envelope(t, goodParams)
			require.True(t, r.handle(t, subject, msg, routed()).acked)
			p.check(t, 1, 1, 1)
			require.Equal(t, 1, p.wire[0].protocol)
			require.JSONEq(t, `{"queueItem":{"devEui":"0102030405060708","fPort":10,"confirmed":false,"data":"Cgs="}}`, p.wire[0].body)
			require.Len(t, r.resp.envs, 1)
			require.Equal(t, "grant-1", r.resp.envs[0].DispatchNonce)
			require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach)
			if tc.immediate {
				require.Equal(t, 1, p.acted)
				require.Zero(t, p.queued)
			} else {
				require.Zero(t, p.acted)
				require.Equal(t, 1, p.queued)
			}

			// The same envelope is stale. A subsequent attempt with the
			// current nonce needs a different winning confirmation.
			require.True(t, r.handle(t, subject, msg, routed()).acked)
			p.check(t, 2, 1, 1)
			require.Equal(t, 1, r.m.get(ResultClaimLost))
			next := strings.Replace(string(msg), "env-nonce", "grant-1", 1)
			require.True(t, r.handle(t, subject, []byte(next), routed()).acked)
			p.check(t, 3, 2, 2)
			require.Len(t, r.resp.envs, 2)
			require.Equal(t, "grant-2", r.resp.envs[1].DispatchNonce)
		})
	}
}

func TestLoRaWANClosureDuringPreparation(t *testing.T) {
	for _, server := range []string{"tts", "webhook"} {
		t.Run(server, func(t *testing.T) {
			p := newDownlinkPeer(t)
			r := p.adapter(t)
			r.a.fenceCommands = true
			// The last step before rendering a confirmed request names
			// the downlink. A closure here must precede confirmation.
			closeRoute := func(b []byte) (int, error) {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.closed = true
				return len(b), nil
			}
			router := r.a.sender.(Router)
			if server == "tts" {
				r.devices.ttsID = "pump"
				r.links.target = ttsTarget(t, p.server.URL)
				router.TTS.(*TTS).rand = closeRoute
			} else {
				r.links.target = webhookTarget(t, p.server.URL, true)
				router.Webhook.(*Webhook).rand = closeRoute
			}
			require.True(t, r.handle(t, subject, envelope(t, confirmedParams), routed()).acked)
			p.check(t, 1, 0, 0)
			require.Equal(t, 1, r.m.get(ResultClaimLost))
			require.Empty(t, r.resp.envs)

			// A peer with an open route must still reach that client.
			p.closed = false
			if server == "tts" {
				router.TTS.(*TTS).rand = rand.Read
			} else {
				router.Webhook.(*Webhook).rand = rand.Read
			}
			require.True(t, r.handle(t, subject, envelope(t, confirmedParams), routed()).acked)
			p.check(t, 2, 1, 1)
			require.Equal(t, 1, p.wire[0].protocol)
			require.Equal(t, 1, r.m.get(ResultQueuedConfirmed))
		})
	}
}

func TestLoRaWANConfirmedAcrossRestart(t *testing.T) {
	p := newDownlinkPeer(t)
	r := p.adapter(t)
	r.a.fenceCommands = true
	store := newDBPending(t)
	r.a.opts.Pending = store
	msg := envelope(t, confirmedParams)
	require.True(t, r.handle(t, subject, msg, routed()).acked)
	p.check(t, 1, 1, 1)
	require.Empty(t, r.resp.envs)
	pending, err := store.Lookup(t.Context(), "acme", "queue-1")
	require.NoError(t, err)
	require.Equal(t, "grant-1", pending.DispatchNonce)

	restarted := p.adapter(t)
	restarted.a.fenceCommands = true
	restarted.a.opts.Pending = store
	require.True(t, restarted.handle(t, subject, msg, routed()).acked)
	p.check(t, 2, 1, 1)
	require.Equal(t, 1, restarted.m.get(ResultClaimLost))
	feed := newAckRig(t)
	feed.f.pending = store
	rep := report("ack", true)
	rep.QueueItemID = "queue-1"
	require.True(t, feed.deliver(t, rep, 1).acked)
	require.Len(t, feed.resp.envs, 1)
	require.Equal(t, "grant-1", feed.resp.envs[0].DispatchNonce)
	require.True(t, feed.resp.envs[0].Success)
	p.check(t, 2, 1, 1)
}

func TestLoRaWANUnknownOutcomeAndRedelivery(t *testing.T) {
	for _, name := range []string{"lost-http-answer", "aborted-connection", "untracked", "lost-response-publish"} {
		t.Run(name, func(t *testing.T) {
			p := newDownlinkPeer(t)
			r := p.adapter(t)
			r.a.fenceCommands = true
			result := ResultUnanswered
			switch name {
			case "lost-http-answer":
				p.status = http.StatusBadGateway // accepted behind a proxy
			case "aborted-connection":
				p.abort = true // aborted after the request was written
			case "untracked":
				r.a.opts.Pending.(*memPending).addErr = errors.New("store unavailable")
				result = ResultPendingFailed
			case "lost-response-publish":
				p.status = http.StatusBadGateway
				r.resp.fail = errors.New("broker unavailable")
				r.a.opts.ResponseAttempts = 3
			}
			writes := 0
			r.resp.onWrite = func() { writes++ }
			msg := envelope(t, confirmedParams)
			require.Equal(t, r.resp.fail == nil, r.handle(t, subject, msg, routed()).acked)
			p.check(t, 1, 1, 1)
			require.Equal(t, 1, r.m.get(result))
			require.Equal(t, r.a.opts.ResponseAttempts, writes)
			if r.resp.fail == nil {
				require.Len(t, r.resp.envs, 1)
				require.Equal(t, "grant-1", r.resp.envs[0].DispatchNonce)
				require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach)
				require.False(t, r.resp.envs[0].Success)
			}
			require.True(t, r.handle(t, subject, msg, routed()).acked)
			p.check(t, 2, 1, 1)
			require.Equal(t, 1, p.queued)
			require.Equal(t, 1, r.m.get(ResultClaimLost))
		})
	}
}

func TestLoRaWANRetriesOnlyWinningOutcome(t *testing.T) {
	p := newDownlinkPeer(t)
	r := p.adapter(t)
	r.a.fenceCommands = true
	r.a.opts.ResponseAttempts = 3
	r.resp.fail = errors.New("lost broker reply")
	r.resp.onWrite = func() {
		if len(r.resp.writes) == 1 {
			r.resp.fail = nil
		}
	}
	require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
	p.check(t, 1, 1, 1)
	require.Len(t, r.resp.writes, 2)
	require.Equal(t, r.resp.writes[0], r.resp.writes[1])
	require.Len(t, r.resp.envs, 1)
	require.Equal(t, "grant-1", r.resp.envs[0].DispatchNonce)
	require.True(t, r.resp.envs[0].Success)
	require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach)
}

func TestLoRaWANRejectsBadConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		err         error
	}{
		{"empty", "", nil},
		{"echo", "env-nonce", nil},
		{"uncertain", "grant", errors.New("lost confirmation")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDownlinkPeer(t)
			r := p.adapter(t)
			r.a.fenceCommands = true
			r.a.claimer = r.claim
			r.claim.nonce, r.claim.err = tc.reply, tc.err
			require.False(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
			require.Equal(t, 1, r.claim.calls)
			require.Equal(t, 1, r.m.get(ResultClaimFailed))
			p.check(t, 0, 0, 0)
			require.Empty(t, r.resp.envs)
		})
	}
}

func TestLoRaWANNoReservationBypass(t *testing.T) {
	r := newRig(t, nil)
	f, _ := guardedRig(t, r, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id":"queued"}`)
	})
	r.a.fenceCommands = true
	require.False(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
	require.Zero(t, f.transportCalls.Load())
	require.Zero(t, f.reserves)
	require.Zero(t, r.claim.calls)
	require.Equal(t, 1, r.m.get(ResultClaimFailed))
}

func TestLoRaWANSecondReplicaWhileWinnerInFlight(t *testing.T) {
	p := newDownlinkPeer(t)
	winner, other := p.adapter(t), p.adapter(t)
	winner.a.fenceCommands, other.a.fenceCommands = true, true
	msg := envelope(t, confirmedParams)
	// Hold the HTTP answer after acceptance. Neither replica can depend
	// on a pending row to keep a second request off the wire.
	arrived, release := make(chan struct{}), make(chan struct{})
	p.pause = func() {
		close(arrived)
		<-release
	}
	done := make(chan bool, 1)
	go func() {
		ack := &fakeAck{}
		winner.a.handle(t.Context(), messaging.NewConsumedMessage(subject, msg, 1, routed(), ack))
		done <- ack.acked
	}()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	select {
	case <-arrived:
	case <-done:
		t.Fatal("winner returned before reaching the network server")
	case <-time.After(5 * time.Second):
		t.Fatal("no enqueue")
	}
	require.True(t, other.handle(t, subject, msg, routed()).acked)
	require.Equal(t, 1, other.m.get(ResultClaimLost))
	require.Empty(t, other.resp.envs)
	p.check(t, 2, 1, 1)
	unblock()
	require.True(t, <-done)
	require.Equal(t, 1, winner.m.get(ResultQueuedConfirmed))
}

func TestLoRaWANRetryNeedsLiveConfirmation(t *testing.T) {
	p := newDownlinkPeer(t)
	r := p.adapter(t)
	r.a.fenceCommands = true
	msg := envelope(t, goodParams)
	r.links.err = errors.New("temporary lookup failure")
	require.False(t, r.handle(t, subject, msg, routed()).acked)
	p.check(t, 0, 0, 0)
	r.links.err = nil
	p.closed = true
	require.True(t, r.handle(t, subject, msg, routed()).acked)
	p.check(t, 1, 0, 0)
	require.Empty(t, r.resp.envs)
}

func TestLoRaWANRefusesMissingNonceOrUnsafeSender(t *testing.T) {
	p := newDownlinkPeer(t)
	r := p.adapter(t)
	r.a.fenceCommands = true
	msg := envelope(t, goodParams)
	empty := strings.Replace(string(msg), "env-nonce", "", 1)
	require.False(t, r.handle(t, subject, []byte(empty), routed()).acked)
	r.a.sender = struct{ Enqueuer }{r.send} // cannot prepare a single request
	require.False(t, r.handle(t, subject, msg, routed()).acked)
	p.check(t, 0, 0, 0)
	require.Empty(t, r.send.calls)
	require.Equal(t, 2, r.m.get(ResultClaimFailed))
}

func TestLoRaWANLostConfirmationAcrossRestart(t *testing.T) {
	p := newDownlinkPeer(t)
	p.loseReply = true
	r := p.adapter(t)
	r.a.fenceCommands = true
	msg := envelope(t, goodParams)
	require.False(t, r.handle(t, subject, msg, routed()).acked)
	p.check(t, 1, 1, 0)
	require.Equal(t, 1, r.m.get(ResultClaimFailed))
	p.loseReply = false
	restarted := p.adapter(t)
	restarted.a.fenceCommands = true
	require.True(t, restarted.handle(t, subject, msg, routed()).acked)
	p.check(t, 2, 1, 0)
	require.Equal(t, 1, restarted.m.get(ResultClaimLost))
}

func TestLoRaWANExpiryDuringConfirmation(t *testing.T) {
	p := newDownlinkPeer(t)
	r := p.adapter(t)
	r.a.fenceCommands = true
	r.a.claimer = r.claim
	r.claim.onClaim = func() { r.now = r.now.Add(time.Hour) }
	headers := routed()
	headers[cmddownlink.HeaderCommandExpires] = r.now.Add(time.Minute).Format(time.RFC3339)
	require.True(t, r.handle(t, subject, envelope(t, goodParams), headers).acked)
	require.Equal(t, 1, r.claim.calls)
	p.check(t, 0, 0, 0)
	require.Equal(t, 1, r.m.get(ResultRefusedExpired))
	require.Len(t, r.resp.envs, 1)
	require.Equal(t, r.claim.nonce, r.resp.envs[0].DispatchNonce)
}
