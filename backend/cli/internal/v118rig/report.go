// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

// publishReport sends a resolved measurement with the owners it had before the
// transfer. The timestamp and incarnation belong to the historical report.
func publishReport() error {
	var r struct {
		URL, User, Password, CA, ServerName string
		Instance, Tenant, Device, OldOwner  string
		Incarnation                         uint64
		At                                  time.Time
	}
	if err := json.NewDecoder(os.Stdin).Decode(&r); err != nil {
		return err
	}
	if r.Incarnation == 0 || r.At.IsZero() || r.OldOwner == "" {
		return errors.New("missing historical report identity")
	}
	opts := []nats.Option{nats.UserInfo(r.User, r.Password), nats.Timeout(5 * time.Second),
		nats.CustomInboxPrefix(messaging.InboxPrefix("device-management"))}
	if r.CA != "" {
		opts = append(opts, nats.Secure(&tls.Config{ServerName: r.ServerName, MinVersion: tls.VersionTLS12}), nats.RootCAs(r.CA))
	}
	nc, err := nats.Connect(r.URL, opts...)
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := nc.JetStream(nats.MaxWait(5 * time.Second))
	if err != nil {
		return err
	}
	anchor := resolvedevent.ResolvedAnchor{AnchorType: "customer", AnchorToken: r.OldOwner, RelationshipId: 1}
	sample := resolvedevent.ResolvedMeasurementsEntry{
		OccurredTime: r.At,
		Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "v118-reading", Value: "731.25"}},
	}
	data, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source:            "v118-rehearsal",
		SourceDeviceToken: r.Device,
		DeviceIncarnation: r.Incarnation,
		EventType:         eventtype.Measurement,
		OccurredTime:      r.At,
		ProcessedTime:     r.At,
		Anchors:           []resolvedevent.ResolvedAnchor{anchor},
		Payload:           &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{sample}},
	})
	if err != nil {
		return err
	}
	_, err = js.Publish(messaging.ConcreteSubjectFor(r.Instance, r.Tenant, streams.ResolvedEvents, r.Device), data)
	return err
}
