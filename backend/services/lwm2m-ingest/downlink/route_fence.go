// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-lwm2m-ingest/session"
	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/udp/client"
)

// sendFenced returns whether the command's fate is sealed. Prepare before
// claiming, then consume the confirmation on this term's
// session. CD must exclude previously exposed tenants from activation:
// no RPC can recall a final grant already in flight when CD closes.
func (d *Dispatcher) sendFenced(ctx context.Context, conn mux.Conn, tenant, device, token, name string,
	payload []byte, first func() *cmddownlink.ConfirmedDispatch) bool {
	cc, ok := conn.(*client.Conn)
	if !ok || ctx.Err() != nil {
		return false
	}
	command, refusal := prepareCommand(name, payload)
	wire, err := prepareDatagrams(ctx, conn, command.requests, cc.GetMessageID)
	defer wire.release(conn)
	if err != nil {
		return false
	}
	confirmed := first()
	if confirmed == nil || ctx.Err() != nil {
		return false
	}
	// SHADOW covers the full CoAP exchange. Without an ExpectReply
	// entry RouteReplies delegates to the normal go-coap handler.
	if confirmed.Shadow() {
		started := false
		_, err = confirmed.Send(ctx, func(ctx context.Context) (handoff.Outcome, error) {
			current, reach := d.conns.Lookup(tenant, device)
			deadline, bounded := ctx.Deadline()
			if ctx.Err() != nil || bounded && !time.Now().Before(deadline) || reach != ReachLive || current != conn {
				return handoff.DefinitiveNoSend, errors.New("LwM2M session changed or expired")
			}
			started = true
			d.executeAndReport(ctx, conn, tenant, device, name, token, confirmed.Nonce(), payload)
			return handoff.Indeterminate, nil
		})
		return started && err == nil
	}
	if refusal.Err != nil {
		d.reportResult(tenant, device, token, confirmed.Nonce(), refusal)
		return true
	}
	opCtx, cancel := context.WithTimeout(ctx, d.opTimeout)
	defer cancel()
	// Only the dispatcher drives this exchange. Never register the command
	// with go-coap's block cache, where a reply could trigger another send.
	transport := cc.Session()
	started := false
	send := func(ctx context.Context, req *pool.Message) (*pool.Message, error) {
		if started {
			req.SetMessageID(cc.GetMessageID())
			ref := cmddownlink.DispatchRef{Tenant: tenant, Token: token, PriorNonce: confirmed.Nonce()}
			var err error
			confirmed, err = cmddownlink.ConfirmOnce(ctx, d.claimer, ref)
			if err != nil {
				return nil, err
			}
		}
		req.SetContext(ctx)
		reply, forget, err := session.ExpectReply(cc, req.Token())
		if err != nil {
			return nil, err
		}
		defer forget()
		_, err = confirmed.Send(ctx, func(ctx context.Context) (handoff.Outcome, error) {
			current, reach := d.conns.Lookup(tenant, device)
			deadline, _ := ctx.Deadline()
			if ctx.Err() != nil || !time.Now().Before(deadline) || reach != ReachLive || current != conn {
				return handoff.DefinitiveNoSend, errors.New("LwM2M session changed or expired")
			}
			started = true
			// Even a successful local write needs a device reply.
			return handoff.Indeterminate, transport.WriteMessage(req)
		})
		if err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-cc.Context().Done():
			return nil, cc.Context().Err()
		case resp := <-reply:
			if resp == nil {
				return nil, errors.New("unreadable LwM2M response")
			}
			return resp, nil
		}
	}
	i := 0
	res := command.execute(opCtx, func(ctx context.Context, op coapRequest) (*pool.Message, error) {
		if i >= len(wire.plan) || wire.plan[i] != op {
			return nil, errors.New("unexpected LwM2M operation")
		}
		req := wire.requests[i]
		i++
		return commandBlocks(ctx, req, op.body, send)
	})
	if !started {
		return false
	}
	// After any exchange there is no local retry, even on silence. Losing
	// a later confirmation also loses the right to answer on the old nonce.
	if confirmed != nil && ctx.Err() == nil {
		d.reportResult(tenant, device, token, confirmed.Nonce(), res)
	}
	return true
}
