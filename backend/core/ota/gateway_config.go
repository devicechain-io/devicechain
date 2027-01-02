// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ota

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// An opening sync must distinguish a child publication from an agent retry.
// Both use nonempty assignmentId so a legacy platform (which only opens on
// omission) cannot silently turn a renewal into an unrestricted session.
const (
	GatewayConfigOpen  = "open"
	GatewayConfigRenew = "renew_" // followed by the last challenged assignmentId
)

// GatewayConfigRoute carries no tenant or device names. After the challenge,
// AssignmentID binds the device pair and generation. AttemptID identifies one send.
type GatewayConfigRoute struct {
	SessionID    string `json:"sessionId"`
	AssignmentID string `json:"assignmentId,omitempty"`
	AttemptID    string `json:"attemptId,omitempty"`
}

// OpensSession identifies an opening request, never a confirmation or status.
func (r GatewayConfigRoute) OpensSession() bool {
	return r.AssignmentID == GatewayConfigOpen || strings.HasPrefix(r.AssignmentID, GatewayConfigRenew)
}

// Base64 keeps the entire original frame, including whitespace and JSON escapes.
type gatewayConfig struct {
	V int `json:"v"`
	GatewayConfigRoute
	Message string `json:"message"`
}

var errGatewayConfig = errors.New("ota: invalid gateway configuration envelope")

// EncodeGatewayReport wraps a child sync or configuration status.
func EncodeGatewayReport(route GatewayConfigRoute, report []byte) ([]byte, error) {
	if err := route.validateReport(report); err != nil {
		return nil, err
	}
	return route.encode(report)
}

// DecodeGatewayReport returns the route and the original child report.
func DecodeGatewayReport(b []byte) (GatewayConfigRoute, []byte, error) {
	route, report, err := decodeGatewayConfig(b, MaxReportBytes)
	if err != nil || route.validateReport(report) != nil {
		return GatewayConfigRoute{}, nil, errGatewayConfig
	}
	return route, report, nil
}

// EncodeGatewayDesired wraps one already encoded configuration revision.
func EncodeGatewayDesired(route GatewayConfigRoute, revision []byte) ([]byte, error) {
	if err := route.validateDesired(revision); err != nil {
		return nil, err
	}
	return route.encode(revision)
}

// DecodeGatewayDesired returns the exact revision bytes to forward to the child.
func DecodeGatewayDesired(b []byte) (GatewayConfigRoute, []byte, error) {
	route, revision, err := decodeGatewayConfig(b, MaxDesiredBytes)
	if err != nil || route.validateDesired(revision) != nil {
		return GatewayConfigRoute{}, nil, errGatewayConfig
	}
	return route, revision, nil
}

func (r GatewayConfigRoute) validateReport(b []byte) error {
	if r.AttemptID != "" || checkID("sessionId", r.SessionID) != nil || len(b) > MaxReportBytes || !utf8.Valid(b) {
		return errGatewayConfig
	}
	report, err := DecodeDeviceReport(b)
	if err != nil || (report.Kind != KindSync && report.Kind != KindConfigStatus) {
		return errGatewayConfig
	}
	if report.Sync != nil && r.AssignmentID == "" {
		return nil
	}
	return checkID("assignmentId", r.AssignmentID)
}

func (r GatewayConfigRoute) validateDesired(b []byte) error {
	if checkID("sessionId", r.SessionID) != nil || checkID("assignmentId", r.AssignmentID) != nil ||
		checkID("attemptId", r.AttemptID) != nil || len(b) > MaxDesiredBytes || !utf8.Valid(b) {
		return errGatewayConfig
	}
	c, err := DecodeConfigRevision(b)
	// Match device-management's MaxConfigurationDocumentBytes even for
	// documents that fit the larger escaped wire limit.
	if err != nil || len(c.Document) > 64<<10 || !c.DigestMatches() {
		return errGatewayConfig
	}
	return nil
}

func (r GatewayConfigRoute) encode(b []byte) ([]byte, error) {
	return json.Marshal(gatewayConfig{ReportVersion, r, base64.StdEncoding.EncodeToString(b)})
}

func decodeGatewayConfig(b []byte, limit int) (GatewayConfigRoute, []byte, error) {
	// Room for three bounded IDs, version and field names before any JSON work.
	if len(b) > base64.StdEncoding.EncodedLen(limit)+1024 {
		return GatewayConfigRoute{}, nil, errGatewayConfig
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	var w gatewayConfig
	keys := shape{"v": nil, "sessionId": nil, "assignmentId": nil, "attemptId": nil, "message": nil}
	seen := map[string]bool{}
	if err != nil || tok != json.Delim('{') || scanObject(dec, keys, seen, nil) != nil ||
		strictDecode(b, &w) != nil || w.V != ReportVersion ||
		seen["assignmentId"] && w.AssignmentID == "" || seen["attemptId"] && w.AttemptID == "" {
		return GatewayConfigRoute{}, nil, errGatewayConfig
	}
	inner, err := base64.StdEncoding.Strict().DecodeString(w.Message)
	if err != nil || len(inner) > limit || strings.ContainsAny(w.Message, "\r\n") {
		return GatewayConfigRoute{}, nil, errGatewayConfig
	}
	return w.GatewayConfigRoute, inner, nil
}
