// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package solutionwire is the document event-processing hands to device-management, through the
// person who approved it, when a solution is set up: the draft profile, its readings and rules,
// and the device type that adopts it. The producer and the consumer decode one type, so neither
// can accept a field the other does not know.
//
// Pattern-exempt: one wire document of two services.
package solutionwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const (
	// Version is the document's format version.
	Version = 1
	// MaxBytes bounds the document as text. The largest one a recipe can produce is far smaller.
	MaxBytes = 256 << 10
	// MaxMetrics and MaxRules bound what one setup creates.
	MaxMetrics = 8
	MaxRules   = 8
)

// DeviceBundle is everything a setup creates in device-management.
type DeviceBundle struct {
	Version    int      `json:"version"`
	Profile    Entity   `json:"profile"`
	DeviceType Entity   `json:"deviceType"`
	Metrics    []Metric `json:"metrics"`
	Rules      []Rule   `json:"rules"`
}

// Entity is a token with its display text.
type Entity struct {
	Token       string `json:"token"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Metric is one measured metric of the profile.
type Metric struct {
	Token    string `json:"token"`
	Key      string `json:"key"`
	Name     string `json:"name"`
	DataType string `json:"dataType"`
	Unit     string `json:"unit,omitempty"`
}

// Rule is one detection rule of the profile, enabled, with its compiled definition.
type Rule struct {
	Token      string          `json:"token"`
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
}

// Decode reads a bundle, refusing an unknown field, trailing content, another version and a
// bundle over the bounds. Tokens and definitions are checked by the writers that store them.
func Decode(text string) (*DeviceBundle, error) {
	if len(text) > MaxBytes {
		return nil, fmt.Errorf("the device bundle is %d bytes, above the limit of %d", len(text), MaxBytes)
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	var b DeviceBundle
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("the device bundle does not decode: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("the device bundle has content after the document")
	}
	if b.Version != Version {
		return nil, fmt.Errorf("the device bundle has version %d; this release reads version %d", b.Version, Version)
	}
	if n := len(b.Metrics); n == 0 || n > MaxMetrics {
		return nil, fmt.Errorf("the device bundle has %d metrics; it needs between 1 and %d", n, MaxMetrics)
	}
	if n := len(b.Rules); n > MaxRules {
		return nil, fmt.Errorf("the device bundle has %d rules, above the limit of %d", n, MaxRules)
	}
	return &b, nil
}
