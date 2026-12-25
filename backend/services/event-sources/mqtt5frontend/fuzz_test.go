// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/jwt/v2"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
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

func FuzzSignedAuthorizationReply(f *testing.F) {
	const now = int64(2000000000)
	issuer, err := nkeys.CreateAccount()
	require.NoError(f, err)
	f.Cleanup(issuer.Wipe)
	otherIssuer, err := nkeys.CreateAccount()
	require.NoError(f, err)
	f.Cleanup(otherIssuer.Wipe)
	issuerID, err := issuer.PublicKey()
	require.NoError(f, err)
	user, otherUser := fuzzUserKey(f), fuzzUserKey(f)
	listener, listenerID := fuzzXKey(f)
	responder, responderID := fuzzXKey(f)
	a := &CalloutAuthorizer{Seal: listener, ResponderPublic: responderID, IssuerPublic: issuerID,
		Account: "APP", Now: func() time.Time { return time.Unix(now, 0) }}

	f.Add(false, false, "APP", now+1)
	f.Add(true, false, "APP", now+1)
	f.Add(false, true, "APP", now+1)
	f.Add(false, false, "OTHER", now+1)
	f.Add(false, false, "APP", now)
	f.Add(false, false, "APP", int64(0))
	f.Fuzz(func(t *testing.T, wrongIssuer, wrongNkey bool, audience string, expiry int64) {
		if len(audience) > 64 {
			return
		}
		signer, subject := nkeys.KeyPair(issuer), user
		if wrongIssuer {
			signer = otherIssuer
		}
		if wrongNkey {
			subject = otherUser
		}
		claims := jwt.NewUserClaims(subject)
		claims.Name, claims.Audience, claims.Expires = "tenant", audience, expiry
		token, err := claims.Encode(signer)
		require.NoError(t, err)
		body, err := json.Marshal(authReply{JWT: token, SuffixLimit: 1})
		require.NoError(t, err)
		sealed, err := responder.Seal(body, listenerID)
		require.NoError(t, err)
		grant, err := a.openReply(sealed, user)
		if wrongIssuer || wrongNkey || audience != "APP" || expiry <= now {
			require.Error(t, err)
			require.Nil(t, grant)
		} else {
			require.NoError(t, err)
			require.Equal(t, &Grant{Tenant: "tenant", Pub: []string{}, Sub: []string{},
				Expires: time.Unix(expiry, 0), SuffixLimit: 1}, grant)
		}
	})
}

func fuzzUserKey(f *testing.F) string {
	f.Helper()
	kp, err := nkeys.CreateUser()
	require.NoError(f, err)
	defer kp.Wipe()
	pub, err := kp.PublicKey()
	require.NoError(f, err)
	return pub
}

func fuzzXKey(f *testing.F) (*natsauth.XKeyCodec, string) {
	f.Helper()
	seed, pub, err := natsauth.GenerateXKey()
	require.NoError(f, err)
	codec, err := natsauth.NewXKeyCodec(seed)
	require.NoError(f, err)
	return codec, pub
}

type stateFuzzAuthorizer struct{ calls int }

func (a *stateFuzzAuthorizer) Authorize(context.Context, string, []byte, string) (*Grant, error) {
	a.calls++
	return &Grant{Tenant: "tenant", Pub: []string{"pub"}, Sub: []string{"test"}}, nil
}

func FuzzListenerConnectionState(f *testing.F) {
	broker, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1})
	require.NoError(f, err)
	go broker.Start()
	f.Cleanup(broker.WaitForShutdown)
	f.Cleanup(broker.Shutdown)
	require.True(f, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(f, err)
	f.Cleanup(nc.Close)

	frames := [][]byte{
		connectFrame(nil),
		{packets.PINGREQ << 4, 0},
		// Uplinks go to a topic the sequence never subscribes to: an echo would be delivered back
		// asynchronously, and enough of them close the connection as a slow consumer.
		{packets.PUBLISH << 4, 6, 0, 3, 'p', 'u', 'b', 0},
		{packets.SUBSCRIBE<<4 | 2, 10, 0, 1, 0, 0, 4, 't', 'e', 's', 't', 0},
		{packets.UNSUBSCRIBE<<4 | 2, 9, 0, 2, 0, 0, 4, 't', 'e', 's', 't'},
		{packets.AUTH << 4, 0},
		{packets.DISCONNECT << 4, 0},
	}
	f.Add([]byte{1, 0, 2})
	f.Add([]byte{0, 2, 1, 3, 4, 6, 1})
	f.Add([]byte{0, 0, 1})
	f.Add([]byte{0, 5, 1})
	f.Fuzz(func(t *testing.T, sequence []byte) {
		sequence = sequence[:min(len(sequence), 24)]
		var input []byte
		for _, op := range sequence {
			input = append(input, frames[int(op)%len(frames)]...)
		}
		auth := &stateFuzzAuthorizer{}
		s, err := New(DefaultConfig(), nc, auth)
		require.NoError(t, err)
		t.Cleanup(s.Close)
		c, socket := memoryConnection(t, s, input)
		s.sockets[c], s.unauthenticated = struct{}{}, 1
		c.handle()
		require.Empty(t, s.sessions)
		require.Zero(t, s.Connections())

		if len(sequence) == 0 || int(sequence[0])%len(frames) != 0 {
			require.Zero(t, auth.calls)
			require.Zero(t, s.Stats.Published0.Load())
			require.Empty(t, socket.output.Bytes())
			return
		}
		check := func(typ byte) incomingPacket {
			cp, err := packets.ReadPacket(&socket.output)
			require.NoError(t, err)
			require.Equal(t, typ, cp.Type)
			return incomingPacket{ControlPacket: cp}
		}
		require.Equal(t, 1, auth.calls)
		ack := check(packets.CONNACK)
		require.Zero(t, ack.Content.(*packets.Connack).ReasonCode)
		var published int64
	stream:
		for _, op := range sequence[1:] {
			switch int(op) % len(frames) {
			case 0:
				p := check(packets.DISCONNECT).Content.(*packets.Disconnect)
				require.Equal(t, byte(packets.DisconnectProtocolError), p.ReasonCode)
				break stream
			case 1:
				check(packets.PINGRESP)
			case 2:
				published++
			case 3:
				check(packets.SUBACK)
			case 4:
				check(packets.UNSUBACK)
			case 5:
				p := check(packets.DISCONNECT).Content.(*packets.Disconnect)
				require.Equal(t, byte(0x8c), p.ReasonCode)
				break stream
			case 6:
				break stream
			}
		}
		require.Equal(t, published, s.Stats.Published0.Load())
		require.Empty(t, socket.output.Bytes())
	})
}

func (stateFuzzAuthorizer) DownlinkMode(context.Context, string) (control.Mode, error) {
	return control.ModeShadow, nil
}
