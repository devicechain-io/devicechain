// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	nats "github.com/nats-io/nats.go"
)

func ReplayResolver(manager *messaging.NatsManager, instance, key string) func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
	subject := messaging.ReplayResolveSubject(instance)
	return func(ctx context.Context, request resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
		var result resolvedevent.ReplayResolveResponse
		conn := manager.Conn()
		if conn == nil || !conn.IsConnected() {
			return result, errors.New("replay resolver connection is unavailable")
		}
		tenant, ok := core.TenantFromContext(ctx)
		if !ok || key == "" {
			return result, errors.New("replay requires a verified tenant and capability key")
		}
		ref := request.Archive
		ref.ExpiresNanos = time.Now().Add(10 * time.Second).UnixNano()
		body, err := json.Marshal(messaging.SignReplayCapability(ref, tenant, key))
		if err != nil {
			return result, err
		}
		msg := nats.NewMsg(subject)
		msg.Header.Set(messaging.HeaderReplayMeta, string(body))
		response, err := conn.RequestMsgWithContext(ctx, msg)
		if err != nil {
			return result, err
		}
		err = json.Unmarshal([]byte(response.Header.Get(messaging.HeaderReplayMeta)), &result)
		result.Resolved = response.Data
		return result, err
	}
}

// ReplayDeviceIDWatermark is read through the dedicated replay connection
// before event-management starts consuming resolved events.
func ReplayDeviceIDWatermark(ctx context.Context, manager *messaging.NatsManager, instance string) (uint64, error) {
	msg := nats.NewMsg(messaging.ReplayResolveSubject(instance))
	msg.Header.Set(messaging.HeaderReplayWatermark, "request")
	reply, err := manager.Conn().RequestMsgWithContext(ctx, msg)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(reply.Header.Get(messaging.HeaderReplayWatermark), 10, 63)
}
