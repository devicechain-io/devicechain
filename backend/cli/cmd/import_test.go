// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const importManifest = `{"source":"paper-canary","tenant":"one","options":["credentials"],"expected":{"ASSET":1},"mapping":{}}`

func TestImportOffline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	network := newCloudFakes(t)
	old := http.DefaultTransport
	http.DefaultTransport = network
	defer func() { http.DefaultTransport = old }()
	dir := filepath.Join(t.TempDir(), "paper-canary")
	const id = "00000000-0000-4000-8000-000000000001"
	if err := os.MkdirAll(filepath.Join(dir, "asset"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "asset", id+".json")
	body := `{"entityType":"ASSET","entity":{"id":{"entityType":"ASSET","id":"` + id + `"},"name":"demo asset"},
		"paper-canary":"paper-canary","credentials":{"credentialsType":"MQTT_BASIC",
		"credentialsId":"paper-canary","credentialsValue":"paper-canary"}}`
	run := func(input string, args ...string) (string, error) {
		c := newImportEntities()
		var out, warnings bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&warnings)
		c.SetIn(strings.NewReader(input))
		c.SetArgs(args)
		err := c.Execute()
		if strings.Contains(out.String()+warnings.String(), "paper-canary") || (err != nil && strings.Contains(err.Error(), "paper-canary")) {
			t.Fatal("input leaked")
		}
		if len(args) > 0 && args[0] == "--preview" && !strings.HasPrefix(warnings.String(), "Warning:") {
			t.Fatal("credential warning missing")
		}
		return out.String(), err
	}
	if _, err := run(importManifest, dir); err == nil {
		t.Fatal("preview enabled by default")
	}
	for _, raw := range []string{body, body + "paper-canary"} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"--json", "--json=false"} {
			out, err := run(importManifest, "--preview", dir, format)
			if raw == body {
				if err != nil || !strings.Contains(out, "basic credentials") || !strings.Contains(out, "demo asset") ||
					!strings.Contains(out, id) || json.Valid([]byte(out)) != (format == "--json") {
					t.Fatal("offline report failed")
				}
			} else if err == nil || out != "" {
				t.Fatal("malformed input produced a partial report")
			}
		}
	}
	if _, err := run("paper-canary", "--preview", dir); err == nil {
		t.Fatal("bad manifest accepted")
	}
	if len(network.methods) != 0 {
		t.Fatal("offline assessment attempted HTTP")
	}
}
