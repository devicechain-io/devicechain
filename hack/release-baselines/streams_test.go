// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

// Run inside the release messaging package to read its default stream shapes.

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
)

func TestZZGenerateStreamSnapshot(t *testing.T) {
	out := os.Getenv("DC_STREAM_SNAPSHOT_OUT")
	if out == "" {
		t.Skip("DC_STREAM_SNAPSHOT_OUT not set")
	}
	type shape struct {
		Subjects               []string `json:"subjects"`
		Retention              string   `json:"retention"`
		DuplicateWindowSeconds int64    `json:"duplicateWindowSeconds"`
		AllowDirect            bool     `json:"allowDirect"`
	}
	cfg := config.NewDefaultInstanceConfiguration()
	cfg.ApplyDefaults()
	nmgr := &NatsManager{Microservice: &core.Microservice{InstanceId: "inst", InstanceConfiguration: *cfg}}
	snap := map[string]shape{}
	for _, suffix := range streams.Suffixes() {
		e := nmgr.expectedStream(suffix)
		snap[suffix] = shape{Subjects: e.subjects, Retention: e.retention.String(),
			DuplicateWindowSeconds: int64(e.duplicates.Seconds()), AllowDirect: e.allowDirect}
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
