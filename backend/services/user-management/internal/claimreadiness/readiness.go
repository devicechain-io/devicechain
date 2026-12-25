// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

type Writer struct {
	Name        string
	UID         string
	IP          string
	ContainerID string
	// ExpectedArea marks the area's own pod: probed, and required to answer as the area.
	ExpectedArea bool
	// Trusted marks an owner that may supply the area's store evidence (see classifyPods).
	Trusted bool
	// Settling marks a pod of this release that is only starting, unready or leaving
	// (see accountPod). It is never Trusted. It explains why a writer does not answer.
	Settling bool
	// Self marks the pod that took the census.
	Self bool
}

type Inventory func(context.Context) (map[string][]Writer, error)
type Check func(context.Context, string, string) []controljournal.ReadinessBlocker

type querier interface {
	QueryWithServiceToken(context.Context, string, string, string, map[string]any, any, string) error
}

type issueEvidenceToken func(tenant, area, writerUID string) (auth.IssuedToken, error)

const evidenceQuery = `query($probe: Boolean!) {
  controlAdmissionReadinessEvidence(probeOnly: $probe) {
    tenant writerUID writerProtocol canEnforce transports
    guard paths policyRevision floor floorCurrent verdictsCurrent writerFloorRaised
  }
}`

func New(client querier, issue issueEvidenceToken, inventory Inventory, dm, cd config.ServiceEndpoint) Check {
	scan := NewScanner(client, issue, inventory, dm, cd)
	return func(ctx context.Context, tenant, revision string) []controljournal.ReadinessBlocker {
		return scan(ctx, tenant, revision).ReadinessBlockers(tenant)
	}
}

// Census binds the assessed evidence to the very same inventory. A second
// enumeration could drop an unverified replica between the two calls.
type Census struct {
	// Set together by PinRoutes, only from the round's signed CENSUS.
	RoutePin *controljournal.RoutePin
	Routes   controljournal.RouteProof
	// IssuerFloor is update-management's verified erasure floor, zero included.
	// Only its evidence of a closed route supplies it, and nil never reads as zero.
	IssuerFloor *int64
	mqtt5       mqtt5Observation
	// mqtt5Refused says why a closed MQTT 5 route still has no listener evidence.
	mqtt5Refused string
	// Continuity is the plain placement statement: the registry read-back and
	// delivery operations carry it. RouteContinuity is the route-bound one that
	// Collect needs. Neither reader accepts the other's document.
	Continuity, RouteContinuity []byte
	Floors                      controljournal.ErasureFloors
	// Held says both owners acknowledged a delivery hold on the committed round
	// this census finishes, so Collect asks for its steps without the lost parts.
	Held bool
	// Populated only after the command owner has read back the stage.
	Boots    []controljournal.ShadowBoot
	Writers  map[string][]Writer
	Evidence map[string]controljournal.ReadinessEvidence
	Blockers []controljournal.ReadinessBlocker
}
type Scanner func(context.Context, string, string) Census

// Capabilities enumerates the pods again and asks the writers of the named
// areas only what they support. It reads no store, so it neither waits for
// the owner's readiness spacing nor fails while a send is unsettled, and an
// area that is not named is never contacted. It proves nothing about a
// store: the owner checks its own guard and state when it applies a request.
type Capabilities func(ctx context.Context, tenant string, areas ...string) Census

func NewCapabilities(client querier, issue issueEvidenceToken, inventory Inventory, dm, cd config.ServiceEndpoint) Capabilities {
	endpoints := map[string]config.ServiceEndpoint{controljournal.DeviceManagement: dm, controljournal.CommandDelivery: cd}
	return func(ctx context.Context, tenant string, areas ...string) Census {
		// Two of these and one owner request fit in one recovery attempt.
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		out := Census{Evidence: make(map[string]controljournal.ReadinessEvidence, len(areas)), Blockers: []controljournal.ReadinessBlocker{}}
		if inventory != nil {
			if writers, err := inventory(ctx); err == nil {
				out.Writers = writers
			}
		}
		for _, area := range areas {
			evidence, blockers := inspectArea(ctx, client, issue, tenant, area, endpoints[area], out.Writers[area], true)
			if evidence != nil {
				out.Evidence[area] = *evidence
			}
			out.Blockers = append(out.Blockers, blockers...)
		}
		return out
	}
}

func NewScanner(client querier, issue issueEvidenceToken, inventory Inventory, dm, cd config.ServiceEndpoint) Scanner {
	return func(ctx context.Context, tenant, revision string) Census {
		ctx, cancel := context.WithTimeout(ctx, controljournal.ReadinessWait+2*time.Second)
		defer cancel()
		var writers map[string][]Writer
		if inventory != nil {
			var err error
			writers, err = inventory(ctx)
			if err != nil {
				writers = nil
			}
		}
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
					inspectArea(ctx, client, issue, tenant, area, endpoints[i], writers[area], false)
			})
		}
		// It has no configured endpoint: every area serves GraphQL on one port, and its
		// pods are dialled by address. Update-management's answer can only add a part of the route manifest. It is kept
		// only from a clean read, and nothing about it blocks by itself: an instance
		// without the area, or with it down, has no firmware evidence and no more.
		var firmware *controljournal.ReadinessEvidence
		if installed := writers[controljournal.UpdateManagement]; firmwareInstalled(installed) {
			wg.Go(func() {
				found, blockers := inspectArea(ctx, client, issue, tenant, controljournal.UpdateManagement, dm, installed, false)
				if len(blockers) == 0 {
					firmware = found
				}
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
		out := Census{Writers: writers, Evidence: evidence, Blockers: controljournal.AssessReadiness(tenant, revision, evidence, blockers)}
		out.addFirmware(firmware)
		return out
	}
}

func inspectArea(ctx context.Context, client querier, issue issueEvidenceToken, tenant, area string, endpoint config.ServiceEndpoint,
	writers []Writer, probeOnly bool,
) (*controljournal.ReadinessEvidence, []controljournal.ReadinessBlocker) {
	var blockers []controljournal.ReadinessBlocker
	add := func(code, subject string) {
		blockers = append(blockers, controljournal.ReadinessBlocker{Area: area, Code: code, Subject: subject})
	}
	// A trusted replica of the area must be in the inventory. Credential holders that are not
	// the area, or claim to be it without the catalogue attesting it, cannot stand in for it.
	if !slices.ContainsFunc(writers, func(w Writer) bool { return w.Trusted }) {
		add("WRITER_INVENTORY_UNAVAILABLE", "")
	}
	var evidence *controljournal.ReadinessEvidence
	for _, writer := range writers {
		if client == nil || issue == nil || writer.Name == "" || writer.UID == "" || net.ParseIP(writer.IP) == nil || endpoint.Port == 0 {
			add("WRITER_UNVERIFIED", writer.Name)
			continue
		}
		token, err := issue(tenant, area, writer.UID)
		if err != nil || token.Token == "" {
			add("WRITER_UNVERIFIED", writer.Name)
			continue
		}
		url := "http://" + net.JoinHostPort(writer.IP, strconv.FormatUint(uint64(endpoint.Port), 10)) + "/graphql"
		var probe *controljournal.ReadinessEvidence
		// The capability query does no store I/O. Give a transient deadline
		// miss one fresh attempt within the overall census budget.
		for range 2 {
			probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
			probe, err = readEvidence(probeCtx, client, url, tenant, token.Token, true)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				break
			}
		}
		switch {
		case writer.ExpectedArea && oldWriter(err):
			add("LIVE_OLD_WRITER", writer.Name)
			continue
		case err != nil || probe.WriterUID != writer.UID || !writer.ExpectedArea:
			add("WRITER_UNVERIFIED", writer.Name)
			continue
		}
		// A matching bridge probe identifies an old owner even when its image
		// is outside the catalogue. A self-reported capability cannot clear
		// an unattested writer or qualify it to supply store evidence.
		code := probe.WriterBlocker(area)
		if code == "LIVE_OLD_WRITER" {
			add(code, writer.Name)
			continue
		}
		if !writer.Trusted {
			add("WRITER_UNVERIFIED", writer.Name)
			continue
		}
		if code != "" {
			add(code, writer.Name)
		}
		if evidence == nil && probeOnly {
			evidence = probe
		}
		if evidence == nil {
			// A writer that fails the full read stays unverified even if another
			// replica supplies the store evidence. Only trusted replicas supply it:
			// any other writer is probed, never trusted for the store.
			// The owner may keep the read waiting for its turn before those 900ms start.
			readCtx, cancel := context.WithTimeout(ctx, controljournal.ReadinessWait+900*time.Millisecond)
			full, err := readEvidence(readCtx, client, url, tenant, token.Token, false)
			cancel()
			if err != nil || full.WriterUID != writer.UID || full.WriterProtocol != probe.WriterProtocol ||
				full.CanEnforce != probe.CanEnforce || !slices.Equal(full.Transports, probe.Transports) {
				add("WRITER_UNVERIFIED", writer.Name)
				continue
			}
			evidence = full
		}
	}
	return evidence, blockers
}

func readEvidence(ctx context.Context, client querier, url, tenant, token string, probe bool) (*controljournal.ReadinessEvidence, error) {
	var answer struct {
		ControlAdmissionReadinessEvidence *controljournal.ReadinessEvidence
	}
	// Keep the capability probe readable by the bridge. Only a trusted
	// writer supplying full evidence may describe its durable routes.
	query := evidenceQuery
	if !probe {
		query = strings.Replace(query, "guard paths", "routes { route subject excluded } routeComponents { route part generation digest admissionGeneration } guard paths", 1)
	}
	err := client.QueryWithServiceToken(ctx, url, tenant, query, map[string]any{"probe": probe}, &answer, token)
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
		// v1.15 lacks the probe itself. v1.16 can identify a pod but
		// cannot attest to its protocol or enforcement capabilities.
		if strings.Contains(message, `Cannot query field "controlAdmissionReadinessEvidence"`) ||
			strings.Contains(message, `Cannot query field "writerProtocol"`) ||
			strings.Contains(message, `Cannot query field "canEnforce"`) ||
			strings.Contains(message, `Cannot query field "transports"`) {
			return true
		}
	}
	return false
}
