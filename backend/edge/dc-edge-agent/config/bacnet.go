// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// BACnetEndpoint is a site pin. Only Present_Value can be read.
type BACnetEndpoint struct {
	Interface      string             `json:"interface"`
	Subnet         string             `json:"subnet"`
	DeviceInstance *uint32            `json:"deviceInstance"`
	Objects        []BACnetPermission `json:"objects"`
}

type BACnetPermission struct {
	Child  string       `json:"child"`
	Object BACnetObject `json:"object"`
}

type BACnetObject struct {
	Type     string  `json:"type"`
	Instance *uint32 `json:"instance"` // zero is valid
}

// The all-ones 22-bit instance is reserved.
const maxInstance = 1<<22 - 2

func (o BACnetObject) Check() error {
	switch o.Type {
	case "analog-input", "analog-output", "analog-value", "binary-input", "binary-output", "binary-value":
	default:
		return errors.New("object.type must be an analog or binary input, output or value")
	}
	if o.Instance == nil || *o.Instance > maxInstance {
		return fmt.Errorf("object.instance must be 0 to %d", maxInstance)
	}
	return nil
}

func (b *BACnetEndpoint) Allows(child string, object BACnetObject) bool {
	return b != nil && slices.ContainsFunc(b.Objects, func(p BACnetPermission) bool {
		return p.Child == child && p.Object.Type == object.Type &&
			p.Object.Instance != nil && object.Instance != nil && *p.Object.Instance == *object.Instance
	})
}

func (b *BACnetEndpoint) validate(to netip.AddrPort, children []string, network func() (bacnetNetwork, error)) error {
	if b.DeviceInstance == nil || *b.DeviceInstance > maxInstance {
		return fmt.Errorf("bacnet.deviceInstance must be 0 to %d", maxInstance)
	}
	if len(b.Objects) == 0 {
		return errors.New("bacnet.objects is empty")
	}
	for i, p := range b.Objects {
		if !slices.Contains(children, p.Child) {
			return fmt.Errorf("bacnet.objects[%d].child must be in children", i)
		}
		if err := p.Object.Check(); err != nil {
			return fmt.Errorf("bacnet.objects[%d].%w", i, err)
		}
	}
	a := to.Addr()
	subnet, err := netip.ParsePrefix(b.Subnet)
	if err != nil || subnet.Masked().String() != b.Subnet || !subnet.Addr().Is4() || subnet.Bits() > 30 || !subnet.Addr().IsPrivate() {
		return errors.New("bacnet.subnet must be a private IPv4 network with room for two hosts")
	}
	if !a.Is4() || !a.IsPrivate() || to.Port() != 47808 || !subnet.Contains(a) || a == subnet.Addr() || !subnet.Contains(a.Next()) {
		return errors.New("bacnet needs a private IPv4 host on the specified subnet and port 47808")
	}
	n, err := network()
	if err != nil {
		return fmt.Errorf("bacnet: cannot verify the local network: %w", err)
	}
	if n.local[a] || !n.attached[b.Interface][subnet] {
		return errors.New("bacnet requires a remote host on a subnet directly attached to the named interface")
	}
	// A more specific route can override the connected subnet.
	direct := false
	for _, r := range n.routes {
		if r.prefix.Bits() < subnet.Bits() || !r.prefix.Contains(a) {
			continue
		}
		if r.viaGateway || r.name != b.Interface {
			return errors.New("bacnet address has a conflicting route")
		}
		direct = true
	}
	if !direct {
		return errors.New("bacnet address needs a direct route")
	}
	return nil
}

type bacnetNetwork struct {
	local    map[netip.Addr]bool
	attached map[string]map[netip.Prefix]bool
	routes   []bacnetRoute
}

type bacnetRoute struct {
	name       string
	prefix     netip.Prefix
	viaGateway bool
}

// Only inspect local state. A transport must repeat these checks at reconnect.
func localBACnetNetwork() (bacnetNetwork, error) {
	n := bacnetNetwork{local: map[netip.Addr]bool{}, attached: map[string]map[netip.Prefix]bool{}}
	interfaces, err := net.Interfaces()
	if err != nil {
		return n, err
	}
	for _, dev := range interfaces {
		addrs, err := dev.Addrs()
		if err != nil {
			return n, err
		}
		n.attached[dev.Name] = map[netip.Prefix]bool{}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err != nil {
				return n, err
			}
			n.local[p.Addr().Unmap()] = true
			if dev.Flags&net.FlagUp != 0 && dev.Flags&net.FlagBroadcast != 0 {
				n.attached[dev.Name][p.Masked()] = true
			}
		}
	}
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return n, err
	}
	err = n.readRoutes(string(data))
	return n, err
}

// Linux exposes IPv4 destinations and masks in host byte order in /proc/net/route.
func (n *bacnetNetwork) readRoutes(data string) error {
	for line := range strings.Lines(data) {
		var name string
		var dst, gateway, flags, mask uint32
		var refs, uses, metric int
		if strings.HasPrefix(line, "Iface\tDestination") {
			continue
		}
		if _, err := fmt.Sscanf(line, "%s %x %x %x %d %d %d %x", &name, &dst, &gateway, &flags, &refs, &uses, &metric, &mask); err != nil {
			return err
		}
		var ip [4]byte
		binary.NativeEndian.PutUint32(ip[:], dst)
		ones, bits := net.IPMask(binary.NativeEndian.AppendUint32(nil, mask)).Size()
		if bits != 32 {
			return errors.New("invalid IPv4 route mask")
		}
		n.routes = append(n.routes, bacnetRoute{name, netip.PrefixFrom(netip.AddrFrom4(ip), ones), gateway != 0 || flags&3 != 1})
	}
	return nil
}
