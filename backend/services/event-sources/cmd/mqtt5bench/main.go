// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command mqtt5bench runs a loopback MQTT 5 interoperability listener or a raw-wire
// load driver. On MQTT 5, timing is measured through PINGRESP after a QoS 0 PUBLISH.
// On MQTT 3.1.1, the driver measures QoS 1 PUBACKs from a separate gateway.
//
//	mqtt5bench serve -open -front 127.0.0.1:1884
//	mqtt5bench load -addr 127.0.0.1:1884 -proto 5 -clients 4
package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/messaging"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: mqtt5bench serve|load [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "load":
		load(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "usage: mqtt5bench serve|load [flags]")
		os.Exit(2)
	}
}

// openAuth admits everyone to everything: for running a protocol conformance suite against the
// codec and state machine, which connects anonymously to arbitrary topics. NEVER a production mode.
type openAuth struct{}

func (openAuth) Authorize(context.Context, string, []byte, string) (*frontend.Grant, error) {
	return &frontend.Grant{Pub: []string{">"}, Sub: []string{">"}}, nil
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	front := fs.String("front", "127.0.0.1:1884", "MQTT 5 harness loopback listen address")
	open := fs.Bool("open", false, "admit any client to any topic for interoperability checks")
	_ = fs.Parse(args)
	host, _, err := net.SplitHostPort(*front)
	must(err)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		must(fmt.Errorf("MQTT 5 harness requires a loopback listen address"))
	}
	if !*open {
		must(fmt.Errorf("serve requires -open to run the anonymous loopback harness"))
	}
	b, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1})
	must(err)
	go b.Start()
	defer b.WaitForShutdown()
	defer b.Shutdown()
	if !b.ReadyForConnections(5 * time.Second) {
		must(fmt.Errorf("local NATS broker did not start"))
	}
	nc, err := nats.Connect(b.ClientURL())
	must(err)
	defer nc.Close()
	srv, err := frontend.New(frontend.DefaultConfig(), nc, openAuth{})
	must(err)
	defer srv.Close()
	ln, err := net.Listen("tcp", *front)
	must(err)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	fmt.Printf("ready pid=%d front=%s open=true\n", os.Getpid(), ln.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-served:
		must(err)
	case <-ctx.Done():
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// ---- load generator: raw sockets, the same code for both protocol levels ----

type result struct {
	Addr        string  `json:"addr"`
	Proto       int     `json:"proto"`
	Clients     int     `json:"clients"`
	Window      int     `json:"window"`
	TargetRate  int     `json:"targetRate"`
	Payload     int     `json:"payload"`
	Seconds     float64 `json:"seconds"`
	Completed   int64   `json:"completed"`
	ConnectFail int64   `json:"connectFail"`
	Rate        float64 `json:"msgsPerSec"`
	P50ms       float64 `json:"p50ms"`
	P99ms       float64 `json:"p99ms"`
	P999ms      float64 `json:"p999ms"`
	MaxMs       float64 `json:"maxms"`
	ServerCPU   float64 `json:"serverCpuCores"`
	CPUPer1k    float64 `json:"serverCpuCoresPer1kMsgs"`
}

func load(args []string) {
	fs := flag.NewFlagSet("load", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:1884", "broker address")
	proto := fs.Int("proto", 5, "MQTT protocol level: 4 (3.1.1) or 5")
	clients := fs.Int("clients", 4, "connections (devices dev-0..N-1)")
	window := fs.Int("window", 16, "PUBLISH round trips in flight per connection")
	rate := fs.Int("rate", 0, "total target msgs/s (0 = as fast as the window allows)")
	payload := fs.Int("payload", 200, "payload bytes")
	dur := fs.Duration("duration", 30*time.Second, "measured duration")
	warm := fs.Duration("warmup", 5*time.Second, "unmeasured warmup")
	pid := fs.Int("serverpid", 0, "server pid to sample CPU from /proc")
	tenant := fs.String("tenant", "acme", "tenant")
	instance := fs.String("instance", "inst-1", "instance")
	_ = fs.Parse(args)
	if (*proto != 4 && *proto != 5) || *clients < 1 || *window < 1 || *window > 65535 ||
		*rate < 0 || *dur <= 0 || *warm < 0 || *payload < 0 || *payload > 1<<20 {
		must(fmt.Errorf("invalid load options"))
	}
	_, err := messaging.DeviceClientID(*instance, *tenant, "dev-0")
	must(err)

	body := []byte(`{"readings":[{"name":"t","value":1}],"pad":"` + strings.Repeat("x", max(0, *payload-40)) + `"}`)
	var completed, cfail atomic.Int64
	var measuring atomic.Bool
	lat := make([][]time.Duration, *clients)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	ready := make(chan struct{}, *clients)
	for i := 0; i < *clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dev := fmt.Sprintf("dev-%d", i)
			topic := fmt.Sprintf("%s/%s/devices/%s/events", *instance, *tenant, dev)
			perClient := 0.0
			if *rate > 0 {
				perClient = float64(*rate) / float64(*clients)
			}
			clientID, _ := messaging.DeviceClientID(*instance, *tenant, dev)
			err := runClient(*addr, byte(*proto), *tenant+":tok-"+dev, clientID, topic, body, *window,
				perClient, stop, ready, func(d time.Duration) {
					if !measuring.Load() {
						return
					}
					completed.Add(1)
					lat[i] = append(lat[i], d)
				})
			if err != nil {
				cfail.Add(1)
				ready <- struct{}{}
				fmt.Fprintln(os.Stderr, dev, err)
			}
		}(i)
	}
	for i := 0; i < *clients; i++ {
		<-ready
	}
	time.Sleep(*warm)
	cpu0 := procCPU(*pid)
	measuring.Store(true)
	t0 := time.Now()
	time.Sleep(*dur)
	measuring.Store(false)
	secs := time.Since(t0).Seconds()
	cpu1 := procCPU(*pid)
	close(stop)
	wg.Wait()

	var all []time.Duration
	for _, l := range lat {
		all = append(all, l...)
	}
	sort.Slice(all, func(a, b int) bool { return all[a] < all[b] })
	q := func(p float64) float64 {
		if len(all) == 0 {
			return 0
		}
		return float64(all[min(len(all)-1, int(p*float64(len(all))))].Microseconds()) / 1000
	}
	r := result{Addr: *addr, Proto: *proto, Clients: *clients, Window: *window, TargetRate: *rate, Payload: len(body),
		Seconds: secs, Completed: completed.Load(), ConnectFail: cfail.Load(),
		Rate: float64(completed.Load()) / secs, P50ms: q(0.50), P99ms: q(0.99), P999ms: q(0.999)}
	if len(all) > 0 {
		r.MaxMs = float64(all[len(all)-1].Microseconds()) / 1000
	}
	if *pid > 0 && cpu1 >= cpu0 {
		r.ServerCPU = (cpu1 - cpu0) / secs
		if r.Rate > 0 {
			r.CPUPer1k = r.ServerCPU / (r.Rate / 1000)
		}
	}
	out, _ := json.Marshal(r)
	fmt.Println(string(out))
}

// procCPU is a process's user+system CPU seconds from /proc (Linux; 0 elsewhere).
func procCPU(pid int) float64 {
	if pid <= 0 {
		return 0
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	s := string(b)
	end := strings.LastIndexByte(s, ')')
	if end < 0 || end+2 >= len(s) {
		return 0
	}
	f := strings.Fields(s[end+2:])
	if len(f) <= 12 {
		return 0
	}
	ut, _ := strconv.ParseFloat(f[11], 64)
	st, _ := strconv.ParseFloat(f[12], 64)
	return (ut + st) / 100 // USER_HZ
}

func runClient(addr string, proto byte, user, clientID, topic string, body []byte, window int, rate float64,
	stop <-chan struct{}, ready chan<- struct{}, record func(time.Duration)) error {
	nc, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	defer nc.Close()
	if tc, ok := nc.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	if _, err := nc.Write(connectPacket(proto, clientID, user)); err != nil {
		return err
	}
	br := bufio.NewReaderSize(nc, 64<<10)
	_ = nc.SetReadDeadline(time.Now().Add(15 * time.Second))
	typ, b, err := readRaw(br)
	if err != nil {
		return fmt.Errorf("connack: %w", err)
	}
	if typ != 2 || len(b) < 2 || b[1] != 0 {
		return fmt.Errorf("connect refused: type %d body %x", typ, b)
	}
	_ = nc.SetReadDeadline(time.Time{})
	ready <- struct{}{}

	slots := make(chan struct{}, window)
	var sent [65536]int64
	done := make(chan struct{})
	go func() { // reader
		defer close(done)
		var pongID uint16
		for {
			typ, b, err := readRaw(br)
			if err != nil {
				return
			}
			var id uint16
			switch {
			case proto == 5 && typ == 13: // PINGRESP is ordered after the preceding PUBLISH.
				pongID = nextID(pongID)
				id = pongID
			case proto == 4 && typ == 4 && len(b) == 2:
				id = binary.BigEndian.Uint16(b)
			default:
				return
			}
			record(time.Duration(time.Now().UnixNano() - atomic.LoadInt64(&sent[id])))
			<-slots
		}
	}()
	defer func() {
		_ = nc.Close()
		<-done
	}()
	var pid uint16
	var interval time.Duration
	if rate > 0 {
		interval = time.Duration(float64(time.Second) / rate)
	}
	next := time.Now()
	pkt := make([]byte, 0, len(body)+len(topic)+16)
	for {
		select {
		case <-stop:
			_, _ = nc.Write([]byte{0xE0, 0})
			return nil
		case <-done:
			return io.ErrUnexpectedEOF
		case slots <- struct{}{}:
		}
		if interval > 0 {
			next = next.Add(interval)
			if d := time.Until(next); d > 0 {
				timer := time.NewTimer(d)
				select {
				case <-stop:
					timer.Stop()
					return nil
				case <-done:
					timer.Stop()
					return io.ErrUnexpectedEOF
				case <-timer.C:
				}
			}
		}
		pid = nextID(pid)
		pkt = publishPacket(pkt[:0], proto, topic, pid, body)
		if proto == 5 {
			pkt = append(pkt, 0xc0, 0) // PINGREQ measures processing, not durable acceptance.
		}
		atomic.StoreInt64(&sent[pid], time.Now().UnixNano())
		_ = nc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := nc.Write(pkt); err != nil {
			return err
		}
	}
}

func connectPacket(proto byte, clientID, user string) []byte {
	var vh []byte
	vh = append(vh, 0, 4, 'M', 'Q', 'T', 'T', proto, 0x82, 0, 60) // username + clean
	if proto == 5 {
		vh = append(vh, 0) // no properties
	}
	vh = appendStr(vh, clientID)
	vh = appendStr(vh, user)
	return append(append([]byte{0x10}, vbi(len(vh))...), vh...)
}

func nextID(id uint16) uint16 {
	id++
	if id == 0 {
		return 1
	}
	return id
}

func publishPacket(dst []byte, proto byte, topic string, pid uint16, body []byte) []byte {
	n := 2 + len(topic) + len(body)
	if proto == 5 {
		dst = append(dst, 0x30) // QoS 0
		dst = append(dst, vbi(n+1)...)
		dst = appendStr(dst, topic)
		dst = append(dst, 0) // no properties
	} else {
		dst = append(dst, 0x32) // QoS 1
		dst = append(dst, vbi(n+2)...)
		dst = appendStr(dst, topic)
		dst = append(dst, byte(pid>>8), byte(pid))
	}
	return append(dst, body...)
}

func appendStr(b []byte, s string) []byte {
	return append(append(b, byte(len(s)>>8), byte(len(s))), s...)
}

func vbi(n int) []byte {
	var out []byte
	for {
		d := byte(n % 128)
		n /= 128
		if n > 0 {
			d |= 0x80
		}
		out = append(out, d)
		if n == 0 {
			return out
		}
	}
}

func readRaw(r *bufio.Reader) (byte, []byte, error) {
	h, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	var n, mul int = 0, 1
	for i := 0; i < 4; i++ {
		d, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		n += int(d&0x7F) * mul
		mul *= 128
		if d&0x80 == 0 {
			break
		}
	}
	b := make([]byte, n)
	_, err = io.ReadFull(r, b)
	return h >> 4, b, err
}
