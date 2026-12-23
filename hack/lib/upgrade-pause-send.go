// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// This rig-only sender uses the workspace's MQTT 3.1.1 client.
// Build from the repository root: go build -o pause-send ./hack/lib/upgrade-pause-send.go
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

const publishTimeout = 5 * time.Second

func readWindow(path string) (string, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	window := strings.TrimSpace(string(body))
	switch window {
	case "before", "during", "after":
		return window, nil
	default:
		return "", fmt.Errorf("invalid pause window %q in %s", window, path)
	}
}

func send(ctx context.Context, opts *mqtt.ClientOptions, dir, topic, device string) error {
	windowPath := filepath.Join(dir, "window")
	if _, err := readWindow(windowPath); err != nil {
		return err
	}
	// An existing ledger belongs to an earlier run. Start with a fresh directory
	// so a sender restart cannot reuse IDs or replace observed PUBACKs.
	const ledgerFlags = os.O_CREATE | os.O_EXCL | os.O_WRONLY | os.O_APPEND
	acked, err := os.OpenFile(filepath.Join(dir, "acked.tsv"), ledgerFlags, 0600)
	if err != nil {
		return err
	}
	defer acked.Close()
	unacked, err := os.OpenFile(filepath.Join(dir, "unacked.tsv"), ledgerFlags, 0600)
	if err != nil {
		return err
	}
	defer unacked.Close()

	var client mqtt.Client
	defer func() {
		if client != nil {
			client.Disconnect(0)
		}
	}()

	// One small reading per second with at most one publish awaiting PUBACK.
	// No disconnected queue and no replay of an ID with an uncertain outcome.
	var seq uint64
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if client == nil || !client.IsConnectionOpen() {
			if client != nil {
				client.Disconnect(0)
			}
			client = mqtt.NewClient(opts)
			connect := client.Connect()
			connect.Wait()
			if err := connect.Error(); err != nil {
				log.Printf("MQTT connect: %v", err)
				client = nil
			}
		}
		if client != nil && ctx.Err() == nil {
			window, err := readWindow(windowPath)
			if err != nil {
				return err
			}
			seq++
			id := fmt.Sprintf("pause-%09d", seq)
			body := fmt.Sprintf(`{"device":%q,"altId":%q,"eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21"}}]}}`, device, id)
			token := client.Publish(topic, 1, false, body)
			settled := token.WaitTimeout(publishTimeout)
			if !settled || token.Error() != nil {
				client.Disconnect(0)
				client = nil
				// Paho finishes the token when either the PUBACK is received or
				// clean-session teardown has run. Drain that race before recording.
				settled = token.WaitTimeout(publishTimeout)
			}
			at := time.Now().UnixMilli()
			ledger := unacked
			if settled && token.Error() == nil {
				ledger = acked
			}
			end, windowErr := readWindow(windowPath)
			if end != window {
				window = "boundary"
			}
			if _, err := fmt.Fprintf(ledger, "%s\t%s\t%d\n", id, window, at); err != nil {
				return err
			}
			if err := ledger.Sync(); err != nil {
				return err
			}
			if windowErr != nil {
				return windowErr
			}
			if !settled {
				return fmt.Errorf("MQTT client did not settle %s after disconnect", id)
			}
			// Avoid a queued tick making two sends close together after a slow ACK.
			ticker.Reset(time.Second)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return nil
}

func run() error {
	broker := flag.String("broker", "", "broker host:port, usually a loopback port-forward")
	caFile := flag.String("ca", "", "broker CA PEM file")
	serverName := flag.String("server-name", "", "broker certificate name")
	instance := flag.String("instance", "", "broker instance ID")
	tenant := flag.String("tenant", "", "fixture tenant")
	device := flag.String("device", "", "fixture device and MQTT credential ID")
	passwordFile := flag.String("password-file", "", "file containing the MQTT password")
	dir := flag.String("evidence", "", "local run directory containing the window file")
	flag.Parse()
	segment := regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	if flag.NArg() != 0 || *broker == "" || *caFile == "" || *serverName == "" || *passwordFile == "" || *dir == "" ||
		!segment.MatchString(*instance) || !segment.MatchString(*tenant) || !segment.MatchString(*device) {
		flag.Usage()
		return errors.New("all sender flags are required")
	}
	pem, err := os.ReadFile(*caFile)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return errors.New("broker CA file has no certificates")
	}
	password, err := os.ReadFile(*passwordFile)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	opts := mqtt.NewClientOptions().AddBroker("ssl://" + *broker).
		SetTLSConfig(&tls.Config{RootCAs: roots, ServerName: *serverName, MinVersion: tls.VersionTLS12}).
		SetClientID(*instance + ":" + *tenant + ":" + *device).
		SetUsername(*tenant + ":" + *device).SetPassword(strings.TrimRight(string(password), "\r\n")).
		SetProtocolVersion(4).SetCleanSession(true).SetAutoReconnect(false).SetConnectRetry(false).
		SetConnectTimeout(publishTimeout).SetWriteTimeout(publishTimeout)
	return send(ctx, opts, *dir, *instance+"/"+*tenant+"/devices/"+*device+"/events", *device)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
