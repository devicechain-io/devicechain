// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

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
	PublicPath       = "/public/graphql"
	EligibilityPath  = "/internal/share-eligibility"
	MeasurementsPath = "/internal/share-measurements"
	InternalPort     = 8082

	MaxSeries        = 50
	MaxBuckets       = 25
	MaxRequestBytes  = 32 << 10
	MaxResponseBytes = 256 << 10
	RequestTimeout   = 6 * time.Second
	PeerTimeout      = 3 * time.Second

	VerifyDocument = "query ShareEligibility($input: ShareEligibilityInput!) { eligible(input: $input) }"
	ReadDocument   = "query ShareMeasurements($input: ShareReadInput!) { readings(input: $input) { time value } }"
)

type Identity struct {
	Token string `json:"token"`
	ID    int64  `json:"id"`
}

func (i Identity) Valid() bool {
	return i.ID > 0 && core.ValidateToken(i.Token) == nil
}

type Eligibility struct {
	Customer Identity   `json:"customer"`
	Devices  []Identity `json:"devices"`
}

func (e Eligibility) Valid() bool {
	if !e.Customer.Valid() || len(e.Devices) > MaxSeries {
		return false
	}
	seen := make(map[int64]bool, len(e.Devices))
	for _, device := range e.Devices {
		if !device.Valid() || seen[device.ID] {
			return false
		}
		seen[device.ID] = true
	}
	return true
}

type Series struct {
	Device      Identity `json:"device"`
	Measurement string   `json:"measurement"`
}

type Preset string

const (
	Latest   Preset = ""
	Hour     Preset = "HOUR"
	SixHours Preset = "SIX_HOURS"
	Day      Preset = "DAY"
)

func (p Preset) Window() (length, width time.Duration, ok bool) {
	switch p {
	case Latest:
		return 24 * time.Hour, 0, true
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

type Read struct {
	Customer Identity `json:"customer"`
	Series   []Series `json:"series"`
	Preset   Preset   `json:"preset"`
}

func (r Read) Valid() bool {
	if !r.Customer.Valid() || len(r.Series) == 0 || len(r.Series) > MaxSeries {
		return false
	}
	if _, _, ok := r.Preset.Window(); !ok {
		return false
	}
	for _, series := range r.Series {
		name := series.Measurement
		if !series.Device.Valid() || name == "" || len(name) > 128 || strings.TrimSpace(name) != name {
			return false
		}
	}
	return true
}

// Point is an observed value or the mean of a history bucket. Time is the
// sample time for latest and the UTC bucket start for history.
type Point struct {
	Time  time.Time `json:"time"`
	Value float64   `json:"value"`
}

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
