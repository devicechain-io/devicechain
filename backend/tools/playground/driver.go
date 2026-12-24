// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// noSuchSim is the error dcctl reports when a sim record is missing.
const noSuchSim = "no sim named"

// Runner runs a command to completion and returns its combined output.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// execRunner runs real commands. WaitDelay bounds how long a cancelled command may keep its
// output pipe open.
//
// 🔴 `dcctl sim run` starts dc-simulator as a CHILD that inherits the output pipe. Killing
// dcctl alone leaves the child holding the pipe, and the wait for output waits for the pipe
// to close: without a WaitDelay a cancelled supervisor never returns, and the day-boundary
// exit that hands the next day to a fresh start would hang on yesterday's simulator
// forever. The interrupt asks dcctl to stop its child the way it does for Ctrl+C; where a
// process cannot be sent one (Windows) it is killed; the delay then closes the pipes on
// whatever is left.
type execRunner struct {
	WaitDelay time.Duration
	// Stream, when set, receives the live output of `dcctl sim run` as it is written, so a
	// running simulator is visible in the pod's logs. Other commands are not streamed:
	// `sim create` prints what it minted.
	Stream io.Writer
}

// maxOutput bounds what a command's output keeps in memory. Only the tail is ever used
// (the exit log shows 400 bytes), and a simulator that fails the same way for a day must
// not grow the driver without limit.
const maxOutput = 16 << 10

// tailBuffer is an io.Writer that keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		return n, nil
	}
	if over := len(t.buf) + len(p) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	t.buf = append(t.buf, p...)
	return n, nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func (r execRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	c.Cancel = func() error {
		if err := c.Process.Signal(os.Interrupt); err != nil {
			return c.Process.Kill()
		}
		return nil
	}
	c.WaitDelay = r.WaitDelay
	buf := &tailBuffer{max: maxOutput}
	var w io.Writer = buf
	if r.Stream != nil && len(args) >= 2 && args[0] == "sim" && args[1] == "run" {
		w = io.MultiWriter(buf, r.Stream)
	}
	c.Stdout, c.Stderr = w, w
	err := c.Run()
	return buf.String(), err
}

// Driver performs a rotation and then keeps the current day's simulators running.
type Driver struct {
	Cfg Config
	// Dcctl is the dcctl binary; Simulator is passed to `dcctl sim run --simulator`.
	Dcctl     string
	Simulator string
	// ReachArgs are appended to every `dcctl sim create` and `dcctl sim destroy`: where
	// the instance is (--server, --instance, --host-header, --tls). CreateArgs are
	// appended to `sim create` only: flags destroy does not have (--ingress,
	// --mqtt-broker), which it refuses as unknown. Both are deployment facts, not
	// policy, so they come from the environment of the pod.
	ReachArgs  []string
	CreateArgs []string
	// ProbeArgs and AdminPassword let the driver ask the platform whether a tenant still
	// exists when dcctl has lost the sim's record (`dcctl tenant-deletion status`: --server,
	// --tls, --email). Without them a missing record is never taken as "the tenant is gone".
	ProbeArgs     []string
	AdminPassword string
	// Days tracks attempted creates, including ones interrupted before dcctl saved a record.
	Days *DayLedger
	// RecordsDir is dcctl's sim record directory. Older drivers may have records without
	// ledger entries.
	RecordsDir string
	// BaseControlPort is the first of the control ports; each scenario gets one.
	BaseControlPort int
	Runner          Runner
	Log             io.Writer
	// CheckEvery is how often Run looks at the clock for the end of the day (a minute
	// when zero); RestartPause is the first pause before a dead simulator is restarted
	// (two seconds when zero). Both exist so a test need not wait for them.
	CheckEvery   time.Duration
	RestartPause time.Duration
}

// Stable ports let today's saved records coexist with a changed scenario list.
func (d *Driver) controlPort(scenario string) int {
	return d.BaseControlPort + slices.Index(AllowedScenarios, scenario)
}

func (d *Driver) logf(format string, a ...any) {
	if d.Log != nil {
		fmt.Fprintf(d.Log, format+"\n", a...)
	}
}

// createArgs is the `dcctl sim create` command line for a scenario.
func (d *Driver) createArgs(scenario, name string) []string {
	args := []string{"sim", "create", name,
		"--manifest", scenario,
		"--seed", strconv.FormatInt(d.Cfg.Seed, 10),
		"--tenant-name", "Playground " + scenario,
		"--control-addr", fmt.Sprintf("http://localhost:%d", d.controlPort(scenario)),
	}
	args = append(args, d.ReachArgs...)
	return append(args, d.CreateArgs...)
}

// Rotate clears stale tenants before creating anything. A failed cleanup is retried
// on restart and prevents a persistent deletion failure from growing the live set.
func (d *Driver) Rotate(ctx context.Context, now time.Time) (Plan, error) {
	if err := d.Cfg.Validate(); err != nil {
		return Plan{}, err
	}
	p := PlanRotation(now, d.Cfg)
	saved, err := d.cleanup(ctx, p)
	if err != nil {
		return p, err
	}
	for i, name := range p.Create {
		if slices.Contains(saved, name) {
			record, err := os.ReadFile(filepath.Join(d.RecordsDir, name+".json"))
			if err != nil {
				return p, err
			}
			// Keep scenario identities in a saved record. Retry a create that was
			// interrupted while dcctl was writing it.
			if json.Valid(record) {
				continue
			}
		}
		if err := d.Days.Set(name, p.Day); err != nil {
			return p, err
		}
		if out, err := d.Runner.Run(ctx, d.Dcctl, d.createArgs(d.Cfg.Scenarios[i], name)...); err != nil {
			return p, fmt.Errorf("create %s: %w\n%s", name, err, out)
		}
		d.logf("created %s", name)
	}
	return p, nil
}

func (d *Driver) cleanup(ctx context.Context, p Plan) ([]string, error) {
	names, err := d.Days.Names()
	if err != nil {
		return nil, err
	}
	var saved []string
	if d.RecordsDir != "" {
		entries, err := os.ReadDir(d.RecordsDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read sim records: %w", err)
		}
		for _, entry := range entries {
			if name, ok := strings.CutSuffix(entry.Name(), ".json"); ok && entry.Type().IsRegular() {
				saved = append(saved, name)
			}
		}
	}

	names = append(names, saved...)
	slices.Sort(names)
	var stale []string
	for _, name := range slices.Compact(names) {
		m := rotationName.FindStringSubmatch(name)
		if m == nil || !slices.Contains(AllowedScenarios, m[1]) {
			continue
		}
		if day, err := strconv.ParseInt(strings.TrimPrefix(m[2], "d"), 10, 64); err == nil {
			if day > p.Day {
				return nil, fmt.Errorf("%s is from a future playground day, check the clock", name)
			}
			if day == p.Day {
				continue
			}
		}
		stale = append(stale, name)
	}
	var failures []error
	for _, name := range stale {
		if err := d.destroy(ctx, name); err != nil {
			failures = append(failures, fmt.Errorf("destroy %s: %w", name, err))
		}
	}
	return saved, errors.Join(failures...)
}

// A missing record can mean create was interrupted after the platform made the
// tenant. Keep the ledger entry until the platform confirms the tenant is gone.
func (d *Driver) destroy(ctx context.Context, name string) error {
	out, err := d.Runner.Run(ctx, d.Dcctl, append([]string{"sim", "destroy", name}, d.ReachArgs...)...)
	switch {
	case err == nil:
		d.logf("destroyed %s", name)
	case strings.Contains(out, noSuchSim):
		if err := d.confirmTenantGone(ctx, name); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w\n%s", err, out)
	}
	return d.Days.Forget(name)
}

// tenantActive is what `dcctl tenant-deletion status` says of a tenant that exists and is
// not being deleted; noDeletionRecord is what it says of a token with no tenant and no
// completed deletion. TestDcctlSourceStillMatchesWhatTheDriverAssumes pins both against
// dcctl's source.
const (
	tenantActive     = "the tenant is active and is not being deleted"
	noDeletionRecord = "no deletion record for tenant"
)

// confirmTenantGone asks the platform whether the sim's tenant still exists and returns nil
// only when it does not. Anything it cannot tell is an error.
func (d *Driver) confirmTenantGone(ctx context.Context, name string) error {
	if len(d.ProbeArgs) == 0 || d.AdminPassword == "" {
		return fmt.Errorf("%s has no sim record, and the driver cannot ask the platform whether its tenant still exists "+
			"(no probe is configured); the ledger entry is kept", name)
	}
	token := "sim-" + name
	args := append([]string{"tenant-deletion", "status", token}, d.ProbeArgs...)
	out, err := d.Runner.Run(ctx, d.Dcctl, append(args, "--password", d.AdminPassword)...)
	switch {
	case strings.Contains(out, tenantActive):
		return fmt.Errorf("%s has no sim record but its tenant %s is still live; dcctl cannot destroy it without the record, "+
			"so a superuser must delete the tenant by hand. The ledger entry is kept", name, token)
	case err == nil, strings.Contains(out, noDeletionRecord):
		return nil
	default:
		return fmt.Errorf("%s has no sim record, and whether tenant %s still exists could not be confirmed (the ledger entry is kept): %w\n%s",
			name, token, err, tail(out, 400))
	}
}

// Run rotates and then supervises one `dcctl sim run` per scenario.
// It returns nil when ctx is cancelled, and an error when the playground day ends with the
// pod still up: the exit is what hands the next day to a fresh start, which rotates.
func (d *Driver) Run(ctx context.Context, now func() time.Time) error {
	p, err := d.Rotate(ctx, now())
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	for _, name := range p.Create {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.supervise(runCtx, name)
		}()
	}
	every := d.CheckEvery
	if every <= 0 {
		every = time.Minute
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			stop()
			wg.Wait()
			return nil
		case <-tick.C:
			if Day(now(), d.Cfg.ResetHour) != p.Day {
				stop()
				wg.Wait()
				return fmt.Errorf("playground day %d ended, exiting so the next start rotates", p.Day)
			}
		}
	}
}

// supervise keeps one simulator running, restarting it with a growing pause.
func (d *Driver) supervise(ctx context.Context, name string) {
	base := d.RestartPause
	if base <= 0 {
		base = 2 * time.Second
	}
	pause := base
	for ctx.Err() == nil {
		started := time.Now()
		out, err := d.Runner.Run(ctx, d.Dcctl, "sim", "run", name, "--simulator", d.Simulator)
		if ctx.Err() != nil {
			return
		}
		d.logf("simulator for %s exited (%v), restarting in %s\n%s", name, err, pause, tail(out, 400))
		if time.Since(started) > time.Minute {
			pause = base
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		if pause < time.Minute {
			pause *= 2
		}
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

var errNotInCluster = errors.New("not running in a cluster: KUBERNETES_SERVICE_HOST is unset")
