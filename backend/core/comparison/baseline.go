// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package comparison

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/deviceidentity"
)

// Tenant pins the last completed purge in UTC. A known zero epoch denotes
// the first incarnation. The owner obtains it under the tenant fence.
type Tenant struct {
	ID    string
	Epoch time.Time
	Known bool
}

// Pin travels with the evidence, independently of its lookup token.
// Generation zero identifies the original unit. When replacement is enabled
// the owner must supply a known generation even for that original unit.
// Otherwise the owner must explicitly attest that tracking is disabled.
type Pin struct {
	Tenant           Tenant
	Token            string
	DeviceID         uint64
	Incarnation      uint64
	TrackingDisabled bool
	GenerationKnown  bool
	UnitGeneration   uint64
}

// Valid checks the frozen tenant, device and replacement evidence.
func (id Pin) Valid() bool {
	return strings.TrimSpace(id.Tenant.ID) != "" && id.Tenant.Known && id.Tenant.Epoch == id.Tenant.Epoch.UTC() &&
		strings.TrimSpace(id.Token) != "" && deviceidentity.ValidateID(id.DeviceID) == nil &&
		deviceidentity.ValidateID(id.Incarnation) == nil && id.TrackingDisabled != id.GenerationKnown &&
		(id.UnitGeneration == 0 || (id.GenerationKnown && deviceidentity.ValidateID(id.UnitGeneration) == nil))
}

// CheckRoster checks the owner's complete start snapshot under its dispatch
// fence. Every assigned identity must appear exactly once, in either order.
func (p Plan) CheckRoster(current []Pin) error {
	if len(p.pairs) == 0 || len(current) != 2*len(p.pairs) {
		return fmt.Errorf("incomplete or expanded start roster")
	}
	expected := make(map[Pin]bool, len(current))
	for _, pair := range p.pairs {
		expected[pair.Treated.Before.Pin] = true
		expected[pair.Control.Before.Pin] = true
	}
	for _, id := range current {
		if !expected[id] {
			return fmt.Errorf("changed or duplicate start identity")
		}
		delete(expected, id)
	}
	return nil
}

// frozen stores the explicit assignments in draw order. The owner must
// protect these bytes with the plan's evidence digest and persist them once.
type frozen struct {
	Version int
	Metric  Metric
	Seed    uint64
	Pairs   []Pair
}

func (p Plan) MarshalJSON() ([]byte, error) {
	if len(p.pairs) == 0 {
		return nil, fmt.Errorf("missing fixed comparison plan")
	}
	return json.Marshal(frozen{1, p.metric, p.seed, p.pairs})
}

// UnmarshalJSON accepts the exact frozen encoding. Replay only the assigned
// devices with the saved seed to verify every pair without a live roster.
func (p *Plan) UnmarshalJSON(data []byte) error {
	var f frozen
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	devices := make([]Device, 0, 2*len(f.Pairs))
	for _, pair := range f.Pairs {
		devices = append(devices, pair.Treated, pair.Control)
	}
	plan, _, err := Draw(devices, len(f.Pairs), f.Metric, f.Seed)
	if err != nil {
		return err
	}
	canonical, err := plan.MarshalJSON()
	if err != nil || !bytes.Equal(data, canonical) {
		return fmt.Errorf("inconsistent frozen comparison")
	}
	*p = plan
	return nil
}
