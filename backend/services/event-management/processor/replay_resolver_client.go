// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	nats "github.com/nats-io/nats.go"
)

func ReplayResolver(manager *messaging.NatsManager, instance string) func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
	subject := messaging.ReplayResolveSubject(instance)
	return func(ctx context.Context, request resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
		var result resolvedevent.ReplayResolveResponse
		conn := manager.Conn()
		if conn == nil || !conn.IsConnected() {
			return result, errors.New("replay resolver connection is unavailable")
		}
		body, err := json.Marshal(request)
		if err != nil {
			return result, err
		}
		msg := nats.NewMsg(subject)
		msg.Header.Set(messaging.HeaderReplayMeta, string(body))
		msg.Data = request.Payload
		response, err := conn.RequestMsgWithContext(ctx, msg)
		if err != nil {
			return result, err
		}
		err = json.Unmarshal([]byte(response.Header.Get(messaging.HeaderReplayMeta)), &result)
		result.Resolved = response.Data
		return result, err
	}
}
