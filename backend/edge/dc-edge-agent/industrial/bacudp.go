// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-edge-agent/config"
)

func bacSource(b *config.BACnetEndpoint, to netip.AddrPort, network func() (bacnetNetwork, error)) (netip.Addr, error) {
	subnet, err := b.SubnetFor(to)
	if err != nil {
		return netip.Addr{}, err
	}
	a := to.Addr()
	n, err := network()
	if err != nil {
		return netip.Addr{}, fmt.Errorf("bacnet: cannot verify the local network: %w", err)
	}
	local := n.attached[b.Interface][subnet]
	if n.local[a] || a == local || !subnet.Contains(local) || local == subnet.Addr() || !subnet.Contains(local.Next()) {
		return netip.Addr{}, errors.New("bacnet requires a remote host on a subnet directly attached to the named interface")
	}
	// A more specific route can override the connected subnet.
	direct := false
	for _, r := range n.routes {
		if r.prefix.Bits() < subnet.Bits() || !r.prefix.Contains(a) {
			continue
		}
		if r.viaGateway || r.name != b.Interface {
			return netip.Addr{}, errors.New("bacnet address has a conflicting route")
		}
		direct = direct || r.prefix == subnet
	}
	if !direct {
		return netip.Addr{}, errors.New("bacnet address needs a direct route")
	}
	return local, nil
}

type bacnetNetwork struct {
	local    map[netip.Addr]bool
	attached map[string]map[netip.Prefix]netip.Addr
	routes   []bacnetRoute
}

type bacnetRoute struct {
	name       string
	prefix     netip.Prefix
	viaGateway bool
}

// Only inspect local state. A transport must repeat these checks at reconnect.
func localBACnetNetwork() (bacnetNetwork, error) {
	n := bacnetNetwork{local: map[netip.Addr]bool{}, attached: map[string]map[netip.Prefix]netip.Addr{}}
	interfaces, err := net.Interfaces()
	if err != nil {
		return n, err
	}
	for _, dev := range interfaces {
		addrs, err := dev.Addrs()
		if err != nil {
			return n, err
		}
		n.attached[dev.Name] = map[netip.Prefix]netip.Addr{}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err != nil {
				return n, err
			}
			n.local[p.Addr().Unmap()] = true
			if dev.Flags&(net.FlagUp|net.FlagLoopback) == net.FlagUp && dev.Flags&net.FlagBroadcast != 0 && p.Addr().Is4() {
				n.attached[dev.Name][p.Masked()] = p.Addr()
			}
		}
	}
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return n, err
	}
	err = n.readRoutes(string(data))
	return n, err
}

// Linux exposes IPv4 destinations and masks in host byte order in /proc/net/route.
func (n *bacnetNetwork) readRoutes(data string) error {
	for line := range strings.Lines(data) {
		var name string
		var dst, gateway, flags, mask uint32
		var refs, uses, metric int
		if strings.HasPrefix(line, "Iface\tDestination") {
			continue
		}
		if _, err := fmt.Sscanf(line, "%s %x %x %x %d %d %d %x", &name, &dst, &gateway, &flags, &refs, &uses, &metric, &mask); err != nil {
			return err
		}
		var ip [4]byte
		binary.NativeEndian.PutUint32(ip[:], dst)
		ones, bits := net.IPMask(binary.NativeEndian.AppendUint32(nil, mask)).Size()
		if bits != 32 {
			return errors.New("invalid IPv4 route mask")
		}
		n.routes = append(n.routes, bacnetRoute{name, netip.PrefixFrom(netip.AddrFrom4(ip), ones), gateway != 0 || flags&3 != 1})
	}
	return nil
}

type bacSocket interface {
	net.Conn
	net.PacketConn
}

// Keep the connected socket private. Dial's net.Conn interface gives a
// worker no way to submit a datagram, even a well-formed request.
type bacUDP struct {
	socket bacSocket
	site   *config.BACnetEndpoint
	peer   netip.AddrPort
	may    func() error
	unlink func() bool
	used   [256]bool
}

func (c *bacUDP) Read([]byte) (int, error)           { return 0, ErrNotAllowed }
func (c *bacUDP) Write([]byte) (int, error)          { return 0, ErrNotAllowed }
func (c *bacUDP) LocalAddr() net.Addr                { return c.socket.LocalAddr() }
func (c *bacUDP) RemoteAddr() net.Addr               { return c.socket.RemoteAddr() }
func (c *bacUDP) SetDeadline(t time.Time) error      { return c.socket.SetDeadline(t) }
func (c *bacUDP) SetReadDeadline(t time.Time) error  { return c.socket.SetReadDeadline(t) }
func (c *bacUDP) SetWriteDeadline(t time.Time) error { return c.socket.SetWriteDeadline(t) }

func (c *bacUDP) Close() error {
	c.unlink()
	return c.socket.Close()
}

func dialBACnet(plan, ctx context.Context, e *config.IndustrialEndpoint, to netip.AddrPort, may func() error,
	network func() (bacnetNetwork, error), d *net.Dialer, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	local, err := bacSource(e.BACnet, to, network)
	if err != nil {
		return nil, err
	}
	d.LocalAddr = net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0))
	if err := may(); err != nil {
		return nil, err
	}
	conn, err := dial(ctx, "udp4", to.String())
	if err != nil {
		return nil, err
	}
	socket, udp := conn.(bacSocket)
	src, ok := conn.LocalAddr().(*net.UDPAddr)
	dst, remote := conn.RemoteAddr().(*net.UDPAddr)
	if !udp || !ok || !remote || src.AddrPort().Addr().Unmap() != local || dst.AddrPort() != to {
		_ = conn.Close()
		return nil, ErrNotAllowed
	}
	unlink := context.AfterFunc(plan, func() { _ = conn.Close() })
	return &bacUDP{socket: socket, site: e.BACnet, peer: to, may: may, unlink: unlink}, nil
}

// A worker owns one reader. A late response must never meet its invoke
// again on the same socket, even after a lost or interrupted reply.
type bacReader struct {
	dial Dial
	conn *bacUDP
	busy atomic.Bool
}

func (r *bacReader) close() {
	if r.conn != nil {
		_ = r.conn.Close()
		r.conn = nil
	}
}

func (r *bacReader) readProperty(ctx context.Context, invoke byte, point Point) (float64, error) {
	results, err := r.exchange(ctx, invoke, bacReadProperty, []Point{point})
	if err != nil {
		return 0, err
	}
	return results[0].value, results[0].err
}

func (r *bacReader) readPropertyMultiple(ctx context.Context, invoke byte, points []Point) ([]bacResult, error) {
	return r.exchange(ctx, invoke, bacReadPropertyMultiple, points)
}

var bacKinds = map[string]uint16{
	"analog-input": bacAnalogInput,
	"analog-value": bacAnalogValue,
	"binary-input": bacBinaryInput,
	"binary-value": bacBinaryValue,
}

func (r *bacReader) exchange(ctx context.Context, invoke, service byte, points []Point) ([]bacResult, error) {
	if !r.busy.CompareAndSwap(false, true) {
		return nil, bacFailure("BACnet exchange already active")
	}
	defer r.busy.Store(false)
	if len(points) == 0 || len(points) > bacMaxPoints {
		return nil, ErrNotAllowed
	}
	reads := make(bacMultiple, len(points))
	for i, p := range points {
		if p.Object == nil || p.Object.Instance == nil {
			return nil, ErrNotAllowed
		}
		kind, ok := bacKinds[p.Object.Type]
		if !ok {
			return nil, ErrNotAllowed
		}
		reads[i] = bacRead{invoke, kind, *p.Object.Instance}
	}
	var request []byte
	var err error
	switch service {
	case bacReadProperty:
		request, err = reads[0].request()
	case bacReadPropertyMultiple:
		request, err = reads.request()
	default:
		return nil, ErrNotAllowed
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.conn == nil || r.conn.used[invoke] {
		r.close()
		conn, err := r.dial(ctx)
		if err != nil {
			return nil, err
		}
		var ok bool
		r.conn, ok = conn.(*bacUDP)
		if !ok {
			_ = conn.Close()
			return nil, ErrNotAllowed
		}
	}
	c := r.conn
	c.used[invoke] = true
	stop := context.AfterFunc(ctx, func() { _ = c.socket.Close() })
	defer stop()
	start := time.Now()
	if err := c.SetDeadline(start.Add(bacExchangeTTL)); err != nil {
		return nil, err
	}
	x := bacExchange{invoke: invoke, service: service}
	frame := request
	var answer []byte
	var buf [bacMaxDatagram + 1]byte
	for {
		if frame != nil {
			if !x.allowed(c.site, points, frame) {
				return nil, ErrNotAllowed
			}
			if err := c.may(); err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if time.Since(start) >= bacExchangeTTL {
				return nil, bacExpired
			}
			if n, err := c.socket.Write(frame); err != nil {
				return nil, err
			} else if n != len(frame) {
				return nil, io.ErrShortWrite
			}
		}
		if answer != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if service == bacReadProperty {
				v, err := reads[0].decode(answer)
				return []bacResult{{v, err}}, err
			}
			return reads.decode(answer)
		}
		n, from, err := c.socket.ReadFrom(buf[:])
		if canceled := ctx.Err(); canceled != nil {
			return nil, canceled
		}
		if err != nil {
			return nil, err
		}
		if n > bacMaxDatagram {
			return nil, bacMalformed
		}
		peer, ok := from.(*net.UDPAddr)
		if !ok || peer.AddrPort() != c.peer {
			return nil, bacMismatch
		}
		answer, frame, err = x.receive(buf[:n], time.Since(start))
		if err != nil {
			return nil, err
		}
	}
}

// Check the complete wire image independently of the request encoder. An
// ACK is only produced by receive, for this exchange's pinned read list.
func (x *bacExchange) allowed(site *config.BACnetEndpoint, points []Point, frame []byte) bool {
	if len(points) == 0 || len(points) > bacMaxPoints || x.failed != nil {
		return false
	}
	for _, p := range points {
		if p.Object == nil || !site.Allows(p.Child, *p.Object) {
			return false
		}
	}
	if x.next != 0 || x.drops != 0 {
		if len(frame) != 10 {
			return false
		}
		seq := frame[8]
		if !bytes.Equal(frame[:8], []byte{0x81, 10, 0, 10, 1, 0, frame[6], x.invoke}) || frame[9] != 1 {
			return false
		}
		return frame[6] == 0x40 && seq < x.next ||
			frame[6] == 0x42 && x.drops > 0 && seq == x.next-1
	}
	stride := 9
	tail := []byte{0x1e, 9, bacPresentValue, 0x1f}
	if x.service == bacReadProperty && len(points) == 1 {
		stride, tail = 7, []byte{0x19, bacPresentValue}
	} else if x.service != bacReadPropertyMultiple {
		return false
	}
	size := 10 + stride*len(points)
	if len(frame) != size || !bytes.Equal(frame[:10], []byte{0x81, 10, 0, byte(size), 1, 4, 2, 0x33, x.invoke, x.service}) {
		return false
	}
	for i, p := range points {
		kind, ok := bacKinds[p.Object.Type]
		id, err := (bacRead{x.invoke, kind, *p.Object.Instance}).objectID()
		spec := frame[10+i*stride : 10+(i+1)*stride]
		if !ok || err != nil || spec[0] != 0x0c || binary.BigEndian.Uint32(spec[1:]) != id || !bytes.Equal(spec[5:], tail) {
			return false
		}
	}
	return true
}
