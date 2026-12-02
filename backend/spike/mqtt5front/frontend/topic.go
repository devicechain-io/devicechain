// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"errors"
	"strings"
)

var errTopic = errors.New("topic not representable as a NATS subject")

// TopicToSubject maps an MQTT topic name (no wildcards) to the NATS subject the NATS MQTT gateway
// uses for it: "/" becomes ".". SPIKE: the gateway's full codec also escapes a "." inside a level
// ("//") and maps empty levels; those topics are refused here instead, which is enough for every
// topic DeviceChain grants (all levels are core.ValidateToken tokens).
func TopicToSubject(topic string) (string, error) {
	if topic == "" || strings.HasPrefix(topic, "$") || strings.ContainsAny(topic, ".*> \t\r\n+#\x00") {
		return "", errTopic
	}
	levels := strings.Split(topic, "/")
	for _, l := range levels {
		if l == "" {
			return "", errTopic
		}
	}
	return strings.Join(levels, "."), nil
}

// FilterToSubject maps an MQTT topic filter to a NATS subscription subject: "+" becomes "*" and a
// trailing "#" becomes ">".
func FilterToSubject(filter string) (string, error) {
	if filter == "" || strings.HasPrefix(filter, "$") || strings.ContainsAny(filter, ".*> \t\r\n\x00") {
		return "", errTopic
	}
	levels := strings.Split(filter, "/")
	for i, l := range levels {
		switch {
		case l == "":
			return "", errTopic
		case l == "+":
			levels[i] = "*"
		case l == "#":
			if i != len(levels)-1 {
				return "", errTopic
			}
			levels[i] = ">"
		case strings.ContainsAny(l, "+#"):
			return "", errTopic
		}
	}
	return strings.Join(levels, "."), nil
}

// SubjectToTopic is the inverse for a concrete subject.
func SubjectToTopic(subject string) string { return strings.ReplaceAll(subject, ".", "/") }

// Covers reports whether the NATS permission pattern allow admits subject, which may itself be a
// subscription pattern: a wildcard in subject is admitted only where allow is at least as wide.
// This is the NATS permission rule, applied by the front end because the broker no longer sees the
// device's own connection.
func Covers(allow, subject string) bool {
	a := strings.Split(allow, ".")
	s := strings.Split(subject, ".")
	for i, tok := range a {
		if tok == ">" {
			return len(s) > i
		}
		if i >= len(s) {
			return false
		}
		switch {
		case tok == "*":
			if s[i] == ">" {
				return false
			}
		case s[i] != tok:
			return false
		}
	}
	return len(s) == len(a)
}

// Allowed reports whether any pattern in allows covers subject.
func Allowed(allows []string, subject string) bool {
	for _, p := range allows {
		if Covers(p, subject) {
			return true
		}
	}
	return false
}
