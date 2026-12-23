// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-lwm2m-ingest/session"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/udp/client"
	"github.com/rs/zerolog/log"
)

// Each confirmation rotates the current SENT nonce. A failed RPC may have
// committed. Never continue on the input nonce, even for a read.
func (d *Dispatcher) confirmOperation(ctx context.Context, tenant, token, previous string) (string, bool) {
	if ctx.Err() != nil || previous == "" || d.claimer == nil {
		return "", false
	}
	next, won, err := d.claimer.ClaimDispatch(ctx, tenant, token, previous)
	if err != nil || !won || next == "" || next == previous {
		log.Debug().Err(err).Str("tenant", tenant).Str("command", token).
			Msg("Stopping LwM2M command without a fresh dispatch confirmation.")
		return "", false
	}
	return next, true
}

// sendFenced returns whether the command's fate is sealed. Prepare before
// claiming, then consume one confirmation per datagram on this term's
// session. CD must exclude previously exposed tenants from activation:
// no RPC can recall a final grant already in flight when CD closes.
func (d *Dispatcher) sendFenced(ctx context.Context, conn mux.Conn, tenant, device, token, name string,
	payload []byte, first func() (string, bool)) bool {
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
	nonce, ok := first()
	if !ok || ctx.Err() != nil {
		return false
	}
	if refusal.Err != nil {
		d.reportResult(tenant, device, token, nonce, refusal)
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
			nonce, ok = d.confirmOperation(ctx, tenant, token, nonce)
			if !ok {
				return nil, errors.New("LwM2M dispatch no longer confirmed")
			}
		}
		req.SetContext(ctx)
		reply, forget, err := session.ExpectReply(cc, req.Token())
		if err != nil {
			return nil, err
		}
		defer forget()
		current, reach := d.conns.Lookup(tenant, device)
		deadline, _ := ctx.Deadline()
		if ctx.Err() != nil || !time.Now().Before(deadline) || reach != ReachLive || current != conn {
			return nil, errors.New("LwM2M session changed or expired")
		}
		started = true
		if err := transport.WriteMessage(req); err != nil {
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
	if ok && ctx.Err() == nil {
		d.reportResult(tenant, device, token, nonce, res)
	}
	return true
}
