// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"net/netip"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
)

// DriverModbusTCP is the only driver an endpoint can name.
const DriverModbusTCP = "modbus-tcp"

// MaxIndustrialEndpoints bounds the site's list.
const MaxIndustrialEndpoints = 8

// IndustrialReadsConfiguration is the site's own say in what equipment is read. The platform sends
// a plan that names endpoints by name; a plan that asks for anything not listed here is refused.
type IndustrialReadsConfiguration struct {
	Enabled   bool                 `json:"enabled"`
	Endpoints []IndustrialEndpoint `json:"endpoints,omitempty"`
}

// IndustrialEndpoint is one controller the agent may connect to, and what it may be used for.
type IndustrialEndpoint struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
	// Address is an exact IP address and port. A host name is refused: whoever answers for the
	// name would choose what the agent connects to.
	Address string `json:"address"`
	// Children are the devices behind this gateway that may be given values from here.
	Children []string `json:"children"`
	// Registers are the only registers that are ever asked for.
	Registers []RegisterRange `json:"registers"`
}

// RegisterRange is a run of registers, both ends included, counted from zero.
type RegisterRange struct {
	Unit  *uint8  `json:"unit"`
	Table string  `json:"table"`
	First *uint16 `json:"first"`
	Last  *uint16 `json:"last"`
}

// Covers reports whether the range holds count registers from first.
func (r RegisterRange) Covers(unit uint8, table string, first uint16, count int) bool {
	return *r.Unit == unit && r.Table == table && count > 0 && first >= *r.First && int(first)+count-1 <= int(*r.Last)
}

// validate runs whether or not reading is enabled, so a mistake is found when it is written.
func (c *IndustrialReadsConfiguration) validate(gateway string) error {
	if len(c.Endpoints) > MaxIndustrialEndpoints {
		return fmt.Errorf("endpoints has more than %d entries", MaxIndustrialEndpoints)
	}
	names, addresses := map[string]bool{}, map[string]bool{}
	for i, e := range c.Endpoints {
		if err := e.validate(gateway); err != nil {
			return fmt.Errorf("endpoints[%d].%w", i, err)
		}
		if names[e.Name] {
			return fmt.Errorf("endpoints[%d].name %q is used twice", i, e.Name)
		}
		// One controller has one entry, because it gets one connection.
		if addresses[e.Address] {
			return fmt.Errorf("endpoints[%d].address %q is used twice", i, e.Address)
		}
		names[e.Name], addresses[e.Address] = true, true
	}
	return nil
}

func (e IndustrialEndpoint) validate(gateway string) error {
	if core.ValidateToken(e.Name) != nil {
		return fmt.Errorf("name %q must be letters, digits, hyphens and underscores", e.Name)
	}
	if e.Driver != DriverModbusTCP {
		return fmt.Errorf("driver %q unsupported (want %q)", e.Driver, DriverModbusTCP)
	}
	to, err := netip.ParseAddrPort(e.Address)
	if err != nil || to.String() != e.Address || to.Port() == 0 {
		return fmt.Errorf("address %q must be an IP address and port, for example 10.20.0.17:502", e.Address)
	}
	// Plain Modbus has no protection of its own, so it stays on the site's private network.
	if a := to.Addr(); !(a.IsPrivate() || a.IsLoopback()) || a.Is4In6() || a.Zone() != "" || isMetadata(a) {
		return fmt.Errorf("address %q is not a private address", e.Address)
	}
	if len(e.Children) == 0 {
		return errors.New("children is empty")
	}
	for _, child := range e.Children {
		if core.ValidateToken(child) != nil {
			return fmt.Errorf("children: %q is not a valid device token", child)
		}
		if child == gateway {
			return fmt.Errorf("children: %q is the gateway itself", child)
		}
	}
	if len(e.Registers) == 0 {
		return errors.New("registers is empty")
	}
	for i, r := range e.Registers {
		if r.Unit == nil || r.First == nil || r.Last == nil || *r.First > *r.Last || r.Table != "holding" && r.Table != "input" {
			return fmt.Errorf(`registers[%d] needs unit, table ("holding" or "input"), first and last, with first not after last`, i)
		}
	}
	return nil
}

func isMetadata(a netip.Addr) bool {
	for _, p := range egress.MetadataProviders {
		for _, m := range p.Addresses {
			if m == a {
				return true
			}
		}
	}
	return false
}
