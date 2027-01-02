// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package industrial reads equipment on the site's own network for the edge agent. It only ever
// reads. The platform says what to read (a Plan), and the Supervisor is the one owner of the
// workers that carry a plan out: it starts them, stops them, and is the only way out for a value.
package industrial

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/core"
)

// Limits of one plan.
const (
	MaxPlanBytes       = 48 * 1024 // the whole document has 64 KiB; 256 full points take about 40
	MaxSources         = config.MaxIndustrialEndpoints
	MaxPoints          = 256
	MaxIntervalSeconds = 86400
	maxMetricBytes     = 128
)

// storedMagnitude is what a stored measurement stays below. The platform refuses a whole event for
// one value over it. It is core's calcfield.StoredMagnitude, repeated because that package brings an
// expression compiler with it.
const storedMagnitude = 1e12

// The names of the drivers in a plan.
const (
	ModbusTCP = config.DriverModbusTCP
	OPCUA     = config.DriverOPCUA
	BACnetIP  = config.DriverBACnetIP
)

// ErrUnsupported is the answer to a plan this build has no driver for.
var ErrUnsupported = errors.New("this agent cannot run industrial reads")

// Plan is the platform's industrialReadsV1 document. It names site endpoints by alias only and
// carries no address, path or credential.
type Plan struct {
	// Enabled must be written out: a plan that forgot it would otherwise read nothing in silence.
	Enabled *bool    `json:"enabled"`
	Sources []Source `json:"sources"`
}

// Source is everything read from one endpoint of the site.
type Source struct {
	Endpoint        string  `json:"endpoint"`
	Driver          string  `json:"driver"`
	IntervalSeconds int     `json:"intervalSeconds"`
	Points          []Point `json:"points"`
}

// Point maps one value on the equipment to one metric of one child device.
type Point struct {
	Child  string `json:"child"`
	Metric string `json:"metric"`

	Unit *uint8 `json:"unit"`
	// Table is "holding" or "input".
	Table string `json:"table"`
	// Address is the zero-based register offset, not the 4xxxx or 3xxxx number of a manual.
	Address *uint16 `json:"address"`
	Type    string  `json:"type"`
	// ByteOrder and WordOrder are "big" (the default) or "little". WordOrder only means something
	// for a type two registers wide.
	ByteOrder string `json:"byteOrder"`
	WordOrder string `json:"wordOrder"`

	// The metric is value*Scale + Offset. Scale defaults to 1.
	Scale  *float64 `json:"scale"`
	Offset float64  `json:"offset"`

	// Namespace and Node name an OPC UA node, as in the site's list. They replace unit, table,
	// address, type and the orders, which are Modbus only: an OPC UA value says its own type.
	Namespace string `json:"namespace"`
	Node      string `json:"node"`

	// BACnet/IP points always select Present_Value. The site supplies the device instance.
	Object *config.BACnetObject `json:"object,omitempty"`
}

func (p Point) node() config.OPCUANode { return config.OPCUANode{Namespace: p.Namespace, ID: p.Node} }

var registerCount = map[string]int{"int16": 1, "uint16": 1, "int32": 2, "uint32": 2, "float32": 2}

// Registers is how many registers the point spans.
func (p Point) Registers() int { return registerCount[p.Type] }

func (p *Plan) reads() bool { return p != nil && *p.Enabled }

// Parse checks a plan as a whole; nothing of a plan with one bad point is used. An absent or empty
// document is no plan and no error. The errors name positions and never repeat the document.
func Parse(raw []byte, gateway string, drivers map[string]Driver) (*Plan, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var object map[string]any
	if len(raw) > MaxPlanBytes || json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, fmt.Errorf("industrialReadsV1 must be an object of at most %d bytes", MaxPlanBytes)
	}
	if len(object) == 0 {
		return nil, nil
	}
	if len(drivers) == 0 {
		return nil, ErrUnsupported
	}
	var p Plan
	// This decoder also refuses duplicate names and names in another letter case.
	if json.Unmarshal(raw, &p, json.RejectUnknownMembers(true)) != nil {
		return nil, errors.New("industrialReadsV1 has an unknown setting or a value of the wrong type")
	}
	if p.Enabled == nil {
		return nil, errors.New("enabled must be true or false")
	}
	if len(p.Sources) < 1 || len(p.Sources) > MaxSources {
		return nil, fmt.Errorf("sources must have 1 to %d entries", MaxSources)
	}
	type destination struct{ child, metric string }
	endpoints, destinations := map[string]bool{}, map[destination]bool{}
	perSecond := 0.0
	for i := range p.Sources {
		src := &p.Sources[i]
		fail := func(format string, args ...any) (*Plan, error) {
			return nil, fmt.Errorf("sources[%d]%s", i, fmt.Sprintf(format, args...))
		}
		switch {
		case core.ValidateToken(src.Endpoint) != nil:
			return fail(".endpoint is not a valid alias")
		case endpoints[src.Endpoint]:
			return fail(".endpoint is used twice")
		case src.Driver == BACnetIP && drivers[src.Driver] == nil:
			return fail(".driver bacnet-ip is not registered on this agent")
		case drivers[src.Driver] == nil:
			return fail(".driver is not one this agent has")
		case src.IntervalSeconds < 1 || src.IntervalSeconds > MaxIntervalSeconds:
			return fail(".intervalSeconds must be 1 to %d", MaxIntervalSeconds)
		case len(src.Points) == 0:
			return fail(".points is empty")
		}
		endpoints[src.Endpoint] = true
		for j := range src.Points {
			pt := &src.Points[j]
			if err := pt.check(gateway, src.Driver); err != nil {
				return fail(".points[%d].%v", j, err)
			}
			to := destination{pt.Child, pt.Metric}
			if destinations[to] {
				return fail(".points[%d] writes a child's metric that another point writes", j)
			}
			destinations[to] = true
		}
		rate := float64(src.requests()) / float64(src.IntervalSeconds)
		if src.Driver == BACnetIP && rate > 5 {
			return fail(" needs more than 5 requests a second for one BACnet controller")
		}
		perSecond += rate
	}
	if len(destinations) > MaxPoints {
		return nil, fmt.Errorf("a plan has at most %d points", MaxPoints)
	}
	if perSecond > maxRequestsPerSecond {
		return nil, fmt.Errorf("the plan needs more than %d requests a second: read less often, or points that are next to each other", maxRequestsPerSecond)
	}
	return &p, nil
}

// requests is how many requests one round takes.
func (src Source) requests() int {
	switch src.Driver {
	case BACnetIP:
		return len(src.Points) // reserve one Present_Value read per point even when batching
	case OPCUA:
		return (len(src.Points) + maxReadNodes - 1) / maxReadNodes
	}
	return len(registerReads(src.Points))
}

func (p *Point) check(gateway, driver string) error {
	switch {
	case core.ValidateToken(p.Child) != nil:
		return errors.New("child is not a valid device token")
	case p.Child == gateway:
		return errors.New("child is the gateway itself")
	case !printable(p.Metric):
		return fmt.Errorf("metric must be 1 to %d printable bytes", maxMetricBytes)
	case p.Scale != nil && *p.Scale == 0:
		return errors.New("scale must not be 0")
	}
	if p.Scale == nil {
		one := 1.0
		p.Scale = &one
	}
	if driver != BACnetIP && p.Object != nil {
		return errors.New("object is for BACnet/IP only")
	}
	if driver == OPCUA || driver == BACnetIP {
		if p.Unit != nil || p.Address != nil || p.Table+p.Type+p.ByteOrder+p.WordOrder != "" {
			return errors.New("unit, table, address, type, byteOrder and wordOrder are for Modbus only")
		}
	}
	if driver == OPCUA {
		if p.node().Check() != nil {
			return errors.New("namespace and node must be a namespace URI and i=, s=, g= or b= with an identifier in its standard form")
		}
		return nil
	}
	if p.Namespace+p.Node != "" {
		return errors.New("namespace and node are for OPC UA only")
	}
	if driver == BACnetIP {
		if p.Object == nil {
			return errors.New("object is required")
		}
		if err := p.Object.Check(); err != nil {
			return err
		}
		if strings.HasPrefix(p.Object.Type, "binary-") && (*p.Scale != 1 || p.Offset != 0) {
			return errors.New("binary objects require scale 1 and offset 0")
		}
		return nil
	}
	order := func(s string) bool { return s == "" || s == "big" || s == "little" }
	switch {
	case p.Unit == nil:
		return errors.New("unit is required")
	case p.Table != "holding" && p.Table != "input":
		return errors.New(`table must be "holding" or "input"`)
	case p.Address == nil:
		return errors.New("address is required")
	case p.Registers() == 0:
		return errors.New("type is not supported")
	case int(*p.Address)+p.Registers() > 1<<16:
		return errors.New("address runs past the last register")
	case !order(p.ByteOrder), !order(p.WordOrder):
		return errors.New(`byteOrder and wordOrder must be "big" or "little"`)
	case p.WordOrder != "" && p.Registers() == 1:
		return errors.New("wordOrder needs a type two registers wide")
	}
	return nil
}

func (p Point) convert(raw float64) (float64, bool) {
	v := raw**p.Scale + p.Offset
	return v, math.Abs(v) < storedMagnitude // false for NaN
}

func printable(s string) bool {
	if s == "" || len(s) > maxMetricBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
