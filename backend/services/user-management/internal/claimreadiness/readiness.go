// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

type Writer struct {
	Name string
	UID  string
	IP   string
}

type Inventory func(context.Context) (map[string][]Writer, error)
type Check func(context.Context, string, string) []controljournal.ReadinessBlocker

type querier interface {
	Query(context.Context, string, string, string, map[string]any, any) error
}

const evidenceQuery = `query($probe: Boolean!) {
  controlAdmissionReadinessEvidence(probeOnly: $probe) {
    tenant writerUID guard paths policyRevision floor floorCurrent verdictsCurrent
  }
}`

func New(client querier, inventory Inventory, dm, cd config.ServiceEndpoint) Check {
	return func(ctx context.Context, tenant, revision string) []controljournal.ReadinessBlocker {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		writers, inventoryErr := inventory(ctx)
		areas := []string{controljournal.DeviceManagement, controljournal.CommandDelivery}
		endpoints := []config.ServiceEndpoint{dm, cd}
		type observation struct {
			evidence *controljournal.ReadinessEvidence
			blockers []controljournal.ReadinessBlocker
		}
		var wg sync.WaitGroup
		var observations [2]observation
		for i, area := range areas {
			wg.Go(func() {
				observations[i].evidence, observations[i].blockers =
					inspectArea(ctx, client, tenant, area, endpoints[i], writers[area], inventoryErr)
			})
		}
		wg.Wait()
		evidence := make(map[string]controljournal.ReadinessEvidence, len(areas))
		blockers := make([]controljournal.ReadinessBlocker, 0)
		for i, observed := range observations {
			if observed.evidence != nil {
				evidence[areas[i]] = *observed.evidence
			}
			blockers = append(blockers, observed.blockers...)
		}
		return controljournal.AssessReadiness(tenant, revision, evidence, blockers)
	}
}

func inspectArea(ctx context.Context, client querier, tenant, area string, endpoint config.ServiceEndpoint,
	writers []Writer, inventoryErr error,
) (*controljournal.ReadinessEvidence, []controljournal.ReadinessBlocker) {
	var blockers []controljournal.ReadinessBlocker
	add := func(code, subject string) {
		blockers = append(blockers, controljournal.ReadinessBlocker{Area: area, Code: code, Subject: subject})
	}
	if inventoryErr != nil || len(writers) == 0 {
		add("WRITER_INVENTORY_UNAVAILABLE", "")
	}
	var evidence *controljournal.ReadinessEvidence
	for _, writer := range writers {
		if writer.UID == "" || net.ParseIP(writer.IP) == nil || endpoint.Port == 0 {
			add("WRITER_UNVERIFIED", writer.Name)
			continue
		}
		url := "http://" + net.JoinHostPort(writer.IP, strconv.FormatUint(uint64(endpoint.Port), 10)) + "/graphql"
		probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		probe, err := readEvidence(probeCtx, client, url, tenant, true)
		cancel()
		switch {
		case oldWriter(err):
			add("LIVE_OLD_WRITER", writer.Name)
		case err != nil || probe.WriterUID != writer.UID:
			add("WRITER_UNVERIFIED", writer.Name)
		case evidence == nil:
			// A writer that answered the probe but not the full read is unverified: another
			// replica or the Service may still supply the store evidence, but the failure must
			// not vanish from the assessment because they did.
			readCtx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
			full, err := readEvidence(readCtx, client, url, tenant, false)
			cancel()
			if err != nil {
				add("WRITER_UNVERIFIED", writer.Name)
				continue
			}
			evidence = full
		}
	}
	if evidence == nil && endpoint.Configured() {
		var err error
		evidence, err = readEvidence(ctx, client, endpoint.GraphQLURL(), tenant, false)
		if oldWriter(err) {
			// The Service routed to a pod that predates the query: an old writer is live
			// even though the census could not name it.
			add("LIVE_OLD_WRITER", "service")
		}
	}
	return evidence, blockers
}

func readEvidence(ctx context.Context, client querier, url, tenant string, probe bool) (*controljournal.ReadinessEvidence, error) {
	var answer struct {
		ControlAdmissionReadinessEvidence *controljournal.ReadinessEvidence
	}
	err := client.Query(ctx, url, tenant, evidenceQuery, map[string]any{"probe": probe}, &answer)
	if err != nil {
		return nil, err
	}
	if answer.ControlAdmissionReadinessEvidence == nil || answer.ControlAdmissionReadinessEvidence.Tenant != tenant {
		return nil, errors.New("missing tenant claims readiness evidence")
	}
	return answer.ControlAdmissionReadinessEvidence, nil
}

func oldWriter(err error) bool {
	var gql *svcclient.GraphQLError
	if !errors.As(err, &gql) {
		return false
	}
	for _, message := range gql.Messages {
		if strings.Contains(message, `Cannot query field "controlAdmissionReadinessEvidence"`) {
			return true
		}
	}
	return false
}
