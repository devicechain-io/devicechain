// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package sharelink is the wire shared by the three services behind a public dashboard share
// link (Preview): dashboard-management, which holds the link and serves the anonymous viewer,
// and the two readers it asks on the viewer's behalf. device-management answers which of the
// link's devices the link's customer still owns, and since when; event-management answers the
// numeric readings of named series from that instant on.
//
// 🔴 THE READERS TRUST THE CALLER'S QUESTION AND NOTHING ELSE ABOUT IT. Neither knows what a
// link is. Every identity in a read (tenant, customer, device, measurement, lower time bound) is
// derived by dashboard-management from the stored grant, never from the anonymous request, and
// the readers are reachable only on an in-cluster listener by a service token minted for
// dashboard-management with share-link:read. What keeps one customer's readings from another
// customer's link is the ownership instant device-management answers with: event-management
// returns nothing older than it (see ReadableFrom).
package sharelink

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

const (
	// PublicPath is the anonymous viewer endpoint dashboard-management serves on its public
	// listener. POST only; it executes no GraphQL (see dashboard-management's public handler).
	PublicPath = "/public/graphql"
	// EligibilityPath is device-management's reader, on its share listener only.
	EligibilityPath = "/internal/share-eligibility"
	// ReadingsPath is event-management's reader, on its share listener only.
	ReadingsPath = "/internal/share-readings"
	// InternalPort is the share listener of device-management and event-management. It is in
	// no ingress route; the chart renders it on each area's ClusterIP Service only.
	InternalPort = 8082
	// Subject is the only service-token subject the readers answer.
	Subject = "dashboard-management"

	// MaxManifestSeries bounds the series one link may publish.
	MaxManifestSeries = 50
	// MaxRequestSeries bounds the series one public request may read.
	MaxRequestSeries = 20
	// MaxBuckets bounds the buckets one history series returns: the longest preset's bucket
	// count plus the partial bucket at its start.
	MaxBuckets = 25
	// MaxRequestBytes bounds a reader request body.
	MaxRequestBytes = 32 << 10
	// MaxResponseBytes bounds every response a reader or the public endpoint writes.
	MaxResponseBytes = 256 << 10
	// PeerTimeout bounds one reader call end to end.
	PeerTimeout = 3 * time.Second
	// LatestWindow is how far back a latest-value read looks.
	LatestWindow = 24 * time.Hour

	// EligibilityDocument and ReadingsDocument are the only documents the readers accept.
	// They are GraphQL-shaped so the platform's service client carries them unchanged, but
	// they are matched literally and never executed as GraphQL.
	EligibilityDocument = "query ShareEligibility($input: ShareEligibilityInput!) { eligibility(input: $input) }"
	ReadingsDocument    = "query ShareReadings($input: ShareReadingsInput!) { readings(input: $input) }"
)

// Ref names one entity incarnation: its row id in the owning service and its token. An id of
// zero asks the owner to resolve the token (only when a link is created); a non-zero id pins the
// incarnation, so a deleted and re-created entity with the same token matches nothing.
type Ref struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
}

func (r Ref) valid() bool { return r.ID >= 0 && core.ValidateToken(r.Token) == nil }

// EligibilityInput asks device-management whether a customer still exists, and which of the
// named devices it owns through a tracked relationship.
type EligibilityInput struct {
	Customer Ref   `json:"customer"`
	Devices  []Ref `json:"devices"`
}

// Valid bounds the question before any lookup runs.
func (e EligibilityInput) Valid() bool {
	if !e.Customer.valid() || len(e.Devices) > MaxManifestSeries {
		return false
	}
	seen := make(map[string]bool, len(e.Devices))
	for _, d := range e.Devices {
		if !d.valid() || seen[d.Token] {
			return false
		}
		seen[d.Token] = true
	}
	return true
}

// DeviceEligibility is one owned device and the earliest reading time the link may show for
// it. ReadableFrom is the instant the customer's current, unbroken ownership began plus the
// largest future skew the platform lets a device's clock claim (see ReadableFrom for what that
// bound does and does not exclude).
type DeviceEligibility struct {
	ID           int64     `json:"id"`
	Token        string    `json:"token"`
	ReadableFrom time.Time `json:"readableFrom"`
}

// EligibilityResult answers an EligibilityInput. CustomerID is zero when the customer does not
// exist, or exists as another incarnation than the one pinned. Devices holds only the eligible
// devices; a device absent from it is not readable through the link.
type EligibilityResult struct {
	CustomerID int64               `json:"customerId"`
	Devices    []DeviceEligibility `json:"devices"`
}

// ReadableFrom is the lower bound on a reading's time for a device whose current ownership
// began at since, when devices may date a reading up to maxFutureSkew past the instant the
// platform processed it.
//
// A reading's stored time is at most its processing time plus the skew (device-management
// clamps it there when it resolves the event). So a reading dated at or after since+skew was
// processed at or after since. That excludes what was processed before the ownership began: the
// previous owner's readings, a deleted device's that held the same token earlier, and a
// clock-ahead reading dated past since but processed before it. Store-and-forward readings the
// previous owner's device buffered with a correct clock are dated before since and excluded too.
//
// 🔴 IT IS A BOUND ON PROCESSING TIME, NOT ON WHEN A READING WAS TAKEN. A backlog the previous
// owner's device uploads after the move, from a clock running far enough ahead, is processed
// after since and can be dated at or after since+skew, so it is shown. That is the same
// attribution the customer's signed-in members get: their reads follow the anchors recorded when
// each event was processed. The cost on the other side is the first few minutes of the
// customer's own history.
func ReadableFrom(since time.Time, maxFutureSkew time.Duration) time.Time {
	if maxFutureSkew < 0 {
		maxFutureSkew = 0
	}
	return since.Add(maxFutureSkew)
}

// Preset is a bounded rolling window a public viewer may ask history for. The empty preset is
// the latest-value read.
type Preset string

const (
	Latest   Preset = ""
	Hour     Preset = "HOUR"
	SixHours Preset = "SIX_HOURS"
	Day      Preset = "DAY"
)

// Window is the preset's length and bucket width (zero width for Latest).
func (p Preset) Window() (length, width time.Duration, ok bool) {
	switch p {
	case Latest:
		return LatestWindow, 0, true
	case Hour:
		return time.Hour, 5 * time.Minute, true
	case SixHours:
		return 6 * time.Hour, 15 * time.Minute, true
	case Day:
		return 24 * time.Hour, time.Hour, true
	default:
		return 0, 0, false
	}
}

// PresetFor is the narrowest public window that covers span, or the widest one when none does.
func PresetFor(span time.Duration) Preset {
	for _, p := range []Preset{Hour, SixHours} {
		if length, _, _ := p.Window(); span <= length {
			return p
		}
	}
	return Day
}

// SeriesRead is one device and measurement, readable from ReadableFrom on.
type SeriesRead struct {
	DeviceToken  string    `json:"deviceToken"`
	Measurement  string    `json:"measurement"`
	ReadableFrom time.Time `json:"readableFrom"`
}

// ReadingsInput asks event-management for the readings of each series over the preset.
type ReadingsInput struct {
	Series []SeriesRead `json:"series"`
	Preset Preset       `json:"preset"`
}

// ValidMeasurement is the measurement-name rule the link compiler and the reader share.
func ValidMeasurement(name string) bool {
	return name != "" && len(name) <= 128 && strings.TrimSpace(name) == name
}

// Valid bounds the question before any read runs.
func (r ReadingsInput) Valid() bool {
	if len(r.Series) == 0 || len(r.Series) > MaxRequestSeries {
		return false
	}
	if _, _, ok := r.Preset.Window(); !ok {
		return false
	}
	for _, s := range r.Series {
		if core.ValidateToken(s.DeviceToken) != nil || !ValidMeasurement(s.Measurement) || s.ReadableFrom.IsZero() {
			return false
		}
	}
	return true
}

// Point is a reading, or the mean of a history bucket. Time is the reading's time for the
// latest read and the bucket's UTC start for history.
type Point struct {
	Time  time.Time `json:"time"`
	Value float64   `json:"value"`
}

// Decode reads exactly one JSON value into value, refusing fields value does not declare and
// anything after the value.
func Decode(r io.Reader, value any) error {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected a single JSON value")
	}
	return nil
}

// MemberVerifyPath is user-management's issuer check, on its internal listener only.
const MemberVerifyPath = "/internal/share-issuer"

// MemberVerifyDocument is the only document the issuer check accepts.
const MemberVerifyDocument = "query ShareIssuer($input: ShareIssuerInput!) { issuer(input: $input) }"

// IssuerAuthorities are what a person must hold, through an enabled and unscoped membership,
// to issue a link and for the link to keep working: the power to change the dashboard and the
// power to decide who may see the tenant. "*" holds both.
var IssuerAuthorities = []string{"dashboard:write", "member:write"}

// IssuerInput names the person whose standing in the header's tenant is asked about.
type IssuerInput struct {
	Principal string `json:"principal"`
}

// Valid bounds the question.
func (i IssuerInput) Valid() bool {
	return i.Principal != "" && len(i.Principal) <= 256 && strings.TrimSpace(i.Principal) == i.Principal
}

// IssuerStanding answers an IssuerInput. Grant is empty unless Qualifies. It is a digest of
// every record the person's standing rests on (the tenant's and the identity's incarnations, the
// identity's session epoch, the membership row as last written, and each assigned role as last
// written), so a link remembers the grant it was issued under and stops working when any of them
// moves, including when a revoked standing is later restored: that is a new grant, not the old one.
type IssuerStanding struct {
	Qualifies bool   `json:"qualifies"`
	Grant     string `json:"grant"`
}
