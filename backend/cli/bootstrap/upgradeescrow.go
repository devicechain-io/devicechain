// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/secrets/escrow"
	"github.com/devicechain-io/dcctl/internal/secretenv"
	"github.com/fatih/color"
)

// escrowOutcome is what an upgrade found where this instance's second copy of its
// root key should be.
type escrowOutcome string

const (
	escrowVerified              escrowOutcome = "verified"
	escrowWritten               escrowOutcome = "written"
	escrowAbsent                escrowOutcome = "absent"
	escrowProtectsADifferentKey escrowOutcome = "protects a different key"
	escrowUnreadable            escrowOutcome = "unreadable"
	escrowNoRootKey             escrowOutcome = "no root key"
	// escrowPresentNotOpened is an artifact whose header names the running key, which this run
	// had no passphrase to open. The header is cleartext: it is not proof the artifact opens.
	escrowPresentNotOpened escrowOutcome = "present, not opened (no passphrase was given to open it)"
	// escrowDoesNotOpen is an artifact whose header names the running key, which the passphrase
	// given did not open to that key: damaged, or written under another passphrase.
	escrowDoesNotOpen escrowOutcome = "does not open"
)

// reconcileUpgradeEscrow checks that the instance's root-key escrow still protects
// the key the instance is running on, and writes one when there is none and a
// passphrase to protect it with.
//
// 🔴 THIS JOB LOST ITS HOME WHEN BOOTSTRAP BECAME A CREATE VERB, and it is not a
// small one. Two published behaviours depended on being able to re-run a bootstrap
// over a live instance: an instance first built with --no-escrow could gain an
// escrow later, and an existing artifact was checked against the running key on every
// run. Both are documented, in both locales. Withdrawing the re-run without moving
// them would have left an instance whose only copy of its root key is inside the
// cluster, with no supported way to make a second one — and losing that key makes
// every stored secret permanently unreadable, including from a database backup,
// because no DeviceChain backup contains etcd.
//
// 🔑 THE FINGERPRINT CHECK IS FREE; VERIFICATION IS NOT. An artifact records a
// FINGERPRINT of the key it protects in cleartext, so every upgrade checks, without
// asking for anything, that it still names the running key, and catches the orphan.
// But the fingerprint is a claim: damage to the ciphertext leaves it intact. So the
// artifact is called verified only when the upgrade was given its passphrase (a file or
// the environment, never a prompt) and it opened to the running key; without one it is
// "present, not opened".
//
// 🔴 IT WARNS AND DOES NOT FAIL. An escrow problem is about a future disaster; the
// upgrade in front of it is about the running instance. Blocking a security patch
// because a backup artifact is stale would be trading a certain problem for a
// hypothetical one — and an operator who cannot upgrade will find a way around this
// check rather than fix it.
// The outcome is RETURNED as well as printed, so a test can tell which of these
// states was reached. Asserting only on the file left behind cannot: WriteEscrow
// refuses to overwrite an artifact that is already there, so "the mismatched file was
// not replaced" stays true even if this branch stopped distinguishing a mismatch from
// an absence. Two enforcers of one property is good; a test that cannot say which one
// is holding is not.
func reconcileUpgradeEscrow(st *State, rootKeyBase64 string, opts UpgradeOptions) escrowOutcome {
	if rootKeyBase64 == "" {
		// There is no such thing as an instance that uses no secret store: user-management
		// seals the JWT signing key under the root key in every profile, and refuses to
		// start without one. dcctl mints a key at bootstrap, so a configuration with none
		// was edited outside dcctl — and the instance just upgraded cannot sign anyone in.
		// That is a bigger problem than a missing escrow, so it is named instead of one.
		// Still a warning rather than a failure, for the reason above: the upgrade has
		// already been applied, and refusing now would change nothing about it.
		fmt.Println(color.YellowString(
			"  ⚠️  This instance's configuration carries NO instance root key\n" +
				"     (infrastructure.secrets.rootKey). Every instance needs one: user-management\n" +
				"     seals the token-signing key under it and will not start without it, so no one\n" +
				"     can sign in. There is no key here to escrow."))
		return escrowNoRootKey
	}

	path, err := resolveEscrowPath(st.Instance, escrowPathToCheck(st.Instance, opts.EscrowFile))
	if err != nil {
		fmt.Println(color.YellowString("  Could not work out where this instance's escrow lives (%v)", err))
		return escrowUnreadable
	}

	raw, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		return writeMissingEscrow(st, rootKeyBase64, path, opts)
	case err != nil:
		fmt.Println(color.YellowString(
			"  Could not read the root-key escrow at %s (%v), so it has not been checked against\n"+
				"  the key this instance is running on.", path, err))
		return escrowUnreadable
	}

	art, err := escrow.Decode(raw)
	if err != nil {
		fmt.Println(color.YellowString(
			"  ⚠️  %s exists but is not a readable escrow artifact (%v). This instance's root key\n"+
				"     may have no usable second copy. Move the file aside and re-run with\n"+
				"     --escrow-passphrase-file to write a fresh one.", path, err))
		return escrowUnreadable
	}

	key, err := base64.StdEncoding.DecodeString(rootKeyBase64)
	if err != nil {
		fmt.Println(color.YellowString("  Could not read this instance's root key to check its escrow (%v)", err))
		return escrowUnreadable
	}
	defer zeroBytes(key)

	if !art.Matches(key) {
		// 🔴 THE WORST STATE THERE IS, AND IT IS SILENT WITHOUT THIS. An artifact that
		// looks like an escrow, is stored like an escrow, and protects a DIFFERENT key
		// — most often one belonging to an instance of the same name that was
		// destroyed and rebuilt. It is discovered during a restore, which is the one
		// moment it cannot be fixed.
		fmt.Println(color.YellowString(
			"  ⚠️  The escrow artifact at %s does NOT protect the root key this instance is\n"+
				"     running on. It probably belongs to an earlier instance of the same name.\n"+
				"     Restoring from it would recover a cluster that cannot read its own secrets.\n"+
				"     Move it aside and re-run with --escrow-passphrase-file to write the right one.",
			path))
		return escrowProtectsADifferentKey
	}
	rememberEscrowPath(st.Instance, path, opts.EscrowFile)
	pass := escrowPassphraseWithoutAsking(opts.EscrowPassphraseFile)
	if pass == "" {
		fmt.Printf("  %s %s\n", color.WhiteString("Root-key escrow:"), color.YellowString(
			"present at %s and names the running key, but not opened (no passphrase was given).\n"+
				"     Check that it opens: dcctl secrets escrow verify %s --instance %s --open", path, path, st.Instance))
		return escrowPresentNotOpened
	}
	if err := openMatchesKey(art, pass, key); err != nil {
		fmt.Println(color.YellowString(
			"  ⚠️  The escrow artifact at %s names the root key this instance is running on, but %v.\n"+
				"     Its header matches; what it protects could not be confirmed, so as it stands it may\n"+
				"     recover nothing. Check the passphrase, or move the file aside and re-run with\n"+
				"     --escrow-passphrase-file to write a fresh one.", path, err))
		return escrowDoesNotOpen
	}
	fmt.Printf("  %s %s\n", color.WhiteString("Root-key escrow:"),
		color.GreenString("verified: it opened to the running key"))
	return escrowVerified
}

// escrowPathToCheck is where an upgrade looks for the instance's escrow: the path given
// with --escrow-file, else the one recorded when the instance was bootstrapped with a
// custom --escrow-file, else (returned empty) the default.
//
// 🔴 WITHOUT THE RECORD THE CHECK WAS BLIND TO A CUSTOM PATH, and said the instance had no
// escrow, which tells an operator who did the right thing that they did not. A record that
// cannot be read is the same as none: the default is checked, as before.
func escrowPathToCheck(instance, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if rec, err := ReadInstanceRecord(instance); err == nil {
		return rec.EscrowPath
	}
	return ""
}

// EscrowPlanPathToRecord is EscrowPathToRecord for a settled plan: where the artifact was
// written, or, for a restore (which writes none), the artifact the key was restored from,
// which stays the instance's second copy. A dry run's restore plan names it too; the record
// is not written on a dry run.
func EscrowPlanPathToRecord(instance string, plan EscrowPlan) string {
	path := plan.Path
	if path == "" && plan.RestoredFrom != "" {
		if abs, err := filepath.Abs(plan.RestoredFrom); err == nil {
			path = abs
		} else {
			path = plan.RestoredFrom
		}
	}
	return EscrowPathToRecord(instance, path)
}

// EscrowPathToRecord is what InstanceRecord.EscrowPath should hold for an artifact at path:
// empty when that is the default location, which needs no record.
func EscrowPathToRecord(instance, path string) string {
	if path == "" {
		return ""
	}
	def, err := DefaultEscrowPath(instance)
	if err != nil {
		return path
	}
	abs, aerr := filepath.Abs(path)
	defAbs, derr := filepath.Abs(def)
	if aerr == nil && derr == nil && abs == defAbs {
		return ""
	}
	return path
}

// rememberEscrowPath records, on an instance that has a record, the custom location an
// upgrade was told its escrow lives at, so the next upgrade finds it without the flag. It
// only runs for an explicit --escrow-file, never fabricates a record, and a failure is a
// note rather than a stop: the escrow itself is already settled.
func rememberEscrowPath(instance, path, explicit string) {
	if explicit == "" {
		return
	}
	want := EscrowPathToRecord(instance, path)
	rec, err := ReadInstanceRecord(instance)
	if err != nil || rec.EscrowPath == want {
		return
	}
	rec.EscrowPath = want
	if err := WriteInstanceRecord(rec); err != nil {
		fmt.Println(color.YellowString("  Could not record the escrow location for later upgrades (%v).", err))
	}
}

// writeMissingEscrow writes the second copy an instance does not have, when there is
// a passphrase to protect it with.
func writeMissingEscrow(st *State, rootKeyBase64, path string, opts UpgradeOptions) escrowOutcome {
	// 🔴 ONLY FROM A FILE OR THE ENVIRONMENT, NEVER A PROMPT. An upgrade is the verb
	// most likely to be run unattended, and a command that stops halfway through
	// moving a live instance to ask for a passphrase is a command that hangs a
	// pipeline mid-rollout. Bootstrap may prompt because it has not touched anything
	// yet; this one has.
	pass := escrowPassphraseWithoutAsking(opts.EscrowPassphraseFile)
	if pass == "" {
		fmt.Println(color.YellowString(
			"  ⚠️  This instance's root key has no escrow at %s, so the only copy of it is inside\n"+
				"     the cluster: losing the cluster would make every stored secret permanently\n"+
				"     unreadable, even from a database backup. Re-run with\n"+
				"     --escrow-passphrase-file <path> (or $%s) to write one.",
			path, EscrowPassphraseEnv))
		return escrowAbsent
	}

	if err := WriteEscrow(EscrowPlan{Path: path, Passphrase: pass}, rootKeyBase64,
		st.Instance, time.Now().UTC()); err != nil {
		fmt.Println(color.YellowString("  ⚠️  Could not write the root-key escrow: %v", err))
		return escrowAbsent
	}
	fmt.Printf("  %s %s\n", color.WhiteString("Root-key escrow:"),
		color.GreenString("written to "+path+" (this instance had none)"))
	rememberEscrowPath(st.Instance, path, opts.EscrowFile)
	return escrowWritten
}

// escrowPassphraseWithoutAsking reads the passphrase from a file or the environment,
// and returns "" when neither has one.
//
// 🔴 IT DOES NOT FALL BACK TO A PROMPT, AND THAT IS THE DIFFERENCE FROM THE BOOTSTRAP
// PATH. This runs at the END of an upgrade, after the operator, the configuration
// document and the release have all moved. Bootstrap may stop and ask because it has
// not touched anything yet; stopping here to ask for a secret would block a finished
// rollout on somebody noticing a prompt — and the thing being asked for is optional.
// An absent passphrase is reported and the upgrade completes.
func escrowPassphraseWithoutAsking(file string) string {
	if file != "" {
		raw, warning, err := readPassphraseFile(file)
		if err != nil {
			fmt.Println(color.YellowString("  Could not read the escrow passphrase file: %v", err))
			return ""
		}
		if warning != "" {
			fmt.Println(color.YellowString("  warning: %s", warning))
		}
		// Trailing newlines only, matching the bootstrap path: `echo secret > pass.txt`
		// is how this file gets made, and a passphrase carrying a "\n" would open
		// nothing when typed by hand later.
		return strings.TrimRight(string(raw), "\r\n")
	}
	if pass, ok := secretenv.LookupEscrowPassphrase(); ok {
		return pass
	}
	return ""
}
