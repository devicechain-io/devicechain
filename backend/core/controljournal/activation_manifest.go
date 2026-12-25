// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/partition"
)

// RoutePin is the common scope of every component. Zero is a real floor in
// all three stores. The issuer floor must be independently established too.
// PlacementEpoch stays at admission even when the live table advances.
type RoutePin struct {
	Instance, TenantId string
	Incarnation        uint
	PlacementGroup     int32
	PlacementEpoch     int64
	VPartition         int
	Floors             ErasureFloors
	IssuerFloor        int64
}

type RouteRequirement struct {
	Route, Part, Owner string
}

// RouteRequirements returns the complete vocabulary in wire order. Each
// Route names the corresponding public <Route>_EXCLUSION_UNPROVEN blocker.
// No subset qualifies. In particular all three CLEAN assertions depend on
// BOTH command closures. CD attests the same history row for each adapter,
// with a separately qualified sender roster for each. CD's HTTP digest
// covers claim and reclaim, including direct pulls. RESPONSES covers every
// managed winner through flush or definitive no-send. MQTT5 requires both
// the DM lease wait and positive listener drain and policy-door evidence.
// OTA is readiness to fence only. Idle and grant expiry are DRAIN receipts.
func RouteRequirements() []RouteRequirement {
	return []RouteRequirement{
		{"CONFIRM_COMMAND_DISPATCH", "CLOSED", CommandDelivery},
		{"DESIRED_CONFIGURATION", "CLOSED", DeviceManagement},
		{"DESIRED_CONFIGURATION", "PUBLISHERS_CLEAR", DeviceManagement},
		{"HTTP_PULL", "CLAIMS_CLOSED", CommandDelivery},
		{"HTTP_PULL", "RESPONSES_CLEAR", CommandDelivery},
		{"HTTP_PULL", "TYPES_CLOSED", DeviceManagement},
		{"LORAWAN", "CLEAN", CommandDelivery},
		{"LWM2M", "CLEAN", CommandDelivery},
		{"MARK_COMMAND_SENT", "CLOSED", CommandDelivery},
		{"MQTT5", "LEASE_CLOSED", DeviceManagement},
		{"MQTT5", "LISTENERS_CLEAR", "event-sources"},
		{"MQTT5", "POLICY_PROBED", "event-sources"},
		{"OTA", "READY_TO_FENCE", UpdateManagement},
		{"SPARKPLUG", "CLEAN", CommandDelivery},
	}
}

// RouteComponent describes stable evidence, never a signed challenge,
// timestamp of a probe, or list of diagnostic subjects. For CLEAN the
// generation is the history generation. The roster digest commits to the
// qualified participants (including retiring boots) at this admission.
type RouteComponent struct {
	RouteRequirement
	Generation            int64
	Digest                []byte
	AdmissionGeneration   int64
	QualifiedRosterDigest []byte
}

type RouteManifest struct {
	Version int
	RoutePin
	Components []RouteComponent
}

func routeDigest(d []byte) bool {
	return len(d) == sha256.Size && [sha256.Size]byte(d) != [sha256.Size]byte{}
}

func routeName(s string) bool {
	return s != "" && len(s) <= 128 && strings.TrimSpace(s) == s && !strings.ContainsRune(s, 0)
}

// Valid reports whether every coordinate is present. It proves none of them.
func (c RouteComponent) Valid() bool {
	return c.Generation > 0 && c.AdmissionGeneration > 0 && routeDigest(c.Digest) && routeDigest(c.QualifiedRosterDigest)
}

func compareComponent(a, b RouteComponent) int {
	return cmp.Or(cmp.Compare(a.Route, b.Route), cmp.Compare(a.Part, b.Part), cmp.Compare(a.Owner, b.Owner))
}

func (m RouteManifest) valid() bool {
	want := RouteRequirements()
	if m.Version != 1 || !routeName(m.Instance) || !routeName(m.TenantId) ||
		m.Incarnation == 0 || uint64(m.Incarnation) > math.MaxInt64 ||
		m.PlacementGroup < 0 || m.PlacementEpoch < 0 || m.VPartition < 0 || m.VPartition >= partition.MaxP ||
		m.Floors.Device < 0 || m.Floors.Command < 0 || m.IssuerFloor < 0 || len(m.Components) != len(want) {
		return false
	}
	var history, listener RouteComponent
	for i, c := range m.Components {
		if c.RouteRequirement != want[i] || !c.Valid() {
			return false
		}
		switch c.Part {
		case "CLEAN":
			if history.Generation != 0 && (c.Generation != history.Generation || !bytes.Equal(c.Digest, history.Digest)) {
				return false
			}
			history = c
		case "PUBLISHERS_CLEAR", "RESPONSES_CLEAR", "LISTENERS_CLEAR", "POLICY_PROBED":
			// Each of these follows its own closure (or its companion
			// listener report). HTTP type and claim generations are independent.
			if c.Generation != m.Components[i-1].Generation {
				return false
			}
			if c.Part == "LISTENERS_CLEAR" {
				listener = c
			}
			if c.Part == "POLICY_PROBED" && (c.AdmissionGeneration != listener.AdmissionGeneration ||
				!bytes.Equal(c.QualifiedRosterDigest, listener.QualifiedRosterDigest)) {
				return false
			}
		}
	}
	return true
}

// Lost names the first part of this manifest that area proves and that parts, the
// evidence it holds now, no longer matches. The admission generation counts while
// the owner still has to answer for the activation: it moves with the writer floor
// and reopens no route, so an upgrade must not end a completed activation. The
// roster is left out, because writers may be replaced after COMMIT.
func (m RouteManifest) Lost(area string, parts []RouteComponentEvidence, admission bool) *RouteRequirement {
	for _, c := range m.Components {
		if c.Owner != area {
			continue
		}
		i := slices.IndexFunc(parts, func(e RouteComponentEvidence) bool { return e.Route == c.Route && e.Part == c.Part })
		if i < 0 || parts[i].Generation != c.Generation || !bytes.Equal(parts[i].Digest, c.Digest) ||
			admission && parts[i].AdmissionGeneration != c.AdmissionGeneration {
			return &c.RouteRequirement
		}
	}
	return nil
}

// Encode accepts inventory in any order. Never reorder the caller's snapshot.
func (m RouteManifest) Encode() ([]byte, error) {
	if len(m.Components) != len(RouteRequirements()) {
		return nil, ErrOwnerProof
	}
	m.Components = slices.Clone(m.Components)
	slices.SortFunc(m.Components, compareComponent)
	if !m.valid() {
		return nil, ErrOwnerProof
	}
	return ownerBytes(m)
}

// DecodeRouteManifest accepts only the unique sorted form, including
// explicit zero-valued coordinates. Bound input before parsing any JSON.
func DecodeRouteManifest(data []byte) (RouteManifest, error) {
	var m RouteManifest
	if decodeOwner(data, &m) != nil || !m.valid() {
		return RouteManifest{}, ErrOwnerProof
	}
	return m, nil
}

// RouteProof travels in the signed CENSUS and placement continuity. Retain
// the exact manifest for recovery. Never reconstruct it from a later scan.
type RouteProof struct {
	Version                  int
	WriterHash, ManifestHash []byte
	Manifest                 json.RawMessage
}

func (m RouteManifest) Bind(writerHash []byte) (RouteProof, error) {
	raw, err := m.Encode()
	if err != nil || !routeDigest(writerHash) {
		return RouteProof{}, ErrOwnerProof
	}
	sum := sha256.Sum256(raw)
	return RouteProof{2, bytes.Clone(writerHash), sum[:], raw}, nil
}

// CensusHash is the existing 32-byte journal coordinate for this round.
// Both inputs have fixed width. A legacy writer-only hash cannot stand in
// for the combined hash. There is no dependency on the probe or its expiry.
func (p RouteProof) CensusHash() ([]byte, error) {
	return p.censusHash(nil)
}

func (p RouteProof) censusHash(pin *RoutePin) ([]byte, error) {
	if p.Version != 2 || !routeDigest(p.WriterHash) || !routeDigest(p.ManifestHash) {
		return nil, ErrOwnerProof
	}
	m, err := DecodeRouteManifest(p.Manifest)
	if err != nil || pin != nil && m.RoutePin != *pin || sha256.Sum256(p.Manifest) != [sha256.Size]byte(p.ManifestHash) {
		return nil, ErrOwnerProof
	}
	h := sha256.New()
	h.Write([]byte("devicechain/control-activation/census/v2\x00"))
	h.Write(p.WriterHash)
	h.Write(p.ManifestHash)
	return h.Sum(nil), nil
}

// Check compares a route proof with the independently pinned scope and
// UM proof. Callers must still qualify the roster and recheck each actual
// closure, generation and digest under its owner's locks.
func (p RouteProof) Check(pin RoutePin, um ActivationProof) error {
	slot := ActivationReceipt{ActivationProof: um, Owner: UserManagement, Kind: ReceiptCensus, Subject: StoreSubject}
	if !slot.validSlot() || um.TenantId != pin.TenantId || um.Incarnation != pin.Incarnation ||
		um.PlacementGroup != pin.PlacementGroup || um.PlacementEpoch != pin.PlacementEpoch {
		return ErrOwnerProof
	}
	hash, err := p.censusHash(&pin)
	if err != nil || !bytes.Equal(hash, um.CensusHash) {
		return ErrOwnerProof
	}
	return nil
}
