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
	"github.com/devicechain-io/dc-microservice/svcclient"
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
			handoffIncarnationCheck(peer))
	}()
	return nil
}

// handoffIncarnationCheck is the worker's tenant-incarnation check: user-management's
// answer, classified by checkHandoffIncarnation. It is the callback RunHandoff is given, so
// a test of it is a test of what production settles.
func handoffIncarnationCheck(peer svcclient.Seam) func(context.Context, string, time.Time) error {
	return func(ctx context.Context, tenant string, recorded time.Time) error {
		current, err := governance.ReadTenantIncarnation(ctx, peer, tenant)
		return checkHandoffIncarnation(recorded, current, err)
	}
}

// checkHandoffIncarnation classifies a tenant-incarnation lookup for one queued record.
// Only two answers are definite enough to drop the record (frontend.ErrStaleTenantIncarnation):
// user-management says the tenant is unknown or purging, or its active incarnation is
// LATER than the record's, so the record was accepted for a tenant since recreated. A
// lookup that failed, an incomplete answer, or a current incarnation EARLIER than the
// record's (which no recreation can produce) leaves the record queued.
func checkHandoffIncarnation(recorded, current time.Time, err error) error {
	switch {
	case errors.Is(err, governance.ErrUnrecognizedTenantLifecycle):
		return err // no active incarnation, but not a known deletion: never settle on it
	case errors.Is(err, governance.ErrNoTenantIncarnation):
		return fmt.Errorf("%w: %w", frontend.ErrStaleTenantIncarnation, err)
	case err != nil:
		return err
	case current.Equal(recorded):
		return nil
	case current.After(recorded):
		return fmt.Errorf("%w: the tenant was recreated after the publish was accepted", frontend.ErrStaleTenantIncarnation)
	default:
		return errors.New("queued MQTT 5 publish names a tenant incarnation later than the current one")
	}
}
