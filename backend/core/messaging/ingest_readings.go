// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/eventlimit"
	nats "github.com/nats-io/nats.go"
)

func IngestReadingAdmissionSubject(instance string) string {
	return instance + ".internal.ingest.readings"
}

func RequestsIngestReadingAdmission(area string) bool {
	return slices.Contains([]string{"event-sources", "lwm2m-ingest", "sparkplug-ingest"}, area)
}

type ingestReadingRequest struct {
	Tenant   string
	Readings int
}

// AdmitIngestReadings uses the shared live and replay budget before publishing fresh readings.
func (nmgr *NatsManager) AdmitIngestReadings(tenant string, readings int) bool {
	if nmgr == nil || nmgr.Conn() == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	data, err := json.Marshal(ingestReadingRequest{Tenant: tenant, Readings: readings})
	if err != nil {
		return false
	}
	reply, err := nmgr.Conn().RequestWithContext(ctx, IngestReadingAdmissionSubject(nmgr.Microservice.InstanceId), data)
	return err == nil && string(reply.Data) == "1"
}

// ServeIngestReadingAdmission accepts charges only from the ingest areas' private reply inboxes.
func (nmgr *NatsManager) ServeIngestReadingAdmission(lifetime context.Context,
	admit func(context.Context, string, int) (bool, error)) error {
	subject := IngestReadingAdmissionSubject(nmgr.Microservice.InstanceId)
	_, err := QueueSubscribeSynced(nmgr.Conn(), subject, "ingest-readings", func(msg *nats.Msg) {
		prefix, _, ok := strings.Cut(msg.Reply, ".")
		area, private := strings.CutPrefix(prefix, "_INBOX_")
		if !ok || !private || !RequestsIngestReadingAdmission(area) || len(msg.Data) > 1024 {
			return
		}
		var req ingestReadingRequest
		if json.Unmarshal(msg.Data, &req) != nil || req.Tenant == "" || len(req.Tenant) > 128 ||
			req.Readings <= 0 || req.Readings > eventlimit.MaxReadingsPerEvent {
			_ = msg.Respond([]byte("0"))
			return
		}
		ctx, cancel := context.WithTimeout(lifetime, time.Second)
		defer cancel()
		allowed, err := admit(ctx, req.Tenant, req.Readings)
		if err != nil || !allowed {
			_ = msg.Respond([]byte("0"))
			return
		}
		_ = msg.Respond([]byte("1"))
	})
	return err
}
