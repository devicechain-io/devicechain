// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"runtime"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/streams"
)

// reportsTopic is the topic the agent speaks for itself on: its gateway device's own reports.
func (up *Uplink) reportsTopic() string {
	return messaging.SubjectToMqttTopic(up.instanceID + "." + up.tenant + "." + streams.DeviceReports + "." + up.gateway)
}

// status is the agent's report about itself right now.
func (a *Agent) status() (*ota.EdgeStatusReport, error) {
	info, err := a.js.StreamInfo(captureStream)
	if err != nil {
		return nil, err
	}
	s := &ota.EdgeAgentStatus{Version: a.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, StartedAt: a.startedAt,
		EverySeconds: a.cfg.Status.IntervalSeconds, BacklogEvents: int64(info.State.Msgs), BacklogBytes: int64(info.State.Bytes),
		DroppedEvents: a.droppedTotal.Load(), CommandsEnabled: a.commandsOn()}
	if a.commandsOn() {
		inbox, err := a.js.StreamInfo(cmdInboxStream)
		if err != nil {
			return nil, err
		}
		s.WaitingCommands, s.StoreID = int64(inbox.State.Msgs), a.cmd.storeID
	}
	return &ota.EdgeStatusReport{V: ota.ReportVersion, Kind: ota.KindEdgeStatus, Agent: s}, nil
}

// statusLoop reports to the platform on every connect and then at the configured interval. A
// report that is not sent is not kept: the next one replaces it.
func (a *Agent) statusLoop(ctx context.Context) {
	every := time.Duration(min(a.cfg.Status.IntervalSeconds, ota.MaxEdgeStatusSeconds)) * time.Second
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	connected := false // not yet said in a report that was sent
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.uplink.connected:
			ticker.Reset(every)
			connected = true
		case <-ticker.C:
		}
		if !a.uplink.Connected() {
			continue
		}
		if err := a.reportStatus(connected); err != nil {
			a.log.Warn("could not report the agent's status; the next report will say it", "err", err)
		} else {
			connected = false
		}
	}
}

func (a *Agent) statusBody(connected bool) ([]byte, error) {
	report, err := a.status()
	if err != nil {
		return nil, err
	}
	report.Agent.Connected = connected
	return json.Marshal(report)
}

func (a *Agent) reportStatus(connected bool) error {
	body, err := a.statusBody(connected)
	if err != nil {
		return err
	}
	wait, err := a.uplink.Begin(a.uplink.reportsTopic(), body)
	if err != nil {
		return err
	}
	return wait()
}
