// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	sppb "github.com/devicechain-io/dc-sparkplug-ingest/proto"
)

type testCommandPermit func(func(time.Time) error) error

func (p testCommandPermit) Consume(send func(time.Time) error) error { return p(send) }

func TestCommandBeginAfterFinalTableCheck(t *testing.T) {
	c, mqttClient, _ := bornClient(t, enabledCommands())
	ref, err := c.LookupMetric(wireNodeT, "Setpoint")
	require.NoError(t, err)
	beginCalls := 0
	begin := func(w CommandWire) (CommandPermit, error) {
		beginCalls++
		assert.Equal(t, uint64(77), *w.Alias)
		return testCommandPermit(func(send func(time.Time) error) error { return send(time.Now().Add(time.Second)) }), nil
	}
	_, err = c.PublishMetric(context.Background(), ref, 5, func(CommandWire) error {
		remapCommandAlias(t, c)
		return nil
	}, begin)
	require.ErrorIs(t, err, ErrTableMoved)
	require.Zero(t, beginCalls)
	require.Empty(t, mqttClient.sentTo(ref.Target.Topic()))

	wire, err := c.PublishMetric(context.Background(), ref, 5, func(CommandWire) error { return nil }, begin)
	require.NoError(t, err)
	require.Equal(t, 1, beginCalls)
	sent := mqttClient.sentTo(ref.Target.Topic())
	require.Len(t, sent, 1)
	hash := sha256.Sum256(sent[0].payload)
	assert.Equal(t, hex.EncodeToString(hash[:]), wire.SHA256)
}

func TestGuardedCommandRechecksAfterBegin(t *testing.T) {
	for _, name := range []string{"alias moved", "session replaced", "term ended", "budget exhausted"} {
		t.Run(name, func(t *testing.T) {
			c, mqttClient, _ := bornClient(t, enabledCommands())
			ref, err := c.LookupMetric(wireNodeT, "Setpoint")
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			replacement := newFakeClient()
			_, err = c.PublishMetric(ctx, ref, 5, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
				remaining := time.Second
				switch name {
				case "alias moved":
					remapCommandAlias(t, c)
				case "session replaced":
					c.setSessionIfLive(ctx, replacement, 2000)
				case "term ended":
					cancel()
				case "budget exhausted":
					remaining = 0
				}
				return testCommandPermit(func(send func(time.Time) error) error { return send(time.Now().Add(remaining)) }), nil
			})
			require.Error(t, err)
			assert.Empty(t, mqttClient.sentTo(ref.Target.Topic()))
			assert.Empty(t, replacement.sentTo(ref.Target.Topic()))
		})
	}
}

func TestGuardedRebirthRequiresBegin(t *testing.T) {
	c, mqttClient, _ := bornClient(t, enabledCommands())
	refused := errors.New("gate sealed")
	_, err := c.PublishRebirth(context.Background(), wireDevT, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
		return nil, refused
	})
	assert.ErrorIs(t, err, refused)
	assert.Empty(t, mqttClient.sentTo(wireNodeT.Topic()))
}

func TestGuardedPublishDoesNotRetryLostAcknowledgement(t *testing.T) {
	c, mqttClient, _ := bornClient(t, enabledCommands())
	mqttClient.pubErr = errors.New("publish acknowledgement lost")
	ref, err := c.LookupMetric(wireNodeT, "Setpoint")
	require.NoError(t, err)
	_, err = c.PublishMetric(context.Background(), ref, 5, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
		return testCommandPermit(func(send func(time.Time) error) error { return send(time.Now().Add(time.Second)) }), nil
	})
	var unknown *PublishIndeterminateError
	require.ErrorAs(t, err, &unknown)
	assert.Len(t, mqttClient.sentTo(ref.Target.Topic()), 1)
}

// A right works for one call inside Consume, and never after it.
func TestGuardedPublishRefusesASecondOrLateCallback(t *testing.T) {
	for _, use := range []bool{true, false} {
		c, mqttClient, _ := bornClient(t, enabledCommands())
		ref, err := c.LookupMetric(wireNodeT, "Setpoint")
		require.NoError(t, err)
		var kept func(time.Time) error
		_, err = c.PublishMetric(context.Background(), ref, 5, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
			return testCommandPermit(func(send func(time.Time) error) error {
				kept = send
				if !use {
					return errors.New("authorization expired")
				}
				require.NoError(t, send(time.Now().Add(time.Second)))
				require.ErrorIs(t, send(time.Now().Add(time.Second)), ErrCommandAuthorization)
				return nil
			}), nil
		})
		want := 0
		if use {
			require.NoError(t, err)
			want = 1
		} else {
			require.ErrorIs(t, err, ErrCommandAuthorization)
		}
		require.ErrorIs(t, kept(time.Now().Add(time.Second)), ErrCommandAuthorization)
		assert.Len(t, mqttClient.sentTo(ref.Target.Topic()), want)
	}
}

func remapCommandAlias(t *testing.T, c *Client) {
	t.Helper()
	c.onMessage(nil, fakeMessage{topic: wireNBirth, payload: encodeT(t, &sppb.Payload{Seq: proto.Uint64(0), Metrics: []*sppb.Payload_Metric{
		bdSeqM(8),
		{Name: proto.String("Setpoint"), Alias: proto.Uint64(77), Datatype: proto.Uint32(datatypeInt8), Value: &sppb.Payload_Metric_IntValue{IntValue: 1}},
	}})})
}

// A guarded rebirth passes its last check, then waits on the session tracker's
// lock to mark the rebirth. If its start deadline passes during that wait it
// publishes nothing: the deadline is checked again after the lock, at the last
// point before the publish this process controls.
func TestGuardedCommandStartDeadlineHoldsAfterTheSessionLock(t *testing.T) {
	c, mqttClient, _ := bornClient(t, enabledCommands())
	ref, err := c.LookupMetric(wireNodeT, "Setpoint")
	require.NoError(t, err)
	node := CommandTarget{Group: ref.Target.Group, Node: ref.Target.Node}
	const budget = 100 * time.Millisecond
	_, err = c.PublishRebirth(context.Background(), node, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
		return testCommandPermit(func(send func(time.Time) error) error {
			c.sessions.mu.Lock() // a rebirth answer holds the tracker past the deadline
			time.AfterFunc(4*budget, c.sessions.mu.Unlock)
			return send(time.Now().Add(budget))
		}), nil
	})
	require.ErrorIs(t, err, ErrCommandAuthorization)
	require.Empty(t, mqttClient.sentTo(node.Topic()), "published after the start deadline")
}

// A guarded rebirth is recorded against the BIRTH the node had when it was asked for. If a newer
// BIRTH lands before the bytes go out, the rebirth is stale and publishes nothing.
func TestGuardedRebirthRefusesANewerBirth(t *testing.T) {
	c, mqttClient, _ := bornClient(t, enabledCommands())
	node := CommandTarget{Group: wireNodeT.Group, Node: wireNodeT.Node}
	before := len(mqttClient.sentTo(node.Topic()))
	_, err := c.PublishRebirth(context.Background(), node, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
		remapCommandAlias(t, c) // the node re-births while the command is being authorized
		return testCommandPermit(func(send func(time.Time) error) error {
			return send(time.Now().Add(time.Second))
		}), nil
	})
	require.ErrorIs(t, err, ErrTableMoved)
	assert.Len(t, mqttClient.sentTo(node.Topic()), before, "a stale rebirth was published")
}

// A guarded rebirth against the BIRTH that is still current is sent exactly once.
func TestGuardedRebirthSendsAgainstTheCurrentBirth(t *testing.T) {
	c, mqttClient, _ := bornClient(t, enabledCommands())
	node := CommandTarget{Group: wireNodeT.Group, Node: wireNodeT.Node}
	before := len(mqttClient.sentTo(node.Topic()))
	_, err := c.PublishRebirth(context.Background(), node, func(CommandWire) error { return nil }, func(CommandWire) (CommandPermit, error) {
		return testCommandPermit(func(send func(time.Time) error) error {
			return send(time.Now().Add(time.Second))
		}), nil
	})
	require.NoError(t, err)
	assert.Len(t, mqttClient.sentTo(node.Topic()), before+1)
}
