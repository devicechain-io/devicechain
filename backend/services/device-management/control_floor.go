// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/rs/zerolog/log"
)

var controlFloorWriter messaging.MessageWriter
var stopControlFloorRelay func()

func startControlFloorRelay(ctx context.Context, api *model.Api, writer messaging.MessageWriter) (func(), error) {
	if api == nil {
		return nil, errors.New("control-floor relay requires a device-management API")
	}
	if writer == nil {
		return func() {}, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for ctx.Err() == nil {
			err := api.RelayControlFloors(ctx, func(ctx context.Context, floor control.ClaimFloor) error {
				data, err := json.Marshal(floor)
				if err != nil {
					return err
				}
				return writer.WriteMessages(ctx, messaging.Message{Value: data})
			})
			if err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Msg("Committed claim heads remain pending for the next relay")
			}
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}, nil
}
