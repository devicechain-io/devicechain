// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"unicode"

	"github.com/gopcua/opcua/ua"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
)

// The drivers an endpoint can name.
const (
	DriverModbusTCP = "modbus-tcp"
	DriverOPCUA     = "opc-ua"
	DriverBACnetIP  = "bacnet-ip"
)

// OPCUAPolicies are the security policies an OPC UA endpoint can name, all of them with signing and
// encryption. The older ones are broken or use SHA-1 signatures; the others are weaker than these.
var OPCUAPolicies = map[string]string{
	"Basic256Sha256":       ua.SecurityPolicyURIBasic256Sha256,
	"Aes256_Sha256_RsaPss": ua.SecurityPolicyURIAes256Sha256RsaPss,
}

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
	// Registers are the only registers that are ever asked for. Modbus TCP only.
	Registers []RegisterRange `json:"registers,omitempty"`
	// OPCUA is required for OPC UA and refused for anything else.
	OPCUA *OPCUAEndpoint `json:"opcua,omitempty"`
	// BACnet pins one unicast controller and the children allowed to read its objects.
	BACnet *BACnetEndpoint `json:"bacnet,omitempty"`
}

// OPCUAEndpoint is how the agent and one OPC UA server prove who they are to each other, and what
// the agent may read there. Every file belongs to the site; the platform never sees or names one.
type OPCUAEndpoint struct {
	// Path is what the server's URL has after the port, for example /server. Often there is none.
	Path string `json:"path,omitempty"`
	// SecurityPolicy is Basic256Sha256 or Aes256_Sha256_RsaPss.
	SecurityPolicy string `json:"securityPolicy"`
	// ServerCertificateFile holds the certificate of this very server, PEM or DER. No other
	// certificate is accepted, whoever issued it, and none is ever learned from the server.
	ServerCertificateFile string `json:"serverCertificateFile"`
	// ClientCertificateFile and ClientKeyFile are the agent's own, PEM.
	ClientCertificateFile string `json:"clientCertificateFile"`
	ClientKeyFile         string `json:"clientKeyFile"`
	// Username and PasswordFile go together. Without them the session is anonymous.
	Username     string `json:"username,omitempty"`
	PasswordFile string `json:"passwordFile,omitempty"`
	// Nodes are the only nodes that are ever asked for.
	Nodes []OPCUANode `json:"nodes"`
}

// OPCUANode names one node for good. The namespace is written as its URI, because its number may
// change whenever the server restarts.
type OPCUANode struct {
	Namespace string `json:"namespace"`
	// ID is the identifier with its type: i=1234, s=Motor.Temperature, g=<GUID> or b=<base64>.
	ID string `json:"id"`
}

const maxNodeBytes = 512

// Check says what is wrong with the name.
func (n OPCUANode) Check() error {
	if n.Namespace == "" || len(n.Namespace) > maxNodeBytes || strings.ContainsFunc(n.Namespace, unicode.IsControl) {
		return errors.New("namespace must be the URI of a namespace")
	}
	// Read back, so that one node has one spelling.
	id, err := n.At(1)
	if err != nil || len(n.ID) < 3 || len(n.ID) > maxNodeBytes || strings.ContainsFunc(n.ID, unicode.IsControl) || id.String() != "ns=1;"+n.ID {
		return errors.New("id must be i=, s=, g= or b= and an identifier in its standard form, without a namespace")
	}
	return nil
}

// At is the node's address while its namespace has this index.
func (n OPCUANode) At(index uint16) (*ua.NodeID, error) {
	return ua.ParseNodeID(fmt.Sprintf("ns=%d;%s", index, n.ID))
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
func (c *IndustrialReadsConfiguration) validate(gateway string, network func() (bacnetNetwork, error)) error {
	if len(c.Endpoints) > MaxIndustrialEndpoints {
		return fmt.Errorf("endpoints has more than %d entries", MaxIndustrialEndpoints)
	}
	names, addresses := map[string]bool{}, map[string]bool{}
	for i, e := range c.Endpoints {
		if err := e.validate(gateway, network); err != nil {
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

func (e IndustrialEndpoint) validate(gateway string, network func() (bacnetNetwork, error)) error {
	if core.ValidateToken(e.Name) != nil {
		return fmt.Errorf("name %q must be letters, digits, hyphens and underscores", e.Name)
	}
	if e.Driver != DriverModbusTCP && e.Driver != DriverOPCUA && e.Driver != DriverBACnetIP {
		return fmt.Errorf("driver %q unsupported (want %q, %q or %q)", e.Driver, DriverModbusTCP, DriverOPCUA, DriverBACnetIP)
	}
	to, err := netip.ParseAddrPort(e.Address)
	if err != nil || to.String() != e.Address || to.Port() == 0 {
		return fmt.Errorf("address %q must be an IP address and port, for example 10.20.0.17:502", e.Address)
	}
	// Equipment is on the site's private network. Plain Modbus has no protection of its own.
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
	if e.Driver == DriverBACnetIP {
		if e.BACnet == nil || e.OPCUA != nil || e.Registers != nil {
			return errors.New("bacnet-ip needs bacnet and takes no opcua or registers")
		}
		return e.BACnet.validate(to, e.Children, network)
	}
	if e.BACnet != nil {
		return fmt.Errorf("bacnet is only for driver %q", DriverBACnetIP)
	}
	if e.Driver == DriverOPCUA {
		if e.OPCUA == nil || len(e.Registers) > 0 {
			return fmt.Errorf("driver %q needs opcua and takes no registers", DriverOPCUA)
		}
		return e.OPCUA.validate()
	}
	if e.OPCUA != nil {
		return fmt.Errorf("opcua is only for driver %q", DriverOPCUA)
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

func (o *OPCUAEndpoint) validate() error {
	switch {
	case o.Path != "" && (o.Path[0] != '/' || strings.ContainsFunc(o.Path, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune("?#%", r) })):
		return errors.New("opcua.path must start with / and be plain text")
	case OPCUAPolicies[o.SecurityPolicy] == "":
		return errors.New("opcua.securityPolicy must be Basic256Sha256 or Aes256_Sha256_RsaPss")
	case o.ServerCertificateFile == "":
		return errors.New("opcua.serverCertificateFile is required: the agent never trusts a server it was not told about")
	case o.ClientCertificateFile == "" || o.ClientKeyFile == "":
		return errors.New("opcua.clientCertificateFile and opcua.clientKeyFile are required")
	case (o.Username == "") != (o.PasswordFile == ""):
		return errors.New("opcua.username and opcua.passwordFile must be set together")
	case len(o.Nodes) == 0:
		return errors.New("opcua.nodes is empty")
	}
	for i, n := range o.Nodes {
		if err := n.Check(); err != nil {
			return fmt.Errorf("opcua.nodes[%d].%w", i, err)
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
