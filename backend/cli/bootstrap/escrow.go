// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/secrets/escrow"
	"github.com/devicechain-io/dcctl/dcdir"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/secretenv"
	"github.com/fatih/color"
	"golang.org/x/term"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// The instance secret-store root key (ADR-059) wraps every per-secret DEK, and
// bootstrap mints it in memory and hands it to Helm. Its only durable copy is then
// the instance K8s Secret — which lives in etcd, and etcd is in NO backup this
// platform takes: CNPG archives Postgres WAL and the Timescale backup covers
// Timescale. Neither contains a byte of the key.
//
// The failure that follows is the reason this file exists, and it is invisible
// until the worst possible moment. Restoring a database backup IN PLACE works
// perfectly, because etcd still holds the key — which is exactly the drill an
// operator is most likely to have run. Restoring the same backup to a FRESH
// cluster rehydrates ciphertext that nothing alive can decrypt, reports no error
// while doing it, and only surfaces when a service tries to read a stored
// credential. There is no recovery from that point: the key is not derivable, and
// the wrapped DEKs are not brute-forceable.
//
// So escrow is ON BY DEFAULT and must be opted OUT of. An opt-IN escrow would
// reproduce the exact gap it exists to close — an operator who does not know about
// this failure mode is precisely the operator who would not pass the flag. The cost
// of that choice is that a non-interactive bootstrap with no passphrase now FAILS
// rather than quietly producing an unrecoverable instance; --no-escrow is the
// one-word answer for a throwaway, and --dev implies it.
const (
	// EscrowPassphraseEnv supplies the passphrase to an automated bootstrap that has
	// no terminal to prompt at. dcctl takes it out of its own environment at process
	// start (secretenv.Capture), so no child it starts inherits it.
	EscrowPassphraseEnv = secretenv.EscrowPassphrase

	// EscrowFileExt is the artifact suffix. destroy keys on it to decide what to
	// spare, so it is a constant rather than a literal in two places.
	EscrowFileExt = ".escrow"

	// escrowFileMode keeps the artifact readable only by its owner. It is not the
	// protection — the passphrase is — but a key file that is world-readable on a
	// shared box gives an attacker unlimited offline guesses at that passphrase.
	escrowFileMode = 0o600
	escrowDirMode  = 0o700
)

// EscrowFlags is the raw operator input, before any of it has been reconciled.
type EscrowFlags struct {
	// File overrides where the artifact is written (default: DefaultEscrowPath).
	File string
	// PassphraseFile reads the passphrase from a file instead of the environment
	// or a prompt.
	PassphraseFile string
	// NoEscrow opts out entirely. See the note above for why this is the flag
	// rather than its inverse.
	NoEscrow bool
	// RestoreFile seeds the instance's root key FROM an existing artifact instead
	// of minting a fresh one — the disaster-recovery direction.
	RestoreFile string
	// DryRun suppresses passphrase acquisition. A dry run writes nothing, so it must
	// not demand a secret — the first version did, which meant any script running
	// `bootstrap --dry-run` as a validation step failed, and an operator at a
	// terminal was prompted (twice) for the real escrow passphrase by a run that
	// discarded it. Training someone to type that into a no-op is its own harm.
	DryRun bool

	// ask, when set, is how the last source — a person at a terminal — is asked, in
	// place of promptPassphrase. A bootstrap engine run sets it to its prompt broker,
	// so the passphrase reaches the escrow plan through the run's secret channel and
	// never through an event. It changes WHO is asked, never WHEN: the file and the
	// environment still come first, and with no terminal nobody is asked at all.
	ask func(escrowQuestion) (string, error)
	// atTerminal, when set, answers "is a person at a terminal?" in place of
	// stdinIsTerminal. A presenter that draws its own screen hands the process's stdin
	// to the null device while the run is live, so the real terminal is the
	// presenter's to report (BootstrapEngine.PersonAtTerminal). It changes nothing
	// about the order: the file and the environment are still read first.
	atTerminal func() bool
	// con is where the plan's notes go. The zero value is the process's stdout.
	con console
}

// escrowQuestion is one request for a passphrase from a person: what it is for, and
// whether it is asked twice.
type escrowQuestion struct {
	// purpose is the sentence the terminal prompt shows.
	purpose string
	// confirm asks twice: the write side, where a typo is found out years later.
	confirm bool
	// code and params identify the question to a prompt broker.
	code   installflow.MessageCode
	params []installflow.Param
}

// Validate rejects flag combinations that ask for two different things, BEFORE any
// of them is acted on.
//
// The escrow flags used to be silently discarded whenever escrow was off — including
// by --dev, which sets --no-escrow implicitly. So `--dev --escrow-file ~/keep.escrow`
// wrote nothing and said nothing, and even a --escrow-passphrase-file pointing at a
// nonexistent path was never opened. That directly contradicts how every other --dev
// interaction works: the preset REFUSES a contradictory flag rather than masking it,
// precisely so it can never hide a mistake.
func (f EscrowFlags) Validate() error {
	if f.NoEscrow && f.RestoreFile != "" {
		return fmt.Errorf("--no-escrow and --restore-root-key contradict each other: one says this " +
			"instance's key needs no second copy, the other recovers it from one. Drop whichever you did not mean")
	}
	if f.NoEscrow && f.File != "" {
		return fmt.Errorf("--escrow-file names where to write an escrow artifact and --no-escrow says not to " +
			"write one. Drop one of them (note --dev implies --no-escrow, so pass --no-escrow=false to keep the escrow)")
	}
	if f.NoEscrow && f.PassphraseFile != "" {
		return fmt.Errorf("--escrow-passphrase-file supplies a passphrase for an artifact that --no-escrow " +
			"prevents being written. Drop one of them (note --dev implies --no-escrow)")
	}
	if f.RestoreFile != "" && f.File != "" {
		return fmt.Errorf("--restore-root-key reads an existing escrow artifact and --escrow-file names a new one " +
			"to write; pick one (a restored instance keeps the artifact it was restored from)")
	}
	return nil
}

// EscrowPlan is the settled decision: where the root key comes from and where its
// second copy goes. Resolving it is separated from acting on it so the whole thing
// can be decided BEFORE a cluster exists — a missing passphrase must fail in the
// first second, not as a prompt behind ten minutes of cluster spin-up, and a
// restore artifact that cannot be opened must fail before anything has been built
// around a key it was supposed to supply.
type EscrowPlan struct {
	// Path is where the artifact will be written. EMPTY MEANS NOTHING IS WRITTEN,
	// and it is the only thing that means that — there is no second "skip" field to
	// disagree with it. That also makes the zero EscrowPlan inert, which matters
	// because State is constructed in a dozen tests that have no opinion here.
	Path string
	// Passphrase protects the artifact at Path.
	Passphrase string
	// RestoredRootKey is the base64 root key recovered from RestoreFile, in the
	// form the instance config consumes. Empty unless restoring.
	RestoredRootKey string
	// RestoredFrom is the artifact the key came from. It distinguishes the two
	// reasons Path can be empty: a restore (the artifact exists, it is the input)
	// from --no-escrow (there is no artifact at all, and the report says so loudly).
	RestoredFrom string
}

// RestoringRootKey reports whether this run seeds the instance's root key from
// an escrow artifact rather than minting a fresh one.
//
// 🔴 IT KEYS ON RestoredFrom, NOT RestoredRootKey, and the difference is the
// dry run. RestoredRootKey holds the opened key, and a dry run never opens the
// artifact — it writes nothing, so it must not ask for a passphrase. Callers
// that asked "is the root key being restored?" by testing RestoredRootKey
// therefore got `false` on exactly the rehearsal an operator performs before a
// real recovery, and refused the run for want of a flag that was supplied.
//
// Restoring is a property of the REQUEST; having the key in hand is a property
// of having done the work. This is the first, and the two only differ under
// --dry-run: resolveRestore sets both fields together on every other path.
func (p EscrowPlan) RestoringRootKey() bool { return p.RestoredFrom != "" }

// promptPassphrase and stdinIsTerminal are the two terminal seams, indirected so
// tests can drive either branch.
//
// stdinIsTerminal is indirected for a sharper reason than testability. `go test`
// hands the test binary the developer's own stdin, so a test asserting "there is no
// terminal, therefore fail" would find a real terminal when run from a shell and
// BLOCK on a password prompt — passing in CI and hanging on the desk of the person
// who wrote it. A check that can silently become a prompt is not a check.
var (
	promptPassphrase = terminalPassphrase
	stdinIsTerminal  = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

	// lookupDeployedInstance is the seam stepRenderConfig uses to ask what the
	// instance is ALREADY running. Indirected because the branch behind it is the one
	// that decides between "upgrade this instance" and "rotate every credential out
	// from under it", and that decision must be testable without standing up a cluster.
	lookupDeployedInstance = DeployedInstanceConfig

	// lookupDeployedBrokerHashes is the matching seam for the broker's existing
	// password hashes. Separate from the one above because it is deliberately the
	// weaker of the two: that one refuses to guess and fails the run, this one
	// answers "nothing" for every problem it meets. Indirected so a test can prove
	// that difference — that a re-run still produces a working credential set when
	// this returns empty, and that a hash which does not verify is discarded rather
	// than shipped to the broker.
	lookupDeployedBrokerHashes = DeployedBrokerHashes

	// lookupDeployedBrokerXKey is the broker's counterpart for auth_callout.xkey: the curve key
	// its RUNNING configuration encrypts callout requests to, or "". Same weak contract as the
	// hashes (every problem answers "nothing"), and the safe direction: "nothing" defers the
	// encryption to a later step of the same run, it never skips it.
	lookupDeployedBrokerXKey = DeployedBrokerXKey

	// readDeployedBrokerRecord / storeBrokerRecord are the local bridge across the
	// render→Helm gap (steps 6 and 8 today) — see broker_record.go for why it exists
	// and why it is a file.
	// Indirected for the same reason as the two above and one more: every credential test
	// runs with Instance "prod", so an unstubbed read would resolve ~/.devicechain/instances/prod on
	// a maintainer's machine and silently consult a REAL instance's credentials.
	readDeployedBrokerRecord = readBrokerRecord
	storeBrokerRecord        = writeBrokerRecord

	// encodeArtifact is the seam that makes the post-write verification testable.
	//
	// That check exists for a case nothing here can produce on purpose: an artifact
	// that encodes without error and does not open. It guards against a defect in the
	// format itself — and the format has had exactly that defect, where a header's
	// bytes did not survive the round trip. A guard whose failure case cannot be
	// reached is a guard no test can hold, so the test reaches it through here.
	encodeArtifact = func(a *escrow.Artifact) ([]byte, error) { return a.Encode() }
)

// DefaultEscrowPath returns where an instance's artifact is written by default:
// ~/.devicechain/escrow/<instance>-rootkey.escrow.
//
// Deliberately NOT ~/.devicechain/instances/<instance>/, which is where every other piece of
// per-instance state lives, because `dcctl destroy` removes that directory whole.
// An escrow file there would be deleted by the command whose entire premise is that
// the cluster is expendable — taking with it the only thing that could still make
// sense of the database backup the operator kept.
func DefaultEscrowPath(instance string) (string, error) {
	dir, err := dcdir.Sibling(dcdir.Escrow)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, instance+"-rootkey"+EscrowFileExt), nil
}

// ResolveEscrowPlan reconciles the flags into a plan, reading and opening a restore
// artifact or acquiring a passphrase as required. It touches nothing on disk that
// it does not have to.
func ResolveEscrowPlan(instance string, f EscrowFlags) (EscrowPlan, error) {
	if err := f.Validate(); err != nil {
		return EscrowPlan{}, err
	}
	if f.RestoreFile != "" {
		return resolveRestore(instance, f)
	}
	if f.NoEscrow {
		return EscrowPlan{}, nil
	}

	path, err := resolveEscrowPath(instance, f.File)
	if err != nil {
		return EscrowPlan{}, err
	}
	if f.DryRun {
		// The path is resolved so the plan can be reported; the passphrase is not,
		// because nothing will be written with it. See EscrowFlags.DryRun.
		return EscrowPlan{Path: path}, nil
	}
	question := escrowQuestion{
		purpose: fmt.Sprintf("Passphrase to protect the root-key escrow for instance %q", instance),
		confirm: true,
		code:    installflow.QuestionEscrowPassphrase,
		params:  []installflow.Param{{Name: "instance", Value: installflow.Text(instance)}},
	}
	var existing *escrow.Artifact
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		existing, err = escrow.Decode(raw)
		if err != nil {
			return EscrowPlan{}, fmt.Errorf("%s exists but is not a readable escrow artifact (%w). "+
				"Move it aside so a fresh one can be written, or restore the file if it matters", path, err)
		}
		question = escrowQuestion{
			purpose: "Passphrase of the existing escrow at " + path,
			confirm: false,
			code:    installflow.QuestionEscrowExistingPassphrase,
			params:  []installflow.Param{{Name: "artifact", Value: installflow.Text(path)}},
		}
	case !os.IsNotExist(err):
		return EscrowPlan{}, fmt.Errorf("%s: reading the existing escrow: %w", path, err)
	}
	pass, err := resolveEscrowPassphrase(f, question)
	if err != nil {
		return EscrowPlan{}, err
	}
	// Resolve runs before any cluster work. A re-run needs the original passphrase;
	// find a wrong one or damaged ciphertext here, rather than at render-config.
	if existing != nil {
		key, err := escrow.Open(existing, pass)
		if err != nil {
			return EscrowPlan{}, fmt.Errorf("the escrow artifact at %s does not open with the passphrase given (%v).\n"+
				"  A re-run needs the passphrase it was written with. If it is damaged, or belongs to a key\n"+
				"  no longer in use, move it aside to have a new one written", path, err)
		}
		zeroBytes(key)
	}
	return EscrowPlan{Path: path, Passphrase: pass}, nil
}

// resolveRestore opens the supplied artifact and returns its key as the plan's
// input. It rejects flag combinations that ask for two different things at once
// rather than silently honouring one of them.
func resolveRestore(instance string, f EscrowFlags) (EscrowPlan, error) {
	raw, err := os.ReadFile(f.RestoreFile)
	if err != nil {
		return EscrowPlan{}, fmt.Errorf("reading the escrow artifact: %w", err)
	}
	art, err := escrow.Decode(raw)
	if err != nil {
		return EscrowPlan{}, fmt.Errorf("%s: %w", f.RestoreFile, err)
	}
	// A mismatch is not fatal — an operator may deliberately restore an instance
	// under a new name — but it is very often the mistake of reaching for the wrong
	// file, and it is the only chance to say so before the key is in use.
	if art.Instance != instance {
		f.con.println(color.YellowString(
			"  note: %s was escrowed for instance %q and this bootstrap is %q; continuing, but check this is the artifact you meant",
			f.RestoreFile, art.Instance, instance))
	}
	if f.DryRun {
		// Reported, not opened: a dry run writes nothing and must not ask for a
		// secret. The artifact parsed, which is what a dry run can honestly check.
		return EscrowPlan{RestoredFrom: f.RestoreFile}, nil
	}
	pass, err := resolveEscrowPassphrase(f, escrowQuestion{
		purpose: fmt.Sprintf("Passphrase for the root-key escrow %s", f.RestoreFile),
		code:    installflow.QuestionEscrowRestorePassphrase,
		params:  []installflow.Param{{Name: "artifact", Value: installflow.Text(f.RestoreFile)}},
	})
	if err != nil {
		return EscrowPlan{}, err
	}
	key, err := escrow.Open(art, pass)
	if err != nil {
		return EscrowPlan{}, fmt.Errorf("%s: %w", f.RestoreFile, err)
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	zeroBytes(key)
	return EscrowPlan{
		RestoredRootKey: encoded,
		RestoredFrom:    f.RestoreFile,
	}, nil
}

// resolveEscrowPath settles the destination and refuses one that `dcctl destroy`
// would delete.
//
// Refused rather than warned: an artifact inside the instance's own state
// directory is never what anyone intends, the fix is one path, and a warning
// printed during a long bootstrap is a warning nobody reads until they need the
// file that is no longer there.
func resolveEscrowPath(instance, explicit string) (string, error) {
	var path string
	if explicit != "" {
		path = explicit
	} else {
		def, err := DefaultEscrowPath(instance)
		if err != nil {
			return "", fmt.Errorf("resolving the default escrow path: %w", err)
		}
		path = def
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", path, err)
	}
	root, err := instanceRoot(instance)
	if err != nil {
		// No home directory is a real problem for an explicit path too, but not this
		// check's problem: an explicit absolute path is still perfectly usable.
		return abs, nil
	}
	within, err := pathIsWithin(abs, root)
	if err != nil {
		return "", err
	}
	if within {
		return "", fmt.Errorf(
			"the escrow path %s is inside %s, which `dcctl destroy` deletes along with the instance — "+
				"the artifact would be removed by the one command that assumes the instance is expendable. "+
				"Write it somewhere else (the default is %s%c)",
			abs, root, filepath.Dir(mustDefaultEscrowPath(instance)), filepath.Separator)
	}
	return abs, nil
}

// CheckEscrowPath is the rule a bootstrap applies to where it will write an instance's
// escrow artifact, for a screen that asks before the run does: the path made absolute,
// or the refusal the run itself would end with (a path inside the instance's state
// directory, which `dcctl destroy` deletes). It is the run's own check, not a copy of
// it, so a path a screen accepts is one the run's escrow stage accepts too. It writes
// nothing.
func CheckEscrowPath(instance, path string) (string, error) {
	return resolveEscrowPath(instance, path)
}

// mustDefaultEscrowPath is only used to name the default in an error message, so a
// missing home directory degrades to a less specific message rather than replacing
// the real error with a different one.
func mustDefaultEscrowPath(instance string) string {
	if p, err := DefaultEscrowPath(instance); err == nil {
		return p
	}
	return filepath.Join(dcdir.DirName, dcdir.Escrow, instance+"-rootkey"+EscrowFileExt)
}

// pathIsWithin reports whether path is dir or lives beneath it. Both are cleaned
// and made absolute first, so "~/.devicechain/instances/inst/../../escrow" is judged
// on where it
// actually lands rather than on how it was spelled.
func pathIsWithin(path, dir string) (bool, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	// Symlinks are resolved on both sides, so the check is about where the file
	// LANDS rather than how the path is spelled. Without this, --escrow-file
	// /some/link/key.escrow whose target directory is the instance state root was
	// accepted, and the guard described as a refusal was only advisory.
	//
	// Resolved leniently: a path that does not exist yet cannot be resolved, and the
	// escrow file by definition does not exist yet, so each side falls back to its
	// lexical form. Resolving the PARENT is what does the real work here.
	absPath = filepath.Join(resolveSymlinks(filepath.Dir(absPath)), filepath.Base(absPath))
	absDir = resolveSymlinks(absDir)
	rel, err := filepath.Rel(absDir, absPath)
	if err != nil {
		// Different volumes on Windows; not beneath by definition.
		return false, nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, nil
	}
	return true, nil
}

// resolveEscrowPassphrase acquires the passphrase from the first source that is
// present: a file, the environment, then an interactive prompt. q.confirm asks twice
// (a mistyped passphrase on the WRITE side is discovered years later, by an
// operator who no longer has any other copy of the key).
//
// 🔴 THE ORDER IS THE CONTRACT: --escrow-passphrase-file, then DCCTL_ESCROW_PASSPHRASE,
// then a person — and a person only at a terminal. f.ask replaces how the person is
// asked; nothing replaces the order.
func resolveEscrowPassphrase(f EscrowFlags, q escrowQuestion) (string, error) {
	if file := f.PassphraseFile; file != "" {
		raw, warning, err := readPassphraseFile(file)
		if err != nil {
			return "", fmt.Errorf("reading the escrow passphrase file: %w", err)
		}
		if warning != "" {
			f.con.println(color.YellowString("  warning: %s", warning))
		}
		// Trailing newlines only: `echo secret > pass.txt` is the normal way this file
		// gets made, and a passphrase that silently carries a "\n" would open nothing
		// when typed by hand later. Interior and leading whitespace is left alone —
		// it may well be part of the passphrase.
		pass := strings.TrimRight(string(raw), "\r\n")
		if pass == "" {
			return "", fmt.Errorf("the escrow passphrase file %s is empty", file)
		}
		return pass, nil
	}
	// LookupEnv, not Getenv: an empty DCCTL_ESCROW_PASSPHRASE is a broken pipeline
	// (an unset CI secret expands to ""), not a request for an empty passphrase, and
	// falling through to a prompt would hang a job instead of failing it.
	// Taken from memory, not the environment: the process's entry point moved it there
	// before any command ran, so docker, kind, ko and tofu (which dumps its whole
	// environment under TF_LOG=trace) never inherit it. See secretenv.
	if pass, ok := secretenv.LookupEscrowPassphrase(); ok {
		if pass == "" {
			return "", fmt.Errorf("%s is set but empty; unset it to use another source, or give it a value", EscrowPassphraseEnv)
		}
		return pass, nil
	}
	atTerminal := stdinIsTerminal
	if f.atTerminal != nil {
		atTerminal = f.atTerminal
	}
	if !atTerminal() {
		return "", fmt.Errorf(
			"no escrow passphrase and no terminal to ask at.\n"+
				"  Supply one with --escrow-passphrase-file <path> or %s,\n"+
				"  or pass --no-escrow to bootstrap an instance whose root key has no second copy\n"+
				"  (a throwaway; losing the cluster then loses every stored secret permanently).",
			EscrowPassphraseEnv)
	}
	if f.ask != nil {
		return f.ask(q)
	}
	return promptPassphrase(q.purpose, q.confirm)
}

// errEmptyPassphrase and errPassphraseMismatch are what a person's answer is refused
// with, said the same way whoever asked.
var (
	errEmptyPassphrase    = errors.New("the escrow passphrase is empty; the artifact would be readable by anyone holding the file")
	errPassphraseMismatch = errors.New("the two passphrases do not match")
)

// terminalPassphrase reads a passphrase from the terminal without echoing it.
func terminalPassphrase(purpose string, confirm bool) (string, error) {
	fmt.Printf("%s\n", color.WhiteString(purpose))
	first, err := readHidden("  Passphrase: ")
	if err != nil {
		return "", err
	}
	if first == "" {
		return "", errEmptyPassphrase
	}
	if !confirm {
		return first, nil
	}
	second, err := readHidden("  Confirm:    ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errPassphraseMismatch
	}
	return first, nil
}

// readHidden prompts and reads one line with echo off.
func readHidden(prompt string) (string, error) {
	fmt.Print(prompt)
	raw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return "", fmt.Errorf("reading the passphrase: %w", err)
	}
	return string(raw), nil
}

// WriteEscrow wraps the instance root key under the plan's passphrase and writes
// the artifact.
//
// An existing file is an error rather than an overwrite. The path is derived from
// the instance name, so re-bootstrapping an instance of the same name lands on the
// same file — and silently replacing it would destroy the escrow of the instance
// whose database backups the operator still has.
//
// 🔴 THE GUARANTEE IS THE PUBLISH, NOT THE CHECK. The read below that refuses an
// existing artifact is only the early, cheap answer: two runs for the same instance
// name (two clusters bootstrapped from one workstation) can both pass it, since the
// write and the verify between it and the publish take two Argon2id passes. The
// publish itself is therefore exclusive (publishEscrowArtifact), so the run that
// publishes second fails loudly with the same refusal instead of replacing the
// first run's artifact, the only second copy of a key that is already in use.
//
// The temporary files it wrote are removed whatever the outcome, and one that cannot
// be removed is reported by name (removeEscrowTemps): it is a second copy of the
// artifact.
func WriteEscrow(plan EscrowPlan, rootKeyBase64, instance string, now time.Time) error {
	return writeEscrow(plan, rootKeyBase64, instance, now, nil, nil)
}

func writeEscrow(plan EscrowPlan, rootKeyBase64, instance string, now time.Time, confirm, reserve func() error) (retErr error) {
	key, err := base64.StdEncoding.DecodeString(rootKeyBase64)
	if err != nil {
		return fmt.Errorf("decoding the instance root key: %w", err)
	}
	defer zeroBytes(key)

	art, err := escrow.Wrap(key, plan.Passphrase, instance, escrow.DefaultKDFParams(), now)
	if err != nil {
		return err
	}
	encoded, err := encodeArtifact(art)
	if err != nil {
		return err
	}
	if confirm != nil {
		if err := confirm(); err != nil {
			return err
		}
	}
	dir := filepath.Dir(plan.Path)
	if err := os.MkdirAll(dir, escrowDirMode); err != nil {
		return fmt.Errorf("creating the escrow directory: %w", err)
	}

	// Refuse an existing artifact — but say something TRUE about it first.
	//
	// The refusal used to assert that any bytes at this path were "the only copy of
	// ITS root key", which is false for the most common way to get here: a bootstrap
	// that failed after the render step leaves an artifact for a cluster that was never built,
	// and the corrected retry then hits a message sending the operator to hunt for an
	// instance that never existed. A zero-length stub from a failed write triggered
	// the same speech while dcctl's own reader called the file unreadable.
	if existing, err := os.ReadFile(plan.Path); err == nil {
		return fmt.Errorf("%s", describeBlockingArtifact(plan.Path, existing))
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking for an existing escrow artifact: %w", err)
	}

	// Written to a temporary file and published under its name only once whole, so
	// the artifact is either absent or complete and never a truncated stub that blocks its own replacement forever. It
	// is fsynced because the whole point of the file is to survive the machine, and
	// bootstrap goes on to spend ten minutes building a cluster around a key whose
	// only other copy would otherwise be an unflushed page.
	// The published artifact is a second name for the temporary file, which stays.
	var temps []string
	defer func() { retErr = removeEscrowTemps(temps, plan.Path, instance, retErr) }()
	tmpName, err := writeEscrowTemp(dir, encoded, plan.Path, instance, true)
	if tmpName != "" {
		temps = append(temps, tmpName)
	}
	// 🔴 A SHARE THAT GIVES THE FILE ANOTHER OWNER. The owner-only list on a share
	// grants whoever the server makes the file's owner (ownerOnlySDDL), which is the
	// account the share's session authenticated as on Windows servers and on Samba by
	// default. A Samba share set to `inherit owner = yes` makes the parent directory's
	// owner the owner instead, and the client cannot learn or name the account the
	// server authorises before the file exists, so there the owner-only list locks this
	// account out of what it is writing. That is the same case as any other place the
	// list cannot be applied, and gets the same answer: refused at the default path,
	// and at a path the operator named written with its directory's access list and a
	// warning, rather than leaving the root key with no copy outside the cluster.
	if errors.Is(err, errShareLocksOutWriter) {
		if isDefaultEscrowPath(plan.Path, instance) {
			return ownerOnlyRefusal(plan.Path, err)
		}
		escrowWarn(fmt.Sprintf("the network share holding %s made another account the owner of the escrow "+
			"artifact (a share set to inherit the owner of its directory does), so an access list for its "+
			"owner would lock your account out of it. It is written with the access list of its directory "+
			"instead, and anyone who can read that directory can read it. Restrict the directory on the "+
			"server, or move the artifact to a directory under your user profile.", plan.Path))
		var plain string
		plain, err = writeEscrowTemp(dir, encoded, plan.Path, instance, false)
		if plain != "" {
			temps = append(temps, plain)
		}
		tmpName = plain
	}
	if err != nil {
		return err
	}

	// Prove the file opens BEFORE publishing it, so a failed check leaves nothing
	// behind. Verifying after the publish would put an artifact that does not work at
	// the destination, where the overwrite guard would then refuse every retry.
	//
	// This runs at all because everything else about this artifact is checked on the
	// day it is needed, which is the day nothing can be done — and the one defect
	// that mattered most (a header whose bytes did not survive a round trip) was
	// invisible to an in-memory check and visible to exactly this one.
	if err := verifyWrittenArtifact(tmpName, plan.Passphrase, rootKeyBase64); err != nil {
		return err
	}

	if escrowBeforePublish != nil {
		escrowBeforePublish()
	}
	// Wrapping and reopening the temporary artifact can outlast the lease.
	if confirm != nil {
		if err := confirm(); err != nil {
			return err
		}
	}
	if reserve != nil {
		// A lost Create response can mean the cluster is already bound to
		// this key. Keep the verified, encrypted copy until publication succeeds.
		syncDir(dir)
		defer func() {
			if retErr != nil {
				temps = slices.DeleteFunc(temps, func(path string) bool { return path == tmpName })
			}
		}()
		if err := reserve(); err != nil {
			return err
		}
	}
	if err := publishEscrowArtifact(tmpName, plan.Path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			// Another run published first, after the check above.
			existing, rerr := os.ReadFile(plan.Path)
			if rerr != nil {
				return fmt.Errorf("an escrow artifact appeared at %s while this one was being written, "+
					"and will not be overwritten (reading it: %w)", plan.Path, rerr)
			}
			return fmt.Errorf("%s", describeBlockingArtifact(plan.Path, existing))
		}
		return fmt.Errorf("publishing the escrow artifact: %w", err)
	}
	syncDir(dir)
	return nil
}

// removeEscrowTemps removes the temporary files WriteEscrow wrote and returns err, the
// write's own outcome, with any removal failure applied to it.
//
// 🔴 A TEMPORARY FILE THAT STAYS IS A SECOND COPY OF THE ARTIFACT. Another process
// holding it open without FILE_SHARE_DELETE (a reader the directory's access list let
// in, a scanner, an indexer) makes the removal fail on Windows, and a failure that was
// dropped would leave the sealed key under a name nobody was told about. So it is
// reported with the name left behind: at a path the operator named, as a warning (the
// artifact itself is where it was asked to be, or the write's own error says why not);
// at the default path, as an error, since that is dcctl's own directory and the
// operator never chose to keep anything else there.
func removeEscrowTemps(temps []string, path, instance string, err error) error {
	var left []string
	for _, name := range temps {
		if rerr := os.Remove(name); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			left = append(left, fmt.Sprintf("%s (%v)", name, rerr))
		}
	}
	if len(left) == 0 {
		return err
	}
	msg := fmt.Sprintf("the temporary escrow file %s could not be removed; it is a copy of the escrow artifact "+
		"for %s, sealed by the same passphrase. Delete it once nothing holds it open.", strings.Join(left, ", "), path)
	if isDefaultEscrowPath(path, instance) {
		return errors.Join(err, errors.New(msg))
	}
	escrowWarn(msg)
	return err
}

// writeEscrowTemp writes encoded to a new temporary file in dir, flushes and closes it,
// and returns its name. Once the file exists its name is returned with any error too,
// for the caller to remove. With ownerOnly it is limited to its owner before a byte is
// written; without it, it keeps its directory's access list (WriteEscrow's fallback on
// a share that would lock this account out).
//
// The mode set below is the whole of the file's access everywhere but Windows, where
// it is not: there the file would keep its directory's access list, so it is created
// with an owner-only one (createEscrowTemp) and given it again (restrictToOwner)
// before any content is written, and the artifact is never readable more widely.
//
// A volume that keeps no access lists at all (FAT and exFAT, which a removable drive
// often is, and some network and FUSE mounts) is told apart from a failure: no file
// there has more access control than its mode, so the artifact is written as it always
// was on such a volume and the operator is told what that means.
//
// 🔴 ANY OTHER FAILURE REFUSES ONLY AT THE DEFAULT PATH, AT EITHER STEP. The default is
// dcctl's own choice, an NTFS directory under the user's profile where the call has
// every reason to work, so a failure there is a fault to stop on rather than a property
// of the place, and the refusal comes before a byte is written. A path the operator
// named with --escrow-file is the operator's custody decision, and refusing there costs
// more than it protects: the artifact is sealed by its passphrase either way, while a
// refused write leaves the root key with no copy outside the cluster (the upgrade path
// reports the failure and carries on with none). So it is written, with a warning that
// says what it could not do, as a loosely permissioned passphrase file is used with
// one. ownerOnlyFailure is that policy, and it is applied to the create call refusing
// the owner-only list as well as to the restriction after it: a redirector that creates
// files but refuses a descriptor supplied with the create would otherwise fail the
// write before the policy was ever asked.
func writeEscrowTemp(dir string, encoded []byte, path, instance string, ownerOnly bool) (string, error) {
	var (
		tmp     *os.File
		refused error
		err     error
	)
	if ownerOnly {
		tmp, refused, err = createEscrowTemp(dir)
	} else {
		tmp, err = createPlainEscrowTemp(dir)
	}
	if err != nil {
		return "", fmt.Errorf("creating the escrow artifact: %w", err)
	}
	name := tmp.Name()
	fail := func(err error) (string, error) {
		tmp.Close()
		return name, err
	}
	if err := tmp.Chmod(escrowFileMode); err != nil {
		return fail(fmt.Errorf("securing the escrow artifact: %w", err))
	}
	if ownerOnly {
		// The create call refused the owner-only list and the file was created without
		// it. At the default path that is the refusal; elsewhere the restriction below
		// is still tried, and its own answer is the one the policy is applied to.
		if refused != nil && !errors.Is(refused, errNoAccessLists) && isDefaultEscrowPath(path, instance) {
			return fail(ownerOnlyRefusal(path, refused))
		}
		// On a share, whether this process can still open the file is asked after each
		// step that sets the owner-only list, before anything secret is in it.
		remote := escrowDirIsRemote(dir)
		lockedOut := func() error {
			if !remote {
				return nil
			}
			if err := reopenEscrowTemp(name); errors.Is(err, fs.ErrPermission) {
				return fmt.Errorf("%w (reopening %s: %v)", errShareLocksOutWriter, name, err)
			}
			return nil
		}
		// A file this account is locked out of is removed through the handle that
		// created it, before anything is written to it.
		discard := func(err error) (string, error) {
			if derr := discardEscrowTemp(tmp); derr != nil {
				return name, fmt.Errorf("%w (and removing %s: %v)", err, name, derr)
			}
			return name, err
		}
		if err := lockedOut(); err != nil {
			return discard(err)
		}
		if err := restrictToOwner(name); err != nil {
			if refusal := ownerOnlyFailure(path, instance, err); refusal != nil {
				return fail(refusal)
			}
		} else if err := lockedOut(); err != nil {
			return discard(err)
		} else if refused != nil {
			// 🔴 RESTRICTED AFTERWARDS IS NOT OWNER-ONLY FROM THE START. The file existed
			// with its directory's access list until the call above, and Windows does not
			// revoke a handle when the list changes: an account that opened it in between
			// keeps reading it, including the artifact written next. Nothing here can see
			// whether that happened, so it is never silent.
			escrowWarn(fmt.Sprintf("the volume holding %s refused an owner-only access list when the escrow "+
				"artifact was created (%v), so it was created with the access list of its directory and limited "+
				"to your account only afterwards. An account that could read that directory could have opened "+
				"the file in between, before it was restricted, and could keep reading it through that handle. "+
				"Restrict the directory, or move the artifact to a directory under your user profile.", path, refused))
		}
	}
	if _, err := tmp.Write(encoded); err != nil {
		return fail(fmt.Errorf("writing the escrow artifact: %w", err))
	}
	if err := tmp.Sync(); err != nil {
		return fail(fmt.Errorf("flushing the escrow artifact: %w", err))
	}
	if err := tmp.Close(); err != nil {
		return name, fmt.Errorf("writing the escrow artifact: %w", err)
	}
	return name, nil
}

// escrowBeforePublish, when set, runs between WriteEscrow's verify and its publish:
// a test holds two writers there, so both have passed the existence check.
var escrowBeforePublish func()

// linkFile is os.Link; a test replaces it to take the fallback below.
var linkFile = os.Link

// publishEscrowArtifact puts the verified temporary file tmp at dst, and fails with
// an error that is fs.ErrExist when anything is already there. It never replaces dst.
//
// os.Rename cannot do this anywhere: rename(2) replaces its destination atomically,
// and on Windows Go renames with MOVEFILE_REPLACE_EXISTING. A hard link can: link(2)
// on Linux and macOS, and CreateHardLink on Windows, create the new name or fail with
// EEXIST (ERROR_ALREADY_EXISTS), as one atomic step, and the file appears complete,
// since tmp has already been written, flushed and verified. It is in the standard
// library on every platform dcctl ships for, unlike renameat2(RENAME_NOREPLACE)
// (Linux only, and refused by some filesystems), renamex_np(RENAME_EXCL) (macOS only)
// or MoveFileEx without MOVEFILE_REPLACE_EXISTING (Windows only).
//
// A filesystem without hard links (FAT and exFAT, some network and FUSE mounts)
// refuses the link with some other error, and then the only way left to publish is
// to check that dst is absent and rename tmp onto it. That check-then-rename is safe
// only if no other writer can publish in between, by EITHER path.
//
// 🔴 ONE PROTOCOL FOR EVERY WRITER. So every publish, the link included, first takes
// a lock file beside the artifact, created with O_CREATE|O_EXCL, and holds it until it
// returns. A writer that links without the lock could otherwise publish between a
// renaming writer's check and its rename, and be replaced while both report success:
// whether a link works can differ between two runs (another dcctl build, a test, a
// mount that changed), so "the link path needs no lock" is not a property of the file.
// Under the lock a link that meets dst still refuses, and a rename re-checks that dst
// is absent. The artifact appears only whole, and a writer that comes second waits for
// the lock and then finds the first writer's complete artifact. A lock that outlives
// escrowLockWait is reported, by name, rather than taken: it is another run
// publishing, or one that was killed while doing so.
func publishEscrowArtifact(tmp, dst string) error {
	release, err := lockEscrowPublish(dst)
	if err != nil {
		return err
	}
	defer release()
	return publishLocked(tmp, dst)
}

// publishLocked publishes tmp at dst; the caller holds dst's publish lock.
func publishLocked(tmp, dst string) error {
	err := linkFile(tmp, dst)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return &fs.PathError{Op: "publish", Path: dst, Err: fs.ErrExist}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if escrowBeforeRename != nil {
		escrowBeforeRename()
	}
	return os.Rename(tmp, dst)
}

var errEscrowPublishLocked = errors.New("escrow .publishing lock still present")

// lockEscrowPublish takes dst's publish lock, waiting up to escrowLockWait for another
// writer to release it, and returns the function that releases it.
func lockEscrowPublish(dst string) (func(), error) {
	lock := dst + ".publishing"
	deadline := time.Now().Add(escrowLockWait)
	for {
		l, err := os.OpenFile(lock, os.O_WRONLY|os.O_CREATE|os.O_EXCL, escrowFileMode)
		if err == nil {
			l.Close()
			return func() { _ = os.Remove(lock) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("taking the escrow publish lock %s: %w", lock, err)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%w: %s exists: another dcctl run is publishing this escrow artifact, or one was "+
				"interrupted while doing so. If no dcctl run is writing it, remove %s and re-run", errEscrowPublishLocked, lock, lock)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// escrowBeforeRename, when set, runs between the no-link path's absence check and its
// rename: a test holds a writer there while another tries to publish.
var escrowBeforeRename func()

// escrowLockWait bounds how long publishEscrowArtifact waits for another writer's
// lock. Holding it covers one link, or one stat and one rename. A test shortens it.
var escrowLockWait = 10 * time.Second

// keyFromHalfBuiltEscrow finds the root key a killed bootstrap already escrowed, so the
// re-run deploys THAT key instead of minting a second one and then refusing to write it.
//
// 🔴 WHERE THE KEY LIVES AT EACH STEP IS THE WHOLE ARGUMENT. The key is minted and
// escrowed in the render step (6); the infrastructure step (7) writes the instance's
// credential Secrets, none of which holds it; and it reaches the cluster for the first
// time in the instance's config document, written by the Helm step (8). So a run killed
// in step 7 leaves an artifact on disk and NO copy of the key in the cluster — there is
// nothing there to fingerprint against, and the only holder of the key is the artifact.
// A run killed after step 8 began has the config document, `deployed` is set, and the
// reuse-and-ReconcileEscrow path already handles it (art.Matches against the cluster's
// key); this function is for the window before that, and is never consulted otherwise.
//
// Because the minted key has not been written anywhere when this runs, deciding here —
// before the mint — is what guarantees no second key reaches the cluster or the disk.
//
// It answers only when ALL of these hold; any other outcome returns "" and the caller
// proceeds exactly as before (WriteEscrow refuses, with describeBlockingArtifact):
//   - an escrow is being written at all and the artifact at its path parses;
//   - it was written for THIS instance name;
//   - this cluster holds the instance's credential Secret — the evidence this attempt
//     got past the render step, since it is written after the escrow (a destroyed
//     instance's namespace, and so that Secret, is gone, which keeps an old artifact
//     from being adopted by a new instance of the same name);
//   - the passphrase this run was given opens it, which proves the operator can use it.
//
// The key is returned base64 and never printed; keyID is the artifact's fingerprint.
func keyFromHalfBuiltEscrow(ctx context.Context, st *State) (rootKeyBase64, keyID string) {
	if st.Escrow.Path == "" || st.Escrow.Passphrase == "" {
		return "", ""
	}
	raw, err := os.ReadFile(st.Escrow.Path)
	if err != nil {
		return "", ""
	}
	art, err := escrow.Decode(raw)
	if err != nil || art.Instance != st.Instance {
		return "", ""
	}
	held, err := readInstanceCredentialSecret(ctx, st.KubeContext, st.Instance)
	if err != nil || !held {
		return "", ""
	}
	key, err := escrow.Open(art, st.Escrow.Passphrase)
	if err != nil {
		return "", ""
	}
	defer zeroBytes(key)
	if !art.Matches(key) {
		return "", ""
	}
	return base64.StdEncoding.EncodeToString(key), art.Fingerprint
}

// describeBlockingArtifact explains what is already at path, distinguishing a real
// escrow from a stub or a stray file, and names the action that fits each.
func describeBlockingArtifact(path string, existing []byte) string {
	art, err := escrow.Decode(existing)
	if err != nil {
		return fmt.Sprintf("%s already exists but is not a readable escrow artifact (%v). "+
			"It is most likely left over from an interrupted bootstrap. Move it aside and re-run",
			path, err)
	}
	// 🔴 THE FIRST ANSWER IS NARROWER THAN IT USED TO READ, AND SAYING SO IS THE POINT.
	// --restore-root-key seeds an existing key instead of minting one, and a bootstrap now
	// refuses it unless there is something for that key to open: a database the relational
	// store already holds, or this instance half-built in the cluster by the very run that
	// left this artifact. After a `dcctl destroy` neither is true — the next instance is a
	// new instance, with a key of its own — so offering it there would send the operator
	// into a refusal. See refuseAStoreAndKeyThatDoNotMatch.
	return fmt.Sprintf("an escrow artifact for instance %q already exists at %s (key id %s), and this "+
		"will not overwrite it.\n"+
		"  If this is a retry of a bootstrap that failed part-way, that key is the one the half-built "+
		"instance already has: re-run with --restore-root-key %s.\n"+
		"  If it belongs to an instance that is gone — destroyed, or never finished — move it aside; "+
		"the instance built here mints a key of its own. `dcctl secrets escrow show %s` "+
		"will tell you what it is before you decide",
		art.Instance, path, art.Fingerprint, path, path)
}

// verifyWrittenArtifact re-reads the artifact from disk and opens it.
func verifyWrittenArtifact(path, passphrase, rootKeyBase64 string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("re-reading the escrow artifact to verify it: %w", err)
	}
	art, err := escrow.Decode(raw)
	if err != nil {
		return fmt.Errorf("the escrow artifact just written does not parse (%w); refusing to build an "+
			"instance whose key has no working second copy", err)
	}
	key, err := escrow.Open(art, passphrase)
	if err != nil {
		return fmt.Errorf("the escrow artifact just written does not open with the passphrase it was "+
			"written with (%w); refusing to build an instance whose key has no working second copy", err)
	}
	defer zeroBytes(key)
	if base64.StdEncoding.EncodeToString(key) != rootKeyBase64 {
		return fmt.Errorf("the escrow artifact just written returns a different key than the one being " +
			"deployed; refusing to build an instance whose escrow would open nothing")
	}
	return nil
}

// syncDir flushes a directory entry so a freshly published file survives a power loss.
// Best-effort: a filesystem that refuses this (or a platform without it) is not a
// reason to fail a bootstrap that has otherwise succeeded.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Sync()
}

// DeployedInstanceConfig returns the configuration the named instance is ALREADY
// running, or nil if no such instance exists in this cluster.
//
// This is what stops `dcctl bootstrap` wrecking an instance it is only meant to
// update. stepRenderConfig used to mint every generated credential unconditionally,
// and helmInstall upgrades an existing release with them, so a re-run replaced the
// live instance's secrets with fresh ones — on a pipeline that documents itself as
// idempotent and that the docs tell operators to re-run (e.g. to change --host).
// Two flavours of damage came out of that, and the second is why this returns the
// whole document rather than one field:
//
//   - the secret-store root key was the KEK wrapping every stored secret, so
//     rewriting it made all of them permanently undecryptable — silently, on a run
//     that reported success.
//   - the broker-auth material and the service-auth secret live on BOTH sides of a
//     boundary that updates at different times (the NATS ConfigMap reloads when the
//     kubelet gets round to projecting it; the services roll when Helm rolls them),
//     so rotating them opens a window where one side rejects the other. That window
//     is what fails a bootstrap re-run with `Authorization Violation`.
//
// It FAILS CLOSED. Only a NotFound — the instance genuinely is not there — is read
// as "fresh install, mint everything". Any other error means we could not tell, and
// minting on a "could not tell" is exactly the destructive branch. EnsureCluster has
// already run by this point, so the API being unreachable here is an anomaly worth
// stopping for rather than guessing past.
// brokerHashPair matches one `"password": "<bcrypt>", "user": "<name>"` pair in the
// broker's rendered config. The chart writes the account users as JSON objects with
// their keys SORTED, which is what makes a targeted match viable — but see
// DeployedBrokerHashes for why being wrong about that is survivable.
//
// 🔴 SORTED MEANS `permissions` SITS BETWEEN THE TWO. Both logins carry permissions (the
// service login's publish deny, the system login's allow lists), so a pattern that wants
// `user` straight after `password` matched neither: every hash read back as absent, was
// minted afresh with a new salt, changed the ConfigMap's checksum and rolled the broker on
// every upgrade and every bootstrap re-run. The optional group skips one permissions
// object, nested up to the depth the chart renders (permissions → publish → allow/deny).
var brokerHashPair = regexp.MustCompile(`"password":\s*"(\$2[aby]\$[^"]+)",\s*` +
	`(?:"permissions":\s*\{(?:[^{}]|\{(?:[^{}]|\{[^{}]*\})*\})*\},\s*)?` +
	`"user":\s*"([^"]+)"`)

// DeployedBrokerHashes reads the bcrypt password hashes the RUNNING broker is
// configured with, so a bootstrap re-run can keep them rather than minting
// salt-different ones for the same passwords.
//
// 🔑 EVERY FAILURE HERE RETURNS AN EMPTY PAIR AND NO ERROR, ON PURPOSE. The hashes
// are an optimisation, not a credential: natsauth.CredentialsFromDeployed uses one
// only if it verifies against the plaintext it already holds, so a missing, stale or
// mis-parsed value costs a fresh hash and nothing else. That is what makes it safe to
// read a value out of a live cluster's config here — the read cannot introduce a new
// way for an ordinary re-run to fail, which was the standing objection to doing this
// at all.
//
// Why it matters enough to do: the module stamps a checksum of this ConfigMap onto
// the broker's pod template so config changes are actually adopted, so a re-hashed
// line is no longer a cosmetic diff — it rolls the broker. Re-running bootstrap
// against a healthy instance would otherwise drop every MQTT device for a credential
// that did not change.
//
// It reads the ConfigMap rather than the Helm release because that is the artifact
// the server actually loads, and it matches a password/user PAIR rather than hunting
// for a bare `$2a$` so the two accounts cannot be transposed — handing the system
// account's hash to the service login would simply fail to verify and re-hash, but
// silently doing the right thing for the wrong reason is not worth the ambiguity.
func DeployedBrokerHashes(ctx context.Context, kubeContext, namespace, releaseName string) natsauth.DeployedHashes {
	restCfg, err := RestConfig(kubeContext)
	if err != nil {
		return natsauth.DeployedHashes{}
	}
	typed, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return natsauth.DeployedHashes{}
	}
	return deployedBrokerHashesIn(ctx, typed, namespace, releaseName)
}

// deployedBrokerHashesIn is DeployedBrokerHashes against a given client, so which
// namespace it reads can be exercised without a cluster.
func deployedBrokerHashesIn(ctx context.Context, typed kubernetes.Interface, namespace, releaseName string) natsauth.DeployedHashes {
	cm, err := typed.CoreV1().ConfigMaps(namespace).Get(ctx, releaseName+"-config", metav1.GetOptions{})
	if err != nil {
		return natsauth.DeployedHashes{}
	}
	var out natsauth.DeployedHashes
	for _, conf := range cm.Data {
		for _, m := range brokerHashPair.FindAllStringSubmatch(conf, -1) {
			switch m[2] {
			case natsauth.ServiceUser:
				out.Service = m[1]
			case natsauth.SysUser:
				out.Sys = m[1]
			case natsauth.IdentityUser:
				out.Identity = m[1]
			default:
				// The per-area and administrator logins, by username. Anything else with a hash
				// is not ours to read and is left out.
				if isNatsLoginUser(m[2]) || isMQTT5PreviewLoginUser(m[2]) {
					if out.Logins == nil {
						out.Logins = map[string]string{}
					}
					out.Logins[m[2]] = m[1]
				}
			}
		}
	}
	return out
}

func DeployedInstanceConfig(ctx context.Context, kubeContext, instanceId string) (*config.InstanceConfiguration, error) {
	restCfg, err := RestConfig(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("building kube config to check for an existing instance: %w", err)
	}
	typed, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, err
	}
	return deployedInstanceConfigVia(ctx, typed, instanceId)
}

// deployedInstanceConfigVia is DeployedInstanceConfig against a given client, so what it
// overlays and what it refuses can be exercised without a cluster.
func deployedInstanceConfigVia(ctx context.Context, typed kubernetes.Interface, instanceId string) (*config.InstanceConfiguration, error) {
	name := fmt.Sprintf("dci-%s-config", instanceId)
	// 🔴 THE NAMESPACE COMES THROUGH InstanceNamespace; THE SECRET NAME DOES NOT. Both are
	// built from the instance id and they are not the same string — the `dci-` above is the
	// Secret-NAME prefix this read is contracted to (see instanceConfigSecretName). Reading
	// the wrong namespace answers NotFound, which this function reads as "no instance
	// there" — the mint branch, over a live instance.
	// 🔴🔴 BOTH NAMESPACES ARE ASKED, AND THE SECOND IS NOT TIDINESS. An instance built
	// before instance namespaces were prefixed keeps its unprefixed one, and this function
	// is how the other commands find out an instance is THERE. Asking only about the
	// prefixed name answers "nothing here" about a live instance, and what each caller does
	// with that answer is the damage: `dcctl upgrade` reports the instance was never
	// finished and advises completing or destroying it, and stepRefuseRebuild stops
	// refusing — so a re-run mints a fresh root key and re-sets the live instance's
	// database login. On a machine holding that instance's OpenTofu state a later fence
	// still stops it; from any other machine nothing does.
	//
	// 🔑 THE LEGACY CANDIDATE IS LABEL-GATED, for the reason destroy's is: the bare id is
	// the shape of an ordinary namespace somebody else owns, and a Secret in it that
	// happened to match this name would otherwise be read as this instance's.
	for _, candidate := range instanceNamespaceCandidates(ctx, typed, instanceId) {
		sec, err := typed.CoreV1().Secrets(candidate).Get(ctx, name, metav1.GetOptions{})
		switch {
		case err == nil:
			if runtime, ok := sec.Data[instanceRuntimeConfigKey]; ok {
				if err := validateInstanceRuntimeDocument(runtime); err != nil {
					return nil, fmt.Errorf("Secret %s/%s entry %s: %w", candidate, name, instanceRuntimeConfigKey, err)
				}
			}
			cfg, err := parseDeployedConfig(sec.Data["instance"], instanceId, name)
			if err != nil {
				return nil, err
			}
			cfg.Infrastructure.Secrets.RootKey, err = readRootKeySecret(ctx, typed, candidate, instanceId, cfg.Infrastructure.Secrets.RootKey)
			if err != nil {
				return nil, err
			}
			// The callout's seeds live in a Secret of their own now, so this view of the running
			// instance overlays them: every caller that asks what the instance runs on (the
			// reuse paths, the upgrade) gets the seeds from where they are, with the document's own
			// copy as the fallback for an instance written before the split.
			issuer, xkey, err := readCalloutSeeds(ctx, typed, candidate, instanceId)
			if err != nil {
				return nil, err
			}
			if issuer != "" {
				cfg.Infrastructure.Nats.Auth.CalloutIssuerSeed = issuer
			}
			cfg.Infrastructure.Nats.Auth.CalloutXKeySeed = xkey
			// ...and the identity-account login, from the Secret only user-management mounts.
			identity, err := readIdentityPassword(ctx, typed, candidate, instanceId)
			if err != nil {
				return nil, err
			}
			cfg.Infrastructure.Nats.Auth.IdentityPassword = identity
			// ...and each area's own login, from the Secret only that area mounts.
			logins, err := readNatsLoginPasswords(ctx, typed, candidate, instanceId)
			if err != nil {
				return nil, err
			}
			cfg.Infrastructure.Nats.Auth.AreaPasswords = logins
			return cfg, nil
		case apierrors.IsNotFound(err):
			continue
		default:
			return nil, fmt.Errorf("checking whether instance %q already exists (Secret %s/%s): %w. "+
				"Refusing to continue: if the instance IS there, minting fresh credentials would rotate them "+
				"out from under it — making every stored secret unreadable and breaking broker auth for every "+
				"pod that starts afterwards", instanceId, candidate, name, err)
		}
	}
	return nil, nil
}

// instanceNamespaceCandidates is where an instance's own objects may be: its namespace,
// and — only while it carries this instance's label — the unprefixed one an earlier build
// would have used.
//
// 🔴 A FAILED LEGACY LOOKUP DROPS THE CANDIDATE RATHER THAN FAILING THE CALL. The caller's
// read of the instance's own namespace is the authoritative one and reports its own errors;
// this is a widening for one pre-GA generation, and making every caller fail on a cluster
// that will not answer one extra namespace read would be the worse trade. Deletable at GA
// with the rest of the pre-prefix handling.
func instanceNamespaceCandidates(ctx context.Context, typed kubernetes.Interface, instance string) []string {
	own := InstanceNamespace(instance)
	if own == instance {
		return []string{own}
	}
	ns, err := typed.CoreV1().Namespaces().Get(ctx, instance, metav1.GetOptions{})
	if err != nil || ns.Labels[instanceNamespaceLabel] != instance {
		return []string{own}
	}
	return []string{own, instance}
}

// parseDeployedConfig turns the config Secret's payload into the instance's
// configuration. Split out so the two ways it can refuse are testable without a
// cluster — they are the ways this whole lookup can be wrong about a LIVE instance,
// which is the only direction that costs anything.
//
// The Secret being there at all means the instance is there, so an empty or
// undecodable payload is a MALFORMED instance, not an absent one. Reading it as
// absent would take the mint branch against something live. (It used to do exactly
// that for an absent key; the blast radius was one key and is now every credential.)
func parseDeployedConfig(raw []byte, instanceId, secretName string) (*config.InstanceConfiguration, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("instance %q has a configuration Secret (%s/%s) with no \"instance\" payload, "+
			"so what it is running cannot be determined. Refusing to continue rather than treat it as a "+
			"fresh install, which would rotate every credential out from under it. Inspect the Secret, or "+
			"`dcctl destroy` the instance if it is not wanted",
			instanceId, InstanceNamespace(instanceId), secretName)
	}
	// The raw replay check before the typed decode of well-formed JSON: decoding loses a
	// repeated key, and a value the services cannot decode should be named as that rather
	// than as a type error. Malformed JSON keeps the decode's own sentence.
	if json.Valid(raw) {
		if _, err := checkedFailedReplayDocument(raw, false); err != nil {
			return nil, err
		}
	}
	cfg := &config.InstanceConfiguration{}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("decoding the configuration of the existing instance %q: %w", instanceId, err)
	}
	return cfg, nil
}

// ReconcileEscrow settles the artifact for an instance whose root key already
// existed — a re-run, where WriteEscrow's refusal to overwrite would otherwise stop
// a perfectly ordinary upgrade.
//
// Three cases, and each says something different:
//   - an artifact that matches the running key: nothing to do, and saying so is the
//     "is my escrow current?" check happening on every re-run. 🔴 The header's
//     fingerprint is only a CLAIM: it is cleartext, outside what the passphrase
//     protects, so a truncated or altered ciphertext keeps it intact. "verified" is
//     said only of an artifact OPENED with this run's passphrase that gave back the
//     running key; one that does not open is refused, and with no passphrase in hand
//     it is "present, not opened", never verified.
//   - an artifact that does NOT match: refuse. It is an ORPHAN — it protects a key
//     this instance no longer uses — and quietly leaving it would mean the operator
//     holds a file they believe is their recovery path and is not.
//   - no artifact: write one. An instance first bootstrapped with --no-escrow gains
//     an escrow the next time someone runs bootstrap properly.
func ReconcileEscrow(plan EscrowPlan, rootKeyBase64, instance string, now time.Time) (string, error) {
	if plan.Path == "" {
		return "", nil
	}
	raw, err := os.ReadFile(plan.Path)
	if err != nil {
		if os.IsNotExist(err) {
			if err := WriteEscrow(plan, rootKeyBase64, instance, now); err != nil {
				return "", err
			}
			return string(escrowWritten), nil
		}
		return "", fmt.Errorf("reading the existing escrow artifact: %w", err)
	}
	art, err := escrow.Decode(raw)
	if err != nil {
		return "", fmt.Errorf("%s exists but is not a readable escrow artifact (%w). "+
			"Move it aside so a fresh one can be written, or restore the file if it matters", plan.Path, err)
	}
	key, err := base64.StdEncoding.DecodeString(rootKeyBase64)
	if err != nil {
		return "", fmt.Errorf("decoding the instance root key: %w", err)
	}
	defer zeroBytes(key)
	if !art.Matches(key) {
		return "", fmt.Errorf("the escrow artifact at %s does NOT hold the root key instance %q is running.\n"+
			"  It is an orphan: it would not open this instance's stored secrets, so this instance currently has\n"+
			"  no usable escrow. Move it aside to have a correct one written, after checking with\n"+
			"  `dcctl secrets escrow show %s` that it is not the only copy of a key you still need",
			plan.Path, instance, plan.Path)
	}
	if plan.Passphrase == "" {
		return string(escrowPresentNotOpened), nil
	}
	if err := openMatchesKey(art, plan.Passphrase, key); err != nil {
		return "", fmt.Errorf("the escrow artifact at %s names the root key instance %q is running, but %w.\n"+
			"  Its header matches; what it protects could not be confirmed, so as it stands it may recover\n"+
			"  nothing. Re-run with the passphrase it was written with, or check it with\n"+
			"  `dcctl secrets escrow verify %s --instance %s --open`; if it is damaged, move it aside to have a\n"+
			"  correct one written",
			plan.Path, instance, err, plan.Path, instance)
	}
	return string(escrowVerified), nil
}

// openMatchesKey opens art with passphrase and reports whether it gives back key. The
// header's fingerprint (Artifact.Matches) needs no passphrase and is never proof on its
// own: it is cleartext, so damage to the ciphertext leaves it intact.
func openMatchesKey(art *escrow.Artifact, passphrase string, key []byte) error {
	opened, err := escrow.Open(art, passphrase)
	if err != nil {
		return fmt.Errorf("it does not open with the passphrase given (%v)", err)
	}
	defer zeroBytes(opened)
	if !bytes.Equal(opened, key) {
		return errors.New("it does not open to that key")
	}
	return nil
}

// DeployedRootKey reads both deployed copies and requires them to agree when
// both are present. A single copy supports older and dedicated-only instances.
func DeployedRootKey(ctx context.Context, kubeContext, instanceId string) ([]byte, error) {
	restCfg, err := RestConfig(kubeContext)
	if err != nil {
		return nil, fmt.Errorf("building kube config: %w", err)
	}
	typed, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, err
	}
	return deployedRootKeyVia(ctx, typed, instanceId)
}

func deployedRootKeyVia(ctx context.Context, typed kubernetes.Interface, instanceId string) ([]byte, error) {
	name := instanceConfigSecretName(instanceId)
	var rootKey string
	for _, namespace := range instanceNamespaceCandidates(ctx, typed, instanceId) {
		var legacy string
		secret, err := typed.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		configFound := err == nil
		switch {
		case configFound:
			if doc, ok := secret.Data["instance"]; ok {
				cfg, err := parseDeployedConfig(doc, instanceId, name)
				if err != nil {
					return nil, err
				}
				legacy = cfg.Infrastructure.Secrets.RootKey
			}
		case !apierrors.IsNotFound(err):
			return nil, fmt.Errorf("reading Secret %s/%s entry instance: %w", namespace, name, err)
		}
		rootKey, err = readRootKeySecret(ctx, typed, namespace, instanceId, legacy)
		if err != nil {
			return nil, err
		}
		// A config Secret makes its namespace authoritative even if its key is absent.
		if configFound || rootKey != "" {
			break
		}
	}
	key, err := (config.SecretsConfiguration{RootKey: rootKey}).DecodedRootKey()
	if err != nil {
		return nil, fmt.Errorf("instance %q: %w", instanceId, err)
	}
	return key, nil
}

// removeStatePreservingEscrow removes dir the way destroy wants it removed —
// completely — EXCEPT for any *.escrow artifact beneath it, which it leaves in
// place along with the directories needed to hold them. It returns what it kept.
//
// resolveEscrowPath refuses to WRITE an artifact here, so nothing dcctl produces
// should land under this directory in the first place. This is the backstop for the
// two cases that check cannot see: a file an operator put here by hand because it
// seemed like the natural place, and one written by an earlier dcctl that had no
// opinion. Both are exactly the cases where the operator does not know the file is
// about to be deleted.
//
// The asymmetry is deliberate. Sparing a stale escrow file costs a stray file on
// disk. Deleting a live one costs every secret in a database backup that is still
// sitting in object storage, silently, with no error at the time and no way back.
func removeStatePreservingEscrow(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var kept []string
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		switch {
		// The suffix is checked BEFORE IsDir, so a directory called `backups.escrow`
		// is spared rather than descended into and emptied. It reads as a container of
		// escrow material to everyone except a switch that asks "is it a directory?"
		// first, which is what the previous ordering did.
		case looksLikeEscrow(e.Name()):
			kept = append(kept, p)
		case e.IsDir():
			sub, err := removeStatePreservingEscrow(p)
			// Return what was spared even on failure. Dropping it meant that a
			// permission error mid-walk left a half-removed tree AND said nothing about
			// the artifacts still in it — the moment the operator most needs to know.
			kept = append(kept, sub...)
			if err != nil {
				return kept, err
			}
		default:
			if err := os.Remove(p); err != nil {
				return kept, err
			}
		}
	}
	// Only collapse the directory itself once nothing under it survived — including
	// anything a nested call spared, which is why this reads the accumulated list
	// rather than this level's entries.
	if len(kept) == 0 {
		if err := os.RemoveAll(dir); err != nil {
			return kept, err
		}
	}
	return kept, nil
}

// resolveSymlinks returns the real path, or the input unchanged when it cannot be
// resolved (most often because it does not exist yet).
func resolveSymlinks(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// looksLikeEscrow reports whether a name is plausibly root-key escrow material that
// destroy must not delete.
//
// Deliberately GENEROUS, and the asymmetry is the whole argument: sparing a file
// that turns out to be nothing costs a stray file on disk, while deleting a real one
// costs every secret in a database backup the operator still has, silently, with no
// error at the time and no way back. So it matches decoration too — `.escrow.gpg`,
// `.escrow.bak`, `rootkey.txt` — because those are exactly the spellings a careful
// operator produces when they encrypt or copy the artifact, and the earlier
// exact-suffix rule deleted all of them.
func looksLikeEscrow(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, EscrowFileExt) || strings.Contains(lower, "rootkey") || strings.Contains(lower, "root-key")
}

// zeroBytes clears a key buffer once it is no longer needed.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
