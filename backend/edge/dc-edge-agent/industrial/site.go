// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/egress"
)

const (
	dialTimeout = 5 * time.Second
	// maxReadRegisters bounds one request.
	maxReadRegisters = 100
)

// ErrNotAllowed refuses a request that is not a read of registers the site allows.
var ErrNotAllowed = errors.New("the site does not allow this request")

// Dial opens the one connection a worker may have. It takes no address: the site's settings hold
// it, and neither the plan nor the driver can name another.
type Dial func(ctx context.Context) (net.Conn, error)

// Site is what the site itself allows. It comes from the agent's own configuration file, and
// nothing the platform sends can widen it.
type Site struct {
	// StopFile ends all reading while a file of that name exists.
	StopFile  string
	Endpoints []config.IndustrialEndpoint
}

// stopped treats a stop file it cannot look for as present.
func (s Site) stopped() bool {
	_, err := os.Stat(s.StopFile)
	return !errors.Is(err, fs.ErrNotExist)
}

func (s Site) endpoint(name string) *config.IndustrialEndpoint {
	i := slices.IndexFunc(s.Endpoints, func(e config.IndustrialEndpoint) bool { return e.Name == name })
	if i < 0 {
		return nil
	}
	return &s.Endpoints[i]
}

// allows checks every part of a plan against the site's list. The plan has passed Parse.
func (s Site) allows(p *Plan) error {
	for i, src := range p.Sources {
		e := s.endpoint(src.Endpoint)
		if e == nil || e.Driver != src.Driver {
			return fmt.Errorf("sources[%d].endpoint is not on the site's list", i)
		}
		for j, pt := range src.Points {
			if !slices.Contains(e.Children, pt.Child) {
				return fmt.Errorf("sources[%d].points[%d].child is not on the site's list for this endpoint", i, j)
			}
			if !covered(e, *pt.Unit, pt.Table, *pt.Address, pt.Registers()) {
				return fmt.Errorf("sources[%d].points[%d] reads registers that are not on the site's list", i, j)
			}
		}
	}
	return nil
}

// covered looks at each register, so that one request may span ranges that touch.
func covered(e *config.IndustrialEndpoint, unit uint8, table string, first uint16, count int) bool {
	if count < 1 || int(first)+count > 1<<16 {
		return false
	}
	for i := range count {
		if !slices.ContainsFunc(e.Registers, func(r config.RegisterRange) bool { return r.Covers(unit, table, first+uint16(i), 1) }) {
			return false
		}
	}
	return true
}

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
		dialing, cancel := context.WithCancel(dialing)
		defer cancel()
		defer context.AfterFunc(ctx, cancel)()

		// The address is a literal, so no name is looked up. The guard permits this one private
		// address and no other.
		d := egress.NewGuard([]netip.Prefix{netip.PrefixFrom(to.Addr(), to.Addr().BitLen())}).Dialer()
		d.Timeout = dialTimeout
		conn, err := d.DialContext(dialing, "tcp", e.Address)
		if err != nil {
			return nil, err
		}
		return &readOnlyConn{Conn: conn, endpoint: e, may: func() error { return s.may(ctx) },
			unlink: context.AfterFunc(ctx, func() { _ = conn.Close() })}, nil
	}
}

// readOnlyConn lets nothing onto the wire but a whole Modbus request that reads registers the site
// allows. So neither a mistake here nor one in the protocol library can write to equipment.
type readOnlyConn struct {
	net.Conn
	endpoint *config.IndustrialEndpoint
	may      func() error
	unlink   func() bool
}

func (c *readOnlyConn) Close() error {
	c.unlink()
	return c.Conn.Close()
}

func (c *readOnlyConn) Write(b []byte) (int, error) {
	if !allowedRequest(c.endpoint, b) {
		_ = c.Close()
		return 0, ErrNotAllowed
	}
	if err := c.may(); err != nil {
		_ = c.Close()
		return 0, err
	}
	n, err := c.Conn.Write(b)
	if err == nil && n < len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		_ = c.Close() // what follows part of a frame would be read as the rest of it
	}
	return n, err
}

// allowedRequest reads the frame as the equipment will: transaction, protocol 0, length 6, unit,
// function, first register, count.
func allowedRequest(e *config.IndustrialEndpoint, b []byte) bool {
	if len(b) != 12 || binary.BigEndian.Uint16(b[2:]) != 0 || binary.BigEndian.Uint16(b[4:]) != 6 {
		return false
	}
	table := map[byte]string{3: "holding", 4: "input"}[b[7]]
	first, count := binary.BigEndian.Uint16(b[8:]), int(binary.BigEndian.Uint16(b[10:]))
	return table != "" && count <= maxReadRegisters && covered(e, b[6], table, first, count)
}
