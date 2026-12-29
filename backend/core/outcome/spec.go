// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcome

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
)

// Profile comes from the reviewed device declaration. Only a numeric source
// with exact scaled feedback and one LONG setting qualifies.
type Profile struct {
	ProfileVersion string `json:"profileVersion"`
	Measurement    string `json:"measurement"`
	Unit           string `json:"unit"`
	Scale          int64  `json:"scale"`
	PlausibleMin   int64  `json:"plausibleMin"`
	PlausibleMax   int64  `json:"plausibleMax"`
	ConfigKey      string `json:"configKey"`
	SettingUnit    string `json:"settingUnit"`
	SettingType    string `json:"settingType"`
	Direction      string `json:"direction"`

	SettingMeasurement SettingMeasurement `json:"settingMeasurement"`
}

// SettingMeasurement reports the physical setting in the LONG's unit.
// Both ends of the approved setting range must fit in int64 after scaling.
type SettingMeasurement struct {
	Name  string `json:"name"`
	Unit  string `json:"unit"`
	Scale int64  `json:"scale"`
}

func (m *SettingMeasurement) UnmarshalJSON(data []byte) error {
	type fields SettingMeasurement
	return intent.DecodeFields(data, (*fields)(m), "name", "unit", "scale")
}

type document struct {
	Profile
	GroupToken         string `json:"groupToken"`
	GroupVersion       int64  `json:"groupVersion"`
	DeviceToken        string `json:"deviceToken"`
	Low                int64  `json:"low"`
	High               int64  `json:"high"`
	MinSetting         int64  `json:"minSetting"`
	MaxSetting         int64  `json:"maxSetting"`
	Step               int64  `json:"step"`
	MaxAgeSeconds      int64  `json:"maxAgeSeconds"`
	MinIntervalSeconds int64  `json:"minIntervalSeconds"`
	SettleSeconds      int64  `json:"settleSeconds"`
	MaxPosts           int64  `json:"maxPosts"`
	MaxMovement        int64  `json:"maxMovement"`

	// Required progress in scaled outcome units by the deadline after APPLIED.
	MinProgress             int64 `json:"minProgress"`
	ResponseDeadlineSeconds int64 `json:"responseDeadlineSeconds"`
}

// Spec is a validated rule. Its zero value cannot authorize a step.
type Spec struct {
	doc    document
	digest string
}

func (s Spec) Digest() string { return s.digest }

// Parse pins the single reviewed device and the caller's independently approved
// profile. The publisher must verify group membership and the live declarations.
func Parse(doc []byte, approved Profile) (Spec, error) {
	s, err := ParseCandidate(doc)
	if err == nil && s.doc.Profile != approved {
		return Spec{}, errors.New("unsupported profile")
	}
	return s, err
}

var equipmentFields = []string{"profileVersion", "measurement", "unit", "scale", "plausibleMin", "plausibleMax",
	"configKey", "settingUnit", "settingType", "direction", "minSetting", "maxSetting", "step",
	"maxAgeSeconds", "minIntervalSeconds", "settleSeconds", "maxPosts", "maxMovement",
	"settingMeasurement", "minProgress", "responseDeadlineSeconds"}

// MatchesEquipment requires the frozen declaration to independently specify
// every field except the selector, device and requested comfort band.
func (s Spec) MatchesEquipment(raw []byte) bool {
	p := s.doc
	d := document{GroupToken: p.GroupToken, GroupVersion: p.GroupVersion, DeviceToken: p.DeviceToken, Low: p.Low, High: p.High}
	return intent.DecodeFields(raw, &d, equipmentFields...) == nil && d == p
}

// ParseCandidate checks syntax and rule bounds only. Qualification requires
// MatchesEquipment against the active profile snapshot.
func ParseCandidate(doc []byte) (Spec, error) {
	var d document
	err := intent.DecodeFields(doc, &d, append([]string{"groupToken", "groupVersion", "deviceToken", "low", "high"}, equipmentFields...)...)
	if err != nil {
		return Spec{}, err
	}
	token, version, ok := strings.Cut(d.ProfileVersion, "@")
	n, err := strconv.ParseInt(version, 10, 32)
	if !ok || err != nil || n < 1 || strconv.FormatInt(n, 10) != version {
		return Spec{}, errors.New("invalid profile version")
	}
	m := d.SettingMeasurement
	for _, field := range [][2]string{
		{"groupToken", d.GroupToken}, {"deviceToken", d.DeviceToken}, {"profileVersion", token},
		{"settingMeasurement.name", m.Name},
		{"measurement", d.Measurement}, {"configKey", d.ConfigKey},
	} {
		if err := intent.ValidateToken(field[0], field[1]); err != nil {
			return Spec{}, err
		}
	}
	for _, unit := range []string{d.Unit, d.SettingUnit} {
		if unit == "" || strings.TrimSpace(unit) != unit || strings.ContainsRune(unit, 0) || len(unit) > intent.MaxTokenLen {
			return Spec{}, errors.New("invalid unit")
		}
	}
	switch {
	case d.GroupVersion < 1 || d.GroupVersion > math.MaxInt32:
		return Spec{}, errors.New("invalid group version")
	case m.Name == d.Measurement || m.Unit != d.SettingUnit || m.Scale < 1:
		return Spec{}, errors.New("invalid setting measurement")
	case d.MinSetting < math.MinInt64/m.Scale || d.MaxSetting > math.MaxInt64/m.Scale:
		return Spec{}, errors.New("setting exceeds scaled range")
	case d.SettingType != intent.ValueTypeLong || d.Scale < 1 ||
		d.Direction != "DIRECT" && d.Direction != "INVERSE":
		return Spec{}, errors.New("unsupported profile")
	case d.Low < d.PlausibleMin || d.Low > d.High || d.High > d.PlausibleMax:
		return Spec{}, errors.New("invalid target band")
	case d.MinProgress < 1 || uint64(d.MinProgress) > uint64(d.PlausibleMax)-uint64(d.PlausibleMin) ||
		d.ResponseDeadlineSeconds <= d.SettleSeconds || d.ResponseDeadlineSeconds > math.MaxInt64/int64(time.Second):
		return Spec{}, errors.New("invalid response limits")
	case d.MinSetting >= d.MaxSetting || d.Step <= 0 || uint64(d.Step) > uint64(d.MaxSetting)-uint64(d.MinSetting):
		return Spec{}, errors.New("invalid setting limits")
	case d.MaxAgeSeconds < 1 || d.MaxAgeSeconds > 300 || d.MinIntervalSeconds < 1800 ||
		d.MinIntervalSeconds > math.MaxInt64/int64(time.Second) || d.SettleSeconds < 1 || d.SettleSeconds > d.MinIntervalSeconds:
		return Spec{}, errors.New("invalid timing")
	case d.MaxPosts < 1 || d.MaxPosts > 4 || d.Step > math.MaxInt64/4 ||
		d.MaxMovement < d.Step || d.MaxMovement > 4*d.Step:
		return Spec{}, errors.New("invalid rolling limits")
	}
	digest, err := ledger.Digest(d)
	if err != nil {
		return Spec{}, err
	}
	return Spec{d, digest}, nil
}
