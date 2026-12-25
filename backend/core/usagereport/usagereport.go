// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package usagereport is the document an instance publishes for one closed UTC day of usage,
// and the names of the ConfigMaps that carry it. The instance writes it and a provider reads
// it, possibly from another release, so fields are only ever added.
//
// Pattern-exempt: one wire format with one writer and one reader, not a general helper.
package usagereport

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/usagefeed"
)

const (
	// Slots is how many days stay readable: two full months, so a reader that was away for
	// weeks still finds every day it missed. The chart renders the same number of ConfigMaps.
	Slots = 62
	// Key is the binaryData key of the gzip-compressed JSON document.
	Key = "report.json.gz"
	// MaxEncoded leaves room for the rest of the object under the 1 MiB ConfigMap limit.
	MaxEncoded = 1000 << 10
	// maxDecoded bounds what one compressed document may expand to in the reader.
	maxDecoded = 64 << 20
	// maxCount is far above any real day, and keeps sums over many rows exact in 64 bits.
	maxCount = int64(1_000_000_000_000)
	version  = 1
)

// ErrTooLarge means the day has too many tenants for one ConfigMap.
var ErrTooLarge = errors.New("usage report exceeds the ConfigMap limit")

// Report is every tenant's sealed figures for one closed UTC day.
type Report struct {
	Version  int    `json:"version"`
	Instance string `json:"instance"`
	Day      string `json:"day"`
	// PublishedAt moves forward with every change of the day's figures, and only then.
	PublishedAt time.Time `json:"publishedAt"`
	Tenants     []Tenant  `json:"tenants"`
}

// Tenant holds one tenant's figures. Nil means the instance has no sealed figure: unknown,
// never zero.
type Tenant struct {
	Token string `json:"token"`
	// Epoch is when the previous holder of this token was purged, empty if there was none.
	// It keeps a new tenant apart from a deleted one that used the same name.
	Epoch             string `json:"epoch,omitempty"`
	EventsIngested    *int64 `json:"eventsIngested"`
	RegisteredDevices *int64 `json:"registeredDevices"`
	CommandsAccepted  *int64 `json:"commandsAccepted"`
}

// Slot is the ConfigMap index of a UTC day.
func Slot(day time.Time) int {
	return int(day.UTC().Unix() / int64(24*time.Hour/time.Second) % Slots)
}

// ConfigMapName is the ConfigMap of one slot.
func ConfigMapName(instance string, slot int) string {
	return fmt.Sprintf("dc-%s-usage-%02d", instance, slot)
}

// Encode compresses a report for its ConfigMap.
func Encode(r Report) ([]byte, error) {
	r.Version = version
	if r.Tenants == nil {
		r.Tenants = []Tenant{}
	}
	var out bytes.Buffer
	zip := gzip.NewWriter(&out)
	if err := errors.Join(json.NewEncoder(zip).Encode(r), zip.Close()); err != nil {
		return nil, err
	}
	if out.Len() > MaxEncoded {
		return nil, ErrTooLarge
	}
	return out.Bytes(), nil
}

// Decode reads the document of one slot and refuses anything that cannot be a closed day of
// that instance. A partly valid report is refused whole.
func Decode(raw []byte, instance string, slot int) (Report, error) {
	zip, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return Report{}, errors.New("usage report is not compressed JSON")
	}
	body, err := io.ReadAll(io.LimitReader(zip, maxDecoded+1))
	if err != nil || len(body) > maxDecoded {
		return Report{}, errors.New("usage report is damaged or too large")
	}
	var r Report
	if err := json.Unmarshal(body, &r); err != nil {
		return Report{}, errors.New("usage report is not valid JSON")
	}
	day, err := time.Parse(usagefeed.DayLayout, r.Day)
	if r.Version != version || r.Instance != instance || err != nil || day.Unix() < 0 || Slot(day) != slot ||
		r.PublishedAt.Before(day.AddDate(0, 0, 1)) || r.Tenants == nil {
		return Report{}, errors.New("usage report does not describe a closed day of this instance")
	}
	type key struct{ token, epoch string }
	seen := make(map[key]bool, len(r.Tenants))
	for _, t := range r.Tenants {
		k := key{t.Token, t.Epoch}
		if core.ValidateToken(t.Token) != nil || seen[k] || !validEpoch(t.Epoch) ||
			!validCount(t.EventsIngested) || !validCount(t.RegisteredDevices) || !validCount(t.CommandsAccepted) {
			return Report{}, errors.New("usage report holds an invalid tenant row")
		}
		seen[k] = true
	}
	return r, nil
}

// FormatEpoch writes a purge epoch the way Tenant.Epoch carries it.
func FormatEpoch(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func validEpoch(s string) bool {
	if s == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return err == nil && FormatEpoch(t) == s
}

func validCount(n *int64) bool { return n == nil || (*n >= 0 && *n <= maxCount) }
