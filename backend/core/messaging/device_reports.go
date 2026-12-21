// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// A device publishes its reports on "{instance}.{tenant}.device-reports.{device}". After its
// hardware has been replaced, the unit in the field may also publish on
// "….device-reports.{device}~{replacementId}", which the broker grants to its sessions alone
// (natsauth.WithReplacement). A tilde is outside the token grammar, so the second form can never
// be another device's ordinary subject.
const reportReplacementSeparator = "~"

// DeviceReportSegment is the last segment of a device's report subject: its token, or the token
// and the hardware replacement that put this unit in the field when replacementID is not zero.
func DeviceReportSegment(deviceToken string, replacementID uint) string {
	if replacementID == 0 {
		return deviceToken
	}
	return deviceToken + reportReplacementSeparator + strconv.FormatUint(uint64(replacementID), 10)
}

// ParseDeviceReportSegment reverses DeviceReportSegment, and accepts only what it produces: one
// spelling per pair, so "d~07" and "d~0" are not other names for a subject the broker granted.
func ParseDeviceReportSegment(segment string) (deviceToken string, replacementID uint, ok bool) {
	deviceToken, suffix, bound := strings.Cut(segment, reportReplacementSeparator)
	if core.ValidateToken(deviceToken) != nil {
		return "", 0, false
	}
	if !bound {
		return deviceToken, 0, true
	}
	id, err := strconv.ParseUint(suffix, 10, strconv.IntSize)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != suffix {
		return "", 0, false
	}
	return deviceToken, uint(id), true
}

const (
	// HeaderDeviceAcceptedAt is when the broker accepted a device's publish into the store a
	// platform forwarder then copied it from, in RFC 3339 with nanoseconds. A forwarded copy's own
	// append time is when the FORWARDER wrote it, which a backlog can put hours later. Every
	// forwarder of device reports sets it; no device can, since the gateways set the headers.
	HeaderDeviceAcceptedAt = "Dc-Device-Accepted-At"
	// MQTT5HeaderQoS is the publish's QoS on a message the MQTT 5 listener wrote.
	MQTT5HeaderQoS = "Devicechain-Mqtt5-Qos"
)

// DevicePublishedAt is when the broker accepted the device publish m carries, and false when m
// does not prove it. The append time alone proves nothing about a copy a forwarder wrote, and a
// forwarder of an earlier release does not say so:
//
//   - a forwarder of this release states the time (HeaderDeviceAcceptedAt);
//   - a message an MQTT gateway wrote straight into the stream was appended as it was published.
//     Not at QoS 2: the gateway holds that one until its PUBREL, which a later session can send.
//   - anything else is unproven.
func DevicePublishedAt(m Message) (time.Time, bool) {
	if stated, ok := m.Headers[HeaderDeviceAcceptedAt]; ok {
		at, err := time.Parse(time.RFC3339Nano, stated)
		return at, err == nil && !at.IsZero()
	}
	qos := m.Headers[mqttGatewayHeader]
	direct := qos != "" && (qos[0] == '0' || qos[0] == '1') || m.Headers[MQTT5HeaderQoS] == "0"
	if !direct || m.AppendTime.IsZero() {
		return time.Time{}, false
	}
	return m.AppendTime, true
}

// StampDeviceAccepted returns headers with HeaderDeviceAcceptedAt set to at, leaving the given map
// alone. A zero time states nothing, and removes any value already there.
func StampDeviceAccepted(headers map[string]string, at time.Time) map[string]string {
	out := make(map[string]string, len(headers)+1)
	for k, v := range headers {
		out[k] = v
	}
	delete(out, HeaderDeviceAcceptedAt)
	if !at.IsZero() {
		out[HeaderDeviceAcceptedAt] = at.UTC().Format(time.RFC3339Nano)
	}
	return out
}
