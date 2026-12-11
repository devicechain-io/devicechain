// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/nats-io/nats.go"
)

var stopMQTT5Handoff func()

func startMQTT5Handoff() error {
	generation, password := os.Getenv("DC_MQTT5_PREVIEW_GENERATION"), os.Getenv("DC_MQTT5_WORKER_PASSWORD")
	appPassword := os.Getenv("DC_MQTT5_HANDOFF_APP_PASSWORD")
	if generation == "" && password == "" && appPassword == "" {
		return nil
	}
	if password == "" || appPassword == "" || messaging.CheckMQTT5Generation(generation) != nil {
		return errors.New("MQTT 5 handoff requires DC_MQTT5_PREVIEW_GENERATION, DC_MQTT5_WORKER_PASSWORD and DC_MQTT5_HANDOFF_APP_PASSWORD")
	}
	peer, err := servicePeers.UserManagement(auth.TenantRead)
	if err != nil {
		return err
	}
	cfg := Microservice.InstanceConfiguration.Infrastructure.Nats
	tlsConfig, err := cfg.TLSConfig(cfg.Hostname)
	if err != nil {
		return err
	}
	opts := []nats.Option{nats.MaxReconnects(-1), nats.ReconnectBufSize(-1)}
	if tlsConfig != nil {
		opts = append(opts, nats.Secure(tlsConfig))
	}
	broker := NatsManager.NatsUrl()
	if strings.Contains(broker, "@") {
		return errors.New("MQTT 5 handoff requires a broker address without embedded user credentials")
	}
	dial := func(user, password, principal string) (*nats.Conn, error) {
		return nats.Connect(broker, append(opts, nats.UserInfo(user, password), nats.Name(principal),
			nats.CustomInboxPrefix(messaging.InboxPrefix(principal)))...)
	}
	preview, err := dial(natsauth.MQTT5PreviewWorkerUser, password, messaging.MQTT5WorkerPrincipal)
	if err != nil {
		return fmt.Errorf("connecting the MQTT 5 handoff worker: %w", err)
	}
	src, err := preview.JetStream()
	if err != nil {
		preview.Close()
		return err
	}
	app, err := dial(natsauth.MQTT5HandoffAPPUser, appPassword, natsauth.MQTT5HandoffAPPPrincipal)
	if err != nil {
		preview.Close()
		return fmt.Errorf("connecting the MQTT 5 handoff APP publisher: %w", err)
	}
	dst, err := app.JetStream()
	if err != nil {
		preview.Close()
		app.Close()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	stopMQTT5Handoff = func() {
		cancel()
		preview.Close()
		app.Close()
		<-stopped
	}
	go func() {
		defer close(stopped)
		frontend.RunHandoff(ctx, src, dst, Microservice.InstanceId, generation, cfg.MqttDeviceUplinks,
			func(ctx context.Context, tenant string, recorded time.Time) error {
				current, err := governance.ReadTenantIncarnation(ctx, peer, tenant)
				if err != nil {
					return err
				}
				if !current.Equal(recorded) {
					return errors.New("queued MQTT 5 publish belongs to a previous tenant incarnation")
				}
				return nil
			})
	}()
	return nil
}
