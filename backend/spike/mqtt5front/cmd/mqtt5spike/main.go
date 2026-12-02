// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command mqtt5spike runs the spike's broker side (serve) and a raw-socket QoS 1 load generator
// (load) that drives the 3.1.1 NATS gateway and the MQTT 5 front end with identical client code.
//
//	mqtt5spike serve -dir /tmp/js -mqtt 1883 -front 127.0.0.1:1884 [-open]
//	mqtt5spike load -addr 127.0.0.1:1884 -proto 5 -clients 100 -window 16 -rate 0 -duration 30s -serverpid N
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

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-mqtt5-frontend/frontend"
	"github.com/devicechain-io/dc-mqtt5-frontend/rig"
	"github.com/nats-io/nats.go"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: mqtt5spike serve|load [flags]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "load":
		load(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "usage: mqtt5spike serve|load [flags]")
		os.Exit(2)
	}
}

// benchApi authenticates any access token "tok-<device>" as <device>: the bench measures the data
// path, not the credential store (the E2E test runs the real model).
type benchApi struct{ model.DeviceManagementApi }

func (benchApi) AuthenticateDeviceConnect(_ context.Context, p *model.PresentedCredential, _ time.Time) (*model.Device, error) {
	tok, ok := strings.CutPrefix(p.CredentialId, "tok-")
	if !ok {
		return nil, model.ErrCredentialSecretMismatch
	}
	d := &model.Device{}
	d.Token = tok
	return d, nil
}

// openAuth admits everyone to everything: for running a protocol conformance suite against the
// codec and state machine, which connects anonymously to arbitrary topics. NEVER a production mode.
type openAuth struct{}

func (openAuth) Authorize(context.Context, string, []byte, string) (*frontend.Grant, error) {
	return &frontend.Grant{Pub: []string{">"}, Sub: []string{">"}}, nil
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dir := fs.String("dir", "/tmp/mqtt5spike", "JetStream store dir")
	mqttPort := fs.Int("mqtt", 1883, "3.1.1 NATS gateway port")
	natsPort := fs.Int("nats", 4222, "NATS client port")
	front := fs.String("front", "127.0.0.1:1884", "MQTT 5 harness loopback listen address")
	open := fs.Bool("open", false, "admit any client to any topic (conformance runs only)")
	recvMax := fs.Int("receive-max", 256, "front-end Receive Maximum")
	failClosed := fs.Bool("failclosed", false, "declare the gateway's $MQTT_msgs store fail-closed, as mqttFailClosed does")
	_ = fs.Parse(args)
	host, _, err := net.SplitHostPort(*front)
	must(err)
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		must(fmt.Errorf("MQTT 5 harness requires a loopback listen address"))
	}
	if *recvMax < 1 || *recvMax > 256 {
		must(fmt.Errorf("receive-max must be between 1 and 256"))
	}
	_ = os.MkdirAll(*dir, 0o755)
	b, err := rig.Start(rig.Options{Dir: *dir, MQTTPort: *mqttPort, ClientPort: *natsPort}, benchApi{})
	must(err)
	defer b.Close()
	capture, err := b.CaptureStream(4 << 30)
	must(err)
	if *failClosed {
		// The gateway's message store declared the way event-sources declares it with
		// infrastructure.nats.mqttFailClosed on: interest retention held by the platform durables,
		// discard new, bounded. Declared before any MQTT client connects, so the gateway keeps it.
		js, err := b.Service.JetStream()
		must(err)
		_, err = js.AddStream(&nats.StreamConfig{Name: messaging.MqttMessageStore, Subjects: []string{"$MQTT.msgs.>"},
			Storage: nats.FileStorage, Retention: nats.InterestPolicy, Discard: nats.DiscardNew, MaxBytes: 8 << 30})
		must(err)
		for _, d := range messaging.MqttFailClosedDurables(rig.Instance) {
			_, err = js.AddConsumer(messaging.MqttMessageStore, messaging.MqttFailClosedConsumerConfig(d, 1))
			must(err)
		}
	}
	if *open {
		// Capture every plain topic a conformance suite uses, so QoS 1 PUBACKs still follow a store.
		js, err := b.Service.JetStream()
		must(err)
		_, err = js.AddStream(&nats.StreamConfig{Name: "conformance", Subjects: []string{"TopicA", "TopicA.>", "Topic.>", "client_test5.>", "test.>"},
			Storage: nats.FileStorage, MaxBytes: 1 << 30})
		if err != nil {
			fmt.Fprintln(os.Stderr, "conformance capture stream:", err)
		}
	}
	fnc, err := b.FrontendConn()
	must(err)
	defer fnc.Close()
	var auth frontend.Authorizer = b.Authorizer(fnc)
	if *open {
		auth = openAuth{}
	}
	cfg := frontend.DefaultConfig()
	cfg.ReceiveMaximum = uint16(*recvMax)
	srv, err := frontend.New(cfg, fnc, auth)
	must(err)
	ln, err := net.Listen("tcp", *front)
	must(err)
	go func() { _ = srv.Serve(ln) }()
	fmt.Printf("ready pid=%d gateway=:%d front=%s capture=%s open=%v\n", os.Getpid(), *mqttPort, *front, capture, *open)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-sig:
			srv.Close()
			return
		case <-t.C:
			st := &srv.Stats
			fmt.Printf("stats connects=%d refused=%d pub1=%d acked=%d ackFailed=%d denied=%d downlinkTooLarge=%d downlinkQueueFull=%d\n",
				st.Connects.Load(), st.Refused.Load(), st.Published1.Load(), st.Acked.Load(),
				st.AckFailed.Load(), st.Denied.Load(), st.DownlinkTooLarge.Load(), st.DownlinkQueueFull.Load())
		}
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
	Acked       int64   `json:"acked"`
	NonZeroRC   int64   `json:"nonZeroRC"`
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
	clients := fs.Int("clients", 100, "connections (devices dev-0..N-1)")
	window := fs.Int("window", 16, "QoS 1 PUBLISHes in flight per connection")
	rate := fs.Int("rate", 0, "total target msgs/s (0 = as fast as the window allows)")
	payload := fs.Int("payload", 200, "payload bytes")
	dur := fs.Duration("duration", 30*time.Second, "measured duration")
	warm := fs.Duration("warmup", 5*time.Second, "unmeasured warmup")
	pid := fs.Int("serverpid", 0, "server pid to sample CPU from /proc")
	tenant := fs.String("tenant", "acme", "tenant")
	_ = fs.Parse(args)

	body := []byte(`{"readings":[{"name":"t","value":1}],"pad":"` + strings.Repeat("x", max(0, *payload-40)) + `"}`)
	var acked, nonzero, cfail atomic.Int64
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
			topic := fmt.Sprintf("%s/%s/devices/%s/events", rig.Instance, *tenant, dev)
			perClient := 0.0
			if *rate > 0 {
				perClient = float64(*rate) / float64(*clients)
			}
			err := runClient(*addr, byte(*proto), *tenant+":tok-"+dev, rig.ClientID(*tenant, dev), topic, body, *window,
				perClient, stop, ready, func(d time.Duration, rc byte) {
					if !measuring.Load() {
						return
					}
					acked.Add(1)
					if rc != 0 {
						nonzero.Add(1)
					}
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
		Seconds: secs, Acked: acked.Load(), NonZeroRC: nonzero.Load(), ConnectFail: cfail.Load(),
		Rate: float64(acked.Load()) / secs, P50ms: q(0.50), P99ms: q(0.99), P999ms: q(0.999)}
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
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+2:])
	ut, _ := strconv.ParseFloat(f[11], 64)
	st, _ := strconv.ParseFloat(f[12], 64)
	return (ut + st) / 100 // USER_HZ
}

func runClient(addr string, proto byte, user, clientID, topic string, body []byte, window int, rate float64,
	stop <-chan struct{}, ready chan<- struct{}, record func(time.Duration, byte)) error {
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
		for {
			typ, b, err := readRaw(br)
			if err != nil {
				return
			}
			if typ == 4 && len(b) >= 2 {
				pid := binary.BigEndian.Uint16(b)
				rc := byte(0)
				if proto == 5 && len(b) >= 3 {
					rc = b[2]
				}
				record(time.Duration(time.Now().UnixNano()-atomic.LoadInt64(&sent[pid])), rc)
				<-slots
			}
		}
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
			_ = nc.Close()
			<-done
			return nil
		case <-done:
			return io.ErrUnexpectedEOF
		case slots <- struct{}{}:
		}
		if interval > 0 {
			next = next.Add(interval)
			if d := time.Until(next); d > 0 {
				time.Sleep(d)
			}
		}
		pid++
		if pid == 0 {
			pid = 1
		}
		pkt = publishPacket(pkt[:0], proto, topic, pid, body)
		atomic.StoreInt64(&sent[pid], time.Now().UnixNano())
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

func publishPacket(dst []byte, proto byte, topic string, pid uint16, body []byte) []byte {
	n := 2 + len(topic) + 2 + len(body)
	if proto == 5 {
		n++
	}
	dst = append(dst, 0x32)
	dst = append(dst, vbi(n)...)
	dst = appendStr(dst, topic)
	dst = append(dst, byte(pid>>8), byte(pid))
	if proto == 5 {
		dst = append(dst, 0)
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
