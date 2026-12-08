// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxTopicBytes = 4096

var (
	errTopic = errors.New("topic not representable as a NATS subject")
	errGrant = errors.New("subject outside the device grant")
)

func validSubjectTopic(topic string) bool {
	return len(topic) > 0 && len(topic) <= maxTopicBytes && utf8.ValidString(topic) &&
		!strings.HasPrefix(topic, "$") && topic[0] != '/' && topic[len(topic)-1] != '/' &&
		!strings.Contains(topic, "//") && !strings.ContainsAny(topic, ".*>") &&
		strings.IndexFunc(topic, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// TopicToSubject maps an MQTT topic name (no wildcards) to the NATS subject the NATS MQTT gateway
// uses for it: "/" becomes ".". The preview accepts the nonempty, unescaped levels used in device grants.
func TopicToSubject(topic string) (string, error) {
	if !validSubjectTopic(topic) || strings.ContainsAny(topic, "+#") {
		return "", errTopic
	}
	return strings.ReplaceAll(topic, "/", "."), nil
}

// FilterToSubject maps an MQTT topic filter to a NATS subscription subject: "+" becomes "*" and a
// trailing "#" becomes ">".
func FilterToSubject(filter string) (string, error) {
	if !validSubjectTopic(filter) {
		return "", errTopic
	}
	levels := strings.Split(filter, "/")
	for i, l := range levels {
		switch {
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

func authorizedSubject(topic string, allows []string, filter bool) (string, error) {
	mapTopic := TopicToSubject
	if filter {
		mapTopic = FilterToSubject
	}
	subject, err := mapTopic(topic)
	if err != nil {
		return "", err
	}
	if !Allowed(allows, subject) {
		return "", errGrant
	}
	return subject, nil
}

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
