// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"errors"

	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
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
// claiming, then consume one confirmation per operation on this term's
// session. CD must exclude previously exposed tenants from activation:
// no RPC can recall a final grant already in flight when CD closes.
func (d *Dispatcher) sendFenced(ctx context.Context, conn mux.Conn, tenant, device, token, name string,
	payload []byte, first func() (string, bool)) bool {
	session, ok := conn.(interface{ GetMessageID() int32 })
	if !ok || ctx.Err() != nil {
		return false
	}
	command, refusal := prepareCommand(name, payload)
	wire, err := prepareDatagrams(ctx, conn, command.requests, session.GetMessageID)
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
	wire.startBefore, _ = opCtx.Deadline()
	res := command.execute(opCtx, func(ctx context.Context, req coapRequest) (*pool.Message, error) {
		if wire.started > 0 {
			nonce, ok = d.confirmOperation(ctx, tenant, token, nonce)
			if !ok {
				return nil, errors.New("LwM2M dispatch no longer confirmed")
			}
		}
		current, reach := d.conns.Lookup(tenant, device)
		if reach != ReachLive || current != conn {
			return nil, errors.New("LwM2M session changed")
		}
		resp, err := wire.exchange(ctx, conn, req)
		if err == nil && (resp.HasOption(message.Block1) || resp.HasOption(message.Block2)) {
			return nil, errors.New("unexpected blockwise LwM2M response")
		}
		return resp, err
	})
	if wire.started == 0 {
		return false
	}
	// After any exchange there is no local retry, even on silence. Losing
	// a later confirmation also loses the right to answer on the old nonce.
	if ok && ctx.Err() == nil {
		d.reportResult(tenant, device, token, nonce, res)
	}
	return true
}
