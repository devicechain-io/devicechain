// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package decode

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-sources/adapter"
)

type tlvType uint8

const (
	tlvUnknown tlvType = iota
	tlvFloat
	tlvSigned
)

type resourceKey struct {
	object   int
	resource uint16
}

type resourceSpec struct {
	kind     tlvType
	multiple bool
}

// TLV carries no scalar type. Only reviewed object/resource pairs yield readings.
var telemetryResources = map[resourceKey]resourceSpec{
	{3303, 5700}: {kind: tlvFloat, multiple: false},
}

// SupportsTLV reports whether an instance has any reviewed telemetry resource.
func SupportsTLV(path string) bool {
	object, canonical, ok := objectInstancePath(path)
	if !ok || canonical != path {
		return false
	}
	for key := range telemetryResources {
		if key.object == object {
			return true
		}
	}
	return false
}

func (kind tlvType) number(b []byte) (float64, error) {
	switch kind {
	case tlvFloat:
		var value float64
		switch len(b) {
		case 4:
			value = float64(math.Float32frombits(binary.BigEndian.Uint32(b)))
		case 8:
			value = math.Float64frombits(binary.BigEndian.Uint64(b))
		default:
			return 0, ErrMalformedTLV
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, ErrMalformedTLV
		}
		return value, nil
	case tlvSigned:
		n, err := TLVInteger(b)
		if err != nil {
			return 0, err
		}
		value := float64(n)
		// MaxInt64 rounds up to 2^63, outside the range of the round trip.
		if value >= 1<<63 || int64(value) != n {
			return 0, ErrMalformedTLV
		}
		return value, nil
	default:
		return 0, ErrMalformedTLV
	}
}

// TLVTelemetry decodes one Observe body for the canonical /object/instance
// path selected at registration. Unknown resources (including object links)
// count once per leaf in NonNumeric. A failed walk discards all results.
func TLVTelemetry(path string, body []byte, receipt time.Time) ([]adapter.Sample, Skips, error) {
	object, canonical, ok := objectInstancePath(path)
	if !ok || canonical != path || len(body) == 0 {
		return nil, Skips{}, ErrMalformedTLV
	}
	w := telemetryWalker{path: path, receipt: receipt.UnixMilli()}
	if TLVKind(body[0]>>6) == TLVObjectInstance {
		wrapper, n, err := w.read(body)
		if err != nil {
			return nil, Skips{}, err
		}
		_, instance, _ := strings.Cut(path[1:], "/")
		if n != len(body) || strconv.Itoa(int(wrapper.ID)) != instance {
			return nil, Skips{}, ErrMalformedTLV
		}
		body = wrapper.Value
	}
	if err := w.resources(object, body); err != nil {
		return nil, Skips{}, err
	}
	return w.samples, w.skips, nil
}

// The grammar bounds depth by construction: optional object instance,
// resources, then only resource instances. All levels spend the same budget.
type telemetryWalker struct {
	path    string
	receipt int64
	entries int
	leaves  int
	samples []adapter.Sample
	skips   Skips
}

func (w *telemetryWalker) read(b []byte) (TLV, int, error) {
	if w.entries >= 1024 {
		return TLV{}, 0, ErrMalformedTLV
	}
	w.entries++
	e, n, err := decodeTLVEntry(b)
	if err != nil {
		return TLV{}, 0, err
	}
	if e.Kind == TLVResource || e.Kind == TLVResourceInstance {
		if w.leaves >= 512 || len(e.Value) > 4096 {
			return TLV{}, 0, ErrMalformedTLV
		}
		w.leaves++
	}
	return e, n, nil
}

func (w *telemetryWalker) resources(object int, b []byte) error {
	if len(b) == 0 {
		return ErrMalformedTLV
	}
	seen := make(map[uint16]bool)
	for len(b) > 0 {
		e, n, err := w.read(b)
		if err != nil {
			return err
		}
		if seen[e.ID] || (e.Kind != TLVResource && e.Kind != TLVMultipleResource) {
			return ErrMalformedTLV
		}
		seen[e.ID] = true
		spec, known := telemetryResources[resourceKey{object, e.ID}]
		multiple := e.Kind == TLVMultipleResource
		if known && spec.multiple != multiple {
			return ErrMalformedTLV
		}
		if multiple {
			err = w.instances(e.ID, spec.kind, e.Value)
		} else {
			err = w.leaf(e.ID, spec.kind, e)
		}
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (w *telemetryWalker) instances(resource uint16, kind tlvType, b []byte) error {
	seen := make(map[uint16]bool)
	for len(b) > 0 {
		e, n, err := w.read(b)
		if err != nil {
			return err
		}
		if e.Kind != TLVResourceInstance || seen[e.ID] {
			return ErrMalformedTLV
		}
		seen[e.ID] = true
		if err := w.leaf(resource, kind, e); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (w *telemetryWalker) leaf(resource uint16, kind tlvType, e TLV) error {
	if kind == tlvUnknown {
		w.skips.NonNumeric++
		return nil
	}
	value, err := kind.number(e.Value)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s/%d", w.path, resource)
	if e.Kind == TLVResourceInstance {
		name += "/" + strconv.Itoa(int(e.ID))
	}
	w.samples = append(w.samples, adapter.Sample{Name: name, Value: value, Time: w.receipt})
	return nil
}
