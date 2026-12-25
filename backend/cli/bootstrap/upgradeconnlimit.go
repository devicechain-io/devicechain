// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"

	"github.com/fatih/color"
	pgx "github.com/jackc/pgx/v5"
)

// An upgrade re-sizes the instance's database login.
//
// 🔴 THE LIMIT IS SET BY BOOTSTRAP AND NEEDED BY THE RELEASE, AND ONLY AN UPGRADE MOVES
// BETWEEN RELEASES. instanceConnectionLimit is a function of the release — which areas a
// profile expands to, which of them open a relational pool, the pool size — and bootstrap
// writes it once, into CREATE ROLE. A bootstrap re-run over a live instance is refused, so
// nothing else ever revisits it: a release that needed more connections would roll its
// services onto a login capped for the previous one, and the store would refuse the new
// pods' pools mid-rollout while reporting itself healthy. Too LOW starves only the upgraded
// instance; too HIGH leaves budget granted that nothing uses, and admission of every other
// instance counts it.
//
// 🔴 GROW BEFORE THE ROLLOUT, SHRINK AFTER IT. The rollout is when the need peaks — a new
// pod holds a full pool before the old one lets go — so a larger limit has to be in place
// before it starts, and a smaller one only once the old release's pods are gone. A failed
// rollout shrinks nothing: the old pods may still be running.
//
// 🔴 A GROW IS ADMITTED, AND REFUSED BEFORE ANYTHING IS WRITTEN. The store's budget is
// shared, so a larger limit is admitted like a new instance — and an upgrade that could
// not get its connections must say so before the declaration, the operator or anything
// else has moved, not after half the instance is on the new release. The check at the
// start is the early answer; the grow re-runs admission under the lock, because the room
// may have been taken in between.

// loginResize is which way a login's CONNECTION LIMIT has to move.
type loginResize int

const (
	loginResizeNone loginResize = iota
	loginResizeGrow
	loginResizeShrink
)

// loginResizeFor decides which way a login holding have has to move to hold want.
//
// 🔴 EQUAL IS NOTHING, AND THAT INCLUDES ADMISSION. An operator may have lowered the
// store's --max-connections below what its instances already hold; that refuses new
// grants, and it must not refuse the upgrade of an instance that is asking for nothing
// new.
//
// A login with no limit at all (have < 0) is a grow: it was built before logins were
// admitted, so it is counted in no budget, and giving it a limit is entering the count.
func loginResizeFor(have, want int) loginResize {
	switch {
	case have < 0 || want > have:
		return loginResizeGrow
	case want < have:
		return loginResizeShrink
	default:
		return loginResizeNone
	}
}

// instanceLoginHave is what the store holds for the instance's login: its CONNECTION LIMIT
// (negative is none) and whether it can log in.
type instanceLoginHave struct {
	limit    int
	canLogin bool
}

// grows reports whether the login has to be admitted and written before a rollout that needs
// want connections: its limit is below want, it has none, or it cannot log in.
//
// 🔴 A DISABLED LOGIN IS A GROW, EVEN AT AN UNCHANGED LIMIT. NOLOGIN refuses new connections
// and ends none, so a login switched to it outside dcctl keeps serving the pooled sessions its
// pods already hold while every replacement connection — the rollout's new pods first — is
// refused. Admission counts such a login only for those sessions (grantedLimitsSQL), so the
// room it held may since have been given to another instance; enabling it again is entering
// the count, admitted like a login being created, exactly as areaLoginsGrow does for an area
// login and as bootstrap's convergence does when it says LOGIN again.
func (h instanceLoginHave) grows(want int) bool {
	return !h.canLogin || loginResizeFor(h.limit, want) == loginResizeGrow
}

// readInstanceLoginLimit reads the CONNECTION LIMIT of the instance's login and whether it can
// log in, refusing a login that is missing or that dcctl's provisioner did not make.
func readInstanceLoginLimit(ctx context.Context, q instanceDBQuerier, instance string) (instanceLoginHave, error) {
	login, found, err := readInstanceLogin(ctx, q, instance)
	switch {
	case err != nil:
		return instanceLoginHave{}, err
	case !found:
		// 🔴 AN INCONSISTENCY, NOT A LOGIN TO CREATE. The upgrade read this login's password
		// out of its Secret a moment ago, so the instance was given one; the store not
		// having it means something removed it outside dcctl, or the store was replaced
		// under a running instance. Creating one here would paper over whichever it was.
		return instanceLoginHave{}, fmt.Errorf("%w: instance %q has a database login Secret, but the relational store has no "+
			"login named %q — the two disagree, so the login was removed outside dcctl or the store was "+
			"replaced under the instance. Nothing has been changed; find out which before upgrading",
			errInstanceDatabaseNotOurs, instance, instance)
	}
	if err := login.refuseIfNotDcctls(instance); err != nil {
		return instanceLoginHave{}, err
	}
	return instanceLoginHave{limit: login.limit, canLogin: login.canLogin}, nil
}

// disabledLoginRefusal says, on a refused admission, that the login being admitted had been
// switched to NOLOGIN outside dcctl: the limit it is asked to hold may be the one it already
// has, so "up from" alone would not explain the refusal.
func disabledLoginRefusal(instance string, h instanceLoginHave, err error) error {
	if err == nil || h.canLogin {
		return err
	}
	return fmt.Errorf("instance %q's database login was switched to NOLOGIN outside dcctl — its open "+
		"sessions keep working, but no new connection can be made, so the rollout's pods could not "+
		"connect — and enabling it again is admitted like a new login: %w", instance, err)
}

// checkInstanceLoginResize reads the login's limit and, when the release needs more,
// asks whether the store would admit it — without changing anything. It returns the limit
// the login holds now.
func checkInstanceLoginResize(ctx context.Context, q instanceDBQuerier, instance string, admit connectionAdmission) (int, error) {
	return checkInstanceAndAreaLoginsResize(ctx, q, instance, admit, nil)
}

// checkInstanceAndAreaLoginsResize is checkInstanceLoginResize over the instance's login and
// its area logins together (areadbrole.go). An area login that does not exist yet is a grow:
// it enters the count. With no area logins it is exactly checkInstanceLoginResize.
func checkInstanceAndAreaLoginsResize(ctx context.Context, q instanceDBQuerier, instance string,
	admit connectionAdmission, areas []areaLimit) (int, error) {
	if err := validateAdmission(instance, admit); err != nil {
		return 0, err
	}
	login, err := readInstanceLoginLimit(ctx, q, instance)
	if err != nil {
		return 0, err
	}
	have := login.limit
	areaHave, err := readAreaLogins(ctx, q, instance, areas)
	if err != nil {
		return have, err
	}
	if !login.grows(admit.Limit) && !areaLoginsGrow(areaHave, areas) {
		return have, nil
	}
	return have, disabledLoginRefusal(instance, login,
		admitInstance(ctx, q, instance, admitted(peakAdmission(have, admit), peakAreaLimits(areaHave, areas))))
}

// peakAdmission is the instance login's limit while a rollout runs: the larger of what it
// holds and what this release needs. A login with no limit is counted at the need.
func peakAdmission(have int, admit connectionAdmission) connectionAdmission {
	if have > admit.Limit {
		return connectionAdmission{Limit: have, Budget: admit.Budget}
	}
	return admit
}

// growInstanceLogin raises the login's limit to admit.Limit when it holds less, admitting
// the larger limit under the same lock bootstrap admits under. It returns the limit the
// login held before.
func growInstanceLogin(ctx context.Context, q instanceDBQuerier, instance string, admit connectionAdmission,
	confirm func(context.Context) error) (int, error) {
	return growInstanceAndAreaLogins(ctx, q, instance, admit, nil, confirm)
}

// growInstanceAndAreaLogins is growInstanceLogin over the instance's login and its area logins
// together, under one admission. Every area login is then made to exist at the larger of its
// limit and its need, with the password its Secret holds (ensureAreaLogin) — on every upgrade,
// not only on a grow, so a login re-passworded or removed outside dcctl is put back before the
// rollout. With no area logins it is exactly growInstanceLogin.
//
// confirm is asked once the advisory lock is held, before the first login is changed: the lock
// can block for as long as another admission holds it, and a run whose cluster lock was
// reclaimed meanwhile must not then grow, enable or re-password anything.
func growInstanceAndAreaLogins(ctx context.Context, q instanceDBQuerier, instance string,
	admit connectionAdmission, areas []areaLogin, confirm func(context.Context) error) (int, error) {
	if err := validateAdmission(instance, admit); err != nil {
		return 0, err
	}
	unlock, err := lockLoginChanges(ctx, q, confirm)
	if err != nil {
		return 0, err
	}
	defer unlock()
	q = fencedLoginSession{q, confirm}
	// Read under the lock, not carried over from the check: this is the value admission
	// is decided on.
	login, err := readInstanceLoginLimit(ctx, q, instance)
	if err != nil {
		return 0, err
	}
	have := login.limit
	want := limitsOf(areas)
	areaHave, err := readAreaLogins(ctx, q, instance, want)
	if err != nil {
		return have, err
	}
	grow := login.grows(admit.Limit)
	if !grow && !areaLoginsGrow(areaHave, want) {
		return have, ensureAreaLogins(ctx, q, instance, areas, peakAreaLimits(areaHave, want))
	}
	peak := peakAdmission(have, admit)
	if err := admitInstance(ctx, q, instance, admitted(peak, peakAreaLimits(areaHave, want))); err != nil {
		return have, disabledLoginRefusal(instance, login, err)
	}
	switch {
	case !login.canLogin:
		// Enabled at the peak it was just admitted at — its own limit when that is the larger,
		// which the shrink after the rollout brings down — never at less than it holds.
		if err := enableInstanceLogin(ctx, q, instance, peak.Limit); err != nil {
			return have, err
		}
	case grow:
		if err := alterInstanceLoginLimit(ctx, q, instance, admit.Limit); err != nil {
			return have, err
		}
	}
	return have, ensureAreaLogins(ctx, q, instance, areas, peakAreaLimits(areaHave, want))
}

// An error past writer staging can follow a committed password change.
type activeLoginError struct{ error }

func (e activeLoginError) Unwrap() error { return e.error }

// ensureAreaLogins runs ensureAreaLogin for every area login at the limit given for it.
func ensureAreaLogins(ctx context.Context, q instanceDBQuerier, instance string, areas []areaLogin, limits []areaLimit) error {
	// A staging failure stops the upgrade before Helm can restart pods. Finish
	// every dormant role before changing a password used by the old release.
	for _, staging := range []bool{true, false} {
		for i, l := range areas {
			if stagedWriter(l.Area) != staging {
				continue
			}
			l.Limit = limits[i].Limit
			if err := ensureAreaLogin(ctx, q, instance, l); err != nil {
				if !staging {
					return activeLoginError{err}
				}
				return err
			}
		}
	}
	return nil
}

// shrinkInstanceLogin lowers the login's limit to admit.Limit when it holds more. It returns
// the limit the login held before.
//
// 🔴 IT COMPARES AGAINST WHAT THE LOGIN HOLDS, NOT AGAINST WHETHER THIS RUN GREW IT. A
// re-run after a rollout that failed on an earlier attempt finds the login still at the
// old release's larger limit, grew nothing, and must still bring it down.
//
// No admission and no lock: a smaller limit can only make an admission running beside it
// count more than is granted, never less.
func shrinkInstanceLogin(ctx context.Context, q instanceDBQuerier, instance string, admit connectionAdmission) (int, error) {
	if err := validateAdmission(instance, admit); err != nil {
		return 0, err
	}
	login, err := readInstanceLoginLimit(ctx, q, instance)
	if err != nil {
		return 0, err
	}
	have := login.limit
	if loginResizeFor(have, admit.Limit) != loginResizeShrink {
		return have, nil
	}
	return have, alterInstanceLoginLimit(ctx, q, instance, admit.Limit)
}

// alterInstanceLoginLimit sets the login's limit and nothing else — no PASSWORD, which
// an upgrade reads and never writes.
func alterInstanceLoginLimit(ctx context.Context, q instanceDBQuerier, instance string, limit int) error {
	if _, err := q.Exec(ctx, fmt.Sprintf("ALTER ROLE %s CONNECTION LIMIT %d",
		pgx.Identifier{instance}.Sanitize(), limit)); err != nil {
		return fmt.Errorf("setting the connection limit of the login for instance %q: %w", instance, err)
	}
	return nil
}

// enableInstanceLogin gives a login switched to NOLOGIN outside dcctl its LOGIN back, at limit.
// No PASSWORD, as alterInstanceLoginLimit: NOLOGIN leaves the password the instance's Secret
// holds in place, and an upgrade reads that password and never writes it.
func enableInstanceLogin(ctx context.Context, q instanceDBQuerier, instance string, limit int) error {
	if _, err := q.Exec(ctx, fmt.Sprintf("ALTER ROLE %s LOGIN CONNECTION LIMIT %d",
		pgx.Identifier{instance}.Sanitize(), limit)); err != nil {
		return fmt.Errorf("enabling the login for instance %q again: %w", instance, err)
	}
	return nil
}

// upgradeLoginSession opens a session on the shared store as the provisioner. Indirected
// so the steps below can be driven against a real PostgreSQL without a cluster, and so a
// dry run can prove it opens none.
var upgradeLoginSession = func(ctx context.Context, st *State, fn func(instanceDBQuerier) error) error {
	return withProvisionerSession(ctx, st, st.Install.Outputs.Rdb, fn)
}

// upgradeLoginNeed is how many connections this release needs the instance's login, and each
// of its area logins, to hold.
func upgradeLoginNeed(st *State) (connectionNeed, error) {
	need, err := relationalProvisioningNeed(st)
	if err != nil {
		return connectionNeed{}, fmt.Errorf("sizing this instance's connection limit: %w", err)
	}
	return need, nil
}

// upgradeLoginAdmission is limit, admitted against the budget of the store the install
// record names.
func upgradeLoginAdmission(st *State, limit int) (connectionAdmission, error) {
	if st.Install == nil {
		return connectionAdmission{}, errors.New("no install record was read for this cluster, so the " +
			"relational store holding this instance's login cannot be found")
	}
	return connectionAdmission{Limit: limit, Budget: st.Install.Outputs.Rdb.MaxConnections}, nil
}

// precheckUpgradeLogin answers, before the upgrade writes anything, whether the store can
// give this release the connections it needs.
//
// 🔴 A DRY RUN OPENS NO SESSION. The budget check first converges the provisioner
// role first, as the database superuser — an idempotent write, but a write, and a
// rehearsal writes nothing. A read-only session would need the provisioner to be signed
// in to without being converged, which is a second path to the store kept only for this
// line. So a rehearsal says what the real run checks, the way the bootstrap's budget
// check does under --dry-run.
func precheckUpgradeLogin(ctx context.Context, st *State) error {
	need, err := upgradeLoginNeed(st)
	if err != nil {
		return err
	}
	if st.DryRun {
		wouldDo(fmt.Sprintf("check the instance's database login against this release's need of %d "+
			"connections, re-sizing it (grow before the rollout, shrink after) and refusing a grow the "+
			"relational store has no budget for", need.Instance))
		for _, a := range need.Areas {
			if stagedWriter(a.Area) {
				wouldDo(fmt.Sprintf("stage the %s database role with NOLOGIN and mint its Secret if missing", a.Area))
				continue
			}
			wouldDo(fmt.Sprintf("make area %s's database login %s exist with %d connections, minting its "+
				"Secret %s if it is absent", a.Area, areaRoleName(st.Instance, a.Area), a.Limit,
				areaDatabaseSecretName(st.Instance, a.Area)))
		}
		return nil
	}
	admit, err := upgradeLoginAdmission(st, need.Instance)
	if err != nil {
		return err
	}

	doing("checking the instance's database login against this release's connection need")
	var have int
	err = upgradeLoginSession(ctx, st, func(q instanceDBQuerier) (err error) {
		if admit, err = foldStagedServing(ctx, q, st.Instance, admit, need.Areas, func(i int) { need.Areas[i].Limit = 0 }); err != nil {
			return err
		}
		have, err = checkInstanceAndAreaLoginsResize(ctx, q, st.Instance, admit, need.Areas)
		return err
	})
	if errors.Is(err, errNoConnectionBudget) {
		err = fmt.Errorf("this release needs instance %q's database login to hold %d connections, up from %s, "+
			"and nothing has been changed: %w%s%s", st.Instance, admit.Limit, describeLoginLimit(have), err,
			describeConnectionShares(st), overlayBudgetHint(st))
	}
	if err != nil {
		return fail("checking the instance's database login", asBudgetRefusal(err))
	}
	done()
	return nil
}

// resizeUpgradeLogin moves the login's limit in one direction, printing what it did.
// Indirected so the rollout's bracket can be driven without a store; the SQL is
// growInstanceLogin and shrinkInstanceLogin, tested against a real PostgreSQL.
var resizeUpgradeLogin = func(ctx context.Context, st *State, dir loginResize) error {
	need, err := upgradeLoginNeed(st)
	if err != nil {
		return err
	}
	admit, err := upgradeLoginAdmission(st, need.Instance)
	if err != nil {
		return err
	}
	what := "sizing the instance's database login for the rollout"
	if dir == loginResizeShrink {
		what = "trimming the instance's database login to this release's need"
	}
	doing(what)
	// The area logins' Secrets before the grow, which gives each login its Secret's password.
	// An instance that runs no area-bound relational area reads none.
	var areas []areaLogin
	if dir == loginResizeGrow {
		if areas, err = areaDatabaseLogins(ctx, st, need.Areas); err != nil {
			return fail(what, err)
		}
	}
	var have int
	err = upgradeLoginSession(ctx, st, func(q instanceDBQuerier) (err error) {
		if dir == loginResizeShrink {
			confirm := lockFence(st, "trimming the database logins")
			unlock, err := lockLoginChanges(ctx, q, confirm)
			if err != nil {
				return err
			}
			defer unlock()
			q = fencedLoginSession{q, confirm}
			if have, err = shrinkInstanceLogin(ctx, q, st.Instance, admit); err != nil {
				return err
			}
			return shrinkAreaLogins(ctx, q, st.Instance, need.Areas)
		}
		if admit, err = foldStagedServing(ctx, q, st.Instance, admit, limitsOf(areas), func(i int) { areas[i].Limit = 0 }); err != nil {
			return err
		}
		have, err = growInstanceAndAreaLogins(ctx, q, st.Instance, admit, areas,
			lockFence(st, "changing the database logins"))
		// Even a fresh mint may now be installed. From here on, compare
		// generations for every consumer, including on a partial failure.
		var active activeLoginError
		if err == nil || errors.As(err, &active) {
			clear(st.mintedAreaLogins)
		}
		return err
	})
	if errors.Is(err, errNoConnectionBudget) {
		// 🔴 THE CHECK AT THE START PASSED, SO SOMETHING TOOK THE ROOM SINCE — and by now the
		// declaration and the operator have moved. Said, because "re-run" is the remedy and
		// the operator needs to know it finishes rather than repeats.
		err = fmt.Errorf("this release needs instance %q's database login to hold %d connections, up from %s, "+
			"and the room it had when this upgrade started has been taken since. The operator has been "+
			"upgraded and the instance's services have NOT; make room and re-run `dcctl upgrade` to finish: %w%s",
			st.Instance, admit.Limit, describeLoginLimit(have), err, describeConnectionShares(st))
	}
	if err != nil && dir == loginResizeShrink && st.pause == nil && !errors.Is(err, ErrClaimLost) {
		// 🔴 A FAILED SHRINK WARNS; IT DOES NOT FAIL THE UPGRADE. By now the services are on
		// the new release and running, and all a limit left too high costs is budget
		// reserved that nothing uses — no instance is broken by it. Failing here would skip
		// the report of what moved and the escrow check that follow, and tell an operator
		// with a working upgrade that it failed. So it is said, loudly, with the remedy:
		// the shrink compares against what the login holds, so a re-run finishes it.
		fmt.Println(color.YellowString("failed."))
		from := ""
		if have > 0 {
			from = fmt.Sprintf(" from %d", have)
		}
		fmt.Println(color.YellowString("warning: the services are on the new release; trimming the "+
			"instance's database login's connection limit%s to %d failed: %v\n  it holds more of the "+
			"store's budget than it needs; re-run `dcctl upgrade` to finish it", from, admit.Limit, err))
		return nil
	}
	if err != nil {
		return fail(what, asBudgetRefusal(err))
	}
	if loginResizeFor(have, admit.Limit) == dir {
		fmt.Println(color.GreenString("%s → %d connections.", describeLoginLimit(have), admit.Limit))
		return nil
	}
	done()
	return nil
}

func describeLoginLimit(limit int) string {
	if limit < 0 {
		return "unlimited"
	}
	return fmt.Sprint(limit)
}

// rolloutWithLoginResize runs a rollout between growing the instance's login to this
// release's need and shrinking it back down. A rollout that fails shrinks nothing.
//
// 🔴 A FUNCTION OF ITS OWN SO THE BRACKET IS SOMETHING A TEST CAN BREAK. Upgrade sits
// behind a live cluster from its first line, so a grow that moved after the rollout, or a
// shrink that ran over a failed one, would break nothing a unit test could reach.
func rolloutWithLoginResize(ctx context.Context, st *State, rollout func() error) error {
	if err := resizeUpgradeLogin(ctx, st, loginResizeGrow); err != nil {
		return err
	}
	// 🔴 THE GROW AND THE SHRINK ARE WRITES TO THE DATABASE ROLE, AND THE ROLLOUT BETWEEN THEM
	// IS MINUTES LONG: the lock is asked again before Helm and before the shrink.
	if err := stillHoldsTheCluster(ctx, st, "rolling out the instance's services"); err != nil {
		return err
	}
	// Nothing to do except on a store restored from before the cutover.
	if err := settleRestoredSchemas(ctx, st); err != nil {
		return err
	}
	if err := rollout(); err != nil {
		return err
	}
	if err := stillHoldsTheCluster(ctx, st, "trimming the instance's database login"); err != nil {
		return err
	}
	return resizeUpgradeLogin(ctx, st, loginResizeShrink)
}

// upgradeRollout is the upgrade's rollout and everything that follows it, in the order that
// leaves the instance finished before anything is allowed to fail the run:
//
//  1. rollout, bracketed by the login grow and shrink (rolloutWithLoginResize);
//  2. afterRollout, the work owed because the services now run the new release (the broker's
//     callout encryption);
//  3. gate, a check on the result that fails the run with its reason (the Gateway's
//     certificate).
//
// 🔴 THE GATE IS LAST ON PURPOSE. It used to run inside the bracket, so a gate that failed
// after the services had rolled skipped the shrink (the login stayed grown) and the callout
// encryption (the broker stayed held back) on an upgrade whose services already ran the new
// release. A gate reports; it must never be what leaves work undone.
func upgradeRollout(ctx context.Context, st *State, rollout, afterRollout, gate func() error) error {
	if err := rolloutWithLoginResize(ctx, st, rollout); err != nil {
		return err
	}
	if err := afterRollout(); err != nil {
		return err
	}
	return gate()
}
