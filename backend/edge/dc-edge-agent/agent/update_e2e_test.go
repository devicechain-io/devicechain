// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
)

// fakePlatform is the platform's side of the update protocol: it answers a sync with the current
// assignment and a download request with a grant, and keeps what the agent reports.
type fakePlatform struct {
	t      *testing.T
	client mqtt.Client
	key    ed25519.PrivateKey
	url    string

	mu         sync.Mutex
	files      map[string][]byte
	assignment []byte
	assigned   string // assignment id
	stages     map[string][]*ota.Report
	inventory  string
	downloads  int
}

func newFakePlatform(t *testing.T, cloudAddr string, key ed25519.PrivateKey) (*fakePlatform, *httptest.Server) {
	p := &fakePlatform{t: t, key: key, client: mqttConnect(t, cloudAddr, "platform"),
		files: map[string][]byte{}, stages: map[string][]*ota.Report{}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		p.mu.Lock()
		body := p.files[name]
		p.downloads++
		p.mu.Unlock()
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	if err := messaging.SubscribeMqttConfirmed(p.client, "test/tenant1/device-reports/gw1", 1,
		func(_ mqtt.Client, m mqtt.Message) { p.receive(m.Payload()) }, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	return p, srv
}

func (p *fakePlatform) receive(body []byte) {
	var kind struct {
		Kind         string `json:"kind"`
		AssignmentID string `json:"assignmentId"`
	}
	_ = json.Unmarshal(body, &kind)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch kind.Kind {
	case "sync":
		if p.assignment != nil {
			p.client.Publish("test/tenant1/device-desired/gw1", 1, false, p.assignment)
		}
	case "download.request":
		grant, _ := json.Marshal(map[string]any{"v": 1, "kind": "download.grant", "assignmentId": kind.AssignmentID,
			"url":       p.url + "/updates/download/" + kind.AssignmentID,
			"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
		p.client.Publish("test/tenant1/device-desired/gw1", 1, false, grant)
	case "update.progress", "update.inventory":
		r, err := ota.DecodeReport(body)
		if err != nil {
			p.t.Errorf("the platform refuses %s: %v", body, err)
			return
		}
		if kind.Kind == "update.inventory" {
			p.inventory = r.Running.Version
			return
		}
		p.stages[r.AssignmentID] = append(p.stages[r.AssignmentID], &r)
	}
}

// assign offers file as version, signed by key, and returns the last report about it.
func (p *fakePlatform) assign(id, version string, file []byte, key ed25519.PrivateKey) *ota.Report {
	p.t.Helper()
	sum := sha256.Sum256(file)
	der, _ := x509.MarshalPKIXPublicKey(key.Public())
	keyID := sha256.Sum256(der)
	body, _ := json.Marshal(map[string]any{"v": 1, "kind": "update.assignment", "attemptId": "att-" + id, "assignmentId": id,
		"component": UpdateComponent(), "trust": "SIGNED",
		"artifact": map[string]any{"version": version, "digest": "sha256:" + hex.EncodeToString(sum[:]),
			"size": len(file), "requiresReboot": true},
		"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(key, sum[:])),
		"keyId":     hex.EncodeToString(keyID[:]), "algorithm": "ED25519"})
	p.mu.Lock()
	p.files[id], p.assignment = file, body
	p.mu.Unlock()
	p.client.Publish("test/tenant1/device-desired/gw1", 1, false, body)
	var last *ota.Report
	waitUntil(p.t, 3*time.Minute, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		if n := len(p.stages[id]); n > 0 {
			last = p.stages[id][n-1]
		}
		return last != nil && (last.Stage == "RUNNING" || last.Stage == "FAILED")
	})
	return last
}

func (p *fakePlatform) running() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inventory
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// The real program, installed as an operator installs it: it takes a signed newer version and runs
// it, refuses one signed by a key it does not hold, and is back on the version that worked after a
// version that does not come up. Telemetry flows after all of it, and one signal stops everything.
func TestTheAgentIsUpgradedAndComesBackFromABrokenVersion(t *testing.T) {
	dir := t.TempDir()
	build := func(version string) string {
		out := filepath.Join(dir, "dc-edge-agent-"+version)
		cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+version, "-o", out, "github.com/devicechain-io/dc-edge-agent")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", version, err, b)
		}
		return out
	}
	installed := build("2.1.0")
	newer, err := os.ReadFile(build("2.1.1"))
	if err != nil {
		t.Fatal(err)
	}
	broken := []byte("#!/bin/sh\n[ \"$1\" = describe ] && echo '{\"product\":\"dc-edge-agent\",\"version\":\"2.1.2\"}' && exit 0\nexit 1\n")

	_, trusted, _ := ed25519.GenerateKey(rand.Reader)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	der, err := x509.MarshalPKIXPublicKey(trusted.Public())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, body []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	keys := write("keys.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	cloudAddr := "127.0.0.1:" + strconv.Itoa(startCloudBroker(t))
	platform, srv := newFakePlatform(t, cloudAddr, trusted)
	events := make(chan mqtt.Message, 16)
	cloudSubscribe(t, cloudAddr, "cloud-events", events)

	port := freePort(t)
	cfg, _ := json.Marshal(map[string]any{
		"instanceId": "test",
		"local":      map[string]any{"listenHost": "127.0.0.1", "listenPort": port, "storeDir": filepath.Join(dir, "store"), "metricsPort": 0},
		"uplink": map[string]any{"tenant": "tenant1", "gatewayToken": "gw1", "brokerUrl": "tcp://" + cloudAddr,
			"username": "tenant1:gw1", "passwordEnv": "DC_EDGE_UPLINK_PASSWORD"},
		"update": map[string]any{"enabled": true, "trustedKeysFile": keys, "downloadOrigin": srv.URL},
	})
	ca := write("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out syncBuffer
	cmd := exec.CommandContext(ctx, installed, "--config", write("config.json", cfg))
	cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+ca, "DC_EDGE_UPLINK_PASSWORD=test")
	cmd.Stderr = &out
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("agent output:\n%s", out.String())
		}
	})
	waitUntil(t, time.Minute, func() bool { return platform.running() == "2.1.0" })

	if r := platform.assign("stranger", "2.1.1", newer, stranger); r.Stage != "FAILED" || r.Result.Code != ota.CodeUnknownSigner {
		t.Fatalf("a version signed by an unknown key ended %s %+v", r.Stage, r.Result)
	}

	r := platform.assign("good", "2.1.1", newer, trusted)
	if r.Stage != "RUNNING" || r.Running.Version != "2.1.1" {
		t.Fatalf("the upgrade ended %s %+v %+v", r.Stage, r.Running, r.Result)
	}
	if platform.running() != "2.1.1" {
		t.Errorf("the agent says it runs %s", platform.running())
	}

	r = platform.assign("broken", "2.1.2", broken, trusted)
	if r.Stage != "FAILED" || r.Result.Code != "ROLLED_BACK" {
		t.Fatalf("the broken version ended %s %+v %+v", r.Stage, r.Running, r.Result)
	}
	if platform.running() != "2.1.1" {
		t.Errorf("after the broken version the agent says it runs %s", platform.running())
	}

	devicePublish(t, fmt.Sprintf("127.0.0.1:%d", port), "dev-1", "test/tenant1/devices/dev-1/events",
		[]byte(`{"eventType":"Measurement","measurements":{"t":1}}`))
	select {
	case m := <-events:
		if !strings.Contains(m.Topic(), "dev-1") {
			t.Errorf("event on %s", m.Topic())
		}
	case <-time.After(30 * time.Second):
		t.Error("the agent forwards nothing after going back to the working version")
	}

	_ = cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Errorf("the agent ended with %v", err)
	}
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		c.Close()
		t.Error("the agent still listens after the launcher was stopped")
	}
}
