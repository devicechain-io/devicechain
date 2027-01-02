// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

func TestBACnetRouteFacts(t *testing.T) {
	var n bacnetNetwork
	require.NoError(t, n.readRoutes("Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\n"+
		"plant\t0000140A\t00000000\t0001\t0\t0\t10\t00FFFFFF\n"+
		"plant\t1100140A\t0100140A\t0003\t0\t0\t10\tFFFFFFFF\n"))
	require.Equal(t, []bacnetRoute{
		{"plant", netip.MustParsePrefix("10.20.0.0/24"), false},
		{"plant", netip.MustParsePrefix("10.20.0.17/32"), true},
	}, n.routes)
	require.Error(t, n.readRoutes("plant\t0000140A"))
}

type bacWire struct {
	net.Conn
	local, peer *net.UDPAddr
	until       time.Time
	closed      chan struct{}
	once        sync.Once
	sent        [][]byte
	next        func([]byte) (int, net.Addr, error)
}

func (w *bacWire) LocalAddr() net.Addr  { return w.local }
func (w *bacWire) RemoteAddr() net.Addr { return w.peer }

func (w *bacWire) SetDeadline(end time.Time) error {
	w.until = end
	return nil
}

func (w *bacWire) Close() error {
	w.once.Do(func() { close(w.closed) })
	return nil
}

func (w *bacWire) WriteTo([]byte, net.Addr) (int, error) { panic("unconnected write") }

func (w *bacWire) Write(p []byte) (int, error) {
	w.sent = append(w.sent, slices.Clone(p))
	return len(p), nil
}

func (w *bacWire) ReadFrom(p []byte) (int, net.Addr, error) {
	if w.next != nil {
		return w.next(p)
	}
	select {
	case <-w.closed:
		return 0, nil, net.ErrClosed
	case <-time.After(time.Until(w.until)):
		return 0, nil, os.ErrDeadlineExceeded
	}
}

var (
	plantIP     = netip.MustParseAddr("10.20.0.2")
	plantSubnet = netip.MustParsePrefix("10.20.0.0/24")
	plantPeer   = netip.MustParseAddrPort("10.20.0.17:47808")
)

type bacRig struct {
	bacnetNetwork
	e      config.IndustrialEndpoint
	points []Point
	wires  []*bacWire
	may    func() error
	next   func([]byte) (int, net.Addr, error)
}

func newBACRig() *bacRig {
	f := &bacRig{may: func() error { return nil }}
	f.local = map[netip.Addr]bool{plantIP: true}
	f.attached = map[string]map[netip.Prefix]netip.Addr{"plant": {plantSubnet: plantIP}}
	f.routes = []bacnetRoute{{"plant", plantSubnet, false}}
	f.e = config.IndustrialEndpoint{Address: plantPeer.String(), Driver: BACnetIP,
		BACnet: &config.BACnetEndpoint{Interface: "plant", Subnet: plantSubnet.String()}}
	for i, kind := range []string{"analog-input", "analog-value", "binary-value"} {
		obj := config.BACnetObject{Type: kind, Instance: &bacBatch[i].instance}
		f.points = append(f.points, Point{Child: "fan", Object: &obj})
		f.e.BACnet.Objects = append(f.e.BACnet.Objects, config.BACnetPermission{Child: "fan", Object: obj})
	}
	return f
}

func (f *bacRig) reader(t *testing.T) *bacReader {
	r := &bacReader{dial: func(ctx context.Context) (net.Conn, error) {
		d := &net.Dialer{}
		list := func() (bacnetNetwork, error) { return f.bacnetNetwork, nil }
		return dialBACnet(t.Context(), ctx, &f.e, netip.MustParseAddrPort(f.e.Address), f.may, list, d,
			func(_ context.Context, network, target string) (net.Conn, error) {
				require.Equal(t, "udp4", network)
				require.Equal(t, plantPeer.String(), target)
				require.Equal(t, "10.20.0.2:0", d.LocalAddr.String())
				w := &bacWire{
					next: f.next, local: d.LocalAddr.(*net.UDPAddr),
					peer: net.UDPAddrFromAddrPort(plantPeer), closed: make(chan struct{}),
				}
				f.wires = append(f.wires, w)
				return w, nil
			})
	}}
	t.Cleanup(r.close)
	return r
}

func TestBACRedialChecksInterface(t *testing.T) {
	f := newBACRig()
	r := f.reader(t)
	f.next = bacAnswer(aiReply)
	for i := range 2 {
		_, err := r.readProperty(t.Context(), 0, f.points[0])
		require.NoError(t, err)
		require.Len(t, f.wires, i+1)
		require.Equal(t, [][]byte{aiRequest}, f.wires[i].sent)
	}
	require.Len(t, f.wires[0].sent, 1)
	select {
	case <-f.wires[0].closed:
	default:
		t.Fatal("old socket still open after invoke reuse")
	}
	delete(f.attached, "plant")
	_, err := r.readProperty(t.Context(), 0, f.points[0])
	require.ErrorContains(t, err, "directly attached")
	require.Len(t, f.wires, 2)
}

func bacAnswer(frame []byte) func([]byte) (int, net.Addr, error) {
	return func(b []byte) (int, net.Addr, error) {
		return copy(b, frame), net.UDPAddrFromAddrPort(plantPeer), nil
	}
}

func TestBACRefusePeer(t *testing.T) {
	for name, address := range map[string]string{
		"self": "10.20.0.2", "alias": "10.20.0.9", "loopback": "127.0.0.1",
		"mapped": "::ffff:10.20.0.17", "metadata": "169.254.169.254", "public": "192.0.2.1",
		"link-local": "169.254.1.2", "limited broadcast": "255.255.255.255",
		"network": "10.20.0.0", "broadcast": "10.20.0.255", "outside": "10.20.1.17",
		"multicast": "224.0.0.1", "unspecified": "0.0.0.0", "IPv6": "fd00::1",
	} {
		t.Run(name, func(t *testing.T) {
			f := newBACRig()
			f.local[netip.MustParseAddr("10.20.0.9")] = true
			to := netip.AddrPortFrom(netip.MustParseAddr(address), 47808)
			_, err := bacSource(f.e.BACnet, to, func() (bacnetNetwork, error) { return f.bacnetNetwork, nil })
			require.Error(t, err)
		})
	}
	for _, local := range []string{"10.20.0.0", "10.20.0.255", "10.20.1.2"} {
		f := newBACRig()
		f.attached["plant"][plantSubnet] = netip.MustParseAddr(local)
		_, err := f.reader(t).readProperty(t.Context(), 0, f.points[0])
		require.ErrorContains(t, err, "directly attached")
		require.Empty(t, f.wires)
	}
	for _, route := range []bacnetRoute{{"other", plantSubnet, false}, {"plant", netip.PrefixFrom(plantPeer.Addr(), 32), true}} {
		f := newBACRig()
		f.routes = append(f.routes, route)
		_, err := f.reader(t).readProperty(t.Context(), 0, f.points[0])
		require.ErrorContains(t, err, "conflicting route")
		require.Empty(t, f.wires)
	}
}

func TestBACOutsideSiteNeverSent(t *testing.T) {
	f := newBACRig()
	f.next = bacAnswer(multipleReply)
	r := f.reader(t)
	f.e.BACnet.Objects = f.e.BACnet.Objects[:2]
	_, err := r.readPropertyMultiple(t.Context(), 42, f.points)
	require.ErrorIs(t, err, ErrNotAllowed)
	require.Empty(t, f.wires[0].sent)
	_, err = r.readProperty(t.Context(), 7, f.points[2])
	require.ErrorIs(t, err, ErrNotAllowed)
	wrong := f.points[0]
	wrong.Child = "coil"
	_, err = r.readProperty(t.Context(), 0, wrong)
	require.ErrorIs(t, err, ErrNotAllowed)
	_, err = r.conn.Write(aiRequest)
	require.ErrorIs(t, err, ErrNotAllowed)
	require.Empty(t, f.wires[0].sent)
}

func TestBACCancelDuringSegment(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := newBACRig()
	f.next = func(p []byte) (int, net.Addr, error) {
		cancel()
		return bacAnswer(bacParts[0])(p)
	}
	_, err := f.reader(t).readPropertyMultiple(ctx, 42, f.points)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, [][]byte{multipleRequest}, f.wires[0].sent)
}

func TestBACWireImage(t *testing.T) {
	f := newBACRig()
	x := bacBatchExchange()
	require.True(t, x.allowed(f.e.BACnet, f.points, multipleRequest))
	for i := range multipleRequest {
		b := slices.Clone(multipleRequest)
		b[i] ^= 1
		require.False(t, x.allowed(f.e.BACnet, f.points, b), i)
	}
}

func TestBACSegmentPermission(t *testing.T) {
	for _, revoke := range []int{1, 2, 3, 4} {
		f := newBACRig()
		part := 0
		f.next = func(p []byte) (int, net.Addr, error) {
			part++
			return bacAnswer(bacParts[part-1])(p)
		}
		f.may = func() error {
			if part == revoke {
				return ErrStopped
			}
			return nil
		}
		results, err := f.reader(t).readPropertyMultiple(t.Context(), 42, f.points)
		want := [][]byte{multipleRequest}
		for seq := range min(3, revoke-1) {
			want = append(want, []byte{0x81, 10, 0, 10, 1, 0, 0x40, 42, byte(seq), 1})
		}
		require.Equal(t, want, f.wires[0].sent, revoke)
		if revoke <= 3 {
			require.ErrorIs(t, err, ErrStopped)
			require.Nil(t, results)
		} else {
			require.NoError(t, err)
			require.Equal(t, []bacResult{{value: 12.5}, {value: -2}, {value: 1}}, results)
		}
	}
}

func TestBACWrongDatagram(t *testing.T) {
	for _, name := range []string{"oversized", "foreign host", "foreign port", "foreign invoke"} {
		t.Run(name, func(t *testing.T) {
			f := newBACRig()
			f.next = func(b []byte) (int, net.Addr, error) {
				n, peer, _ := bacAnswer(aiReply)(b)
				switch name {
				case "oversized":
					require.Len(t, b, 513)
					n = len(b)
				case "foreign host":
					peer.(*net.UDPAddr).IP = net.IPv4(10, 20, 0, 18)
				case "foreign port":
					peer.(*net.UDPAddr).Port++
				case "foreign invoke":
					b[7]++
				}
				return n, peer, nil
			}
			_, err := f.reader(t).readProperty(t.Context(), 0, f.points[0])
			require.Error(t, err)
			require.Len(t, f.wires[0].sent, 1)
		})
	}
}

func TestBACDeadlineCoversSegmentACK(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newBACRig()
		f.next = bacAnswer(bacParts[0])
		f.may = func() error {
			if len(f.wires) > 0 && len(f.wires[0].sent) > 0 {
				time.Sleep(bacExchangeTTL)
			}
			return nil
		}
		_, err := f.reader(t).readPropertyMultiple(t.Context(), 42, f.points)
		require.ErrorIs(t, err, bacExpired)
		require.Equal(t, [][]byte{multipleRequest}, f.wires[0].sent)
	})
}

func TestBACSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newBACRig()
		r := f.reader(t)
		end := time.Now().Add(time.Second)
		_, err := r.readProperty(t.Context(), 0, f.points[0])
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
		require.Equal(t, end, f.wires[0].until)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := r.readProperty(ctx, 1, f.points[0])
			done <- err
		}()
		synctest.Wait()
		_, err = r.readProperty(ctx, 2, f.points[0])
		require.ErrorContains(t, err, "already active")
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		default:
			t.Fatal("cancel did not interrupt receive")
		}
		require.Len(t, f.wires[0].sent, 2)
	})
}
