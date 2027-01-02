// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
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

func (b *BACnetEndpoint) validate(to netip.AddrPort, children []string) error {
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
	_, err := b.SubnetFor(to)
	return err
}

// SubnetFor checks the static pin at load and again before each connect.
func (b *BACnetEndpoint) SubnetFor(to netip.AddrPort) (netip.Prefix, error) {
	if b == nil || b.Interface == "" {
		return netip.Prefix{}, errors.New("bacnet.interface is required")
	}
	a := to.Addr()
	subnet, err := netip.ParsePrefix(b.Subnet)
	if err != nil || subnet.Masked().String() != b.Subnet || !subnet.Addr().Is4() || subnet.Bits() > 30 || !subnet.Addr().IsPrivate() {
		return netip.Prefix{}, errors.New("bacnet.subnet must be a private IPv4 network with room for two hosts")
	}
	if !a.Is4() || !a.IsPrivate() || isMetadata(a) || to.Port() != 47808 || !subnet.Contains(a) || a == subnet.Addr() || !subnet.Contains(a.Next()) {
		return netip.Prefix{}, errors.New("bacnet needs a private IPv4 host on the specified subnet and port 47808")
	}
	return subnet, nil
}
