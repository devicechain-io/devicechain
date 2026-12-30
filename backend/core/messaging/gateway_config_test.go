// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
)

func TestGatewayDesiredSubjectBindsChildAndTenant(t *testing.T) {
	const own = "i.t.gateways.g.devices.c.desired"
	require.Equal(t, own, GatewayDesiredSubject("i", "t", "g", "c"))
	require.True(t, MatchesGatewayDesiredSubject(own, "i", "t", "g", "c"))
	for _, subject := range []string{
		"i.t.gateways.g.devices.sibling.desired",
		"i.other.gateways.g.devices.c.desired",
		"i.t.gateways.other.devices.c.desired",
		"other.t.gateways.g.devices.c.desired",
		"i.t.gateways.g.devices.c.reports",
		own + ".extra",
	} {
		require.False(t, MatchesGatewayDesiredSubject(subject, "i", "t", "g", "c"), subject)
	}
	require.False(t, MatchesGatewayDesiredSubject("i.t.gateways.g.devices.*.desired", "i", "t", "g", "*"))
}

func TestGatewayReportSubject(t *testing.T) {
	const own = "i.t.gateways.g.devices.c.reports"
	require.Equal(t, own, GatewayReportsSubject("i", "t", "g", "c"))
	tenant, gateway, child, ok := ParseGatewayReportSubject("i", own)
	require.True(t, ok)
	require.Equal(t, []string{"t", "g", "c"}, []string{tenant, gateway, child})
	for _, subject := range []string{
		"other.t.gateways.g.devices.c.reports", "i.t.gateways.g.devices.c.desired",
		"i.*.gateways.g.devices.c.reports", "i.t.gateways..devices.c.reports",
		"i.t.gateways.g.devices.+.reports", "i.t.gateways.g.devices.g.reports",
		"i.t.device-reports.c", own + ".extra",
	} {
		_, _, _, ok := ParseGatewayReportSubject("i", subject)
		require.False(t, ok, subject)
	}
}

func TestGatewayReportsQueue(t *testing.T) {
	url := evictRig(t)
	pub := evictConn(t, url)
	got := make(chan string, 4)
	for range 2 {
		require.NoError(t, SubscribeGatewayReports(evictConn(t, url), "i", "device-management",
			func(_ context.Context, subject string, _ []byte) { got <- subject }))
	}
	require.NoError(t, pub.Publish("i.t.device-reports.c", nil))
	require.NoError(t, pub.Publish("i.t.gateways.g.devices.c.desired", nil))
	for _, tenant := range []string{"t", "other"} {
		subject := GatewayReportsSubject("i", tenant, "g", "c")
		require.NoError(t, pub.Publish(subject, nil))
		require.NoError(t, pub.Flush())
		select {
		case s := <-got:
			require.Equal(t, subject, s)
		case <-time.After(time.Second):
			t.Fatal("missing child report")
		}
	}
}

func TestGatewayDesiredCaptureIsAdditive(t *testing.T) {
	require.Equal(t, []string{"i.*.device-desired.*"}, StreamSubjects("i", streams.DeviceDesired))
	require.Equal(t, []string{"i.*.gateways.*.devices.*.desired"}, StreamSubjects("i", streams.GatewayDesired))
}

func TestGatewayDesiredPurge(t *testing.T) {
	nc, js := purgeRig(t)
	name := seedStream(t, js, streams.GatewayDesired, purgeBystander)
	for _, child := range []string{"a", "b"} {
		subject := GatewayDesiredSubject(purgeInstance, purgeVictim, "gw-"+child, child)
		_, err := js.Publish(subject, []byte(child))
		require.NoError(t, err)
	}
	res, err := PurgeTenant(t.Context(), nc, purgeInstance, purgeVictim, nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, res.PerStream[name])
	require.EqualValues(t, 1, streamMsgs(t, js, name))
	left, err := js.GetMsg(name, 1)
	require.NoError(t, err)
	require.Contains(t, left.Subject, "."+purgeBystander+".")
}

func TestGatewayDesiredTracked(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "device-management", streams.GatewayDesired)
	ctx := orderedCtx()
	msg := Message{Value: []byte("revision")}
	conn := awaitDeviceConn(t, w)
	require.Negative(t, conn.Opts.ReconnectBufSize)
	require.Error(t, w.WriteMessages(ctx, msg))
	require.Error(t, w.WriteToDevice(ctx, "child", msg))
	_, refused, err := WriteTracked(ctx, w, "child", msg)
	require.Error(t, err)
	require.True(t, refused)
	direct, err := m.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	require.Same(t, conn, awaitDeviceConn(t, direct))
	_, refused, err = WriteGatewayDesiredTracked(ctx, direct, "gw", "child", msg)
	require.Error(t, err)
	require.True(t, refused)
	for _, route := range [][2]string{{"gw", "gw"}, {"*", "child"}, {"gw", "a.b"}, {"", "child"}, {"gw", ">"}} {
		_, refused, err := WriteGatewayDesiredTracked(ctx, w, route[0], route[1], msg)
		require.Error(t, err)
		require.True(t, refused)
	}
	for _, bad := range []context.Context{t.Context(), core.WithTenant(t.Context(), "bad.*")} {
		_, refused, err := WriteGatewayDesiredTracked(bad, w, "gw", "child", msg)
		require.Error(t, err)
		require.True(t, refused)
	}
	name := StreamName(m.Microservice.InstanceId, streams.GatewayDesired)
	require.Zero(t, streamMsgs(t, m.js, name))
	barrier, refused, err := WriteGatewayDesiredTracked(ctx, w, "gw", "child", msg)
	require.NoError(t, err)
	require.False(t, refused)
	require.Equal(t, DevicePublishBarrier(w), barrier)
	require.EqualValues(t, 1, streamMsgs(t, m.js, name))
	stored, err := m.js.GetMsg(name, 1)
	require.NoError(t, err)
	require.Equal(t, m.Microservice.InstanceId+"."+orderedTenant+".gateways.gw.devices.child.desired", stored.Subject)
	require.Equal(t, msg.Value, stored.Data)
}

func TestGatewayDesiredLostAck(t *testing.T) {
	m, w, _, peer := publisherBehindProxy(t, "device-management", streams.GatewayDesired)
	instance := m.Microservice.InstanceId
	name := StreamName(instance, streams.GatewayDesired)
	// Keep JetStream storage and suppress just the acknowledgement.
	info, err := m.js.StreamInfo(name)
	require.NoError(t, err)
	info.Config.NoAck = true
	_, err = m.js.UpdateStream(&info.Config)
	require.NoError(t, err)
	subject := GatewayDesiredSubject(instance, orderedTenant, "gw", "child")
	ctx, cancel := context.WithTimeout(orderedCtx(), time.Second)
	defer cancel()
	barrier, notSent, err := WriteGatewayDesiredTracked(ctx, w, "gw", "child", Message{Value: []byte("exact")})
	require.Error(t, err, "a missing PubAck cannot confirm delivery")
	require.False(t, notSent, "the attempt may have reached the broker")
	require.Equal(t, DevicePublishBarrier(w), barrier)
	js, err := testJetStream(peer)
	require.NoError(t, err)
	stored, err := js.GetLastMsg(name, subject)
	require.NoError(t, err)
	require.Equal(t, "exact", string(stored.Data))
	require.EqualValues(t, 1, streamMsgs(t, js, name))
}
