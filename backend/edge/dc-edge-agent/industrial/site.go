// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"slices"

	"github.com/devicechain-io/dc-edge-agent/config"
)

// ErrNotAllowed refuses a request that is not a read of registers the site allows.
var ErrNotAllowed = errors.New("the site does not allow this request")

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
			switch src.Driver {
			case BACnetIP:
				if !e.BACnet.Allows(pt.Child, *pt.Object) {
					return fmt.Errorf("sources[%d].points[%d] reads an object not allowed for this child", i, j)
				}
			case OPCUA:
				if !slices.Contains(e.OPCUA.Nodes, pt.node()) {
					return fmt.Errorf("sources[%d].points[%d] reads a node that is not on the site's list", i, j)
				}
			default:
				if !covered(e, *pt.Unit, pt.Table, *pt.Address, pt.Registers()) {
					return fmt.Errorf("sources[%d].points[%d] reads registers that are not on the site's list", i, j)
				}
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
