// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package model includes versioned building plans.
package model

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/geo"
)

type planReference struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type PlanBackdrop struct {
	PictureToken   string      `json:"pictureToken"`
	WidthPx        int         `json:"widthPx"`
	HeightPx       int         `json:"heightPx"`
	Origin         planPoint   `json:"origin"`
	MetresPerPixel geo.Decimal `json:"metresPerPixel"`
	TurnDegrees    float64     `json:"turnDegrees"`
}

type planPoint [2]float64

type buildingRoom struct {
	Key     string         `json:"key"`
	Name    string         `json:"name"`
	Kind    string         `json:"kind"`
	Polygon []planPoint    `json:"polygon"`
	Area    *planReference `json:"area,omitempty"`
}

func validPlanID(s string) bool {
	id, err := strconv.ParseInt(s, 10, 64)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == s
}

func planLabel(s *string, limit int) bool {
	*s = strings.TrimSpace(*s)
	return *s != "" && !strings.ContainsRune(*s, 0) && utf8.RuneCountInString(*s) <= limit
}
