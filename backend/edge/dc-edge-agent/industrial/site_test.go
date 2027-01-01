// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
)

func site(t *testing.T, address string) Site {
	t.Helper()
	unit, first, last := uint8(1), uint16(10), uint16(19)
	return Site{StopFile: filepath.Join(t.TempDir(), "stop"), Endpoints: []config.IndustrialEndpoint{{
		Name: "press7", Driver: ModbusTCP, Address: address, Children: []string{"press7-motor", "press7-pump"},
		Registers: []config.RegisterRange{{Unit: &unit, Table: "input", First: &first, Last: &last}},
	}}}
}

// The plan is well formed and the driver is there; only the site's own list says no.
func TestSiteListRefusesAPlan(t *testing.T) {
	drivers := map[string]Driver{ModbusTCP: func(context.Context, Source, Dial, Emit) error { return nil }}
	judge := func(raw string) error {
		p, err := Parse([]byte(raw), "gw1", drivers)
		require.NoError(t, err)
		return site(t, "127.0.0.1:1").allows(p)
	}
	require.NoError(t, judge(press))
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
		require.ErrorContains(t, judge(raw), c.want, c.new)
	}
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

// short is a wire that takes part of a frame and calls it done.
type short struct{ net.Conn }

func (c short) Write(b []byte) (int, error) { return c.Conn.Write(b[:5]) }
