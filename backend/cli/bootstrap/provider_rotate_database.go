// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/secrets"
)

var errRotateDB = errors.New("provider rotation stopped. Check both database markers, exact login and credential state, session drain and adoption scope before retrying")

func (x *rotationRun) offline(ctx context.Context) error {
	r := x.r
	if err := r.guard(ctx); err != nil {
		return err
	}
	if !providerWritersOffline(ctx, r.c.typed, r.p.Namespace) {
		return errRotateDB
	}
	if err := r.rotationConsumers(ctx, nil); err != nil {
		return err
	}
	return r.exposure(ctx, 0)
}

// Read both sides of a cutover on every invocation. A failed commit reply
// never selects the old password or authorizes another signer rotation.
func (x *rotationRun) database(ctx context.Context, apply bool) error {
	p, o := x.r.p, x.o
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	if err != nil || len(ca) == 0 || !bytes.Equal(ca, x.run.inputs["db-ca.crt"]) {
		return errCustody
	}
	var before func(context.Context) error
	if apply {
		before = x.offline
		if err = before(ctx); err != nil {
			return err
		}
	}
	rot := x.r.fence.lifecycle.state.Rotation
	x.landed = false
	active := maps.Clone(x.run.inputs)
	dbs := p.installDatabases(active)
	switched := false
	if o.Credential == "identity-db" || o.Credential == "fleet-db" {
		d, area, key := dbs.Identity, "user-management", "identity-runtime"
		if o.Credential == "fleet-db" {
			d, area, key = dbs.Fleet, "fleet", "fleet-runtime"
		}
		switched, err = d.RotateRuntimePassword(ctx, ca, area, string(x.next[key]), scramSHA256Verifier, before)
		if errors.Is(err, provider.ErrAdoptionKeyLogging) || errors.Is(err, provider.ErrRuntimePasswordUnknown) || errors.Is(err, provider.ErrRuntimeSessionsHeld) {
			return err
		}
		if err != nil {
			// The rotation names the failed step in text without a secret.
			return errors.Join(err, errRotateDB)
		}
		if !x.acceptsPassword(switched, apply) {
			return errRotateDB
		}
		if switched {
			active[key] = x.next[key]
			x.landed = true
		}
	}
	run := *x.run
	run.um, run.fleet, err = p.connections(active)
	if err != nil {
		return errCustody
	}
	defer run.close()
	if run.connect(ctx) != nil || run.um.verify(ctx) != nil || run.fleet.verify(ctx) != nil {
		return errRotateDB
	}
	store, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: x.key}, run.um.db)
	if err != nil {
		return errCustody
	}
	accounts, grants := run.operators(store, x.fp)
	grants.BeforeCommit = before
	accounts.BeforeCommit = before
	if ok, e := grants.Completed(ctx); e != nil || !ok {
		return errRotateDB
	}
	if o.Credential == "adoption" {
		old, _ := providerAdoption(active["adoption-keys.json"], p.Project)
		next, _ := providerAdoption(x.next["adoption-keys.json"], p.Project)
		switched, err = grants.RotateAdoption(ctx, old, next, apply)
		if err != nil || !x.acceptsState(switched, apply) {
			return errRotateDB
		}
		if switched {
			active["adoption-keys.json"] = x.next["adoption-keys.json"]
			x.landed = true
		}
	}
	var keys map[string]string
	if json.Unmarshal(active["adoption-keys.json"], &keys) != nil || len(keys) != 1 {
		return errCustody
	}
	if report := p.installDatabases(active).VerifyAdoption(ctx, p.Project, keys[p.Project]); len(report.Problems) != 0 || report.State != "adoption verified" {
		return adoptionRefusal(report, errRotateDB)
	}
	signing := o.Compromised || o.Credential == "signing"
	old := ""
	if !x.fresh {
		old = rot.OldSigner
	}
	if signing && apply && grants.EndBrowserSessions(ctx, true) != nil {
		return errRotateDB
	}
	kid, done, err := accounts.ProviderSigner(ctx, o.Request, old, o.Compromised, apply && signing)
	if err != nil || !signing && done || signing && !x.acceptsState(done, apply) {
		return errRotateDB
	}
	// The offline drain is proved before recording the switch. Once
	// retired, publication may already have admitted new sessions, even
	// if an interrupted attempt subsequently withdrew the routes.
	if done && (apply || rot.Step != "retired") && grants.EndBrowserSessions(ctx, false) != nil {
		return errRotateDB
	}
	x.landed = x.landed || done
	x.r.signer = kid
	run.close()
	if apply {
		report := p.checkProviderAdoption(ctx, run.k, active, true, x.r.fence)
		if len(report.Problems) != 0 || report.State != "adoption verified" {
			return adoptionRefusal(report, errRotateDB)
		}
	}
	return nil
}

// A compromised rotation also accepts a database where only the candidate
// password works: an administrator may have set it to lock out a holder of
// the leaked password before dcctl could run. dcctl still ends every other
// session of the role before it uses the candidate. A read-only pass
// (apply=false) runs with no fence and changes nothing; acceptance there
// only lets the run reach the apply=true pass, which always follows and
// fences, settles and proves the sessions before the switch is recorded.
func (x *rotationRun) acceptsPassword(changed, apply bool) bool {
	return x.o.Compromised && changed || x.acceptsState(changed, apply)
}

func (x *rotationRun) acceptsState(changed, apply bool) bool {
	if x.fresh {
		return !changed
	}
	if apply {
		return changed
	}
	switch x.r.fence.lifecycle.state.Rotation.Step {
	case "staging":
		return !changed
	case "draining":
		return true // the database commit may have won the race
	case "aborting":
		// Either: no switch leaves this run refused, a switch takes the
		// abort back to draining.
		return true
	case "switching", "proving", "retiring", "retired":
		return changed
	}
	return false
}

// The adoption proof never sends a key over a login with unsafe logging.
var errParameterLogging = fmt.Errorf("%w. Keep the fleet owner and runtime logins out of parameter auditing and SQL-logging proxies, then retry", provider.ErrAdoptionKeyLogging)

// Surface only known states. Never print arbitrary database diagnostics.
func adoptionRefusal(report provider.DatabaseReport, refused error) error {
	if slices.Contains(report.Problems, provider.ProblemAdoptionKey) {
		refused = errors.Join(errors.New("project adoption key mismatch. Check the project and original adoption key"), refused)
	}
	switch report.State {
	case "disabled", "partially enabled":
		refused = errors.Join(fmt.Errorf("Fleet adoption row security is %s. Check activation on both adoption tables before retrying", report.State), refused)
	}
	if !slices.Contains(report.Problems, provider.ProblemParameterLogging) {
		return refused
	}
	if report.UnsafeLoggingSetting != "" {
		return errors.Join(fmt.Errorf("unsafe PostgreSQL setting %s. %w", report.UnsafeLoggingSetting, errParameterLogging), refused)
	}
	return errors.Join(errParameterLogging, refused)
}
