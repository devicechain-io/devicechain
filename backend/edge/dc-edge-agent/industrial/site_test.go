// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

// The plan is well formed and the driver is there; only the site's own list says no.
func TestSiteListRefusesAPlan(t *testing.T) {
	s, _ := supervise(t, nil)
	s.drivers[ModbusTCP] = func(context.Context, Source, Dial, Emit) error { return nil }
	judged(t, s, press)
	for _, c := range []struct{ old, new, want string }{
		{`"press7"`, `"press8"`, "sources[0].endpoint is not on the site's list"},
		{`"press7-motor"`, `"press8-motor"`, "sources[0].points[0].child is not on the site's list"},
		{`"address":12`, `"address":9`, "registers that are not on the site's list"},
		{`"address":12`, `"address":20`, "registers that are not on the site's list"},
		{`"address":12,"type":"uint16"`, `"address":19,"type":"int32"`, "registers that are not on the site's list"},
		{`"unit":1`, `"unit":2`, "registers that are not on the site's list"},
		{`"input"`, `"holding"`, "registers that are not on the site's list"},
	} {
		raw := strings.Replace(press, c.old, c.new, 1)
		require.NotEqual(t, press, raw)
		p, err := s.Judge([]byte(raw))
		require.ErrorContains(t, err, c.want, c.new)
		require.Nil(t, p)
	}
}

// controller accepts connections and passes on what it is sent.
func controller(t *testing.T) (address string, accepted chan net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	accepted = make(chan net.Conn, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	return l.Addr().String(), accepted
}

// Only a read of listed registers reaches the equipment. Anything else ends the connection with
// nothing sent.
func TestOnlyAllowedReadsReachEquipment(t *testing.T) {
	address, accepted := controller(t)
	s, _ := supervise(t, nil)
	s.site = site(t, address)
	s.allowFor(time.Hour)
	send := func(frame string) (string, error) {
		b, err := hex.DecodeString(strings.ReplaceAll(frame, " ", ""))
		require.NoError(t, err)
		conn, err := s.dialer(t.Context(), "press7")(t.Context())
		require.NoError(t, err)
		_, refused := conn.Write(b)
		_ = conn.Close() // a refusal has closed it already
		got, err := io.ReadAll(<-accepted)
		require.NoError(t, err)
		return hex.EncodeToString(got), refused
	}
	const good = "0001 0000 0006 01 04 000a 000a"
	got, err := send(good)
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(good, " ", ""), got)
	for name, frame := range map[string]string{
		"write one coil":          "0001 0000 0006 01 05 000a ff00",
		"write one register":      "0001 0000 0006 01 06 000a 0001",
		"write registers":         "0001 0000 0009 01 10 000a 0001 02 0001",
		"mask write":              "0001 0000 0008 01 16 000a 0001 0001",
		"read and write":          "0001 0000 000d 01 17 000a 0001 000a 0001 02 0001",
		"diagnostics":             "0001 0000 0006 01 08 0001 0000",
		"other table":             "0001 0000 0006 01 03 000a 0001",
		"other unit":              "0001 0000 0006 02 04 000a 0001",
		"before the range":        "0001 0000 0006 01 04 0009 0002",
		"past the range":          "0001 0000 0006 01 04 000a 000b",
		"nothing":                 "0001 0000 0006 01 04 000a 0000",
		"other protocol":          "0001 0001 0006 01 04 000a 0001",
		"length that hides bytes": "0001 0000 0002 01 04 000a 0001",
		"a write behind a read":   good + "0002 0000 0006 01 06 000a 0001",
		"half a frame":            "0001 0000 0006 01",
	} {
		got, err := send(frame)
		require.ErrorIs(t, err, ErrNotAllowed, name)
		require.Empty(t, got, name)
	}
	_, err = s.dialer(t.Context(), "press8")(t.Context())
	require.ErrorIs(t, err, ErrNotAllowed)
}

// A driver that is stuck reading, and then tries to reconnect, gets cut off and refused.
func TestNoConnectionOutlivesItsPlan(t *testing.T) {
	address, accepted := controller(t)
	redial := make(chan error, 1)
	s, _ := supervise(t, func(_ context.Context, _ Source, dial Dial, _ Emit) error {
		conn, err := dial(context.Background())
		if err == nil {
			_, _ = conn.Read(make([]byte, 1)) // the controller never answers
			_, err = dial(context.Background())
		}
		redial <- err
		return err
	})
	s.site = site(t, address)
	s.joinWait = 3 * time.Second
	s.Set(judged(t, s, press), time.Hour)
	peer := <-accepted
	s.Set(nil, 0)
	select {
	case <-s.workers:
	default:
		t.Fatal("the worker is still connected")
	}
	require.ErrorIs(t, <-redial, ErrStopped)
	_, err := peer.Read(make([]byte, 1))
	require.Error(t, err)
	require.Empty(t, accepted)
}

func TestStopFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := supervise(t, func(ctx context.Context, _ Source, _ Dial, _ Emit) error {
			<-ctx.Done()
			return nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.Set(judged(t, s, press), time.Hour)
		go s.Watch(ctx)
		require.Empty(t, s.Halted())
		require.NoError(t, os.WriteFile(s.site.StopFile, nil, 0o600))
		_, err := s.dialer(ctx, "press7")(ctx)
		require.ErrorIs(t, err, ErrStopped)
		time.Sleep(1100 * time.Millisecond)
		require.Equal(t, HaltedAtSite, s.Halted())
		require.Nil(t, s.running)
		require.Len(t, s.Changed(), 1)
		s.Renew(time.Hour) // the platform cannot undo it
		require.Equal(t, HaltedAtSite, s.Halted())
		require.NoError(t, os.Remove(s.site.StopFile))
		time.Sleep(1100 * time.Millisecond)
		require.Empty(t, s.Halted())
		require.NotNil(t, s.running)
	})
	require.True(t, Site{StopFile: "a\x00b"}.stopped(), "a stop file that cannot be looked for")
}

// A request past the last register must not come out at the front, even if both ends are listed.
func TestCoveredDoesNotWrap(t *testing.T) {
	unit, zero, last := uint8(1), uint16(0), uint16(65535)
	e := &config.IndustrialEndpoint{Registers: []config.RegisterRange{{Unit: &unit, Table: "input", First: &zero, Last: &last}}}
	require.True(t, covered(e, 1, "input", 65535, 1))
	require.False(t, covered(e, 1, "input", 65535, 2))
}

// The check does not rely on the library to stop using a connection that took part of a frame.
func TestPartOfAFrameEndsTheConnection(t *testing.T) {
	client, server := net.Pipe()
	got := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(server); got <- b }()
	c := &readOnlyConn{Conn: short{client}, endpoint: &site(t, "").Endpoints[0], may: func() error { return nil }, unlink: func() bool { return true }}
	frame := []byte{0, 1, 0, 0, 0, 6, 1, 4, 0, 10, 0, 1}
	_, err := c.Write(frame)
	require.ErrorIs(t, err, io.ErrShortWrite)
	_, err = c.Write(frame)
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.Equal(t, frame[:5], <-got)
}

// Permission is looked up for each request, not only for each connection or once a second.
func TestOpenConnectionNeedsPermissionForEachRequest(t *testing.T) {
	frame := []byte{0, 1, 0, 0, 0, 6, 1, 4, 0, 10, 0, 1}
	for name, end := range map[string]func(*Supervisor, context.CancelFunc){
		"stop file": func(s *Supervisor, _ context.CancelFunc) {
			require.NoError(t, os.WriteFile(s.site.StopFile, nil, 0o600))
		},
		"lease": func(s *Supervisor, _ context.CancelFunc) { s.allowFor(0) },
		"plan":  func(_ *Supervisor, cancel context.CancelFunc) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			address, accepted := controller(t)
			s, _ := supervise(t, nil)
			s.site = site(t, address)
			s.allowFor(time.Hour)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			conn, err := s.dialer(ctx, "press7")(t.Context())
			require.NoError(t, err)
			c := conn.(*readOnlyConn)
			c.unlink() // only the check itself can end it
			_, err = c.Write(frame)
			require.NoError(t, err)
			end(s, cancel)
			_, err = c.Write(frame)
			require.ErrorIs(t, err, ErrStopped)
			got, err := io.ReadAll(<-accepted) // ends because the connection is closed
			require.NoError(t, err)
			require.Equal(t, frame, got)
		})
	}
}
