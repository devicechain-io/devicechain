// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/eclipse/paho.golang/packets"
)

// The corpus includes both valid packet families and malformed length/property boundaries.
func FuzzPacketRead(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {
		const maximum = 4096
		input := bytes.NewReader(data)
		r := bufio.NewReaderSize(input, 256)
		packet, err := readPacket(r, maximum)
		consumed := len(data) - input.Len() - r.Buffered()
		if consumed > maximum {
			t.Fatalf("read %d bytes under a %d-byte limit", consumed, maximum)
		}
		if errors.Is(err, errTooLarge) && consumed > 5 {
			t.Fatalf("oversized declaration read %d bytes before refusal", consumed)
		}
		if err == nil && (packet.Type != data[0]>>4 || packet.Flags != data[0]&15) {
			t.Fatal("decoded header disagrees with wire header")
		}
	})
}

func FuzzTopicName(f *testing.F) {
	f.Fuzz(func(t *testing.T, topic string) {
		subject, err := TopicToSubject(topic)
		if err != nil {
			return
		}
		if strings.ContainsAny(topic, "+#") || SubjectToTopic(subject) != topic {
			t.Fatalf("publish mapping changed the topic or accepted a wildcard in %q", topic)
		}
		checkMappedTopic(t, topic, subject)
	})
}

func FuzzTopicFilter(f *testing.F) {
	f.Fuzz(func(t *testing.T, filter string) {
		subject, err := FilterToSubject(filter)
		if err != nil {
			return
		}
		checkMappedTopic(t, filter, subject)
		filterLevels := strings.Split(filter, "/")
		for i, level := range strings.Split(subject, ".") {
			switch {
			case level == ">":
				if !strings.HasSuffix(filter, "#") || i != strings.Count(subject, ".") {
					t.Fatalf("nonterminal or invented tail wildcard in %q", subject)
				}
			case level == "*":
				if filterLevels[i] != "+" {
					t.Fatalf("invented single-level wildcard in %q", subject)
				}
			case strings.ContainsAny(level, "*>+#"):
				t.Fatalf("embedded wildcard in %q", subject)
			}
		}
	})
}

func checkMappedTopic(t *testing.T, topic, subject string) {
	t.Helper()
	if !utf8.ValidString(topic) || len(topic) > maxTopicBytes || strings.HasPrefix(topic, "$") ||
		strings.Count(subject, ".") != strings.Count(topic, "/") ||
		strings.IndexFunc(subject, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		t.Fatalf("invalid mapping %q -> %q", topic, subject)
	}
	for _, level := range strings.Split(subject, ".") {
		if level == "" {
			t.Fatalf("empty subject level in %q", subject)
		}
	}
}

func FuzzSubjectGrant(f *testing.F) {
	allows := []string{
		"inst.acme.devices.sensor.events",
		"inst.acme.gateways.sensor.devices.*.events",
		"inst.acme.gateways.sensor.notices.>",
	}
	f.Fuzz(func(t *testing.T, topic string, filter bool) {
		mapTopic := TopicToSubject
		if filter {
			mapTopic = FilterToSubject
		}
		mapped, mapErr := mapTopic(topic)
		got, err := authorizedSubject(topic, allows, filter)
		levels := strings.Split(mapped, ".")
		allowed := mapped == "inst.acme.devices.sensor.events" ||
			(len(levels) == 7 && strings.HasPrefix(mapped, "inst.acme.gateways.sensor.devices.") &&
				levels[5] != ">" && levels[6] == "events") ||
			strings.HasPrefix(mapped, "inst.acme.gateways.sensor.notices.")
		if mapErr == nil && allowed {
			if err != nil || got != mapped {
				t.Fatalf("refused granted subject %q: %v", mapped, err)
			}
		} else if err == nil || got != "" {
			t.Fatalf("out-of-grant input %q escaped as %q (filter=%v)", topic, got, filter)
		}
	})
}

func FuzzForwardedProperties(f *testing.F) {
	f.Fuzz(func(t *testing.T, header string) {
		props, err := decodeForwardedProperties(header)
		if err != nil {
			return
		}
		clean := strings.NewReplacer("\r", "", "\n", "").Replace(header)
		if len(props) > maxInboundPacketBytes || clean != encodeForwardedProperties(props) {
			t.Fatal("invalid property encoding accepted")
		}
		// Check that the forwarded metadata also passes the client PUBLISH decoder.
		body := []byte{0, 1, 'a'}
		body = binary.AppendUvarint(body, uint64(len(props)))
		body = append(body, props...)
		frame := binary.AppendUvarint([]byte{packets.PUBLISH << 4}, uint64(len(body)))
		frame = append(frame, body...)
		if _, err := readPacket(bufio.NewReader(bytes.NewReader(frame)), maxInboundPacketBytes+16); err != nil {
			t.Fatal("metadata would produce invalid PUBLISH properties")
		}
	})
}

func FuzzAuthorizationReply(f *testing.F) {
	a := &CalloutAuthorizer{IssuerPublic: "issuer", Account: "APP"}
	f.Fuzz(func(t *testing.T, data []byte) {
		grant, err := a.parseReply(data, "connection-user")
		if err == nil || grant != nil {
			t.Fatal("accepted an unverified authorization reply")
		}
	})
}

func FuzzSealedAuthorizationReply(f *testing.F) {
	seed, _, err := natsauth.GenerateXKey()
	if err != nil {
		f.Fatal(err)
	}
	codec, err := natsauth.NewXKeyCodec(seed)
	if err != nil {
		f.Fatal(err)
	}
	_, responder, err := natsauth.GenerateXKey()
	if err != nil {
		f.Fatal(err)
	}
	a := &CalloutAuthorizer{Seal: codec, ResponderPublic: responder, IssuerPublic: "issuer", Account: "APP"}
	f.Fuzz(func(t *testing.T, data []byte) {
		grant, err := a.openReply(data, "connection-user")
		if err == nil || grant != nil {
			t.Fatal("accepted an unauthenticated authorization reply")
		}
	})
}
