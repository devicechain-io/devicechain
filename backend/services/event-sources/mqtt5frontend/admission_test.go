// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestFirstHeaderMustBeConnect(t *testing.T) {
	s := &Server{cfg: DefaultConfig()}
	c, socket := memoryConnection(t, s, []byte{packets.PINGREQ << 4, 0})
	_, ok := c.connect()
	require.False(t, ok)
	require.GreaterOrEqual(t, socket.input.Len()+c.br.Buffered(), 1, "the first packet's Remaining Length must stay unread")
	require.Empty(t, socket.output.Bytes())
}

func TestPropertyDecodeBudget(t *testing.T) {
	t.Run("count", func(t *testing.T) {
		pair := []byte{packets.PropUser, 0, 1, 'k', 0, 1, 'v'}
		valid := connectFrame(bytes.Repeat(pair, 32))
		_, err := readPacket(bufio.NewReader(bytes.NewReader(valid)), maxInboundPacketBytes)
		require.NoError(t, err)
		limited := connectFrame(bytes.Repeat(pair, 33))
		source := bytes.NewReader(nil)
		reader := bufio.NewReader(source)
		var decodeErr error
		allocations := testing.AllocsPerRun(20, func() {
			source.Reset(limited)
			reader.Reset(source)
			_, decodeErr = readPacket(reader, maxInboundPacketBytes)
		})
		require.ErrorIs(t, decodeErr, errQuota)
		// The bounded frame is the main allocation. Paho's per-property allocations must never run.
		require.LessOrEqual(t, allocations, 8.0)
	})
	t.Run("bytes", func(t *testing.T) {
		for _, size := range []int{16 << 10, (16 << 10) + 1} {
			property := []byte{packets.PropUser, 0, 0}
			property = mqttString(property, strings.Repeat("a", size-5))
			_, err := readPacket(bufio.NewReader(bytes.NewReader(connectFrame(property))), maxInboundPacketBytes)
			if size == 16<<10 {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, errQuota)
			}
		}
	})
}

// allocatedPerDecode is the mean heap bytes one readPacket of frame allocates.
func allocatedPerDecode(t *testing.T, frame []byte) (uint64, error) {
	t.Helper()
	const runs = 10
	var err error
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range runs {
		_, err = readPacket(bufio.NewReaderSize(bytes.NewReader(frame), 16<<10), maxInboundPacketBytes)
	}
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) / runs, err
}

// TestDecodeAllocationBoundedByWireSize holds pre-authentication decoding to a small multiple of
// the bytes a peer actually sent, for a packet just inside the property budget and for a packet
// that fills the 1 MiB wire cap with properties.
func TestDecodeAllocationBoundedByWireSize(t *testing.T) {
	if raceEnabled {
		// The bound is enforced by the ordinary test run. Under the race detector, TotalAlloc
		// also counts the detector's own bookkeeping and the sync.Pool entries it discards.
		t.Skip("heap allocation is not measurable under the race detector")
	}
	pair := []byte{packets.PropUser, 0, 1, 'k', 0, 1, 'v'}
	cases := map[string][]byte{
		"many small properties at the cap": connectFrame(bytes.Repeat(pair, maxPacketUserProperties)),
		"wire cap of small properties":     connectFrame(bytes.Repeat(pair, (maxInboundPacketBytes-64)/len(pair))),
		"wire cap of one property per name": connectFrame(func() []byte {
			var props []byte
			for i := 0; len(props) < maxInboundPacketBytes-128; i++ {
				props = append(props, packets.PropUser, 0, 0)
				props = mqttString(props, strings.Repeat("v", 200))
			}
			return props
		}()),
	}
	for name, frame := range cases {
		t.Run(name, func(t *testing.T) {
			allocated, _ := allocatedPerDecode(t, frame)
			// A fixed 32 KiB covers the 16 KiB read buffer and per-packet bookkeeping; four
			// times the wire size leaves room for the body and Paho's decoded copy of it.
			limit := uint64(32<<10) + 4*uint64(len(frame))
			require.LessOrEqual(t, allocated, limit, "wire %d bytes", len(frame))
		})
	}
	t.Run("a rejected packet is not decoded at all", func(t *testing.T) {
		frame := connectFrame(bytes.Repeat(pair, (maxInboundPacketBytes-64)/len(pair)))
		allocated, err := allocatedPerDecode(t, frame)
		require.ErrorIs(t, err, errQuota)
		// A body larger than the read buffer grows as its bytes arrive (so a declared length
		// reserves nothing), which costs up to about twice the wire size; nothing more is decoded.
		require.LessOrEqual(t, allocated, uint64(32<<10)+3*uint64(len(frame)))
	})
}

func TestTopicLengthsCheckedOnWire(t *testing.T) {
	for _, typ := range []byte{packets.PUBLISH, packets.SUBSCRIBE, packets.UNSUBSCRIBE} {
		for _, size := range []int{maxTopicBytes, maxTopicBytes + 1} {
			value := strings.Repeat("a", size)
			var body []byte
			var flags byte
			switch typ {
			case packets.PUBLISH:
				body = append(mqttString(nil, value), 0)
			case packets.SUBSCRIBE:
				flags = 2
				body = append(mqttString([]byte{0, 1, 0}, value), 0)
			case packets.UNSUBSCRIBE:
				flags = 2
				body = mqttString([]byte{0, 1, 0}, value)
			}
			_, err := checkPacketBody(typ, flags, body)
			if size == maxTopicBytes {
				require.NoError(t, err)
			} else {
				require.Error(t, err, "packet type %d", typ)
			}
		}
	}
}

func TestTenantUUIDFitsMQTTWire(t *testing.T) {
	const tenant = "f54b4dc4-d007-4ea6-b541-8c60653c63dd"
	instance := strings.Repeat("i", core.MaxInstanceIdLen)
	device := strings.Repeat("d", core.MaxTokenLen)
	gateway := strings.Repeat("g", core.MaxTokenLen)

	for _, tc := range []struct {
		name, subject string
		bytes         int
	}{
		{"direct", messaging.DeviceEventsSubject(instance, tenant, device), 231},
		{"gateway", messaging.GatewayEventsSubject(instance, tenant, gateway, device), 369},
	} {
		t.Run(tc.name, func(t *testing.T) {
			topic := messaging.SubjectToMqttTopic(tc.subject)
			require.Len(t, topic, tc.bytes)
			_, err := checkPacketBody(packets.PUBLISH, 0, append(mqttString(nil, topic), 0))
			require.NoError(t, err)
			subject, err := TopicToSubject(topic)
			require.NoError(t, err)
			require.Equal(t, tc.subject, subject)
		})
	}

	t.Run("connect", func(t *testing.T) {
		clientID, err := messaging.DeviceClientID(instance, tenant, device)
		require.NoError(t, err)
		require.Len(t, clientID, 216)
		username := tenant + ":" + strings.Repeat("c", credential.MaxAccessTokenBytes)
		require.Len(t, username, 293)

		cp := packets.NewControlPacket(packets.CONNECT)
		connect := cp.Content.(*packets.Connect)
		connect.ClientID, connect.UsernameFlag, connect.Username = clientID, true, username
		var wire bytes.Buffer
		_, err = cp.WriteTo(&wire)
		require.NoError(t, err)
		got, err := readPacket(bufio.NewReader(&wire), DefaultConfig().MaxPacketSize)
		require.NoError(t, err)
		decoded := got.Content.(*packets.Connect)
		require.Equal(t, clientID, decoded.ClientID)
		require.Equal(t, username, decoded.Username)
	})
}

func TestOversizedTopicDisconnectReason(t *testing.T) {
	long := strings.Repeat("a", maxTopicBytes+1)
	publish := append(mqttString(nil, long), 0)
	unsubscribe := mqttString([]byte{0, 1, 0}, long)
	for name, tc := range map[string]struct {
		frame  []byte
		reason byte
	}{
		"topic name":   {append(binary.AppendUvarint([]byte{packets.PUBLISH << 4}, uint64(len(publish))), publish...), packets.DisconnectTopicNameInvalid},
		"topic filter": {append(binary.AppendUvarint([]byte{packets.UNSUBSCRIBE<<4 | 2}, uint64(len(unsubscribe))), unsubscribe...), packets.DisconnectTopicFilterInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Server{cfg: DefaultConfig()}
			c, socket := memoryConnection(t, s, tc.frame)
			c.grant, c.connected = &Grant{}, true
			c.readLoop(time.Minute)
			p, err := packets.ReadPacket(&socket.output)
			require.NoError(t, err)
			require.Equal(t, byte(packets.DISCONNECT), p.Type)
			require.Equal(t, tc.reason, p.Content.(*packets.Disconnect).ReasonCode)
		})
	}
}

func TestEnhancedAuthRefusedByPropertyPresence(t *testing.T) {
	for _, property := range []byte{packets.PropAuthMethod, packets.PropAuthData} {
		s := &Server{cfg: DefaultConfig(), nc: &nats.Conn{}}
		c, socket := memoryConnection(t, s, connectFrame([]byte{property, 0, 0}))
		_, ok := c.connect()
		require.False(t, ok)
		ack, err := packets.ReadPacket(&socket.output)
		require.NoError(t, err)
		require.Equal(t, byte(packets.ConnackBadAuthenticationMethod), ack.Content.(*packets.Connack).ReasonCode)
	}
}

func TestIPv6AdmissionAggregatesByPrefix(t *testing.T) {
	s := Server{sources: make(map[netip.Addr]sourceBudget)}
	now := time.Unix(100, 0)
	base := netip.MustParseAddr("2001:db8:1::")
	for range sourceConnectBurst {
		base = base.Next()
		require.True(t, s.allowSource(net.TCPAddrFromAddrPort(netip.AddrPortFrom(base, 1883)), now))
	}
	addr := &net.TCPAddr{IP: net.ParseIP("2001:db8:1::100"), Port: 1883}
	require.False(t, s.allowSource(addr, now))
	addr.IP = net.ParseIP("2001:db8:2::100")
	require.True(t, s.allowSource(addr, now))
}

func TestSourceTableEvictsOnlyReplenishedLRU(t *testing.T) {
	s := Server{sources: make(map[netip.Addr]sourceBudget)}
	now := time.Unix(100, 0)
	base := netip.MustParseAddr("192.0.0.0")
	addr := func(ip netip.Addr) *net.TCPAddr {
		return net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 1883))
	}
	ip := base
	for range maxAdmissionSources {
		require.True(t, s.allowSource(addr(ip), now))
		ip = ip.Next()
	}
	require.False(t, s.allowSource(addr(ip), now), "spent buckets must not be replaced")
	now = now.Add(sourceRefillInterval)
	require.True(t, s.allowSource(addr(base), now), "refresh the oldest entry")
	require.True(t, s.allowSource(addr(ip), now), "make room for a new source after recovery")
	require.Contains(t, s.sources, base)
	require.NotContains(t, s.sources, base.Next())
	require.Len(t, s.sources, maxAdmissionSources)
}

func TestSubscriptionOperationQuota(t *testing.T) {
	t.Run("one connection shares the budget for both packet types", func(t *testing.T) {
		s := &Server{cfg: DefaultConfig()}
		c, socket := memoryConnection(t, s, nil)
		c.grant, c.connected = &Grant{}, true
		c.onSubscribe(&packets.Subscribe{PacketID: 1, Subscriptions: make([]packets.SubOptions, 128)})
		ack, err := packets.ReadPacket(&socket.output)
		require.NoError(t, err)
		require.Equal(t, byte(packets.SUBACK), ack.Type)
		c.onUnsubscribe(&packets.Unsubscribe{PacketID: 2, Topics: make([]string, 128)})
		requireQuotaDisconnect(t, socket)
	})
	t.Run("sockets share the tenant budget", func(t *testing.T) {
		s := &Server{cfg: DefaultConfig()}
		budget := &tenantBudget{}
		for i := range 3 {
			c, socket := memoryConnection(t, s, nil)
			c.grant, c.connected, c.budget = &Grant{Tenant: "acme"}, true, budget
			c.onUnsubscribe(&packets.Unsubscribe{PacketID: 1, Topics: make([]string, 128)})
			if i == 2 {
				requireQuotaDisconnect(t, socket)
			} else {
				ack, err := packets.ReadPacket(&socket.output)
				require.NoError(t, err)
				require.Equal(t, byte(packets.UNSUBACK), ack.Type)
			}
		}
	})
}

func requireQuotaDisconnect(t *testing.T, socket *memorySocket) {
	t.Helper()
	p, err := packets.ReadPacket(&socket.output)
	require.NoError(t, err)
	require.Equal(t, byte(packets.DISCONNECT), p.Type)
	require.Equal(t, byte(0x97), p.Content.(*packets.Disconnect).ReasonCode)
}

type memorySocket struct {
	input  *bytes.Reader
	output bytes.Buffer
}

func (s *memorySocket) Read(p []byte) (int, error)       { return s.input.Read(p) }
func (s *memorySocket) Write(p []byte) (int, error)      { return s.output.Write(p) }
func (s *memorySocket) Close() error                     { return nil }
func (s *memorySocket) LocalAddr() net.Addr              { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (s *memorySocket) RemoteAddr() net.Addr             { return s.LocalAddr() }
func (s *memorySocket) SetDeadline(time.Time) error      { return nil }
func (s *memorySocket) SetReadDeadline(time.Time) error  { return nil }
func (s *memorySocket) SetWriteDeadline(time.Time) error { return nil }

func memoryConnection(t *testing.T, s *Server, input []byte) (*conn, *memorySocket) {
	socket := &memorySocket{input: bytes.NewReader(input)}
	br, bw := bufioPair(socket)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	c := &conn{s: s, nc: socket, br: br, bw: bw, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), maxWire: maxInboundPacketBytes, subs: map[string]*nats.Subscription{}}
	return c, socket
}

func mqttString(dst []byte, value string) []byte {
	return append(binary.BigEndian.AppendUint16(dst, uint16(len(value))), value...)
}

func connectFrame(properties []byte) []byte {
	body := []byte{0, 4, 'M', 'Q', 'T', 'T', 5, 2, 0, 30}
	body = binary.AppendUvarint(body, uint64(len(properties)))
	body = append(body, properties...)
	body = mqttString(body, "device")
	return append(binary.AppendUvarint([]byte{packets.CONNECT << 4}, uint64(len(body))), body...)
}
