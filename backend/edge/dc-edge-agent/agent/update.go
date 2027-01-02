// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"devicechain.io/examples/ota-device/slotupdate"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/streams"
)

// The remote upgrade of the agent is the platform's ordinary signed over-the-air update, assigned
// to the gateway device this agent authenticates as. The device's side of it (checks, download,
// slots, one try for a new version) is the reference device's, used through slotupdate.
//
// With the upgrade on, the installed program is only a launcher: it starts the version in the
// confirmed slot as its child, and gives a newly installed one a single try. The launcher is never
// itself replaced, so what it passes to the child (its own arguments, slotupdate.SlotEnv and
// slotupdate.RootEnv) and what the child answers with (ExitRestart) must not change.

// ErrRestart is returned by Run when a new version has been installed and must be started.
var ErrRestart = errors.New("a new version of the agent is installed")

// ExitRestart is the exit status that asks the launcher to start the newly installed version.
const ExitRestart = slotupdate.ExitReboot

const updateProduct = "dc-edge-agent"

// Identity is what this program says it is, and what a downloaded one must say.
func Identity(version string) slotupdate.Identity {
	return slotupdate.Identity{Product: updateProduct, Version: strings.TrimPrefix(version, "v")}
}

// UpdateComponent names the program an update must be for: this one, for this kind of machine.
func UpdateComponent() string { return "edge-agent/" + runtime.GOOS + "-" + runtime.GOARCH }

// MustSupervise reports whether this process is to be the launcher rather than the agent. It stays
// the launcher when upgrades are turned off after they were on: off means no new version, and the
// confirmed one keeps running.
func MustSupervise(cfg config.Configuration) bool {
	return os.Getenv(slotupdate.SlotEnv) == "" && (cfg.Update.Enabled || slotupdate.Seeded(updateRoot(cfg)))
}

func updateRoot(cfg config.Configuration) string {
	return filepath.Join(cfg.Local.StoreDir, "agent-update")
}

// Supervise runs the agent as a child from its confirmed slot until ctx ends.
func Supervise(ctx context.Context, cfg config.Configuration, args []string, log *slog.Logger) error {
	if cfg.Update.Enabled {
		if _, _, _, err := updateSettings(cfg.Update); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root := updateRoot(cfg)
	// A container often has no writable directory but the store.
	tmp := filepath.Join(root, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	seeded, err := slotupdate.SeedSlots(root, exe)
	if err != nil {
		return fmt.Errorf("prepare the agent's slots: %w", err)
	}
	if !cfg.Update.Enabled {
		if err := slotupdate.DropPending(root); err != nil {
			return fmt.Errorf("drop an untried version: %w", err)
		}
	}
	if seeded {
		log.Info("the installed agent is the version to run", "program", exe)
	}
	sup := &slotupdate.Supervisor{
		Root:       root,
		Run:        slotupdate.ProcessRunner(root, args, time.Duration(min(cfg.Update.ConfirmSeconds, config.MaxConfirmSeconds))*time.Second, []string{"TMPDIR=" + tmp}),
		MinBackoff: time.Second, MaxBackoff: time.Minute,
		Log: func(f string, v ...any) { log.Info("launcher: " + fmt.Sprintf(f, v...)) },
	}
	if _, err := sup.Loop(ctx, 0); err != nil {
		return err
	}
	if ctx.Err() == nil {
		return errors.New("the agent stopped without being asked to")
	}
	return nil
}

func updateSettings(c config.UpdateConfiguration) (*slotupdate.TrustSet, *url.URL, *http.Client, error) {
	trust, err := slotupdate.LoadTrust(c.TrustedKeysFile)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("update.trustedKeysFile: %w", err)
	}
	origin, err := url.Parse(c.DownloadOrigin)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("update.downloadOrigin: %w", err)
	}
	client, err := slotupdate.NewHTTPClient("", "", origin, false)
	return trust, origin, client, err
}

// updater connects the reference updater to this agent's uplink.
type updater struct {
	*slotupdate.Updater
	up      *Uplink
	log     *slog.Logger
	restart atomic.Bool
}

// newUpdater is nil when the remote upgrade is off. stop ends the agent's run.
func (a *Agent) newUpdater(stop func()) (*updater, error) {
	if !a.cfg.Update.Enabled {
		return nil, nil
	}
	trust, origin, client, err := updateSettings(a.cfg.Update)
	if err != nil {
		return nil, err
	}
	if a.updateHTTP != nil {
		client = a.updateHTTP
	}
	u := &updater{up: a.uplink, log: a.log}
	u.Updater, err = slotupdate.New(slotupdate.Config{
		Root: os.Getenv(slotupdate.RootEnv), Slot: os.Getenv(slotupdate.SlotEnv),
		Component: UpdateComponent(), Product: updateProduct, Version: Identity(a.Version).Version,
		BootID: uuid.NewString(), Trust: trust, RequireSigned: true, Origin: origin, HTTP: client, Async: true,
		// A site link that drops often still makes progress: a download resumes where it stopped.
		ProgressEvery: 5 * time.Second, GrantAttempts: 50, RetryDelay: 10 * time.Second,
		PreflightTimeout: 30 * time.Second,
		Reboot:           func() { u.restart.Store(true); stop() },
		Log:              func(f string, v ...any) { a.log.Info("agent upgrade: " + fmt.Sprintf(f, v...)) },
	}, reportSender{a.uplink})
	if err != nil {
		return nil, err
	}
	a.uplink.desired, a.uplink.listening = make(chan []byte, 64), make(chan struct{}, 1)
	return u, nil
}

// loop settles what the last start left open on every connect, which is also what confirms a new
// version, and hands the platform's messages to the updater.
func (u *updater) loop(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.up.listening:
			if err := u.OnConnect(ctx); err != nil {
				u.log.Warn("agent upgrade: could not report the running version; trying again", "err", err)
				time.AfterFunc(5*time.Second, func() { signalOne(u.up.listening) })
			}
		case body := <-u.up.desired:
			u.Handle(ctx, body)
		case <-tick.C:
			u.Tick(ctx)
		}
	}
}

// reportSender publishes the updater's reports as the gateway device's own.
type reportSender struct{ up *Uplink }

func (s reportSender) Send(body []byte) error {
	// Preserve the updater's boot and installation question on the shared sync.
	if c := s.up.config; c != nil {
		if r, err := ota.DecodeDeviceReport(body); err == nil && r.Sync != nil {
			r.Sync.Config.HaveRevision = c.have.Load()
			body, _ = json.Marshal(r.Sync)
		}
	}
	wait, err := s.up.Begin(s.up.reportsTopic(), body)
	if err != nil {
		return err
	}
	return wait()
}

// desiredTopic is where the platform writes to the gateway device itself.
func (up *Uplink) desiredTopic() string {
	return messaging.SubjectToMqttTopic(up.instanceID + "." + up.tenant + "." + streams.DeviceDesired + "." + up.gateway)
}

func (up *Uplink) handleDesired(_ mqtt.Client, m mqtt.Message) {
	defer m.Ack()
	body := m.Payload()
	var header struct {
		Kind string `json:"kind"`
	}
	if len(body) > ota.MaxDesiredBytes || json.Unmarshal(body, &header) != nil {
		return
	}
	var inbox chan []byte
	switch header.Kind {
	case ota.KindEdgePreview:
		var p ota.EdgePreview
		if up.preview != nil && json.Unmarshal(body, &p) == nil {
			select {
			case up.preview <- p:
			default:
			}
		}
	case ota.KindConfigRevision:
		if up.config != nil {
			inbox = up.config.inbox
		}
	case ota.KindUpdateAssignment, ota.KindDownloadGrant, ota.KindUpdateCancel:
		if len(body) <= ota.MaxAssignmentBytes {
			inbox = up.desired
		}
	}
	if inbox != nil {
		select {
		case inbox <- body:
		default:
			up.log.Warn("gateway desired queue full; message dropped")
		}
	}
}
