// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"time"

	nats "github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/core"
)

// GatewayCommandsWildcard is the pattern over every gateway's commands subjects in an instance,
// which the one area that sends commands through a gateway is granted to publish.
func GatewayCommandsWildcard(instanceId string) string {
	return GatewayDeviceSubject(instanceId, "*", "*", "*", SegmentCommands)
}

// GatewayResponsesWildcard is the pattern over every answer a gateway sends for a child.
func GatewayResponsesWildcard(instanceId string) string {
	return GatewayDeviceSubject(instanceId, "*", "*", "*", SegmentResponses)
}

// ErrGatewayNotListening says that no session took a command: the gateway is not connected, or it
// does not carry commands. Nothing was sent. It is an ErrDevicePublishUnavailable.
var ErrGatewayNotListening = fmt.Errorf("the gateway is not listening for commands: %w", ErrDevicePublishUnavailable)

// GatewayCommandPublisher sends a command for a child on its gateway's own namespace.
type GatewayCommandPublisher struct {
	conn       func() *nats.Conn
	instanceId string
}

// NewGatewayCommandPublisher builds a publisher. conn is read at publish time, because the
// connection is replaced on a reconnect and the publisher is built before it exists.
func NewGatewayCommandPublisher(conn func() *nats.Conn, instanceId string) *GatewayCommandPublisher {
	return &GatewayCommandPublisher{conn: conn, instanceId: instanceId}
}

// gatewayCommandTimeout bounds the broker round trip of one command.
const gatewayCommandTimeout = 5 * time.Second

// PublishGatewayCommand sends body, the command envelope for child, to gateway.
//
// 🔑 THE BROKER SAYS WHETHER ANYBODY IS LISTENING, AND THAT IS THE GATE. The publish carries a
// reply subject, so a broker with no subscriber on the command subject answers "no responders"
// at once, ahead of the PONG that ends the flush. A gateway subscribes only while it is connected
// AND carries commands, so this one answer covers an offline agent, one with commands off and one
// whose recorded presence is stale. It returns an error matching ErrDevicePublishUnavailable when
// nothing was sent; any other error leaves the outcome unknown.
func (p *GatewayCommandPublisher) PublishGatewayCommand(ctx context.Context, tenant, gateway, child string, body []byte) error {
	for _, token := range []string{tenant, gateway, child} {
		if err := core.ValidateToken(token); err != nil {
			return errors.Join(ErrDevicePublishUnavailable, fmt.Errorf("refusing a gateway command subject: %w", err))
		}
	}
	nc := p.conn()
	if nc == nil || !nc.IsConnected() {
		return ErrDevicePublishUnavailable
	}
	reply := nc.NewInbox()
	//subconfirm:ok the same connection publishes, so the broker reads the SUB first
	sub, err := nc.SubscribeSync(reply)
	if err != nil {
		return errors.Join(ErrDevicePublishUnavailable, err)
	}
	defer func() { _ = sub.Unsubscribe() }()
	if err := nc.PublishRequest(GatewayDeviceSubject(p.instanceId, tenant, gateway, child, SegmentCommands), reply, body); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, gatewayCommandTimeout)
	defer cancel()
	if err := nc.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("the broker did not confirm the gateway command: %w", err)
	}
	if n, _, err := sub.Pending(); err != nil || n == 0 {
		return err
	}
	if _, err := sub.NextMsg(time.Second); errors.Is(err, nats.ErrNoResponders) {
		return ErrGatewayNotListening
	}
	return nil
}

// gatewayResponseTimeout bounds the handling of one message, so a stalled store cannot hold the
// subscription for ever.
const gatewayResponseTimeout = 10 * time.Second

// SubscribeGatewayResponses hands every answer a gateway sends for a child to handle, once across
// the replicas of area. Nothing stores an answer that no replica was there to take: the gateway
// keeps it, and gives it again when the command is repeated.
func SubscribeGatewayResponses(nc *nats.Conn, instanceId, area string,
	handle func(ctx context.Context, subject string, body []byte)) error {
	return subscribeOnce(nc, GatewayResponsesWildcard(instanceId), area+"-gateway-responses", handle)
}

// DeviceReportsWildcard is the pattern over every report a device sends about itself.
func DeviceReportsWildcard(instanceId string) string {
	return DeviceScopedSubject(instanceId, "*", SubjectDeviceReports, "*")
}

// SubscribeDeviceReports hands every device's report to handle as it passes, once across the
// replicas of area. It is a hint only: the report's own readers take it from the stream.
func SubscribeDeviceReports(nc *nats.Conn, instanceId, area string,
	handle func(ctx context.Context, subject string, body []byte)) error {
	return subscribeOnce(nc, DeviceReportsWildcard(instanceId), area+"-device-reports", handle)
}

func subscribeOnce(nc *nats.Conn, subject, queue string, handle func(ctx context.Context, subject string, body []byte)) error {
	_, err := QueueSubscribeSynced(nc, subject, queue, func(m *nats.Msg) {
		ctx, cancel := context.WithTimeout(context.Background(), gatewayResponseTimeout)
		defer cancel()
		handle(ctx, m.Subject, m.Data)
	})
	return err
}
