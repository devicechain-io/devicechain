// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
)

func TestCommandSendConformance(t *testing.T) {
	type observation struct {
		claims, grants, protocol, sql int
		acked                         bool
		answer                        *cmddownlink.ResponseEnvelope
	}
	const correlation = "dc:00000000000000000000000000000000"
	for _, row := range []struct{ server, route, body, queue string }{
		{connectorspec.NetworkServerChirpStackV4, "POST /api/devices/0102030405060708/queue",
			`{"queueItem":{"devEui":"0102030405060708","fPort":10,"confirmed":false,"data":"Cgs="}}`, "queue-1"},
		{connectorspec.NetworkServerTTSV3, "POST /api/v3/as/applications/my-app/devices/pump/down/push",
			`{"downlinks":[{"f_port":10,"frm_payload":"Cgs=","confirmed":false,"priority":"NORMAL","correlation_ids":["` + correlation + `"]}]}`, correlation},
		{connectorspec.NetworkServerWebhook, "PATCH /devices/0102030405060708/downlinks?data=Cgs%3D",
			`{"devEui":"0102030405060708","fPort":10,"data":"Cgs=","hex":"0a0b","confirmed":false}`, correlation},
	} {
		t.Run(row.server, func(t *testing.T) {
			frame := handoffqual.Fingerprint(row.route, 0, []byte(row.body))
			queued := &cmddownlink.ResponseEnvelope{CommandToken: "cmd-1", Success: true, Reach: "UNANSWERED", DispatchNonce: "grant-1",
				Payload: strPtr(fmt.Sprintf(`{"queueItemId":%q,"stage":"queued"}`, row.queue))}
			unknown := &cmddownlink.ResponseEnvelope{CommandToken: "cmd-1", Reach: "UNANSWERED", DispatchNonce: "grant-1",
				Error:   strPtr("the network server could not be reached after the request was sent; the downlink may have been queued"),
				Payload: strPtr(`{"reason":"NETWORK_SERVER_REFUSED"}`)}
			// Off-path transcript and counts pinned at 04967d92a.
			cases := []handoffqual.BoundaryCase[observation]{
				{Name: "off", Wire: []handoffqual.Frame{frame}, Want: observation{1, 1, 2, 0, true, queued}},
				{Name: "open", Wire: []handoffqual.Frame{frame}, Want: observation{1, 1, 1, 0, true, queued}},
				{Name: "stale", Want: observation{claims: 1, acked: true}},
				{Name: "route-excluded", Want: observation{claims: 1}},
				{Name: "echo", Want: observation{claims: 1}},
				{Name: "lost-confirmation", Want: observation{claims: 1, grants: 1}},
				{Name: "lost-http-reply", Wire: []handoffqual.Frame{frame}, Want: observation{2, 1, 1, 0, true, unknown}},
				{Name: "recording-fails", Wire: []handoffqual.Frame{frame}, Want: observation{2, 1, 1, 0, false, nil}},
			}
			handoffqual.RunBoundary(t, handoffqual.LPWAN, cases, func(t *testing.T, mode string) (handoffqual.WireWindow, observation) {
				p := newDownlinkPeer(t)
				r := p.adapter(t)
				require.False(t, r.a.fenceCommands)
				r.a.fenceCommands = mode != "off"
				store := newDBPending(t)
				sql := &pendingSQL{Interface: logger.Discard}
				store.rdb.Database.Logger, r.a.opts.Pending = sql, store
				zero := func(b []byte) (int, error) {
					clear(b)
					return len(b), nil
				}
				router := r.a.sender.(Router)
				switch row.server {
				case connectorspec.NetworkServerTTSV3:
					r.links.target, r.devices.ttsID = ttsTarget(t, p.server.URL), "pump"
					router.TTS.(*TTS).rand = zero
				case connectorspec.NetworkServerWebhook:
					r.links.target = webhookTarget(t, p.server.URL, true)
					router.Webhook.(*Webhook).rand = zero
				}
				p.loseReply, p.abort = mode == "lost-confirmation", mode == "lost-http-reply"
				switch mode {
				case "stale":
					p.current = "newer-nonce"
				case "route-excluded":
					r.claim = &fakeClaimer{err: errors.New("this command route is closed for the tenant")}
					r.a.claimer = r.claim
				case "echo":
					r.a.claimer, r.claim.nonce = r.claim, "env-nonce"
				case "recording-fails":
					r.resp.fail = errors.New("response broker unavailable")
					r.a.opts.ResponseAttempts = 3
				}
				msg := envelope(t, goodParams)
				got := observation{acked: r.handle(t, subject, msg, routed()).acked}
				if mode == "recording-fails" {
					require.Equal(t, []string{"grant-1", "grant-1", "grant-1"}, r.resp.attemptNonces)
				}
				if p.abort || r.resp.fail != nil {
					restarted := p.adapter(t)
					restarted.a.fenceCommands, restarted.links.target, restarted.a.sender = true, r.links.target, router
					restarted.devices.ttsID = r.devices.ttsID
					require.True(t, restarted.handle(t, subject, msg, routed()).acked)
					require.Empty(t, restarted.resp.attemptNonces)
				}
				p.mu.Lock()
				defer p.mu.Unlock()
				got.claims, got.grants, got.sql = p.claims+r.claim.calls, p.grants, len(sql.queries)
				require.Len(t, r.links.asked, 1)
				if len(r.resp.envs) != 0 {
					require.Len(t, r.resp.envs, 1)
					got.answer = &r.resp.envs[0]
				}
				wire := handoffqual.WireWindow{Site: handoffqual.LPWAN, Complete: true}
				for _, req := range p.wire {
					require.Equal(t, "grant-1", req.nonce)
					got.protocol = req.protocol
					wire.Frames = append(wire.Frames, handoffqual.Fingerprint(req.method+" "+req.path, 0, []byte(req.body)))
				}
				return wire, got
			})
		})
	}
}
