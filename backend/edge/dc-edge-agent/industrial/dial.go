// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"net"
	"net/netip"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
)

const dialTimeout = 5 * time.Second

// dialer is the only way to equipment. Every connect and reconnect of a worker goes through it.
// The connection is cut when the worker's plan ends, whatever the driver is doing with it.
func (s *Supervisor) dialer(ctx context.Context, name string) Dial {
	return func(dialing context.Context) (net.Conn, error) {
		e := s.site.endpoint(name)
		if e == nil {
			return nil, ErrNotAllowed
		}
		if err := s.may(ctx); err != nil {
			return nil, err
		}
		to, err := netip.ParseAddrPort(e.Address)
		if err != nil {
			return nil, err
		}
		may := func() error { return s.may(ctx) }
		var id *uaIdentity
		if e.Driver == OPCUA {
			// Before the connect: a server is not even called while its certificate, or ours, is no good.
			if id, err = loadIdentity(e.OPCUA); err != nil {
				return nil, err
			}
		}
		dialing, cancel := context.WithCancel(dialing)
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()

		// The address is a literal, so no name is looked up. The guard permits this one private
		// address and no other.
		d := egress.NewGuard([]netip.Prefix{netip.PrefixFrom(to.Addr(), to.Addr().BitLen())}).Dialer()
		d.Timeout = dialTimeout
		if e.Driver == BACnetIP {
			return dialBACnet(ctx, dialing, e, to, may, localBACnetNetwork, d, d.DialContext)
		}
		conn, err := d.DialContext(dialing, "tcp", e.Address)
		if err != nil {
			if ended := s.may(ctx); ended != nil {
				return nil, ended // the plan ended while connecting: not a fault of the equipment
			}
			return nil, err
		}
		if e.Driver == OPCUA {
			// The one thing that may still leave after the end is the request to close the session.
			unlink := context.AfterFunc(ctx, func() { time.AfterFunc(uaCloseTime, func() { _ = conn.Close() }) })
			return &uaConn{TCPConn: conn.(*net.TCPConn), endpoint: e, identity: id, may: may, unlink: unlink}, nil
		}
		unlink := context.AfterFunc(ctx, func() { _ = conn.Close() })
		return &readOnlyConn{Conn: conn, endpoint: e, may: may, unlink: unlink}, nil
	}
}
